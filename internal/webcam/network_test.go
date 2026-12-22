package webcam

import (
	"bytes"
	"fmt"
	"image"
	"image/jpeg"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestViewer(t *testing.T) {
	for _, raw := range []string{"vdo:camera", "vdo://camera", "https://vdo.ninja/?view=camera&password=special%2Bvalue"} {
		c := New(Config{Device: raw}, slog.Default())
		u, err := c.viewer()
		if err != nil || u.Query().Get("view") != "camera" || c.Kind() != "vdo" {
			t.Fatal(raw, err)
		}
		if raw[0] == 'h' && u.Query().Get("password") != "special+value" {
			t.Fatal("password lost")
		}
	}
	for _, raw := range []string{"vdo:", "https://vdo.ninja/?push=x", "https://vdo.ninja/?view=a,b"} {
		if err := New(Config{Device: raw}, nil).Validate(); err == nil {
			t.Error(raw)
		}
	}
}

func TestNetworkFrames(t *testing.T) {
	var buf bytes.Buffer
	jpeg.Encode(&buf, image.NewGray(image.Rect(0, 0, 20, 20)), nil)
	for _, multi := range []bool{false, true} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if multi {
				w.Header().Set("Content-Type", "multipart/x-mixed-replace; boundary=frame")
				fmt.Fprint(w, "--frame\r\nContent-Type: image/jpeg\r\n\r\n")
			}
			w.Write(buf.Bytes())
			if multi {
				fmt.Fprint(w, "\r\n--frame--\r\n")
			}
		}))
		c := New(Config{Device: srv.URL}, slog.Default())
		c.requestFrames(t.Context(), srv.Client())
		srv.Close()
		if _, _, err := c.Frame(); err != nil {
			t.Fatal(err)
		}
		data, err := c.Screenshot(t.Context(), "2,2,10,7")
		if err != nil {
			t.Fatal(err)
		}
		cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
		if err != nil || cfg.Width != 10 || cfg.Height != 7 {
			t.Fatal(cfg, err)
		}
		if _, err := c.Screenshot(t.Context(), "2,2,99,10"); err == nil {
			t.Fatal("invalid crop")
		}
	}
}
