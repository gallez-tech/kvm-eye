package mcpserver

import (
	"testing"

	"github.com/gallez-tech/kvm-eye/internal/activity"
	"github.com/gallez-tech/kvm-eye/internal/eye"
	"github.com/gallez-tech/kvm-eye/internal/kvm"
	"github.com/gallez-tech/kvm-eye/internal/media"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestLocalTools(t *testing.T) {
	ctx := t.Context()
	e := eye.New(nil, nil, eye.Options{}, nil)
	go e.Run(ctx)
	log := activity.New(10, 1)
	s := New(ctx, e, kvm.Controls{}, new(media.Manager), log, nil)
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
	if err != nil || len(list.Tools) != 19 {
		t.Fatal(list, err)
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
