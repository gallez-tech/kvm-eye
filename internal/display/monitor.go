// Package display selects a live view and shares observations between clients.
package display

import (
	"bytes"
	"context"
	"errors"
	"image"
	"sync"
	"time"
)

const period = 500 * time.Millisecond
const sensitivity = .025

type Input struct {
	HDMI, Screen, Webcam []byte
	HDMIAt, CameraAt     time.Time
	Different            bool
}

type Frame struct {
	ID              uint64    `json:"id"`
	At              time.Time `json:"at"`
	Mode            string    `json:"mode"`
	Source          string    `json:"source"`
	Reason          string    `json:"reason"`
	HDMI            bool      `json:"hdmi"`
	Black           bool      `json:"black"`
	Live            bool      `json:"live"`
	CapturedAt      time.Time `json:"captured_at,omitzero"`
	Stale           bool      `json:"stale"`
	Change          float64   `json:"change"`
	StableMS        int64     `json:"stable_ms"`
	Alternate       string    `json:"alternate,omitempty"`
	OtherCapturedAt time.Time `json:"other_captured_at,omitzero"`
	Width           int       `json:"width,omitempty"`
	Height          int       `json:"height,omitempty"`
	Region          *Region   `json:"region,omitempty"`
	Image, Other    []byte    `json:"-"`
	sig, other      *signature
}

// StableSince bounds the interval by both wall time and actual capture time.
// A newly observed but cached frame cannot backdate or extend stability.
func (f Frame) StableSince(start Frame) time.Duration {
	return max(0, min(f.At.Sub(start.At), f.CapturedAt.Sub(start.CapturedAt)))
}

// Compare small patches rather than individual pixels to tolerate camera noise.
type signature struct {
	size    image.Point
	patches [64 * 36][3]uint8
}

func fingerprint(data []byte) *signature {
	if len(data) == 0 {
		return nil
	}
	img, err := (*Region)(nil).Decode(data)
	if err != nil {
		return nil
	}
	return sample(img)
}

func sample(img image.Image) *signature {
	bounds := img.Bounds()
	s := &signature{size: bounds.Size()}
	for i := range s.patches {
		var r, g, b uint32
		for j := range 4 {
			x := bounds.Min.X + (4*(i%64)+1+2*(j%2))*bounds.Dx()/256
			y := bounds.Min.Y + (4*(i/64)+1+2*(j/2))*bounds.Dy()/144
			a, d, c, _ := img.At(x, y).RGBA()
			r += a
			g += d
			b += c
		}
		s.patches[i] = [3]byte{byte(r >> 10), byte(g >> 10), byte(b >> 10)}
	}
	return s
}

func distance(a, b *signature) float64 {
	if a == b {
		return 0
	}
	if a == nil || b == nil || a.size != b.size {
		return 1
	}
	changed := 0
	for i, p := range a.patches {
		for j, v := range p {
			d := int(v) - int(b.patches[i][j])
			if d > 24 || d < -24 {
				changed++
				break
			}
		}
	}
	return float64(changed) / float64(len(a.patches))
}

func black(s *signature) bool {
	if s == nil {
		return false
	}
	lit := 0
	for _, p := range s.patches {
		if max(p[0], p[1], p[2]) > 22 {
			lit++
		}
	}
	return lit < len(s.patches)/100
}

func delta(a, b Frame) float64 {
	if a.Source != b.Source || a.Alternate != b.Alternate {
		return 1
	}
	return max(distance(a.sig, b.sig), distance(a.other, b.other))
}

type Monitor struct {
	capture             func(context.Context) Input
	retention           time.Duration
	mu                  sync.Mutex
	mode                string
	current, anchor     Frame
	video               Frame
	lastHDMI, lastPanel *signature
	hdmiSince           time.Time
	panelMoves          int
	history             []Frame
	size                int
	wake, updated       chan struct{}
}

func New(capture func(context.Context) Input, retention time.Duration) *Monitor {
	return &Monitor{capture: capture, retention: retention, mode: "auto", wake: make(chan struct{}, 1), updated: make(chan struct{})}
}

// Run samples continuously only when recording history. Otherwise requests
// wake one shared producer, including when many clients wait concurrently.
func (m *Monitor) Run(ctx context.Context) {
	var tick <-chan time.Time
	var ticker *time.Ticker
	interval := period
	if m.retention > 0 {
		ticker = time.NewTicker(interval)
		defer ticker.Stop()
		tick = ticker.C
	}
	var last time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick:
		case <-m.wake:
		}
		if delay := period - time.Since(last); delay > 0 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(delay):
			}
		}
		last = time.Now()
		f := m.Capture(ctx)
		if ticker != nil {
			// Only background history backs off. A waiter always wakes the
			// producer directly, even on a previously idle desktop.
			next := period
			if f.StableMS >= 10_000 {
				next = max(period, min(2*time.Second, m.retention/2))
			}
			if interval != next {
				interval = next
				ticker.Reset(interval)
			}
		}
	}
}

// Capture samples synchronously for one-shot snapshots. While Run owns the
// sampler, clients use Current to share observations instead.
func (m *Monitor) Capture(ctx context.Context) Frame {
	in := m.capture(ctx)
	return m.observe(in, time.Now())
}

func (m *Monitor) Select(mode string) error {
	switch mode {
	case "auto", "hdmi", "screen", "webcam":
	default:
		return errors.New("source must be auto, hdmi, screen or webcam")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.mode = mode
	return nil
}

func (m *Monitor) Current(ctx context.Context) (Frame, error) { return m.next(ctx, 0, false) }

// Fresh obtains a new baseline for an action, skipping observations made
// from images captured before the caller started. Signal loss is returned
// immediately so the caller can decline the operation.
func (m *Monitor) Fresh(ctx context.Context) (Frame, error) {
	started := time.Now()
	var id uint64
	for {
		f, err := m.Next(ctx, id)
		if err != nil || !f.Live || f.CapturedAt.After(started) {
			return f, err
		}
		id = f.ID
	}
}

// Next shares the next observation after the given frame ID. Observations
// can repeat a cached image, so consumers also check CapturedAt.
func (m *Monitor) Next(ctx context.Context, after uint64) (Frame, error) {
	return m.next(ctx, after, false)
}

func (m *Monitor) next(ctx context.Context, after uint64, video bool) (Frame, error) {
	for {
		if err := ctx.Err(); err != nil {
			return Frame{}, err
		}
		m.mu.Lock()
		f, ch := m.current, m.updated
		if video {
			f = m.video
		}
		ready := f.ID > after && f.Mode == m.mode && time.Since(f.At) < period
		m.mu.Unlock()
		if ready {
			return f, nil
		}
		select {
		case m.wake <- struct{}{}:
		default:
		}
		select {
		case <-ctx.Done():
			return Frame{}, ctx.Err()
		case <-ch:
		}
	}
}

func (m *Monitor) observe(in Input, now time.Time) Frame {
	if in.HDMIAt.IsZero() {
		in.HDMIAt = now
	}
	if in.CameraAt.IsZero() {
		in.CameraAt = now
	}
	m.mu.Lock()
	mode, prev := m.mode, m.current
	m.mu.Unlock()
	// Repeated HDMI JPEGs are common during boot. Skip decoding them again.
	signatureFor := func(data []byte) *signature {
		if len(data) == 0 {
			return nil
		}
		if bytes.Equal(data, prev.Image) {
			return prev.sig
		}
		if bytes.Equal(data, prev.Other) {
			return prev.other
		}
		return fingerprint(data)
	}
	h, p := signatureFor(in.HDMI), signatureFor(in.Screen)
	var w *signature
	if (h == nil && p == nil) || mode == "webcam" {
		w = signatureFor(in.Webcam)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	f := Frame{ID: prev.ID + 1, At: now, Mode: mode, HDMI: h != nil}
	if h == nil || distance(h, m.lastHDMI) >= sensitivity || now.Sub(prev.At) > 3*time.Second {
		m.lastHDMI = h
		m.hdmiSince = now
		m.panelMoves = 0
	} else if p != nil && m.lastPanel != nil && distance(p, m.lastPanel) >= sensitivity {
		if in.Different {
			m.panelMoves++
		} else {
			m.panelMoves = 0
		}
	}
	m.lastPanel = p
	switch mode {
	case "hdmi":
		f.Source, f.Image, f.sig = "hdmi", in.HDMI, h
	case "screen":
		f.Source, f.Image, f.sig = "screen", in.Screen, p
	case "webcam":
		f.Source, f.Image, f.sig = "webcam", in.Webcam, w
	case "auto":
		switch {
		case p != nil && (h == nil || black(h) && !black(p)):
			f.Source, f.Image, f.sig, f.Reason = "screen", in.Screen, p, "KVM video missing or black"
		case h != nil:
			f.Source, f.Image, f.sig, f.Reason = "hdmi", in.HDMI, h, "KVM video available"
			if p != nil && in.Different && !black(p) {
				f.Alternate, f.Other, f.other, f.Reason = "screen", in.Screen, p, "displays differ"
				if m.panelMoves >= 3 && now.Sub(m.hdmiSince) >= 5*time.Second {
					f.Source, f.Image, f.sig = "screen", in.Screen, p
					f.Alternate, f.Other, f.other, f.Reason = "hdmi", in.HDMI, h, "possible frozen KVM video: panel changing independently"
				}
			}
		case w != nil:
			f.Source, f.Image, f.sig, f.Reason = "webcam", in.Webcam, w, "no straightened screen or KVM video"
		}
	}
	if f.sig == nil {
		f.Image = nil
		f.Reason = "no live picture"
		if mode == "auto" && prev.Image != nil {
			f.Source, f.Image, f.sig, f.Stale = prev.Source, prev.Image, prev.sig, true
			f.CapturedAt = prev.CapturedAt
			f.Reason = "no live picture; last known image is stale"
		}
		m.anchor = Frame{}
	} else {
		if f.Reason == "" {
			f.Reason = "manual selection"
		}
		f.Live = true
		f.CapturedAt = in.CameraAt
		if f.Source == "hdmi" {
			f.CapturedAt = in.HDMIAt
		}
		switch f.Alternate {
		case "hdmi":
			f.OtherCapturedAt = in.HDMIAt
		case "screen":
			f.OtherCapturedAt = in.CameraAt
		}
		f.Black = black(f.sig)
		f.Change = delta(prev, f)
		if m.anchor.sig == nil || delta(m.anchor, f) >= sensitivity || now.Sub(prev.At) > 3*time.Second {
			m.anchor = f
		}
		f.StableMS = f.StableSince(m.anchor).Milliseconds()
	}
	if f.sig != nil {
		f.Width, f.Height = f.sig.size.X, f.sig.size.Y
	}
	// Signal waits track the KVM itself, independently of manual selection.
	m.video = Frame{ID: f.ID, At: now, Mode: mode}
	if h != nil {
		m.video = Frame{
			ID: f.ID, At: now, CapturedAt: in.HDMIAt, Mode: mode, Source: "hdmi", Reason: "KVM video available",
			HDMI: true, Live: true, Black: black(h), Image: in.HDMI, sig: h, Width: h.size.X, Height: h.size.Y,
		}
	}
	m.current = f
	m.record(f)
	close(m.updated)
	m.updated = make(chan struct{})
	return f
}
