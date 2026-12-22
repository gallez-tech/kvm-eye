package kvm

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestHTTPInput(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != "POST" || r.URL.Path != "/api/input/press_key" || r.Header.Get("Authorization") != "Bearer remote" {
			t.Error("wrong request")
		}
		var params map[string]string
		if err := json.NewDecoder(r.Body).Decode(&params); err != nil || params["keys"] != "enter" {
			t.Error(params, err)
		}
		w.WriteHeader(204)
	}))
	defer srv.Close()
	input, err := NewHTTPInput(srv.URL+"/api/input/", "remote")
	if err != nil {
		t.Fatal(err)
	}
	c := Controls{Input: input}
	if _, err := c.Send(t.Context(), "press_key", map[string]any{"keys": "enter"}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"click", "move_mouse", "../rpc", "unknown"} {
		if _, err := c.Send(t.Context(), name, nil); err == nil {
			t.Error(name)
		}
	}
	if calls.Load() != 1 {
		t.Fatal(calls.Load())
	}
}
func TestProbeInput(t *testing.T) {
	var status atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "OPTIONS" || r.URL.Path != "/input" || r.Header.Get("Authorization") != "Bearer sample" {
			t.Errorf("unexpected probe %s %s", r.Method, r.URL)
		}
		w.WriteHeader(int(status.Load()))
	}))
	defer srv.Close()
	input, err := NewHTTPInput(srv.URL+"/input", "sample")
	if err != nil {
		t.Fatal(err)
	}
	for code, want := range map[int]string{200: "reachable", 405: "reachable", 401: "unauthorized", 503: "unavailable"} {
		status.Store(int32(code))
		if got := input.Probe(t.Context()); got != want {
			t.Errorf("status %d: %s", code, got)
		}
	}
}
