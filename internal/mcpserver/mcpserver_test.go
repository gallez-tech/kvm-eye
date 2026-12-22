package mcpserver

import (
	"github.com/gallez-tech/kvm-eye/internal/kvm"
	"testing"

	"github.com/gallez-tech/kvm-eye/internal/activity"
	"github.com/gallez-tech/kvm-eye/internal/eye"
	"github.com/gallez-tech/kvm-eye/internal/media"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestLocalTools(t *testing.T) {
	ctx := t.Context()
	e := new(eye.Eye)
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
	if err != nil || len(list.Tools) != 10 {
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
}
