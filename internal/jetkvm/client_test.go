package jetkvm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

// fakeKVM answers like a JetKVM 0.5.13 for the methods the client uses.
type fakeKVM struct {
	mu       sync.Mutex
	usb      USBDevices
	uploaded bytes.Buffer
	calls    []string
}

func (f *fakeKVM) handler(t *testing.T) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/rpc", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer jk_test" {
			w.WriteHeader(401)
			_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":null,"error":{"code":-32001,"message":"bad token"}}`)
			return
		}
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		f.mu.Lock()
		f.calls = append(f.calls, req.Method)
		f.mu.Unlock()
		var result any
		switch req.Method {
		case "getDeviceID":
			result = "abc"
		case "getUsbDevices":
			f.mu.Lock()
			result = f.usb
			f.mu.Unlock()
		case "setUsbDevices":
			var p struct{ Devices USBDevices }
			_ = json.Unmarshal(req.Params, &p)
			f.mu.Lock()
			f.usb = p.Devices
			f.mu.Unlock()
		case "startStorageFileUpload":
			result = map[string]any{"alreadyUploadedBytes": 3, "dataChannel": "upload_1"}
		case "keyboardReport":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(409)
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"error":{"code":-32005,"message":"A person is typing."}}`))
			return
		default:
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"error":{"code":-32601,"message":"no method"}}`))
			return
		}
		b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
		_, _ = w.Write(b)
	})
	mux.HandleFunc("GET /api/screenshot", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(503)
		_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":null,"error":{"code":-32603,"message":"The computer sends no picture."}}`)
	})
	mux.HandleFunc("POST /storage/upload", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("uploadId") != "upload_1" {
			w.WriteHeader(404)
			return
		}
		f.mu.Lock()
		_, _ = io.Copy(&f.uploaded, r.Body)
		f.mu.Unlock()
		_, _ = io.WriteString(w, `{"message":"Upload completed"}`)
	})
	return mux
}

func setup(t *testing.T) (*fakeKVM, *Client) {
	f := &fakeKVM{usb: USBDevices{"keyboard": true, "mass_storage": false}}
	srv := httptest.NewServer(f.handler(t))
	t.Cleanup(srv.Close)
	return f, New(strings.TrimPrefix(srv.URL, "http://"), "jk_test\n")
}

func TestCall(t *testing.T) {
	_, c := setup(t)
	var id string
	if err := c.CallInto(context.Background(), "getDeviceID", nil, &id); err != nil || id != "abc" {
		t.Fatalf("got %q, %v", id, err)
	}
	_, err := c.Call(context.Background(), "nope", nil)
	var re *RPCError
	if !errors.As(err, &re) || re.Code != -32601 {
		t.Fatalf("want -32601, got %v", err)
	}
	_, err = c.Call(context.Background(), "keyboardReport", map[string]any{"modifier": 0, "keys": []int{}})
	if !errors.As(err, &re) || !re.Busy() {
		t.Fatalf("want busy, got %v", err)
	}
}

func TestScreenshotNoSignal(t *testing.T) {
	_, c := setup(t)
	_, err := c.Screenshot(context.Background(), "")
	if !errors.Is(err, ErrNoSignal) {
		t.Fatalf("want ErrNoSignal, got %v", err)
	}
}

func TestUploadResumes(t *testing.T) {
	f, c := setup(t)
	data := []byte("0123456789")
	var last atomic.Int64
	err := c.Upload(context.Background(), "x.iso", bytes.NewReader(data), int64(len(data)), func(done, total int64) { last.Store(done) })
	if err != nil {
		t.Fatal(err)
	}
	// The fake says 3 bytes were already there: only the rest is sent.
	if got := f.uploaded.String(); got != "3456789" {
		t.Fatalf("uploaded %q", got)
	}
	if last := last.Load(); last != 10 {
		t.Fatalf("progress ended at %d", last)
	}
}

func TestEnsureMassStorageRestores(t *testing.T) {
	f, c := setup(t)
	ctx := context.Background()
	restore, err := c.EnsureMassStorage(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !f.usb["mass_storage"] || !f.usb["keyboard"] {
		t.Fatalf("after ensure: %v", f.usb)
	}
	if err := restore(ctx); err != nil {
		t.Fatal(err)
	}
	if f.usb["mass_storage"] || !f.usb["keyboard"] {
		t.Fatalf("after restore: %v", f.usb)
	}
	// Already on: nothing to restore, no set call.
	f.usb["mass_storage"] = true
	f.calls = nil
	restore, err = c.EnsureMassStorage(ctx)
	if err != nil || restore != nil {
		t.Fatal("expected no change", err)
	}
	for _, m := range f.calls {
		if m == "setUsbDevices" {
			t.Fatal("setUsbDevices called although mass storage was on")
		}
	}
}

func TestRPCFailures(t *testing.T) {
	for _, tc := range []struct {
		code int
		body string
	}{
		{500, `{"message":"failed"}`}, {403, `{"result":null}`}, {200, `{}`}, {200, "invalid"},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(tc.code)
			io.WriteString(w, tc.body)
		}))
		c := New(srv.URL, "")
		if c.Unmount(t.Context()) == nil {
			t.Errorf("accepted %d %s", tc.code, tc.body)
		}
		if _, err := c.MCPTools(t.Context()); err == nil {
			t.Errorf("MCP accepted %d %s", tc.code, tc.body)
		}
		srv.Close()
	}
	_, c := setup(t)
	if _, err := c.Call(t.Context(), "getDeviceID", make(chan int)); err == nil {
		t.Fatal("ignored encoding failure")
	}
}
