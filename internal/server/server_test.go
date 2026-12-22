package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gallez-tech/kvm-eye/internal/activity"
	"github.com/gallez-tech/kvm-eye/internal/console"
	"github.com/gallez-tech/kvm-eye/internal/display"
	"github.com/gallez-tech/kvm-eye/internal/eye"
	"github.com/gallez-tech/kvm-eye/internal/jetkvm"
	"github.com/gallez-tech/kvm-eye/internal/media"
	"github.com/gallez-tech/kvm-eye/internal/vision"
	"github.com/gallez-tech/kvm-eye/internal/webcam"
)

func TestDetectPreservesManualCorners(t *testing.T) {
	if !vision.Available {
		t.Skip("screen calibration requires OpenCV")
	}
	cam := webcam.New(webcam.Config{Device: "http://camera.invalid"}, nil)
	e := eye.New(cam, nil, eye.Options{}, nil)
	points := [4]vision.Point{{}, {X: 100}, {X: 100, Y: 60}, {Y: 60}}
	e.Pin(points)
	handler := (&Server{Console: &console.Console{Eye: e}, Log: slog.Default()}).Handler()
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest("POST", "/api/detect", nil))
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatal("detection should fail before the first camera frame", w.Code)
	}
	if q, _, pinned, _ := e.Quad(); !pinned || q.Points != points {
		t.Fatal("one-off detection cleared the manual corners")
	}
	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("DELETE", "/api/quad", nil))
	if _, _, pinned, _ := e.Quad(); pinned {
		t.Fatal("explicit reset left the corners pinned")
	}
}

func TestUploadLimit(t *testing.T) {
	kvm := jetkvm.New("localhost", "")
	s := &Server{MaxUploadBytes: 4, Console: &console.Console{Eye: eye.New(nil, kvm, eye.Options{}, nil)}, Media: &media.Manager{KVM: kvm}, Activity: activity.New(10, 1), Log: slog.Default()}
	h := s.Handler()
	for _, length := range []int64{5, -1, -1} {
		req := httptest.NewRequest("POST", "/api/media/upload?name=x.iso", strings.NewReader("12345"))
		req.ContentLength = length
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != 413 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
}

func TestChunkedUpload(t *testing.T) {
	received := make(chan string, 1)
	release := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/rpc" {
			io.WriteString(w, `{"result":{"dataChannel":"upload"}}`)
			return
		}
		b, _ := io.ReadAll(r.Body)
		received <- string(b)
		<-release
	}))
	defer upstream.Close()
	defer close(release)
	kvm := jetkvm.New(upstream.URL, "")
	s := &Server{MaxUploadBytes: 4, Console: &console.Console{Eye: eye.New(nil, kvm, eye.Options{}, nil)}, Media: &media.Manager{KVM: kvm}, Activity: activity.New(10, 1), Log: slog.Default()}
	h := s.Handler()
	upload := func() *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/api/media/upload?name=x.iso", strings.NewReader("abcd"))
		r.ContentLength = -1
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	w := upload()
	var result struct{ Size int64 }
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || w.Code != 200 || result.Size != 4 {
		t.Fatal(w.Code, w.Body.String())
	}
	select {
	case b := <-received:
		if b != "abcd" {
			t.Fatal(b)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no upload")
	}
	if w = upload(); w.Code != 409 {
		t.Fatal(w.Code, w.Body.String())
	}
}

type alternateVideo struct{}

func (alternateVideo) Screenshot(_ context.Context, region string) ([]byte, error) {
	return []byte("frame:" + region), nil
}
func TestVideoWithoutController(t *testing.T) {
	s := Server{Console: &console.Console{Eye: eye.New(nil, alternateVideo{}, eye.Options{}, nil), VideoKind: "http"}, Log: slog.Default()}
	h := s.Handler()
	get := func(method, path string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, nil)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	w := get("GET", "/api/status")
	var status statusReply
	if err := json.Unmarshal(w.Body.Bytes(), &status); err != nil || !status.Capabilities["video"] || status.Capabilities["jetkvm"] || status.Capabilities["input"] {
		t.Fatal(w.Body.String())
	}
	if status.Webcam != "none" || status.Capabilities["webcam"] || status.Capabilities["screen"] || status.Capabilities["compare"] || !slices.Equal(status.DisplaySources, []string{"auto", "hdmi"}) {
		t.Fatal("unexpected camera capabilities", w.Body.String())
	}
	for _, path := range []string{"/snap/webcam.jpg", "/snap/screen.jpg", "/stream/webcam.mjpg", "/stream/screen.mjpg", "/api/compare"} {
		if w = get("GET", path); w.Code != http.StatusNotImplemented {
			t.Fatal(path, w.Code)
		}
	}
	if w = get("GET", "/snap/hdmi.jpg?region=0,0,20,20"); w.Code != 200 || w.Body.String() != "frame:0,0,20,20" {
		t.Fatal(w)
	}
	for _, path := range []string{"/api/input/keypress", "/api/rpc", "/api/media/mount", "/api/detect", "/api/quad"} {
		if w = get("POST", path); w.Code != 501 {
			t.Fatal(path, w.Code)
		}
	}
}

func TestDisplayRoutes(t *testing.T) {
	var buf bytes.Buffer
	jpeg.Encode(&buf, image.NewGray(image.Rect(0, 0, 64, 36)), nil)
	e := eye.New(nil, testVideo(func() []byte { return buf.Bytes() }), eye.Options{History: time.Minute}, nil)
	go e.Run(t.Context())
	mux := (&Server{Console: &console.Console{Eye: e}, Log: slog.Default()}).Handler()
	request := func(method, path, body string, want int) []byte {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(body)).WithContext(t.Context())
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s gave %d: %s", path, w.Code, w.Body.String())
		}
		return w.Body.Bytes()
	}
	request("POST", "/api/display", `{"source":"nope"}`, 400)
	request("POST", "/api/display", `{"source":"hdmi"}`, 200)
	request("POST", "/api/display", `{"source":"webcam"}`, 400)
	request("POST", "/api/display", `{"source":"screen"}`, 400)
	request("POST", "/api/display/wait/black", `{"timeout":2}`, 200)
	request("POST", "/api/display/wait/change", `{"threshold":3}`, 400)
	if !bytes.Equal(request("GET", "/snap/display.jpg", "", 200), buf.Bytes()) {
		t.Fatal("wrong JPEG")
	}
	var h struct{ Frames []display.Frame }
	if err := json.Unmarshal(request("GET", "/api/history", "", 200), &h); err != nil || len(h.Frames) != 1 {
		t.Fatal(err)
	}
	if !bytes.Equal(request("GET", fmt.Sprintf("/api/history/%d", h.Frames[0].ID), "", 200), buf.Bytes()) {
		t.Fatal("wrong history JPEG")
	}
	request("GET", "/api/history/0", "", 404)
}
