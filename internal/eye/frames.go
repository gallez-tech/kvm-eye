package eye

import (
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
	source   ScreenshotSource
	mu       sync.Mutex
	at       time.Time
	img      []byte
	err      error
	fetching chan struct{}
}

func (e *Eye) HasVideo() bool { return e.hdmi.source != nil }
func (e *Eye) Screenshot(ctx context.Context, region string) ([]byte, error) {
	if region == "" || !e.HasVideo() {
		return e.HDMI(ctx)
	}
	return e.hdmi.source.Screenshot(ctx, region)
}

// HDMI shares a single bounded fetch. Each caller may leave independently.
func (e *Eye) HDMI(ctx context.Context) ([]byte, error) {
	c := &e.hdmi
	if c.source == nil {
		return nil, errors.New("no KVM video source")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	c.mu.Lock()
	if time.Since(c.at) < 400*time.Millisecond {
		defer c.mu.Unlock()
		return c.img, c.err
	}
	if c.fetching == nil {
		c.fetching = make(chan struct{})
		go c.fetch(context.WithoutCancel(ctx))
	}
	done := c.fetching
	c.mu.Unlock()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-done:
		c.mu.Lock()
		defer c.mu.Unlock()
		return c.img, c.err
	}
}

func (c *screenshotCache) fetch(parent context.Context) {
	ctx, cancel := context.WithTimeout(parent, 8*time.Second)
	defer cancel()
	img, err := c.source.Screenshot(ctx, "")
	if err == nil && len(img) == 0 {
		err = errors.New("empty HDMI screenshot")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.img, c.err, c.at = img, err, time.Now()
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
