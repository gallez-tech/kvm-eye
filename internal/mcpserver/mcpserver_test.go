package mcpserver

import (
	"testing"

	"github.com/gallez-tech/kvm-eye/internal/activity"
	"github.com/gallez-tech/kvm-eye/internal/console"
	"github.com/gallez-tech/kvm-eye/internal/eye"
	"github.com/gallez-tech/kvm-eye/internal/media"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestLocalTools(t *testing.T) {
	ctx := t.Context()
	e := eye.New(nil, nil, eye.Options{}, nil)
	go e.Run(ctx)
	log := activity.New(10, 1)
	s := New(ctx, &console.Console{Eye: e}, new(media.Manager), log, nil)
	a, b := mcp.NewInMemoryTransports()
	ss, err := s.Connect(ctx, a, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	cs, err := client.Connect(ctx, b, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	list, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, tool := range list.Tools {
		names[tool.Name] = true
	}
	for _, name := range []string{"acquire_control", "release_control", "control_status", "read_screen_text", "find_text", "wait_for_text", "wait_for_region_change", "display_snapshot", "media_list"} {
		if !names[name] {
			t.Errorf("missing tool %s", name)
		}
	}
	if names["press_and_wait"] || names["click_and_wait"] {
		t.Fatal("advertised absent controller")
	}
	for _, pin := range []bool{true, false} {
		args := map[string]any{}
		if pin {
			args["points"] = [][]float64{{0, 0}, {10, 0}, {10, 10}, {0, 10}}
		}
		res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "set_screen_corners", Arguments: args})
		if err != nil || res.IsError {
			t.Fatal(res, err)
		}
		if _, _, p, _ := e.Quad(); p != pin {
			t.Fatal("wrong pin state")
		}
	}
	if len(log.Recent(10)) != 2 {
		t.Fatal("activity missing")
	}
	for _, name := range []string{"display_select", "display_status", "get_screen_history"} {
		args := map[string]any{}
		if name == "display_select" {
			args["source"] = "auto"
		}
		r, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil || r.IsError != (name == "get_screen_history") {
			t.Fatal(name, r, err)
		}
	}
}
