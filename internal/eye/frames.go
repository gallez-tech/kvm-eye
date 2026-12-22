package eye

import (
	"bytes"
	"context"
	"errors"
	"sync"
	"time"

	"github.com/gallez-tech/kvm-eye/internal/vision"
)

type FrameSource interface {
	Frame() ([]byte, time.Time, error)
	Next(context.Context, uint64) ([]byte, uint64, error)
}

type ScreenshotSource interface {
	Screenshot(context.Context, string) ([]byte, error)
}

type screenshotCache struct {
	source         ScreenshotSource
	mu             sync.Mutex
	at, capturedAt time.Time
	img            []byte
	err            error
	fetching       chan struct{}
	stillSince     time.Time
	delay          time.Duration
	lifetime       context.Context
}

func (e *Eye) VideoSource() ScreenshotSource { return e.hdmi.source }
func (e *Eye) HasVideo() bool                { return e.hdmi.source != nil }
func (e *Eye) Screenshot(ctx context.Context, region string) ([]byte, error) {
	if region == "" || !e.HasVideo() {
		return e.HDMI(ctx)
	}
	return e.hdmi.source.Screenshot(ctx, region)
}

// HDMI shares a single bounded fetch. Each caller may leave independently.
func (e *Eye) HDMI(ctx context.Context) ([]byte, error) {
	img, _, err := e.HDMIFrame(ctx)
	return img, err
}

func (e *Eye) HDMIFrame(ctx context.Context) ([]byte, time.Time, error) {
	return e.hdmi.get(ctx, time.Time{}, 0)
}

// NextScreenshot shares a single polling schedule across all viewers of a
// screenshot-only source. Slow viewers can skip frames. The ordinary snapshot
// cache remains available for detection, history and action verification.
func (e *Eye) NextScreenshot(ctx context.Context, after time.Time, period time.Duration) ([]byte, time.Time, error) {
	return e.hdmi.get(ctx, after, max(period, time.Second/8))
}

func (c *screenshotCache) get(ctx context.Context, after time.Time, period time.Duration) ([]byte, time.Time, error) {
	if c.source == nil {
		return nil, time.Time{}, errors.New("no KVM video source")
	}
	for {
		if err := ctx.Err(); err != nil {
			return nil, time.Time{}, err
		}
		c.mu.Lock()
		if period == 0 {
			if time.Since(c.at) >= 400*time.Millisecond {
				break
			}
		} else {
			wait := time.Until(c.capturedAt.Add(max(period, c.delay)))
			if wait <= 0 {
				break
			}
			if !c.capturedAt.After(after) {
				c.mu.Unlock()
				select {
				case <-ctx.Done():
					return nil, time.Time{}, ctx.Err()
				case <-time.After(wait):
					continue
				}
			}
		}
		defer c.mu.Unlock()
		return c.img, c.capturedAt, c.err
	}
	if c.fetching == nil {
		c.fetching = make(chan struct{})
		parent := c.lifetime
		if parent == nil {
			parent = context.WithoutCancel(ctx)
		}
		go c.fetch(parent)
	}
	done := c.fetching
	c.mu.Unlock()
	select {
	case <-ctx.Done():
		return nil, time.Time{}, ctx.Err()
	case <-done:
		c.mu.Lock()
		defer c.mu.Unlock()
		return c.img, c.capturedAt, c.err
	}
}

func (c *screenshotCache) fetch(parent context.Context) {
	ctx, cancel := context.WithTimeout(parent, 8*time.Second)
	defer cancel()
	// A request already in flight at the time of an action cannot verify it.
	capturedAt := time.Now()
	var img []byte
	var err error
	if feed, ok := c.source.(FrameSource); ok {
		if _, _, err = feed.Next(ctx, 0); err == nil {
			img, capturedAt, err = feed.Frame()
		}
	} else {
		img, err = c.source.Screenshot(ctx, "")
	}
	if err == nil && len(img) == 0 {
		err = errors.New("empty HDMI screenshot")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, direct := c.source.(FrameSource); !direct {
		// Poll gently on static screens, slow devices and lost signals.
		// A changed picture immediately restores the requested cadence.
		if err != nil {
			c.delay = min(5*time.Second, max(500*time.Millisecond, 2*c.delay))
			c.stillSince = time.Time{}
		} else {
			c.delay = min(2*time.Second, time.Since(capturedAt)*5/4)
			if c.stillSince.IsZero() || !bytes.Equal(img, c.img) {
				c.stillSince = capturedAt
			} else if time.Since(c.stillSince) > 2*time.Second {
				c.delay = max(c.delay, 500*time.Millisecond)
			}
		}
	}
	c.img, c.err, c.at, c.capturedAt = img, err, time.Now(), capturedAt
	close(c.fetching)
	c.fetching = nil
}

type renderCache struct {
	mu   sync.Mutex
	seq  uint64
	quad vision.Quad
	img  []byte
}

// StreamFrame shares the latest render across viewers of the same stream.
// Quads and their optional boxes are immutable after publication.
func (e *Eye) StreamFrame(frame []byte, seq uint64, screen bool) ([]byte, error) {
	cache := &e.overlay
	if screen {
		cache = &e.screen
	}
	cache.mu.Lock()
	defer cache.mu.Unlock()
	q, _, _, _ := e.Quad()
	if cache.img != nil && cache.seq == seq && cache.quad == q {
		return cache.img, nil
	}
	var img []byte
	var err error
	if screen {
		if !q.Found {
			return nil, errors.New("screen not found")
		}
		img, err = vision.Warp(frame, q, e.opts.OutWidth, e.opts.OutHeight, e.opts.JPEGQuality)
	} else {
		img, err = vision.Overlay(frame, q, 80)
	}
	if err == nil && seq >= cache.seq {
		cache.seq, cache.quad, cache.img = seq, q, img
	}
	return img, err
}
