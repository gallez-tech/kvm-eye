package display

import (
	"context"
	"errors"
	"time"
)

const maxBytes = 64 << 20
const maxEntries = 600

func (m *Monitor) prune(now time.Time) {
	for len(m.history) > 0 && (now.Sub(m.history[0].At) > m.retention || len(m.history) > maxEntries || m.size > maxBytes) {
		m.size -= len(m.history[0].Image) + len(m.history[0].Other)
		m.history[0] = Frame{}
		m.history = m.history[1:]
	}
}

func (m *Monitor) record(f Frame) {
	if m.retention <= 0 {
		return
	}
	m.prune(f.At)
	if f.Stale || f.Image == nil {
		return
	}
	if n := len(m.history); n > 0 && delta(m.history[n-1], f) < sensitivity {
		// Preserve the keyframe ID and original pixels, extending its last-seen time.
		m.history[n-1].At = f.At
		m.history[n-1].StableMS = f.StableMS
		return
	}
	m.history = append(m.history, f)
	m.size += len(f.Image) + len(f.Other)
	m.prune(f.At)
}

func (m *Monitor) Enabled() bool { return m.retention > 0 }

func (m *Monitor) History(seconds, limit int) []Frame {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	m.prune(now)
	if limit <= 0 || limit > maxEntries {
		limit = maxEntries
	}
	out := make([]Frame, 0, min(limit, len(m.history)))
	for _, f := range m.history {
		if seconds <= 0 || now.Sub(f.At).Seconds() <= float64(seconds) {
			out = append(out, f)
		}
	}
	return out[max(0, len(out)-limit):]
}

type WaitOptions struct {
	Timeout   int     `json:"timeout,omitempty" jsonschema:"Timeout in seconds (default 30; maximum 300)."`
	Threshold float64 `json:"threshold,omitempty" jsonschema:"Fraction of changed patches (0 to 1; default 0.025)."`
	StableMS  int     `json:"stable_for_ms,omitempty" jsonschema:"Require this many milliseconds of stability after matching."`
}

func (m *Monitor) Wait(ctx context.Context, event string, o WaitOptions) (Frame, error) {
	switch event {
	case "change", "stable", "black", "hdmi":
	default:
		return Frame{}, errors.New("unknown display event")
	}
	if o.Timeout < 0 || o.Timeout > 300 || o.Threshold < 0 || o.Threshold > 1 || o.StableMS < 0 || o.StableMS > 300000 {
		return Frame{}, errors.New("invalid wait options")
	}
	if o.Timeout == 0 {
		o.Timeout = 30
	}
	if o.Threshold == 0 {
		o.Threshold = sensitivity
	}
	if event == "stable" && o.StableMS == 0 {
		o.StableMS = 1000
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(o.Timeout)*time.Second)
	defer cancel()
	var baseline, candidate, prev Frame
	for {
		f, err := m.next(ctx, prev.ID, event == "hdmi")
		if err != nil {
			return Frame{}, err
		}
		if f.ID != prev.ID+1 || f.At.Sub(prev.At) > 2*time.Second {
			candidate = Frame{}
		}
		prev = f
		if f.Stale || f.Image == nil {
			candidate = Frame{}
			continue
		}
		if baseline.Image == nil {
			baseline = f
		}
		diff := delta(baseline, f)
		matched := event == "stable" || event == "hdmi" && f.HDMI || event == "black" && f.Black || event == "change" && diff >= o.Threshold
		if !matched {
			candidate = Frame{}
			continue
		}
		if candidate.Image == nil || delta(candidate, f) >= o.Threshold {
			candidate = f
		}
		if f.At.Sub(candidate.At) >= time.Duration(o.StableMS)*time.Millisecond {
			f.Change = diff
			return f, nil
		}
	}
}
