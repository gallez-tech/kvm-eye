package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/gallez-tech/kvm-eye/internal/console"
	"github.com/gallez-tech/kvm-eye/internal/ocr"
)

func requestOwner(r *http.Request) console.Owner {
	return console.Owner{Web: r.Header.Get("X-KVM-Control")}
}

func readOptions[T any](w http.ResponseWriter, r *http.Request, out *T) bool {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
	d.DisallowUnknownFields()
	var v *T
	if err := d.Decode(&v); err != nil || v == nil || d.Decode(new(any)) != io.EOF {
		httpErr(w, errors.New("expected a single JSON object with valid options"), 400)
		return false
	}
	*out = *v
	return true
}

func errorCode(err error) int {
	switch {
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		return http.StatusRequestTimeout
	case errors.Is(err, console.ErrStopped), errors.Is(err, console.ErrBusy), errors.Is(err, console.ErrReserved):
		return http.StatusConflict
	case errors.Is(err, ocr.ErrUnavailable), errors.Is(err, console.ErrNoDisplay):
		return http.StatusServiceUnavailable
	case errors.Is(err, console.ErrDelivery):
		return http.StatusBadGateway
	case errors.Is(err, console.ErrUnverified):
		return http.StatusUnprocessableEntity
	default:
		return http.StatusBadRequest
	}
}

func query[T, R any](run func(context.Context, T) (R, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var opts T
		if !readOptions(w, r, &opts) {
			return
		}
		result, err := run(r.Context(), opts)
		if err != nil {
			httpErr(w, err, errorCode(err))
			return
		}
		writeJSON(w, result)
	}
}

func action[T any](run func(context.Context, T) (console.Action, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var opts T
		if !readOptions(w, r, &opts) {
			return
		}
		a, err := run(r.Context(), opts)
		if err != nil {
			a.Error = err.Error()
			writeJSONStatus(w, errorCode(err), a)
			return
		}
		writeJSON(w, a)
	}
}

func (s *Server) consoleRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/diagnostics", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, s.Diagnose(r.Context()))
	})
	mux.HandleFunc("GET /api/control", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, s.Control.Status(requestOwner(r)))
	})
	mux.HandleFunc("POST /api/control", s.logged("acquire_control", func(w http.ResponseWriter, r *http.Request) {
		var o struct {
			TTL      int  `json:"ttl"`
			Takeover bool `json:"takeover"`
		}
		if !readOptions(w, r, &o) {
			return
		}
		if _, role := identity(r); role != "admin" && o.Takeover {
			httpErr(w, errors.New("administrator required"), 403)
			return
		}
		g, err := s.Control.Acquire(requestOwner(r), o.TTL, o.Takeover)
		if err != nil {
			httpErr(w, err, errorCode(err))
			return
		}
		writeJSON(w, g)
	}))
	mux.HandleFunc("DELETE /api/control", s.logged("release_control", func(w http.ResponseWriter, r *http.Request) {
		o := requestOwner(r)
		if err := s.Control.Release(o); err != nil {
			httpErr(w, err, errorCode(err))
			return
		}
		writeJSON(w, s.Control.Status(o))
	}))
	display := s.Eye.HasDisplay()
	mux.HandleFunc("POST /api/display/read", s.require(display, s.logged("read_screen_text", query(s.Read))))
	mux.HandleFunc("POST /api/display/find", s.require(display, s.logged("find_text", query(s.Find))))
	mux.HandleFunc("POST /api/display/wait/text", s.require(display, s.logged("wait_for_text", query(s.WaitText))))
	canPress := display && s.Controls.Input != nil
	canClick := s.Eye.HasVideo() && s.Controls.Input != nil && s.Controls.Pointer
	mux.HandleFunc("POST /api/input/press_and_wait", s.require(canPress, s.mutation("press_and_wait", action(s.Press))))
	mux.HandleFunc("POST /api/input/click_and_wait", s.require(canClick, s.mutation("click_and_wait", action(s.Click))))
}
