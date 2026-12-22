package server

import (
	"context"
	"errors"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"strconv"
	"sync"
	"time"

	"github.com/gallez-tech/kvm-eye/internal/eye"
	"github.com/gallez-tech/kvm-eye/internal/jetkvm"
	"github.com/gallez-tech/kvm-eye/internal/webcam"
)

type streamStats struct {
	State   string  `json:"state"`
	Frames  uint64  `json:"frames"`
	FPS     float64 `json:"fps"`
	Kbps    float64 `json:"kbps"`
	Latency int64   `json:"delivery_ms"`
	Age     int64   `json:"age_ms"`
}

type viewer struct {
	streamStats
	id, kind     string
	start, last  time.Time
	count, bytes int
}

// Keep metrics only for active responses. The optional viewer ID lets each
// tab measure its own rate even if another viewer requests a slower stream.
type streamMonitor struct {
	mu     sync.Mutex
	active map[*viewer]bool
}

func (m *streamMonitor) open(id, kind string) *viewer {
	m.mu.Lock()
	defer m.mu.Unlock()
	v := &viewer{id: id, kind: kind, start: time.Now()}
	v.State = "waiting"
	if m.active == nil {
		m.active = make(map[*viewer]bool)
	}
	m.active[v] = true
	return v
}

func (m *streamMonitor) close(v *viewer) {
	m.mu.Lock()
	delete(m.active, v)
	m.mu.Unlock()
}

func (m *streamMonitor) record(v *viewer, at time.Time, size int, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	if err != nil {
		v.State = "reconnecting"
		if errors.Is(err, jetkvm.ErrNoSignal) {
			v.State = "no_signal"
		}
		v.start, v.count, v.bytes = now, 0, 0
		v.FPS, v.Kbps = 0, 0
		return
	}
	v.State = "live"
	v.last = now
	v.Latency = max(0, now.Sub(at).Milliseconds())
	v.Frames++
	v.count++
	v.bytes += size
	if elapsed := now.Sub(v.start); elapsed >= time.Second {
		v.FPS = float64(v.count) / elapsed.Seconds()
		v.Kbps = float64(v.bytes) * 8 / 1000 / elapsed.Seconds()
		v.start, v.count, v.bytes = now, 0, 0
	}
}

func (m *streamMonitor) stats(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("viewer")
	out := map[string]streamStats{}
	m.mu.Lock()
	for v := range m.active {
		if id != "" && v.id != id {
			continue
		}
		st := v.streamStats
		if !v.last.IsZero() {
			st.Age = time.Since(v.last).Milliseconds()
			if st.Age > 5000 && st.State == "live" {
				st.State = "stale"
				st.FPS, st.Kbps = 0, 0
			}
		}
		if old, ok := out[v.kind]; !ok || st.Frames > 0 && (old.Frames == 0 || st.Age < old.Age) {
			out[v.kind] = st
		}
	}
	m.mu.Unlock()
	writeJSON(w, out)
}

type mjpegWriter struct {
	mw *multipart.Writer
	rc *http.ResponseController
}

func newMJPEG(w http.ResponseWriter) *mjpegWriter {
	mw := multipart.NewWriter(w)
	w.Header().Set("Content-Type", "multipart/x-mixed-replace; boundary="+mw.Boundary())
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	return &mjpegWriter{mw: mw, rc: http.NewResponseController(w)}
}

func (m *mjpegWriter) write(img []byte) error {
	_ = m.rc.SetWriteDeadline(time.Now().Add(10 * time.Second))
	defer m.rc.SetWriteDeadline(time.Time{})
	h := textproto.MIMEHeader{}
	h.Set("Content-Type", "image/jpeg")
	h.Set("Content-Length", strconv.Itoa(len(img)))
	pw, err := m.mw.CreatePart(h)
	if err != nil {
		return err
	}
	if _, err := pw.Write(img); err != nil {
		return err
	}
	return m.rc.Flush()
}

func (s *Server) streamWebcam(screen bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		kind, fps := "webcam", 15
		if screen {
			kind, fps = "screen", 8
		}
		s.stream(w, r, kind, s.Eye.Cam, fps, 30)
	}
}

func (s *Server) streamHDMI(w http.ResponseWriter, r *http.Request) {
	if !s.Eye.HasVideo() {
		httpErr(w, errors.New("no KVM video source"), http.StatusServiceUnavailable)
		return
	}
	if source, ok := s.Eye.VideoSource().(eye.FrameSource); ok {
		s.stream(w, r, "hdmi", source, 15, 30)
		return
	}
	s.stream(w, r, "hdmi", nil, 5, 8)
}

func sleepUntil(ctx context.Context, when time.Time) bool {
	if d := time.Until(when); d > 0 {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(d):
		}
	}
	return ctx.Err() == nil
}

// Pace before reading the newest frame. No per-viewer queue accumulates,
// and direct feeds never pass through the screenshot cache.
func (s *Server) stream(w http.ResponseWriter, r *http.Request, kind string, source eye.FrameSource, fps, limit int) {
	q := r.URL.Query()
	rate := float64(fps)
	if v, err := strconv.ParseFloat(q.Get("fps"), 64); err == nil && v >= 0.1 && v <= float64(limit) {
		rate = v
	}
	gap := time.Duration(float64(time.Second) / rate)
	ctx := r.Context()
	out := newMJPEG(w)
	v := s.streams.open(q.Get("viewer"), kind)
	defer s.streams.close(v)
	var seq uint64
	var next, at time.Time
	for sleepUntil(ctx, next) {
		var img []byte
		var err error
		if source == nil {
			img, at, err = s.Eye.NextScreenshot(ctx, at, gap)
		} else if cam, ok := source.(*webcam.Camera); ok {
			img, at, seq, err = cam.NextFrame(ctx, seq)
		} else {
			img, seq, err = source.Next(ctx, seq)
			at = time.Now()
		}
		next = time.Now().Add(gap)
		if err == nil && (kind == "screen" || kind == "webcam" && q.Get("overlay") != "0") {
			img, err = s.Eye.StreamFrame(img, seq, kind == "screen")
		}
		if err != nil {
			s.streams.record(v, at, 0, err)
			if source != nil {
				next = time.Now().Add(time.Second)
			}
			continue
		}
		if out.write(img) != nil {
			return
		}
		s.streams.record(v, at, len(img), nil)
	}
}
