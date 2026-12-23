package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/gallez-tech/kvm-eye/internal/activity"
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
	if !input.Confirm {
		httpErr(w, errors.New("confirm JetKVM takeover"), 409)
		return
	}
	ctx, cancel := context.WithCancelCause(r.Context())
	if !s.jetCancel.CompareAndSwap(nil, &cancel) {
		cancel(nil)
		httpErr(w, errors.New("close the existing live view"), 409)
		return
	}
	defer s.jetCancel.Store(nil)
	defer cancel(nil)

	// A takeover can cancel device-side typing. Serialize it with input until
	// the first picture, then let the operator use the keyboard again.
	guard, done, err := s.Control.Begin(ctx, requestOwner(r))
	if err != nil {
		httpErr(w, err, 409)
		return
	}
	defer done()
	detach := context.AfterFunc(guard, func() { cancel(context.Canceled) })
	defer detach()
	name, _ := identity(r)
	s.Activity.Add(activity.Event{Source: "web", Tool: "jet_live_start", Client: name, Time: time.Now()}, nil)
	camera := webcam.New(webcam.Config{FFmpeg: s.FFmpeg, FPS: 24}, s.Log)
	go func() { cancel(camera.ReceiveJet(ctx, jet.BaseURL, input.Session)) }()
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	w.Header().Set("Content-Type", "application/x-ndjson")
	out := json.NewEncoder(w)
	rc := http.NewResponseController(w)
	defer rc.SetWriteDeadline(time.Time{})
	var seq uint64
	for {
		frame, n, err := camera.Next(ctx, seq)
		if err != nil || ctx.Err() != nil {
			cause := context.Cause(ctx)
			if r.Context().Err() != nil {
				return
			}
			if cause == nil {
				cause = errors.New("no WebRTC frames for 10 seconds, check HDMI and ICE connectivity")
			}
			if !errors.Is(cause, context.Canceled) {
				s.Log.Warn("JetKVM live view ended", "reason", cause)
			}
			if seq == 0 {
				httpErr(w, cause, 502)
			} else {
				_ = out.Encode(map[string]string{"error": cause.Error()})
			}
			return
		}
		if seq == 0 {
			if !detach() {
				httpErr(w, errors.New("takeover interrupted"), 409)
				return
			}
			done()
		}
		_ = rc.SetWriteDeadline(time.Now().Add(5 * time.Second))
		if out.Encode(frame) != nil || rc.Flush() != nil {
			return
		}
		seq = n
	}
}
