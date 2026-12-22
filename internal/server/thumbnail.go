package server

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/jpeg"
	"net/http"
	"sync"
	"time"

	"github.com/gallez-tech/kvm-eye/internal/display"
	"github.com/gallez-tech/kvm-eye/internal/eye"
	"github.com/gallez-tech/kvm-eye/internal/jetkvm"
)

// Thumbnails are demand-driven. Simultaneous dashboard viewers share the
// resize and a bounded upstream request, even when the device is offline.
type thumbnail struct {
	mu    sync.Mutex
	at    time.Time
	data  []byte
	state string
}

func (rt *Runtime) thumbnail(w http.ResponseWriter, r *http.Request) {
	t := &rt.thumb
	t.mu.Lock()
	if time.Since(t.at) > 2*time.Second && r.Context().Err() == nil {
		ctx, cancel := context.WithTimeout(rt.ctx, 3*time.Second)
		t.data, t.state = rt.server.preview(ctx)
		cancel()
		t.at = time.Now()
	}
	data, state := t.data, t.state
	t.mu.Unlock()
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-KVM-State", state)
	if len(data) == 0 {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	_, _ = w.Write(data)
}

func (s *Server) preview(ctx context.Context) ([]byte, string) {
	e := s.Eye
	if !e.HasDisplay() {
		if s.Controls.Jet == nil {
			return nil, "input_only"
		}
		if _, err := s.Controls.Jet.Call(ctx, "getLocalVersion", nil); err != nil {
			return nil, "offline"
		}
		return nil, "connected"
	}
	state := "offline"
	if e.HasVideo() {
		var data []byte
		var err error
		if feed, ok := e.VideoSource().(eye.FrameSource); ok {
			data, _, err = feed.Frame()
		} else {
			data, err = e.HDMI(ctx)
		}
		if err == nil {
			if small := resizeJPEG(data); small != nil {
				return small, "live"
			}
		} else if errors.Is(err, jetkvm.ErrNoSignal) {
			state = "no_signal"
		}
	}
	if e.Cam != nil {
		if data, _, err := e.Cam.Frame(); err == nil {
			if small := resizeJPEG(data); small != nil {
				return small, "camera"
			}
		}
	}
	return nil, state
}

func resizeJPEG(data []byte) []byte {
	img, err := (*display.Region)(nil).Decode(data)
	if err != nil {
		return nil
	}
	width, height := img.Bounds().Dx(), img.Bounds().Dy()
	scale := max(1, float64(width)/480, float64(height)/270)
	if scale == 1 {
		return data
	}
	w, h := max(1, int(float64(width)/scale)), max(1, int(float64(height)/scale))
	small := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			small.Set(x, y, img.At(x*width/w, y*height/h))
		}
	}
	var buf bytes.Buffer
	if jpeg.Encode(&buf, small, &jpeg.Options{Quality: 75}) != nil {
		return nil
	}
	return buf.Bytes()
}
