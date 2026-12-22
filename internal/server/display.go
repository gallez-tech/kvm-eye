package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/gallez-tech/kvm-eye/internal/display"
)

func (s *Server) displayRoutes(mux *http.ServeMux) {
	m := s.Eye.Display
	mux.HandleFunc("GET /api/display", func(w http.ResponseWriter, r *http.Request) {
		f, err := m.Current(r.Context())
		if err != nil {
			httpErr(w, err, 503)
			return
		}
		writeJSON(w, f)
	})
	mux.HandleFunc("POST /api/display", s.mutation("display_select", func(w http.ResponseWriter, r *http.Request) {
		var a struct{ Source string }
		if err := json.NewDecoder(r.Body).Decode(&a); err != nil {
			httpErr(w, err, 400)
			return
		}
		if err := s.Eye.SelectDisplay(a.Source); err != nil {
			httpErr(w, err, 400)
			return
		}
		writeJSON(w, map[string]string{"mode": a.Source})
	}))
	mux.HandleFunc("GET /snap/display.jpg", func(w http.ResponseWriter, r *http.Request) {
		f, err := m.Current(r.Context())
		if err != nil {
			httpErr(w, err, 503)
			return
		}
		if f.Stale || f.Image == nil {
			httpErr(w, errors.New(f.Reason), 503)
			return
		}
		writeFrame(w, r, f)
	})
	mux.HandleFunc("POST /api/display/wait/{event}", s.require(s.Eye.HasDisplay(), func(w http.ResponseWriter, r *http.Request) {
		var o display.WaitOptions
		if !readOptions(w, r, &o) {
			return
		}
		f, err := m.Wait(r.Context(), r.PathValue("event"), o)
		if err != nil {
			code := 400
			if errors.Is(err, context.DeadlineExceeded) {
				code = 408
			}
			httpErr(w, err, code)
			return
		}
		writeJSON(w, f)
	}))
	mux.HandleFunc("GET /api/history", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		seconds, err := strconv.Atoi(q.Get("seconds"))
		if q.Has("seconds") && (err != nil || seconds < 0) {
			httpErr(w, errors.New("invalid seconds"), 400)
			return
		}
		limit, err := strconv.Atoi(q.Get("max_frames"))
		if q.Has("max_frames") && (err != nil || limit < 0) {
			httpErr(w, errors.New("invalid max_frames"), 400)
			return
		}
		writeJSON(w, map[string]any{"enabled": m.Enabled(), "frames": m.History(seconds, limit)})
	})
	mux.HandleFunc("GET /api/history/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseUint(r.PathValue("id"), 10, 64)
		if err == nil {
			for _, f := range m.History(0, 0) {
				if f.ID == id {
					writeFrame(w, r, f)
					return
				}
			}
		}
		http.NotFound(w, r)
	})
}

func writeFrame(w http.ResponseWriter, r *http.Request, f display.Frame) {
	data, source := f.Image, f.Source
	if r.URL.Query().Get("alternate") == "1" {
		data, source = f.Other, f.Alternate
	}
	if data == nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("X-Display-Source", source)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "image/jpeg")
	w.Write(data)
}
