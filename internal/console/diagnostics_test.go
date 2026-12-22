package console

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gallez-tech/kvm-eye/internal/eye"
	"github.com/gallez-tech/kvm-eye/internal/jetkvm"
	"github.com/gallez-tech/kvm-eye/internal/kvm"
)

func TestReadOnlyDiagnostics(t *testing.T) {
	_, boot := pictures(t)
	var calls atomic.Int32
	var offline atomic.Bool
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if offline.Load() {
			http.Error(w, "private-upstream", 503)
			return
		}
		if r.Header.Get("Authorization") != "Bearer private-token" {
			t.Error("wrong credentials")
		}
		switch r.URL.Path {
		case "/api/screenshot":
			w.Header().Set("Content-Type", "image/jpeg")
			w.Write(boot)
		case "/api/rpc":
			var req struct{ Method string }
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Method != "getLocalVersion" {
				t.Error("unexpected request", req)
			}
			io.WriteString(w, `{"result":{"version":"private-version"}}`)
		default:
			t.Error("unexpected path", r.URL.Path)
		}
		calls.Add(1)
	}))
	defer s.Close()
	jet := jetkvm.New(s.URL, "private-token")
	diagnose := func() Diagnostics {
		c := &Console{Eye: eye.New(nil, jet, eye.Options{}, nil), Controls: kvm.Controls{Jet: jet, Input: kvm.JetInput{Client: jet}}, VideoKind: "jetkvm"}
		d := c.Diagnose(t.Context())
		buf, err := json.Marshal(d)
		if err != nil || strings.Contains(string(buf), "private") || strings.Contains(string(buf), s.URL) {
			t.Fatal(string(buf), err)
		}
		return d
	}
	d := diagnose()
	if !d.OK || d.Video.Width != 640 || d.Video.AgeMS == nil || d.JetKVM != "connected" || d.Input != "jetkvm" || calls.Load() != 2 {
		t.Fatal(d)
	}
	offline.Store(true)
	if d := diagnose(); d.OK || len(d.Hints) == 0 || d.JetKVM != "unavailable" {
		t.Fatal(d)
	}
}
