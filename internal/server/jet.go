package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/gallez-tech/kvm-eye/internal/console"
	"github.com/gallez-tech/kvm-eye/internal/jetkvm"
	"github.com/gallez-tech/kvm-eye/internal/webcam"
)

// POST keeps the device session out of URLs. Never retry a takeover.
func (s *Server) jetLive(w http.ResponseWriter, r *http.Request) {
	jet, ok := s.Eye.VideoSource().(*jetkvm.Client)
	if !ok {
		httpErr(w, errors.New("JetKVM video required"), 400)
		return
	}
	var input struct {
		Session string
		Confirm bool
	}
	if !readOptions(w, r, &input) {
		return
	}
	if !input.Confirm || s.Control.Status(console.Owner{}).Stopped || !s.streaming.CompareAndSwap(false, true) {
		httpErr(w, errors.New("confirm takeover, resume input or close the existing live view"), 409)
		return
	}
	defer s.streaming.Store(false)
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	camera := webcam.New(webcam.Config{FFmpeg: s.FFmpeg, FPS: 24}, s.Log)
	go func() { defer cancel(); _ = camera.ReceiveJet(ctx, jet.BaseURL, input.Session) }()
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/x-ndjson")
	out := json.NewEncoder(w)
	rc := http.NewResponseController(w)
	defer rc.SetWriteDeadline(time.Time{})
	var seq uint64
	for {
		frame, n, err := camera.Next(ctx, seq)
		if err != nil {
			if seq == 0 {
				httpErr(w, errors.New("no WebRTC picture, check JetKVM session, HDMI and FFmpeg"), 502)
			}
			return
		}
		_ = rc.SetWriteDeadline(time.Now().Add(5 * time.Second))
		if out.Encode(frame) != nil || rc.Flush() != nil {
			return
		}
		seq = n
	}
}
