package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/gallez-tech/kvm-eye/internal/boot"
	"github.com/gallez-tech/kvm-eye/internal/jetkvm"
)

func (s *Server) NewMonitor() *boot.Monitor {
	c := boot.Config{Activity: s.Activity, OCR: s.OCR, Jet: s.Controls.Jet, Host: s.SSHHost, Path: s.ArchivePath}
	if s.Eye.HasDisplay() {
		c.Display = s.Eye.Display
	}
	if c.Jet == nil {
		c.Jet, _ = s.Eye.VideoSource().(*jetkvm.Client)
	}
	monitor := boot.New(c)
	if s.Machine != nil {
		metadata, _ := json.Marshal(s.Machine)
		monitor.Configuration(string(metadata))
	}
	return monitor
}

func (s *Server) bootRoutes(mux *http.ServeMux) {
	b := s.Boot
	mux.HandleFunc("GET /api/boot", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, b.Status()) })
	for _, method := range []string{"POST", "DELETE"} {
		mux.HandleFunc(method+" /api/boot", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, b.Watch(method == "POST")) })
	}
	mux.HandleFunc("GET /api/events", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query().Get("q")
		if len(q) > 512 {
			httpErr(w, errors.New("query exceeds 512 bytes"), 400)
			return
		}
		list, err := b.Events(q, r.URL.Query().Get("last") == "1")
		if err != nil {
			httpErr(w, errors.New("event storage unavailable"), 503)
			return
		}
		writeJSON(w, list)
	})
	mux.HandleFunc("GET /api/events/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
		data, err := b.Image(id)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "image/jpeg")
		w.Write(data)
	})
	mux.HandleFunc("GET /api/diagnostics/export", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Disposition", `attachment; filename="kvm-eye-diagnostics.json"`)
		writeJSON(w, s.Console.Report())
	})
}
