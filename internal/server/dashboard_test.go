package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gallez-tech/kvm-eye/internal/activity"
	"github.com/gallez-tech/kvm-eye/internal/console"
	"github.com/gallez-tech/kvm-eye/internal/eye"
	"github.com/gallez-tech/kvm-eye/internal/kvm"
	"github.com/gallez-tech/kvm-eye/internal/machines"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func dashboard(t *testing.T, auth string) (*Dashboard, map[string]*testInput) {
	t.Helper()
	inputs := make(map[string]*testInput)
	log := slog.New(slog.DiscardHandler)
	boot, err := os.ReadFile("../ocr/testdata/boot.jpg")
	if err != nil {
		t.Fatal(err)
	}
	d, err := NewDashboard(t.Context(), machines.Store(filepath.Join(t.TempDir(), "machines.json")), func(p machines.Profile, _ *console.Console) (*Server, error) {
		in := new(testInput)
		inputs[p.Revision] = in
		e := eye.New(nil, testVideo(func() []byte { return boot }), eye.Options{}, log)
		con := &console.Console{Eye: e, Controls: kvm.Controls{Input: in, Pointer: true}, VideoKind: "http"}
		return &Server{Console: con, Machine: &p.Info, Activity: activity.New(30, 0), Log: log}, nil
	}, auth, "test", log)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	return d, inputs
}

func dashboardReq(t *testing.T, h http.Handler, method, path, revision, control, body string, want int) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, "http://127.0.0.1:8090"+path, strings.NewReader(body))
	r.RemoteAddr = "127.0.0.1:3000"
	r.Header.Set("Content-Type", "application/json")
	if revision != "" {
		r.Header.Set("X-KVM-Revision", revision)
		r.Header.Set("If-Match", `"`+revision+`"`)
	}
	r.Header.Set("X-KVM-Control", control)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != want {
		t.Fatalf("%s %s: got %d want %d: %s", method, path, w.Code, want, w.Body.String())
	}
	return w
}

func saveMachine(t *testing.T, h http.Handler, id, revision string) machines.Info {
	t.Helper()
	method, path, status := "POST", "/api/machines", 201
	if revision != "" {
		method, path, status = "PUT", path+"/"+id, 200
	}
	body := `{"id":"` + id + `","name":"` + id + `","video":"http","input":"http","camera":"none","connections":{"video":"http://camera/photo.jpg?pass=private","input":"http://device/input","inputToken":"private"}}`
	w := dashboardReq(t, h, method, path, revision, "", body, status)
	var item machines.Info
	if json.Unmarshal(w.Body.Bytes(), &item) != nil || item.ID != id || item.Revision == "" || strings.Contains(w.Body.String(), "private") {
		t.Fatal("invalid machine metadata")
	}
	return item
}

func TestDashboardIsolation(t *testing.T) {
	d, inputs := dashboard(t, "")
	h := d.Handler()
	a := saveMachine(t, h, "first", "")
	b := saveMachine(t, h, "second", "")
	dashboardReq(t, h, "GET", "/mcp", "", "", "", 404)
	dashboardReq(t, h, "POST", "/api/input/press_key", "", "", "{}", 404)
	inventory := dashboardReq(t, h, "GET", "/api/machines", "", "", "", 200).Body.String()
	if strings.Contains(inventory, "private") || !strings.Contains(inventory, b.Revision) {
		t.Fatal(inventory)
	}
	const key = "/api/input/press_key"
	const one = "/machines/first"
	const two = "/machines/second"
	var g console.Grant
	w := dashboardReq(t, h, "POST", one+"/api/control", a.Revision, "", "{}", 200)
	if json.Unmarshal(w.Body.Bytes(), &g) != nil || g.Token == "" {
		t.Fatal("no reservation")
	}
	dashboardReq(t, h, "POST", one+key, "", "", "{}", 412)
	dashboardReq(t, h, "POST", two+key, a.Revision, "", "{}", 412)
	dashboardReq(t, h, "POST", one+key, a.Revision, "", "{}", 409)
	dashboardReq(t, h, "POST", two+key, b.Revision, g.Token, "{}", 409)
	dashboardReq(t, h, "POST", two+key, b.Revision, "", "{}", 200)
	dashboardReq(t, h, "POST", one+key, a.Revision, g.Token, "{}", 200)
	if inputs[a.Revision].calls.Load() != 1 || inputs[b.Revision].calls.Load() != 1 {
		t.Fatal("input crossed machine boundaries")
	}
	thumb := dashboardReq(t, h, "GET", one+"/thumbnail.jpg", "", "", "", 200)
	if thumb.Header().Get("X-KVM-State") != "live" || !bytes.HasPrefix(thumb.Body.Bytes(), []byte{0xff, 0xd8}) {
		t.Fatal("no preview")
	}
	before := d.active["second"]
	old := d.active["first"]
	dashboardReq(t, h, "PUT", "/api/machines/first", a.Revision, "", `{"id":"first","name":""}`, 400)
	if old != d.active["first"] {
		t.Fatal("invalid edit disrupted capture")
	}
	a2 := saveMachine(t, h, a.ID, a.Revision)
	if a2.Revision == a.Revision || old.ctx.Err() == nil || before != d.active["second"] {
		t.Fatal("wrong machine retired")
	}
	dashboardReq(t, h, "POST", one+key, a.Revision, g.Token, "{}", 412)
	dashboardReq(t, h, "POST", one+key, a2.Revision, g.Token, "{}", 409)
	dashboardReq(t, h, "DELETE", "/api/machines/first", a.Revision, "", "", 412)
	dashboardReq(t, h, "POST", one+key, a2.Revision, "", "{}", 200)
	dashboardReq(t, h, "DELETE", "/api/machines/first", a2.Revision, "", "", 204)
	dashboardReq(t, h, "GET", one+"/api/status", "", "", "", 404)
	status := dashboardReq(t, h, "GET", two+"/api/status", "", "", "", 200)
	var result map[string]json.RawMessage
	if json.Unmarshal(status.Body.Bytes(), &result) != nil || !bytes.Contains(result["machine"], []byte(b.Revision)) {
		t.Fatal("missing machine identity in status")
	}
	html := dashboardReq(t, h, "GET", two+"/", "", "", "", 200).Body.String()
	if !strings.Contains(html, `name="kvm-revision" content="`+b.Revision+`"`) {
		t.Fatal("wrong console revision")
	}
}

func TestDashboardMCPSessionsAndSSE(t *testing.T) {
	d, _ := dashboard(t, "")
	h := d.Handler()
	a := saveMachine(t, h, "one", "")
	saveMachine(t, h, "two", "")
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	first, second := connect(t, srv.URL+"/machines/one"), connect(t, srv.URL+"/machines/two")
	for _, client := range []*mcp.ClientSession{first, second} {
		call(t, client, "acquire_control", nil, false)
	}
	// A session header issued by the first endpoint is invalid on the second.
	r, err := http.NewRequestWithContext(t.Context(), "DELETE", srv.URL+"/machines/two/mcp", nil)
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Set("Mcp-Session-Id", first.ID())
	resp, err := srv.Client().Do(r)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 404 {
		t.Fatal("foreign session", resp.StatusCode)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	r, _ = http.NewRequestWithContext(ctx, "GET", srv.URL+"/machines/one/api/activity/stream", nil)
	resp, err = srv.Client().Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	saveMachine(t, h, "one", a.Revision)
	if _, err = io.ReadAll(resp.Body); err != nil || ctx.Err() != nil {
		t.Fatal("old activity stream not retired", err)
	}
	if d.active["one"].server.Control.Status(console.Owner{}).Held {
		t.Fatal("old reservation survived")
	}
	if !d.active["two"].server.Control.Status(console.Owner{}).Held {
		t.Fatal("other reservation lost")
	}
	call(t, second, "release_control", nil, false)
}

func TestDashboardAccess(t *testing.T) {
	d, _ := dashboard(t, "")
	h := d.Handler()
	for _, host := range []string{"malicious.example", "localhost.evil", "127.example:8090"} {
		r := httptest.NewRequest("GET", "http://"+host+"/api/machines", nil)
		r.RemoteAddr = "127.0.0.1:3000"
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 403 {
			t.Errorf("%s: %d", host, w.Code)
		}
	}
	protected, _ := dashboard(t, "secret")
	h = protected.Handler()
	for _, path := range []string{"/", "/dashboard.js", "/api/machines", "/machines/test/thumbnail.jpg", "/machines/test/mcp"} {
		dashboardReq(t, h, "GET", path, "", "", "", 401)
	}
	r := httptest.NewRequest("POST", "http://localhost/api/machines/test", nil)
	r.Header.Set("Authorization", "Bearer secret")
	r.Header.Set("Origin", "https://example.com")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 403 {
		t.Fatal("cross-origin write accepted", w.Code)
	}
	dashboardReq(t, h, "GET", "/machines/test/?token=secret", "", "", "", 303)
}
