package display

import "time"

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
