// Package display selects a live view and shares observations between clients.
package display

import (
	"bytes"
	"context"
	"errors"
	"image/jpeg"
	"sync"
	"time"
)

const period = 500 * time.Millisecond
const sensitivity = .025

type Input struct {
	HDMI, Screen, Webcam []byte
	Different            bool
}

type Frame struct {
	ID           uint64    `json:"id"`
	At           time.Time `json:"at"`
	Mode         string    `json:"mode"`
	Source       string    `json:"source"`
	Reason       string    `json:"reason"`
	HDMI         bool      `json:"hdmi"`
	Black        bool      `json:"black"`
	Live         bool      `json:"live"`
	CapturedAt   time.Time `json:"captured_at,omitzero"`
	Stale        bool      `json:"stale"`
	Change       float64   `json:"change"`
	StableMS     int64     `json:"stable_ms"`
	Alternate    string    `json:"alternate,omitempty"`
	Image, Other []byte    `json:"-"`
	sig, other   *signature
}

// Compare small patches rather than individual pixels to tolerate camera noise.
type signature [64 * 36][3]uint8

func fingerprint(data []byte) *signature {
	if len(data) == 0 {
		return nil
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil || int64(cfg.Width)*int64(cfg.Height) > 32<<20 {
		return nil
	}
	img, err := jpeg.Decode(bytes.NewReader(data))
	if err != nil {
		return nil
	}
	s := new(signature)
	for i := range s {
		var r, g, b uint32
		for j := range 4 {
			x := (4*(i%64) + 1 + 2*(j%2)) * cfg.Width / 256
			y := (4*(i/64) + 1 + 2*(j/2)) * cfg.Height / 144
			a, d, c, _ := img.At(x, y).RGBA()
			r += a
			g += d
			b += c
		}
		s[i] = [3]byte{byte(r >> 10), byte(g >> 10), byte(b >> 10)}
	}
	return s
}

func distance(a, b *signature) float64 {
	if a == b {
		return 0
	}
	if a == nil || b == nil {
		return 1
	}
	changed := 0
	for i, p := range a {
		for j, v := range p {
			d := int(v) - int(b[i][j])
			if d > 24 || d < -24 {
				changed++
				break
			}
		}
	}
	return float64(changed) / float64(len(a))
}

func black(s *signature) bool {
	if s == nil {
		return false
	}
	lit := 0
	for _, p := range s {
		if max(p[0], p[1], p[2]) > 22 {
			lit++
		}
	}
	return lit < len(s)/100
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
	stableSince         time.Time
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
	if m.retention > 0 {
		t := time.NewTicker(period)
		defer t.Stop()
		tick = t.C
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
		m.Capture(ctx)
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
		f.CapturedAt = now
		f.Black = black(f.sig)
		f.Change = delta(prev, f)
		if m.anchor.sig == nil || delta(m.anchor, f) >= sensitivity || now.Sub(prev.At) > 3*time.Second {
			m.anchor = f
			m.stableSince = now
		}
		f.StableMS = now.Sub(m.stableSince).Milliseconds()
	}
	// Signal waits track the KVM itself, independently of manual selection.
	m.video = Frame{ID: f.ID, At: now, Mode: mode}
	if h != nil {
		m.video = Frame{ID: f.ID, At: now, CapturedAt: now, Mode: mode, Source: "hdmi", Reason: "KVM video available", HDMI: true, Live: true, Black: black(h), Image: in.HDMI, sig: h}
	}
	m.current = f
	m.record(f)
	close(m.updated)
	m.updated = make(chan struct{})
	return f
}
