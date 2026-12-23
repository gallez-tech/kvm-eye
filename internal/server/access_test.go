package server

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gallez-tech/kvm-eye/internal/jetkvm"
	"github.com/gallez-tech/kvm-eye/internal/mcpserver"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type accessTransport string

func (t accessTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	r := req.Clone(req.Context())
	r.Header.Set("Authorization", "Bearer "+string(t))
	return http.DefaultTransport.RoundTrip(r)
}
func TestRoles(t *testing.T) {
	raw := `{"accounts":[{"name":"root","role":"admin","token":"aaaaaaaaaaaaaaaaaaaaaaaa"},{"name":"guest","role":"viewer","token":"vvvvvvvvvvvvvvvvvvvvvvvv"},{"name":"bot","role":"operator","token":"oooooooooooooooooooooooo"}]}`
	if ValidateAccess(raw) != nil || ValidateAccess(strings.Replace(raw, "admin", "viewer", 1)) == nil {
		t.Fatal("role validation")
	}
	d, inputs := dashboard(t, raw)
	// Create the machine through the authenticated dashboard.
	srv := httptest.NewServer(d.Handler())
	t.Cleanup(srv.Close)
	token := func(c string) string { return strings.Repeat(c, 24) }
	send := func(c, path, body string, want int) {
		req, _ := http.NewRequest("POST", srv.URL+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token(c))
		req.Header.Set("Content-Type", "application/json")
		if p := d.profiles["one"]; p.ID != "" {
			req.Header.Set("X-KVM-Revision", p.Revision)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode != want {
			data, _ := io.ReadAll(res.Body)
			t.Fatalf("%s %s got %d: %s", c, path, res.StatusCode, data)
		}
	}
	send("v", "/api/machines", "{}", 403)
	send("a", "/api/machines", `{"id":"one","name":"One","video":"none","input":"http","camera":"none","connections":{"input":"http://localhost"}}`, 201)
	path := "/machines/one"
	send("v", path+"/api/input/press_key", "{}", 403)
	send("o", path+"/api/safety", `{"action":"resume"}`, 403)
	send("o", path+"/api/input/press_key", "{}", 200)
	client := func(role string) *mcp.ClientSession {
		c := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
		cs, err := c.Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: srv.URL + path + "/mcp", HTTPClient: &http.Client{Transport: accessTransport(token(role))}}, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { cs.Close() })
		return cs
	}
	v, o := client("v"), client("o")
	call(t, v, "get_machine_health", nil, false)
	call(t, v, "acquire_control", nil, true)
	args := map[string]any{"tool": "press_key", "args": map[string]any{}}
	call(t, v, "kvm_input", args, true)
	call(t, o, "kvm_input", args, false)
	send("a", path+"/api/safety", `{"action":"stop"}`, 204)
	call(t, o, "kvm_input", args, true)
	send("a", path+"/api/input/press_key", "{}", 409)
	send("a", path+"/api/safety", `{"action":"resume"}`, 204)
	if inputs[d.profiles["one"].Revision].calls.Load() != 2 {
		t.Fatal("unexpected inputs")
	}
	req, _ := http.NewRequestWithContext(context.Background(), "DELETE", srv.URL+path+"/mcp", nil)
	req.Header.Set("Mcp-Session-Id", o.ID())
	req.Header.Set("Authorization", "Bearer "+token("v"))
	r, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	if r.StatusCode < 400 {
		t.Fatal("foreign session accepted")
	}
}

func TestOperatorATXApprovalOverMCP(t *testing.T) {
	var sent atomic.Int32
	jet := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if r.URL.Path == "/api/rpc" && strings.Contains(string(body), `"method":"setATXPowerAction"`) {
			if !strings.Contains(string(body), `"action":"reset"`) {
				t.Error("wrong action")
			}
			sent.Add(1)
		}
		io.WriteString(w, `{"result":{}}`)
	}))
	t.Cleanup(jet.Close)
	c := testConsole(t, &testInput{}, false)
	c.Controls.Jet = jetkvm.New(jet.URL, "jk_test")
	s := &Server{Console: c, Log: slog.Default(), AuthToken: `{"accounts":[{"name":"root","role":"admin","token":"aaaaaaaaaaaaaaaaaaaaaaaa"},{"name":"bot","role":"operator","token":"oooooooooooooooooooooooo"}]}`}
	s.MCP = mcpserver.New(t.Context(), c, nil, nil, s.Log)
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	client := mcp.NewClient(&mcp.Implementation{Name: "bot", Version: "1"}, nil)
	cs, err := client.Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: srv.URL + "/mcp", HTTPClient: &http.Client{Transport: accessTransport(strings.Repeat("o", 24))}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	args := map[string]any{"action": "reset"}
	call(t, cs, "atx_action", args, true)
	pending := c.Control.Pending()
	if pending.User != "bot" || sent.Load() != 0 {
		t.Fatal(pending)
	}
	admin := http.Client{Transport: accessTransport(strings.Repeat("a", 24))}
	resp, err := admin.Post(srv.URL+"/api/safety", "application/json", strings.NewReader(`{"action":"approve","id":"`+pending.ID+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 204 || sent.Load() != 0 {
		t.Fatal("approval must not send input")
	}
	if status := call(t, cs, "control_status", nil, false); !strings.Contains(status, `"approved":true`) {
		t.Fatal(status)
	}
	call(t, cs, "atx_action", args, false)
	call(t, cs, "atx_action", args, true)
	if sent.Load() != 1 {
		t.Fatal("expected exactly one action")
	}
}
