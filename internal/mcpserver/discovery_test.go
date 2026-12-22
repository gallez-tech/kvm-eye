package mcpserver

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/gallez-tech/kvm-eye/internal/console"
	"github.com/gallez-tech/kvm-eye/internal/jetkvm"
	"github.com/gallez-tech/kvm-eye/internal/kvm"
)

func TestRediscoverJetKVM(t *testing.T) {
	var mode, calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct{ Method string }
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			return
		}
		if request.Method != "tools/list" {
			calls.Add(1)
			http.Error(w, "unconfirmed", 503)
			return
		}
		switch mode.Load() {
		case 0:
			http.Error(w, "rebooting", 503)
		case 1:
			io.WriteString(w, `{"result":{"tools":[{"name":"video_state","inputSchema":null},{"name":"click"},{"name":"double_click"},{"name":"input"},{"name":"bad name"}]}}`)
		case 2:
			io.WriteString(w, `{"result":{"tools":[{"name":"power_state","inputSchema":{"type":"string"}}]}}`)
		}
	}))
	defer upstream.Close()
	jet := jetkvm.New(upstream.URL, "")
	c := &console.Console{Controls: kvm.Controls{Jet: jet, Input: kvm.JetInput{Client: jet}}}
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	srv := mcp.NewServer(&mcp.Implementation{Name: "discovery", Version: "test"}, &mcp.ServerOptions{Capabilities: &mcp.ServerCapabilities{Tools: &mcp.ToolCapabilities{ListChanged: true}}})
	s := &tools{Server: srv, console: c}
	first, done := make(chan struct{}), make(chan struct{})
	go func() { defer close(done); s.discover(ctx, nil, first, 30*time.Millisecond, 40*time.Millisecond) }()
	defer func() { cancel(); <-done }()
	select {
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	case <-first:
	}
	a, b := mcp.NewInMemoryTransports()
	ss, err := srv.Connect(ctx, a, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()
	var changes atomic.Int32
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "test"}, &mcp.ClientOptions{
		ToolListChangedHandler: func(context.Context, *mcp.ToolListChangedRequest) { changes.Add(1) },
	})
	cs, err := client.Connect(ctx, b, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	expect := func(want string) {
		t.Helper()
		for {
			result, err := cs.ListTools(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			if want == "" && len(result.Tools) == 0 || len(result.Tools) == 1 && result.Tools[0].Name == want {
				return
			}
			select {
			case <-ctx.Done():
				t.Fatal("did not discover", want)
			case <-time.After(10 * time.Millisecond):
			}
		}
	}
	expect("")
	mode.Store(1)
	expect("kvm_video_state")
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "kvm_video_state", Arguments: map[string]any{}})
	if err != nil || !res.IsError {
		t.Fatal("expected an unconfirmed call", res, err)
	}
	mode.Store(0)
	expect("")
	mode.Store(2)
	expect("kvm_power_state")
	if calls.Load() != 1 {
		t.Fatal("tool call replayed", calls.Load())
	}
	for changes.Load() == 0 {
		select {
		case <-ctx.Done():
			t.Fatal("missing tool list notification")
		case <-time.After(10 * time.Millisecond):
		}
	}
}
