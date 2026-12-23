package server

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/gallez-tech/kvm-eye/internal/console"
	"github.com/gallez-tech/kvm-eye/internal/eye"
	"github.com/gallez-tech/kvm-eye/internal/jetkvm"
)

func TestJetOptIn(t *testing.T) {
	c := testConsole(t, &testInput{}, false)
	c.Eye = eye.New(nil, jetkvm.New("http://127.0.0.1:1", "jk_unused"), eye.Options{}, nil)
	c.FFmpeg = filepath.Join(t.TempDir(), "missing")
	s := &Server{Console: c, Log: slog.Default()}
	h := s.Handler()
	web(t, h, "", "POST", "/api/jet/live", "{}", 409)
	body := `{"confirm":true}`
	_, done, err := c.Control.Begin(t.Context(), console.Owner{})
	if err != nil {
		t.Fatal(err)
	}
	web(t, h, "", "POST", "/api/jet/live", body, 409)
	done()
	c.Control.Stop(true)
	web(t, h, "", "POST", "/api/jet/live", body, 409)
	c.Control.Stop(false)
	web(t, h, "", "POST", "/api/jet/live", body, 502)
	if s.jetCancel.Load() != nil {
		t.Fatal("failed stream retained")
	}
	if allowed("viewer", "POST", "/api/jet/live") || allowed("operator", "POST", "/api/jet/live") {
		t.Fatal("admin required")
	}
}

func TestBrowserOCR(t *testing.T) {
	root := t.TempDir()
	t.Setenv("XDG_DATA_HOME", root)
	dir := filepath.Join(root, "kvm-eye", "ocr")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /ocr/{file}", browserOCRAsset)
	for file, status := range map[string]int{"worker.min.js": 200, "eng.traineddata.gz": 200, "secret": 404} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte("test"), 0600); err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", "/ocr/"+file, nil))
		if w.Code != status {
			t.Fatalf("%s got %d", file, w.Code)
		}
	}
}
