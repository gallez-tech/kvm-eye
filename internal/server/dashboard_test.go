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
	if revision != "" {
		body = strings.Replace(body, "photo.jpg", "new.jpg", 1)
	}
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

func TestDashboardSettingsEdit(t *testing.T) {
	d, _ := dashboard(t, "")
	h := d.Handler()
	p := saveMachine(t, h, "desktop", "")
	const body = `{"id":"desktop","name":"Desktop","video":"http","input":"http","camera":"none","settings":{"fps":15,"ocrLang":"eng+fra","uploadMiB":500}}`
	const path = "/api/machines/desktop"
	dashboardReq(t, h, "PUT", path, p.Revision, "", strings.Replace(body, "15", "999", 1), 400)
	dashboardReq(t, h, "PUT", path, p.Revision, "", body, 200)
	inv, err := d.store.Load()
	if err != nil {
		t.Fatal(err)
	}
	saved := inv[p.ID]
	if saved.Settings != (machines.Settings{FPS: 15, OCRLang: "eng+fra", UploadMiB: 500}) || saved.Connections.InputToken != "private" {
		t.Fatal("settings edit lost options or credentials")
	}
	listed := dashboardReq(t, h, "GET", "/api/machines", "", "", "", 200).Body.String()
	var result struct {
		Machines []machines.Info `json:"machines"`
	}
	if strings.Contains(listed, "private") || json.Unmarshal([]byte(listed), &result) != nil || len(result.Machines) != 1 || result.Machines[0] != saved.Info {
		t.Fatal("unexpected settings response")
	}
}

func TestRepairAndLiveEdit(t *testing.T) {
	d, _ := dashboard(t, "")
	h := d.Handler()
	a := saveMachine(t, h, "a", "")
	b := saveMachine(t, h, "b", "")
	rt := d.active["a"]
	dashboardReq(t, h, "PUT", "/api/machines/a", a.Revision, "", `{"id":"a","name":"Renamed","video":"http","input":"http","camera":"none","settings":{"uploadMiB":1}}`, 200)
	if rt != d.active["a"] || rt.ctx.Err() != nil {
		t.Fatal("rename retired live machine")
	}
	dashboardReq(t, h, "GET", "/machines/a/api/status?revision="+a.Revision, "", "", "", 200)
	d.Close()
	if err := os.Remove(string(d.store) + ".d/" + b.Revision + ".json"); err != nil {
		t.Fatal(err)
	}
	restored, err := NewDashboard(t.Context(), d.store, d.build, "", "test", slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	if restored.active["a"] == nil || restored.active["b"] != nil || !restored.profiles["b"].Broken {
		t.Fatal("failed to isolate damaged profile")
	}
	saveMachine(t, restored.Handler(), "b", b.Revision)
	if restored.active["b"] == nil {
		t.Fatal("repair failed")
	}
	if _, err := d.store.Load(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(string(d.store) + ".bak")
	if err != nil || bytes.Contains(data, []byte("private")) {
		t.Fatal("invalid backup")
	}
}

func TestMachineBootMCP(t *testing.T) {
	d, inputs := dashboard(t, "")
	h := d.Handler()
	a := saveMachine(t, h, "first", "")
	saveMachine(t, h, "second", "")
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	agent := connect(t, srv.URL+"/machines/first")
	for _, name := range []string{"watch_boot", "get_machine_health", "get_boot_status", "export_diagnostics"} {
		v := call(t, agent, name, nil, false)
		if !strings.Contains(v, `"watching":true`) || strings.Contains(v, "private") {
			t.Fatal(name, v)
		}
	}
	if d.active["second"].server.Boot.Status().Watching {
		t.Fatal("boots not isolated")
	}
	if inputs[a.Revision].calls.Load() != 0 {
		t.Fatal("observation sent input")
	}
	call(t, agent, "wait_for_ready", map[string]any{"timeout": -1}, true)
	call(t, agent, "watch_boot", map[string]any{"stop": true}, false)
	for _, name := range []string{"get_last_boot", "search_screen_history"} {
		var args map[string]any
		if name == "search_screen_history" {
			args = map[string]any{"query": "stopped"}
		}
		v := call(t, agent, name, args, false)
		if !strings.Contains(v, "stopped") {
			t.Fatal(name, v)
		}
	}
	dashboardReq(t, h, "POST", "/machines/first/api/boot", "", "", "", 412)
	dashboardReq(t, h, "POST", "/machines/first/api/boot", a.Revision, "", "", 200)
	dashboardReq(t, h, "DELETE", "/machines/first/api/boot", a.Revision, "", "", 200)
	report := dashboardReq(t, h, "GET", "/machines/first/api/diagnostics/export", "", "", "", 200)
	if strings.Contains(report.Body.String(), "private") {
		t.Fatal("report leak")
	}
}
