package server

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gallez-tech/kvm-eye/internal/activity"
	"github.com/gallez-tech/kvm-eye/internal/eye"
	"github.com/gallez-tech/kvm-eye/internal/jetkvm"
	"github.com/gallez-tech/kvm-eye/internal/media"
)

func TestUploadLimit(t *testing.T) {
	kvm := jetkvm.New("localhost", "")
	s := &Server{MaxUploadBytes: 4, Eye: eye.New(nil, kvm, eye.Options{}, nil), Media: &media.Manager{KVM: kvm}, Activity: activity.New(10, 1), Log: slog.Default()}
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
	s := &Server{MaxUploadBytes: 4, Eye: eye.New(nil, kvm, eye.Options{}, nil), Media: &media.Manager{KVM: kvm}, Activity: activity.New(10, 1), Log: slog.Default()}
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
	s := Server{Eye: eye.New(nil, alternateVideo{}, eye.Options{}, nil), VideoKind: "http", Log: slog.Default()}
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
	if w = get("GET", "/snap/hdmi.jpg?region=0,0,20,20"); w.Code != 200 || w.Body.String() != "frame:0,0,20,20" {
		t.Fatal(w)
	}
	for _, path := range []string{"/api/input/keypress", "/api/rpc", "/api/media/mount"} {
		if w = get("POST", path); w.Code != 501 {
			t.Fatal(path, w.Code)
		}
	}
}
