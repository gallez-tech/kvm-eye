package server

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/jpeg"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gallez-tech/kvm-eye/internal/activity"
	"github.com/gallez-tech/kvm-eye/internal/console"
	"github.com/gallez-tech/kvm-eye/internal/eye"
	"github.com/gallez-tech/kvm-eye/internal/jetkvm"
	"github.com/gallez-tech/kvm-eye/internal/kvm"
	"github.com/gallez-tech/kvm-eye/internal/mcpserver"
	"github.com/gallez-tech/kvm-eye/internal/media"
	"github.com/gallez-tech/kvm-eye/internal/ocr"
	"github.com/gallez-tech/kvm-eye/internal/webcam"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type testInput struct {
	calls   atomic.Int32
	started chan struct{}
}

func (i *testInput) Send(_ context.Context, _ string, _ map[string]any) (string, error) {
	if i.calls.Add(1) == 1 && i.started != nil {
		close(i.started)
	}
	return "private-controller-result", nil
}

type testVideo func() []byte

func (v testVideo) Screenshot(context.Context, string) ([]byte, error) { return v(), nil }

func testConsole(t *testing.T, in *testInput, change bool) *console.Console {
	return testConsoleWithCamera(t, in, change, nil)
}

func testConsoleWithCamera(t *testing.T, in *testInput, change bool, camera eye.FrameSource) *console.Console {
	t.Helper()
	var blank bytes.Buffer
	if err := jpeg.Encode(&blank, image.NewGray(image.Rect(0, 0, 640, 180)), nil); err != nil {
		t.Fatal(err)
	}
	boot, err := os.ReadFile("../ocr/testdata/boot.jpg")
	if err != nil {
		t.Fatal(err)
	}
	video := testVideo(func() []byte {
		if change && in.calls.Load() > 0 {
			return boot
		}
		return blank.Bytes()
	})
	e := eye.New(camera, video, eye.Options{}, nil)
	go e.Run(t.Context())
	return &console.Console{Eye: e, Controls: kvm.Controls{Input: in, Pointer: true}, FFmpeg: "ffmpeg"}
}

func web(t *testing.T, h http.Handler, token, method, path, body string, want int) string {
	t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body)).WithContext(t.Context())
	r.Header.Set("X-KVM-Control", token)
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != want {
		t.Fatalf("%s %s: got %d, want %d: %s", method, path, w.Code, want, w.Body.String())
	}
	return w.Body.String()
}

func connect(t *testing.T, endpoint string) *mcp.ClientSession {
	t.Helper()
	c := mcp.NewClient(&mcp.Implementation{Name: "same-client-name", Version: "1"}, nil)
	cs, err := c.Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: endpoint + "/mcp"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	return cs
}

func call(t *testing.T, cs *mcp.ClientSession, name string, args map[string]any, fail bool) string {
	t.Helper()
	if args == nil {
		args = map[string]any{}
	}
	r, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatal(name, err)
	}
	if len(r.Content) == 0 {
		t.Fatal("empty result", name)
	}
	text := r.Content[0].(*mcp.TextContent).Text
	if r.IsError != fail {
		t.Fatal(name, text)
	}
	return text
}

func TestControlOnly(t *testing.T) {
	in := &testInput{}
	c := &console.Console{
		Eye:      eye.New(nil, nil, eye.Options{}, nil),
		Controls: kvm.Controls{Input: in, Pointer: true},
	}
	h := (&Server{Console: c, Log: slog.Default()}).Handler()
	for _, path := range []string{
		"display/read", "display/find", "display/wait/text", "display/wait/change",
		"input/press_and_wait", "input/click_and_wait",
	} {
		web(t, h, "", "POST", "/api/"+path, "{}", http.StatusNotImplemented)
	}
	web(t, h, "", "POST", "/api/input/press_key", `{"keys":"f12"}`, http.StatusOK)
	if in.calls.Load() != 1 {
		t.Fatal("only the unverified keypress should reach the input controller")
	}
}

func TestSharedControlAndPrivacy(t *testing.T) {
	in := &testInput{}
	cam := webcam.New(webcam.Config{Device: "http://camera.invalid"}, nil)
	c := testConsoleWithCamera(t, in, true, cam)
	var forwarded atomic.Int32
	jet := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Method string }
		json.NewDecoder(r.Body).Decode(&req)
		if req.Method == "tools/list" {
			io.WriteString(w, `{"result":{"tools":[{"name":"custom_operation","inputSchema":{"type":"object"}}]}}`)
			return
		}
		forwarded.Add(1)
		io.WriteString(w, `{"result":{"content":[{"type":"text","text":"private-upstream"}]}}`)
	}))
	t.Cleanup(jet.Close)
	c.Controls.Jet = jetkvm.New(jet.URL, "private-jet-token")
	act := activity.New(100, 0)
	m := &media.Manager{KVM: c.Controls.Jet}
	s := &Server{Console: c, Activity: act, Media: m, Log: slog.Default(), MCP: mcpserver.New(t.Context(), c, m, act, slog.Default())}
	h := s.Handler()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	a, b := connect(t, srv.URL), connect(t, srv.URL)
	call(t, a, "acquire_control", map[string]any{"ttl": 30}, false)
	call(t, b, "acquire_control", nil, true)
	call(t, b, "release_control", nil, true)
	call(t, b, "display_status", nil, false)
	call(t, b, "kvm_custom_operation", nil, true)
	call(t, b, "display_select", map[string]any{"source": "webcam"}, true)
	if c.Eye.HasScreen() {
		call(t, b, "set_screen_corners", nil, true)
		web(t, h, "", "POST", "/api/detect", "{}", 409)
		web(t, h, "", "POST", "/api/quad", "{}", 409)
		web(t, h, "", "DELETE", "/api/quad", "", 409)
	}
	call(t, b, "jetkvm_rpc", map[string]any{"method": "reboot"}, true)
	call(t, b, "kvm_input", map[string]any{"tool": "type_text", "args": map[string]any{"text": "private-mcp-text"}}, true)
	for _, path := range []string{"display", "input/keypress", "input/press_key", "input/press_and_wait", "input/click_and_wait", "rpc", "media/upload", "media/mount", "media/unmount", "control"} {
		web(t, h, "", "POST", "/api/"+path, `{}`, 409)
	}
	web(t, h, "", "DELETE", "/api/control", "", 409)
	if in.calls.Load() != 0 || forwarded.Load() != 0 {
		t.Fatal("unauthorized operation reached device")
	}
	body := call(t, a, "press_and_wait", map[string]any{"keys": "f12", "timeout": 4, "region": map[string]any{"x": 0, "y": 0, "width": 200, "height": 120}}, false)
	var result console.Action
	if err := json.Unmarshal([]byte(body), &result); err != nil || !result.Verified || in.calls.Load() != 1 {
		t.Fatal(body, err)
	}
	call(t, a, "kvm_custom_operation", nil, false)
	if forwarded.Load() != 1 {
		t.Fatal("owner could not relay")
	}
	call(t, b, "display_snapshot", nil, false)
	body = web(t, h, "", "POST", "/api/control", `{"takeover":true}`, 200)
	var g console.Grant
	if err := json.Unmarshal([]byte(body), &g); err != nil || !g.Yours || g.Token == "" {
		t.Fatal(err)
	}
	call(t, a, "release_control", nil, true)
	state := call(t, a, "control_status", nil, false)
	if strings.Contains(state, g.Token) || strings.Contains(web(t, h, "", "GET", "/api/control", "", 200), g.Token) {
		t.Fatal("control token disclosed")
	}
	web(t, h, "wrong", "POST", "/api/input/type_text", `{"text":"private-typed-text"}`, 409)
	web(t, h, g.Token, "POST", "/api/input/type_text?token=private-query", `{"text":"private-typed-text"}`, 200)
	web(t, h, g.Token, "DELETE", "/api/control", "", 200)
	if in.calls.Load() != 2 {
		t.Fatal("expected one verified key and one typed text")
	}
	call(t, b, "acquire_control", nil, false)
	call(t, b, "release_control", nil, false)
	if c.Control.Status(console.Owner{}).Held {
		t.Fatal("reservation held after release")
	}
	body = web(t, h, "", "GET", "/api/activity", "", 200)
	for _, secret := range []string{"private-", g.Token, "f12", `"args"`, `"result"`, `"hasImage": true`} {
		if strings.Contains(body, secret) {
			t.Fatalf("private payload in activity: %q", secret)
		}
	}
	if !strings.Contains(body, "press_and_wait") {
		t.Fatal("metadata missing")
	}
}

func TestCancelInFlight(t *testing.T) {
	in := &testInput{started: make(chan struct{})}
	c := testConsole(t, in, false)
	h := (&Server{Console: c, Log: slog.Default()}).Handler()
	w := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.ServeHTTP(w, httptest.NewRequest("POST", "/api/input/press_and_wait", strings.NewReader(`{"keys":"f12","timeout":4}`)))
	}()
	select {
	case <-in.started:
	case <-time.After(2 * time.Second):
		t.Fatal("input not sent")
	}
	web(t, h, "", "POST", "/api/input/click", `{"x":1,"y":2}`, 409)
	web(t, h, "", "POST", "/api/control", `{"takeover":true}`, 200)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("takeover did not cancel wait")
	}
	var a console.Action
	if err := json.Unmarshal(w.Body.Bytes(), &a); err != nil || a.Delivery != "sent" || a.Verified || w.Code != 408 || in.calls.Load() != 1 {
		t.Fatal(w.Code, w.Body.String(), err)
	}
}

func TestHTTPValidationAndOCR(t *testing.T) {
	in := &testInput{}
	c := testConsole(t, in, true)
	h := (&Server{Console: c, Log: slog.Default()}).Handler()
	web(t, h, "", "POST", "/api/display/read", "{}", 503)
	for _, bad := range []string{`{"x":1}`, `{"x":1,"y":2,"unexpected":true}`, `{"x":1,"y":2}{}`, `{"x":640,"y":1}`, `{"x":1,"y":2,"region":{"width":0}}`, `null`} {
		web(t, h, "", "POST", "/api/input/click_and_wait", bad, 400)
	}
	if in.calls.Load() != 0 {
		t.Fatal("malformed input sent")
	}
	c.OCR = ocr.New(t.Context(), "tesseract", "eng")
	if !c.OCR.Available {
		t.Skip(c.OCR.Reason)
	}
	web(t, h, "", "POST", "/api/input/click_and_wait", `{"x":0,"y":0,"until_text":"boot menu","timeout":5}`, 200)
	for _, q := range []struct{ path, body string }{
		{"read", "{}"}, {"find", `{"text":"Boot Menu"}`}, {"wait/text", `{"text":"boot menu","timeout":2}`},
	} {
		b := web(t, h, "", "POST", "/api/display/"+q.path, q.body, 200)
		if !strings.Contains(b, "Boot Menu") {
			t.Fatal(q.path, b)
		}
	}
	if strings.Contains(web(t, h, "", "GET", "/api/activity", "", 200), "Boot Menu") {
		t.Fatal("OCR in activity")
	}
}

func TestBrowserAuthAndControlProtection(t *testing.T) {
	s := &Server{Console: testConsole(t, &testInput{}, false), AuthToken: "private-auth", Log: slog.Default()}
	h := s.Handler()
	req := func(method, path, origin string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "https://kvm.example"+path, strings.NewReader("{}"))
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	if w := req("GET", "/?token=bad", ""); w.Code != 401 || len(w.Result().Cookies()) > 0 {
		t.Fatal("unvalidated cookie")
	}
	w := req("GET", "/?token=private-auth", "")
	if w.Code != 303 || w.Header().Get("Location") != "/" || w.Header().Get("Referrer-Policy") != "no-referrer" || len(w.Result().Cookies()) != 1 || !w.Result().Cookies()[0].HttpOnly || !w.Result().Cookies()[0].Secure {
		t.Fatal("authentication leaked token or failed")
	}
	if w := req("POST", "/api/control?token=private-auth", "https://other.example"); w.Code != 403 {
		t.Fatal(w.Code)
	}
	if w := req("POST", "/api/control?token=private-auth", "https://kvm.example"); w.Code != 200 {
		t.Fatal(w.Code)
	}
}

func TestSessionDisconnectReleasesControl(t *testing.T) {
	c := testConsole(t, &testInput{}, false)
	s := &Server{Console: c, Log: slog.Default(), MCP: mcpserver.New(t.Context(), c, nil, nil, slog.Default())}
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	a := connect(t, srv.URL)
	call(t, a, "acquire_control", nil, false)
	if !c.Control.Status(console.Owner{}).Held {
		t.Fatal("missing reservation")
	}
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for c.Control.Status(console.Owner{}).Held {
		if time.Now().After(deadline) {
			t.Fatal("MCP disconnect left control reserved")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestMCPTextTools(t *testing.T) {
	in := &testInput{}
	c := testConsole(t, in, true)
	c.OCR = ocr.New(t.Context(), "tesseract", "eng")
	if !c.OCR.Available {
		t.Skip(c.OCR.Reason)
	}
	in.calls.Store(1)
	s := &Server{Console: c, Log: slog.Default(), MCP: mcpserver.New(t.Context(), c, nil, nil, slog.Default())}
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	cs := connect(t, srv.URL)
	region := map[string]any{"x": 170, "y": 30, "width": 400, "height": 130}
	if !strings.Contains(call(t, cs, "read_screen_text", map[string]any{"region": region}, false), "Boot Menu") {
		t.Fatal("missing text")
	}
	for _, name := range []string{"find_text", "wait_for_text"} {
		b := call(t, cs, name, map[string]any{"region": region, "text": "BOOT MENU"}, false)
		var search console.Search
		if err := json.Unmarshal([]byte(b), &search); err != nil || !search.Found || len(search.Matches) != 1 || search.Matches[0].X < 200 {
			t.Fatal(b, err)
		}
	}
	if !strings.Contains(call(t, cs, "connection_diagnostics", nil, false), `"available":true`) {
		t.Fatal("missing OCR status")
	}
}
