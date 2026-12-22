package server

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/jpeg"
	"io"
	"log/slog"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gallez-tech/kvm-eye/internal/console"
	"github.com/gallez-tech/kvm-eye/internal/eye"
	"github.com/gallez-tech/kvm-eye/internal/webcam"
)

// Exercise real HTTP MJPEG ingress and egress. Every JPEG contains a distinct
// sequence marker, so repeating one cached image cannot pass as higher FPS.
func TestLiveHTTPVideo(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, image.NewGray(image.Rect(0, 0, 64, 36)), nil); err != nil {
		t.Fatal(err)
	}
	src := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		out := newMJPEG(w)
		timer := time.NewTicker(time.Second / 30)
		defer timer.Stop()
		for i := 0; ; i++ {
			frame := []byte{0xff, 0xd8, 0xff, 0xfe, 0, 4, byte(i >> 8), byte(i)}
			if out.write(append(frame, buf.Bytes()[2:]...)) != nil {
				return
			}
			select {
			case <-r.Context().Done():
				return
			case <-timer.C:
			}
		}
	}))
	defer src.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	log := slog.New(slog.DiscardHandler)
	feed := webcam.New(webcam.Config{Device: src.URL}, log)
	s := &Server{Console: &console.Console{Eye: eye.New(nil, feed, eye.Options{}, log)}, Log: log}
	rt := s.Start(ctx)
	defer rt.Close()
	downstream := httptest.NewServer(rt.Handler())
	defer downstream.Close()
	req, _ := http.NewRequestWithContext(ctx, "GET", downstream.URL+"/stream/hdmi.mjpg?fps=8&viewer=test", nil)
	resp, err := downstream.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	_, params, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	reader := multipart.NewReader(resp.Body, params["boundary"])
	start := time.Now()
	seen := map[string]bool{}
	for range 24 {
		p, err := reader.NextPart()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(p)
		if err != nil {
			t.Fatal(err)
		}
		seen[string(data)] = true
	}
	elapsed := time.Since(start)
	t.Logf("30 FPS source, requested 8 FPS: %d/24 unique JPEGs in %v", len(seen), elapsed.Round(time.Millisecond))
	if len(seen) != 24 || elapsed < 2700*time.Millisecond {
		t.Fatal("duplicate or unpaced frames")
	}
	stats := func(id string) map[string]streamStats {
		r, err := downstream.Client().Get(downstream.URL + "/api/streams?viewer=" + id)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		var data map[string]streamStats
		if err := json.NewDecoder(r.Body).Decode(&data); err != nil {
			t.Fatal(err)
		}
		return data
	}
	st := stats("test")["hdmi"]
	if st.FPS <= 0 || st.FPS > 10 || st.Kbps <= 0 || st.Frames < 24 || st.State != "live" || len(stats("other")) != 0 {
		t.Fatal(st)
	}
	t.Logf("measured %.1f FPS, %.1f kbit/s, %d ms capture to write", st.FPS, st.Kbps, st.Latency)
}
func TestLiveHTTPRecovery(t *testing.T) {
	t.Parallel()
	var jpegData bytes.Buffer
	if err := jpeg.Encode(&jpegData, image.NewGray(image.Rect(0, 0, 20, 20)), nil); err != nil {
		t.Fatal(err)
	}
	var requests atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requests.Add(1) == 1 {
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "image/jpeg")
		w.Write(jpegData.Bytes())
	}))
	defer upstream.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	log := slog.New(slog.DiscardHandler)
	feed := webcam.New(webcam.Config{Device: upstream.URL}, log)
	s := &Server{Console: &console.Console{Eye: eye.New(nil, feed, eye.Options{}, log)}, Log: log}
	rt := s.Start(ctx)
	defer rt.Close()
	s.WaitReady(ctx)
	if stats := feed.Stats(); stats.Reconnects != 1 || stats.State != "reconnecting" {
		t.Fatal(stats)
	}
	srv := httptest.NewServer(rt.Handler())
	defer srv.Close()
	req, _ := http.NewRequestWithContext(ctx, "GET", srv.URL+"/stream/hdmi.mjpg", nil)
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	_, params, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	reader := multipart.NewReader(resp.Body, params["boundary"])
	part, err := reader.NextPart()
	if err != nil {
		t.Fatal(err)
	}
	img, err := io.ReadAll(part)
	if err != nil || !bytes.Equal(img, jpegData.Bytes()) || feed.Stats().State != "live" {
		t.Fatal("did not recover from initial outage", err)
	}
}
