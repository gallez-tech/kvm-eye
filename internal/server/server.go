// Package server is the HTTP side of kvm-eye: web UI, MJPEG streams,
// snapshots, a JSON API over the JetKVM, and the MCP endpoint.
package server

import (
	"context"
	"crypto/subtle"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/gallez-tech/kvm-eye/internal/activity"
	"github.com/gallez-tech/kvm-eye/internal/console"
	"github.com/gallez-tech/kvm-eye/internal/jetkvm"
	"github.com/gallez-tech/kvm-eye/internal/kvm"
	"github.com/gallez-tech/kvm-eye/internal/media"
	"github.com/gallez-tech/kvm-eye/internal/vision"
)

//go:embed ui
var uiFS embed.FS

// Server holds the parts of kvm-eye.
type Server struct {
	*console.Console
	UploadContext  context.Context
	MaxUploadBytes int64
	Media          *media.Manager // nil without JetKVM
	Activity       *activity.Log
	MCP            *mcp.Server
	AuthToken      string // optional; required on every request when set
	Log            *slog.Logger
	Version        string
	KVMURL         string
}

// Handler returns the HTTP handler.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	if s.Activity == nil {
		s.Activity = activity.New(300, 0)
	}
	s.displayRoutes(mux)
	s.consoleRoutes(mux)
	ui, _ := fs.Sub(uiFS, "ui")
	mux.Handle("GET /", http.FileServerFS(ui))

	mux.HandleFunc("GET /api/status", s.status)
	mux.HandleFunc("GET /snap/webcam.jpg", s.require(s.Eye.Cam != nil, s.snap(func(r *http.Request) ([]byte, error) {
		return s.Eye.Webcam(r.URL.Query().Get("overlay") != "0")
	})))
	mux.HandleFunc("GET /snap/screen.jpg", s.require(s.Eye.HasScreen(), s.snap(func(*http.Request) ([]byte, error) { return s.Eye.Screen() })))
	mux.HandleFunc("GET /snap/hdmi.jpg", s.snap(func(r *http.Request) ([]byte, error) {
		return s.Eye.Screenshot(r.Context(), r.URL.Query().Get("region"))
	}))
	mux.HandleFunc("GET /stream/webcam.mjpg", s.require(s.Eye.Cam != nil, s.streamWebcam(false)))
	mux.HandleFunc("GET /stream/screen.mjpg", s.require(s.Eye.HasScreen(), s.streamWebcam(true)))
	mux.HandleFunc("GET /stream/hdmi.mjpg", s.streamHDMI)

	mux.HandleFunc("GET /api/compare", s.require(s.Eye.HasScreen() && s.Eye.HasVideo(), func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, s.Eye.Compare(r.Context()))
	}))
	mux.HandleFunc("POST /api/detect", s.require(s.Eye.HasScreen(), s.mutation("detect_screen", func(w http.ResponseWriter, r *http.Request) {
		q, err := s.Eye.Detect()
		if err != nil {
			httpErr(w, err, http.StatusUnprocessableEntity)
			return
		}
		writeJSON(w, q)
	})))
	mux.HandleFunc("POST /api/quad", s.require(s.Eye.HasScreen(), s.mutation("set_screen_corners", s.setQuad)))
	mux.HandleFunc("DELETE /api/quad", s.require(s.Eye.HasScreen(), s.mutation("set_screen_corners", func(w http.ResponseWriter, r *http.Request) {
		s.Eye.Unpin()
		writeJSON(w, map[string]string{"status": "automatic"})
	})))

	// JetKVM: any method, input, power, media.
	mux.HandleFunc("POST /api/rpc", s.require(s.Controls.Jet != nil, s.mutation("rpc", s.rpc)))
	mux.HandleFunc("POST /api/input/keypress", s.require(s.Controls.Input != nil, s.mutation("keypress", s.keypress)))
	mux.HandleFunc("POST /api/input/{tool}", s.require(s.Controls.Input != nil, s.mutation("", s.inputTool)))

	// Live activity of agents and users.
	mux.HandleFunc("GET /api/activity", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, s.Activity.Recent(100))
	})
	mux.HandleFunc("GET /api/activity/stream", s.activityStream)
	mux.HandleFunc("GET /api/activity/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, _ := strconv.ParseInt(strings.TrimSuffix(r.PathValue("id"), ".jpg"), 10, 64)
		img := s.Activity.Image(id)
		if img == nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", http.DetectContentType(img))
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(img)
	})
	mux.HandleFunc("GET /api/media", s.require(s.Media != nil, func(w http.ResponseWriter, r *http.Request) {
		st, err := s.Media.Status(r.Context())
		if err != nil {
			httpErr(w, err, http.StatusBadGateway)
			return
		}
		writeJSON(w, st)
	}))
	mux.HandleFunc("POST /api/media/upload", s.require(s.Media != nil, s.mutation("media_upload", s.upload)))
	mux.HandleFunc("POST /api/media/mount", s.require(s.Media != nil, s.mutation("media_mount", s.mount)))
	mux.HandleFunc("POST /api/media/unmount", s.require(s.Media != nil, s.mutation("media_unmount", func(w http.ResponseWriter, r *http.Request) {
		if err := s.Media.Unmount(r.Context()); err != nil {
			httpErr(w, err, http.StatusBadGateway)
			return
		}
		writeJSON(w, map[string]string{"status": "unmounted"})
	})))

	if s.MCP != nil {
		h := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return s.MCP }, &mcp.StreamableHTTPOptions{SessionTimeout: 30 * time.Minute})
		for _, m := range []string{"GET", "POST", "DELETE"} {
			mux.Handle(m+" /mcp", h)
		}
	}
	return http.NewCrossOriginProtection().Handler(s.auth(logRequests(s.Log, mux)))
}

func (s *Server) mutation(tool string, h http.HandlerFunc) http.HandlerFunc {
	return s.logged(tool, func(w http.ResponseWriter, r *http.Request) {
		ctx, done, err := s.Control.Begin(r.Context(), requestOwner(r))
		if err != nil {
			httpErr(w, err, http.StatusConflict)
			return
		}
		defer done()
		h(w, r.WithContext(ctx))
	})
}

// Record only the registered operation, its duration and outcome. Never
// inspect request or response bodies, query strings or authorization headers.
func (s *Server) logged(tool string, h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		name := tool
		if name == "" {
			name = r.PathValue("tool")
			if !kvm.IsInput(name) {
				name = "unknown_input"
			}
		}
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, code: 200}
		h(rec, r)
		s.Activity.Add(activity.Event{Source: "web", Tool: name, Error: rec.code >= 400, Duration: float64(time.Since(start).Microseconds()) / 1000}, nil)
	}
}

func (s *Server) activityStream(w http.ResponseWriter, r *http.Request) {
	fl, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	ch, cancel := s.Activity.Subscribe()
	defer cancel()
	_, _ = io.WriteString(w, ": ok\n\n")
	fl.Flush()
	ping := time.NewTicker(20 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-ping.C:
			_, _ = io.WriteString(w, ": ping\n\n")
		case ev := <-ch:
			b, _ := json.Marshal(ev)
			_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
		}
		fl.Flush()
	}
}

func (s *Server) auth(next http.Handler) http.Handler {
	if s.AuthToken == "" {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Cache-Control", "no-store")
		tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		fromQuery := tok == "" && r.URL.Query().Get("token") != ""
		if fromQuery {
			tok = r.URL.Query().Get("token")
		}
		if tok == "" {
			if c, err := r.Cookie("kvm_eye"); err == nil {
				tok = c.Value
			}
		}
		if subtle.ConstantTimeCompare([]byte(tok), []byte(s.AuthToken)) != 1 {
			w.Header().Set("WWW-Authenticate", `Bearer realm="kvm-eye"`)
			http.Error(w, "kvm-eye: open the page once with ?token=… or send Authorization: Bearer …", http.StatusUnauthorized)
			return
		}
		if fromQuery {
			http.SetCookie(w, &http.Cookie{Name: "kvm_eye", Value: tok, Path: "/", HttpOnly: true, Secure: r.TLS != nil, SameSite: http.SameSiteStrictMode})
			if r.Method == "GET" && r.URL.Path == "/" {
				http.Redirect(w, r, "/", http.StatusSeeOther)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) require(available bool, h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !available {
			httpErr(w, errors.New("KVM capability unavailable"), http.StatusNotImplemented)
			return
		}
		h(w, r)
	}
}

type statusReply struct {
	AuthRequired   bool            `json:"authRequired"`
	VideoKind      string          `json:"videoSource"`
	CameraKind     string          `json:"cameraSource"`
	DisplaySources []string        `json:"displaySources"`
	Capabilities   map[string]bool `json:"capabilities"`

	Version   string          `json:"version"`
	Vision    bool            `json:"vision"`
	KVMURL    string          `json:"kvmUrl,omitempty"`
	KVM       map[string]any  `json:"kvm,omitempty"`
	KVMError  string          `json:"kvmError,omitempty"`
	Quad      vision.Quad     `json:"quad"`
	QuadAge   float64         `json:"quadAgeSeconds"`
	Pinned    bool            `json:"pinned"`
	QuadError string          `json:"quadError,omitempty"`
	Webcam    string          `json:"webcam"`
	Extra     json.RawMessage `json:"extra,omitempty"`
}

func (s *Server) status(w http.ResponseWriter, r *http.Request) {
	rep := statusReply{
		AuthRequired: s.AuthToken != "", VideoKind: s.VideoKind, CameraKind: s.CameraKind,
		DisplaySources: s.Eye.DisplaySources(), Version: s.Version, Vision: vision.Available, KVMURL: s.KVMURL,
		Capabilities: map[string]bool{
			"video": s.Eye.HasVideo(), "webcam": s.Eye.Cam != nil, "screen": s.Eye.HasScreen(),
			"compare": s.Eye.HasScreen() && s.Eye.HasVideo(), "ocr": s.OCR != nil && s.OCR.Available,
			"input": s.Controls.Input != nil, "pointer": s.Controls.Pointer, "jetkvm": s.Controls.Jet != nil, "media": s.Media != nil,
		},
	}
	q, at, pinned, qerr := s.Eye.Quad()
	rep.Quad, rep.Pinned, rep.QuadError = q, pinned, qerr
	if !at.IsZero() {
		rep.QuadAge = time.Since(at).Seconds()
	}
	rep.Webcam = "ok"
	if s.Eye.Cam == nil {
		rep.Webcam = "none"
	} else if _, _, err := s.Eye.Cam.Frame(); err != nil {
		rep.Webcam = err.Error()
	}
	if s.Controls.Jet != nil {
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		rep.KVM = map[string]any{}
		for _, m := range []string{"getLocalVersion", "getVideoState", "getATXState", "getVirtualMediaState", "getUsbDevices", "getKeyboardLayout", "getKeyboardTargetSystem"} {
			if m == "getVideoState" && s.VideoKind != "jetkvm" {
				continue
			}
			raw, err := s.Controls.Jet.Call(ctx, m, nil)
			if m == "getUsbDevices" && jetkvm.Forbidden(err) {
				continue
			}
			if err != nil {
				if rep.KVMError == "" {
					rep.KVMError = err.Error()
				}
				continue
			}
			rep.KVM[strings.TrimPrefix(m, "get")] = json.RawMessage(raw)
		}
	}
	writeJSON(w, rep)
}

func (s *Server) snap(get func(*http.Request) ([]byte, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		img, err := get(r)
		if err != nil {
			code := http.StatusServiceUnavailable
			httpErr(w, err, code)
			return
		}
		w.Header().Set("Content-Type", "image/jpeg")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(img)
	}
}

type mjpegWriter struct {
	mw *multipart.Writer
	fl http.Flusher
}

func newMJPEG(w http.ResponseWriter) *mjpegWriter {
	mw := multipart.NewWriter(w)
	w.Header().Set("Content-Type", "multipart/x-mixed-replace; boundary="+mw.Boundary())
	w.Header().Set("Cache-Control", "no-store")
	fl, _ := w.(http.Flusher)
	return &mjpegWriter{mw: mw, fl: fl}
}

func (m *mjpegWriter) write(img []byte) error {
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
	if m.fl != nil {
		m.fl.Flush()
	}
	return nil
}

// streamWebcam streams the webcam (overlay unless ?overlay=0) or the
// straightened screen. ?fps= limits the rate (default 15, screen 8).
func (s *Server) streamWebcam(screen bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		fps := 15.0
		if screen {
			fps = 8
		}
		if v, err := strconv.ParseFloat(r.URL.Query().Get("fps"), 64); err == nil && v > 0 && v <= 30 {
			fps = v
		}
		overlay := r.URL.Query().Get("overlay") != "0"
		out := newMJPEG(w)
		var seq uint64
		minGap := time.Duration(float64(time.Second) / fps)
		last := time.Time{}
		for {
			frame, n, err := s.Eye.Cam.Next(r.Context(), seq)
			if err != nil {
				return
			}
			seq = n
			if time.Since(last) < minGap {
				continue
			}
			last = time.Now()
			img := frame
			switch {
			case screen:
				img, err = s.Eye.StreamFrame(frame, n, true)
			case overlay:
				img, err = s.Eye.StreamFrame(frame, n, false)
			}
			if err != nil {
				select {
				case <-r.Context().Done():
					return
				case <-time.After(time.Second):
				}
				continue
			}
			if out.write(img) != nil {
				return
			}
		}
	}
}

// streamHDMI polls the JetKVM screenshot (default 3 fps, ?fps= up to 8).
func (s *Server) streamHDMI(w http.ResponseWriter, r *http.Request) {
	if !s.Eye.HasVideo() {
		httpErr(w, errors.New("no KVM video source"), http.StatusServiceUnavailable)
		return
	}
	fps := 3.0
	if v, err := strconv.ParseFloat(r.URL.Query().Get("fps"), 64); err == nil && v > 0 && v <= 8 {
		fps = v
	}
	out := newMJPEG(w)
	t := time.NewTicker(time.Duration(float64(time.Second) / fps))
	defer t.Stop()
	for {
		if img, err := s.Eye.HDMI(r.Context()); err == nil {
			if out.write(img) != nil {
				return
			}
		}
		select {
		case <-r.Context().Done():
			return
		case <-t.C:
		}
	}
}

func (s *Server) setQuad(w http.ResponseWriter, r *http.Request) {
	var a struct {
		Points [][]float64 `json:"points"`
	}
	if err := json.NewDecoder(r.Body).Decode(&a); err != nil || len(a.Points) != 4 {
		httpErr(w, errors.New("send {\"points\": [[x,y],[x,y],[x,y],[x,y]]} in webcam pixels"), http.StatusBadRequest)
		return
	}
	var p [4]vision.Point
	for i, xy := range a.Points {
		if len(xy) != 2 {
			httpErr(w, fmt.Errorf("point %d needs x and y", i), http.StatusBadRequest)
			return
		}
		p[i] = vision.Point{X: xy[0], Y: xy[1]}
	}
	// Order the corners like the detector does.
	p = orderPoints(p)
	if err := s.Eye.Pin(p); err != nil {
		httpErr(w, err, http.StatusBadRequest)
		return
	}
	writeJSON(w, map[string]any{"status": "pinned", "points": p})
}

func orderPoints(p [4]vision.Point) [4]vision.Point {
	var o [4]vision.Point
	best := func(f func(vision.Point) float64, max bool) vision.Point {
		b := p[0]
		for _, q := range p[1:] {
			if (max && f(q) > f(b)) || (!max && f(q) < f(b)) {
				b = q
			}
		}
		return b
	}
	sum := func(a vision.Point) float64 { return a.X + a.Y }
	dif := func(a vision.Point) float64 { return a.Y - a.X }
	o[0], o[2] = best(sum, false), best(sum, true)
	o[1], o[3] = best(dif, false), best(dif, true)
	return o
}

func (s *Server) rpc(w http.ResponseWriter, r *http.Request) {
	var a struct {
		Method string          `json:"method"`
		Params json.RawMessage `json:"params"`
	}
	if err := json.NewDecoder(r.Body).Decode(&a); err != nil || a.Method == "" {
		httpErr(w, errors.New(`send {"method": "...", "params": {...}}`), http.StatusBadRequest)
		return
	}
	var params any
	if len(a.Params) > 0 && string(a.Params) != "null" && string(a.Params) != "{}" {
		params = a.Params
	}
	res, err := s.Controls.Jet.Call(r.Context(), a.Method, params)
	if err != nil {
		var re *jetkvm.RPCError
		if errors.As(err, &re) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadGateway)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": re})
			return
		}
		httpErr(w, err, http.StatusBadGateway)
		return
	}
	if len(res) == 0 {
		res = []byte("null")
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{"result":`))
	_, _ = w.Write(res)
	_, _ = w.Write([]byte(`}`))
}

func (s *Server) keypress(w http.ResponseWriter, r *http.Request) {
	var a struct {
		Key   int  `json:"key"`
		Press bool `json:"press"`
	}
	if err := json.NewDecoder(r.Body).Decode(&a); err != nil || a.Key <= 0 || a.Key > 255 {
		httpErr(w, errors.New(`send {"key": <HID usage>, "press": true|false}`), http.StatusBadRequest)
		return
	}
	if _, err := s.Controls.Send(r.Context(), "keypress", map[string]any{"key": a.Key, "press": a.Press}); err != nil {
		httpErr(w, err, http.StatusBadGateway)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// inputTool relays to a JetKVM MCP tool: type_text, press_key, click,
// move_mouse, scroll, drag, power, paste_text.
func (s *Server) inputTool(w http.ResponseWriter, r *http.Request) {
	tool := r.PathValue("tool")
	if !kvm.IsInput(tool) {
		httpErr(w, fmt.Errorf("unknown input tool %q", tool), http.StatusNotFound)
		return
	}
	var args map[string]any
	if err := json.NewDecoder(r.Body).Decode(&args); err != nil {
		httpErr(w, err, http.StatusBadRequest)
		return
	}
	msg, err := s.Controls.Send(r.Context(), tool, args)
	if err != nil {
		httpErr(w, err, http.StatusBadGateway)
		return
	}
	writeJSON(w, map[string]any{"isError": false, "content": []map[string]string{{"type": "text", "text": msg}}})
}

const DefaultMaxUploadBytes = 16 << 30

// upload takes the raw body (?name=) or a host path ({"path": ...}) and
// uploads it to the JetKVM in the background. Progress is in GET /api/media.
func (s *Server) upload(w http.ResponseWriter, r *http.Request) {
	var a struct{ Path, Name string }
	var body io.Reader
	if strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		if err := json.NewDecoder(r.Body).Decode(&a); err != nil || a.Path == "" {
			httpErr(w, errors.New("path is required"), http.StatusBadRequest)
			return
		}
		if a.Name == "" {
			a.Name = filepath.Base(a.Path)
		}
	} else {
		a.Name = filepath.Base(r.URL.Query().Get("name"))
		if a.Name == "." || a.Name == "/" {
			httpErr(w, errors.New("?name= is required"), http.StatusBadRequest)
			return
		}
		limit := s.MaxUploadBytes
		if limit <= 0 {
			limit = DefaultMaxUploadBytes
		}
		if r.ContentLength > limit {
			httpErr(w, &http.MaxBytesError{Limit: limit}, http.StatusRequestEntityTooLarge)
			return
		}
		body = http.MaxBytesReader(w, r.Body, limit)
	}
	ctx := s.UploadContext
	if ctx == nil {
		ctx = context.Background()
	}
	size, err := s.Media.StartUpload(ctx, a.Path, a.Name, body)
	if err != nil {
		code := http.StatusBadRequest
		var tooLarge *http.MaxBytesError
		if errors.Is(err, media.ErrBusy) {
			code = http.StatusConflict
		} else if errors.As(err, &tooLarge) {
			code = http.StatusRequestEntityTooLarge
		}
		httpErr(w, err, code)
		return
	}
	result := map[string]any{"status": "started", "name": a.Name}
	if body != nil {
		result["size"] = size
	}
	writeJSON(w, result)
}

func (s *Server) mount(w http.ResponseWriter, r *http.Request) {
	var a struct{ Filename, URL, Mode string }
	if err := json.NewDecoder(r.Body).Decode(&a); err != nil {
		httpErr(w, err, http.StatusBadRequest)
		return
	}
	if err := s.Media.Mount(r.Context(), a.Filename, a.URL, a.Mode); err != nil {
		httpErr(w, err, http.StatusBadGateway)
		return
	}
	writeJSON(w, map[string]string{"status": "mounted"})
}

func writeJSON(w http.ResponseWriter, v any) {
	writeJSONStatus(w, http.StatusOK, v)
}

func writeJSONStatus(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}

func httpErr(w http.ResponseWriter, err error, code int) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
}

type statusRecorder struct {
	http.ResponseWriter
	code int
}

func (s *statusRecorder) WriteHeader(c int) { s.code = c; s.ResponseWriter.WriteHeader(c) }
func (s *statusRecorder) Flush() {
	if f, ok := s.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}
func (s *statusRecorder) Unwrap() http.ResponseWriter { return s.ResponseWriter }

func logRequests(log *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, code: 200}
		next.ServeHTTP(rec, r)
		if strings.HasPrefix(r.URL.Path, "/stream/") || r.URL.Path == "/api/status" {
			return
		}
		log.Debug("http", "method", r.Method, "route", r.Pattern, "code", rec.code, "dur", time.Since(start).Round(time.Millisecond))
	})
}
