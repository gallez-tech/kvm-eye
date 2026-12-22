package media

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gallez-tech/kvm-eye/internal/jetkvm"
)

func TestRestoreRetry(t *testing.T) {
	var ejects atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ejects.Add(1)
		io.WriteString(w, `{"result":null}`)
	}))
	defer srv.Close()
	calls := 0
	m := &Manager{KVM: jetkvm.New(srv.URL, ""), restore: func(ctx context.Context) error {
		calls++
		if ctx.Err() != nil {
			t.Error("cancelled cleanup")
		}
		if calls == 1 {
			return errors.New("offline")
		}
		return nil
	}}
	if err := m.Unmount(t.Context()); err == nil || m.restore == nil {
		t.Fatal("lost restoration state")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := m.Unmount(ctx); err != nil || m.restore != nil || ejects.Load() != 1 || calls != 2 {
		t.Fatal(err, ejects.Load(), calls)
	}
}

func TestMountRollback(t *testing.T) {
	var restored atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Method string
			Params struct{ Devices jetkvm.USBDevices }
		}
		json.NewDecoder(r.Body).Decode(&req)
		switch req.Method {
		case "getUsbDevices":
			io.WriteString(w, `{"result":{"keyboard":true,"mass_storage":false}}`)
		case "setUsbDevices":
			d := req.Params.Devices
			restored.Store(d["keyboard"] && !d["mass_storage"])
			io.WriteString(w, `{"result":null}`)
		case "mountWithStorage":
			http.Error(w, "failed", 500)
		default:
			t.Error(req.Method)
		}
	}))
	defer srv.Close()
	m := &Manager{KVM: jetkvm.New(srv.URL, "")}
	if err := m.Mount(t.Context(), "x.iso", "", ""); err == nil || !restored.Load() || m.restore != nil {
		t.Fatal(err, restored.Load())
	}
}

func TestUploadReservation(t *testing.T) {
	m := new(Manager)
	u, err := m.reserve("first")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(u)
	if strings.Contains(string(b), "ended") {
		t.Fatal(string(b))
	}
	body := strings.NewReader("second")
	if _, err := m.StartUpload(t.Context(), "", "x", body); !errors.Is(err, ErrBusy) || body.Len() != 6 {
		t.Fatal(err)
	}
	m.finish(u, nil)
	if err := m.UploadFile(t.Context(), t.TempDir(), "dir"); err == nil || m.upload.Running {
		t.Fatal("failed upload did not release slot")
	}
}

func TestControlRoleMountWithoutUSBAdmin(t *testing.T) {
	var mounted atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Method string }
		json.NewDecoder(r.Body).Decode(&req)
		switch req.Method {
		case "getUsbDevices":
			w.WriteHeader(http.StatusForbidden)
			io.WriteString(w, `{"jsonrpc":"2.0","id":1,"error":{"code":-32002,"message":"needs the admin role"}}`)
		case "mountWithHTTP":
			mounted.Store(true)
			io.WriteString(w, `{"jsonrpc":"2.0","id":2,"result":null}`)
		default:
			t.Error(req.Method)
		}
	}))
	defer srv.Close()
	m := Manager{KVM: jetkvm.New(srv.URL, "")}
	if err := m.Mount(t.Context(), "", "https://example.org/image.iso", ""); err != nil || !mounted.Load() || m.restore != nil {
		t.Fatal(err)
	}
}
