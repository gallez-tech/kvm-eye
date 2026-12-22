// Package activity records what agents and users do through kvm-eye (MCP
// tool calls, input and media requests), so a person can watch an agent work
// live without opening a second JetKVM web session (the JetKVM web UI accepts
// one WebRTC session at a time; the HTTP API that kvm-eye uses does not take it).
package activity

import (
	"slices"
	"sync"
	"time"
)

// Event deliberately has no fields for arguments, results or error messages.
// These may contain keystrokes, credentials, OCR text and viewer URLs.
type Event struct {
	ID       int64     `json:"id"`
	Time     time.Time `json:"time"`
	Source   string    `json:"source"` // mcp, web
	Client   string    `json:"client,omitempty"`
	Tool     string    `json:"tool"`
	Error    bool      `json:"error"`
	Duration float64   `json:"durationMs"`
	HasImage bool      `json:"hasImage"`
}

// Log is a bounded, concurrency-safe event log with live subscribers.
type Log struct {
	mu         sync.Mutex
	next       int64
	events     []Event
	images     map[int64][]byte
	order      []int64 // ids with images, oldest first
	subs       map[chan Event]struct{}
	max        int
	maxImg     int
	imageBytes int
}

// New keeps the last max events and maxImg pictures.
func New(max, maxImg int) *Log {
	return &Log{max: max, maxImg: maxImg, images: map[int64][]byte{}, subs: map[chan Event]struct{}{}}
}

const maxImageBytes = 64 << 20

// Add records an event and returns its id. img (JPEG) is optional.
func (l *Log) Add(e Event, img []byte) int64 {
	e.HasImage = false
	l.mu.Lock()
	l.next++
	e.ID = l.next
	if e.Time.IsZero() {
		e.Time = time.Now()
	}
	if len(img) > 0 && len(img) <= maxImageBytes && l.maxImg > 0 && l.max > 0 {
		l.imageBytes += len(img)
		e.HasImage = true
		l.images[e.ID] = img
		l.order = append(l.order, e.ID)
	}
	for len(l.order) > 0 && (len(l.order) > l.maxImg || l.imageBytes > maxImageBytes || l.order[0] <= e.ID-int64(l.max)) {
		l.imageBytes -= len(l.images[l.order[0]])
		delete(l.images, l.order[0])
		l.order = l.order[1:]
	}
	l.events = append(l.events, e)
	if len(l.events) > l.max {
		l.events = l.events[len(l.events)-l.max:]
	}
	for ch := range l.subs {
		select {
		case ch <- e:
		default: // slow viewer: drop
		}
	}
	l.mu.Unlock()
	return e.ID
}

// Recent returns the last n events, oldest first.
func (l *Log) Recent(n int) []Event {
	l.mu.Lock()
	defer l.mu.Unlock()
	if n <= 0 || n > len(l.events) {
		n = len(l.events)
	}
	out := slices.Clone(l.events[len(l.events)-n:])
	for i := range out {
		_, out[i].HasImage = l.images[out[i].ID]
	}
	return out
}

// Image returns the picture of an event.
func (l *Log) Image(id int64) []byte {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.images[id]
}

// Subscribe returns a channel of new events; call the cancel function to stop.
func (l *Log) Subscribe() (<-chan Event, func()) {
	ch := make(chan Event, 64)
	l.mu.Lock()
	l.subs[ch] = struct{}{}
	l.mu.Unlock()
	return ch, func() {
		l.mu.Lock()
		delete(l.subs, ch)
		l.mu.Unlock()
	}
}
