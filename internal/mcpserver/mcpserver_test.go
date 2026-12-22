package mcpserver

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/gallez-tech/kvm-eye/internal/activity"
	"github.com/gallez-tech/kvm-eye/internal/console"
	"github.com/gallez-tech/kvm-eye/internal/eye"
	"github.com/gallez-tech/kvm-eye/internal/media"
	"github.com/gallez-tech/kvm-eye/internal/vision"
	"github.com/gallez-tech/kvm-eye/internal/webcam"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func connectTools(t *testing.T, e *eye.Eye) (*mcp.ClientSession, *activity.Log, map[string]bool) {
	t.Helper()
	ctx := t.Context()
	go e.Run(ctx)
	log := activity.New(10, 1)
	s := New(ctx, &console.Console{Eye: e}, new(media.Manager), log, nil)
	a, b := mcp.NewInMemoryTransports()
	ss, err := s.Connect(ctx, a, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ss.Close() })
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	cs, err := client.Connect(ctx, b, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	list, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, tool := range list.Tools {
		names[tool.Name] = true
	}
	return cs, log, names
}

func TestLocalTools(t *testing.T) {
	ctx := t.Context()
	cam := webcam.New(webcam.Config{Device: "http://camera.invalid"}, nil)
	e := eye.New(cam, nil, eye.Options{}, nil)
	cs, log, names := connectTools(t, e)
	if !names["webcam_snapshot"] || names["compare"] || names["display_compare"] || names["hdmi_screenshot"] || names["wait_for_hdmi"] {
		t.Fatal("camera-only tools", names)
	}
	for _, name := range []string{"screen_view", "detect_screen", "set_screen_corners"} {
		if names[name] != vision.Available {
			t.Errorf("%s availability inconsistent with vision build", name)
		}
	}
	for _, name := range []string{"acquire_control", "release_control", "control_status", "read_screen_text", "find_text", "wait_for_text", "wait_for_region_change", "display_snapshot", "media_list"} {
		if !names[name] {
			t.Errorf("missing tool %s", name)
		}
	}
	if names["press_and_wait"] || names["click_and_wait"] {
		t.Fatal("advertised absent controller")
	}
	if vision.Available {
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

type stillVideo []byte

func (v stillVideo) Screenshot(context.Context, string) ([]byte, error) { return v, nil }

func TestKVMOnlyTools(t *testing.T) {
	frame, err := os.ReadFile("../ocr/testdata/boot.jpg")
	if err != nil {
		t.Fatal(err)
	}
	e := eye.New(nil, stillVideo(frame), eye.Options{}, nil)
	cs, _, names := connectTools(t, e)
	for _, name := range []string{"webcam_snapshot", "screen_view", "compare", "display_compare", "detect_screen", "set_screen_corners"} {
		if names[name] {
			t.Errorf("advertised %s without a webcam", name)
		}
	}
	for _, name := range []string{"hdmi_screenshot", "display_snapshot", "wait_for_hdmi", "read_screen_text", "wait_for_region_change"} {
		if !names[name] {
			t.Errorf("missing %s without a webcam", name)
		}
	}
	if strings.Contains(cs.InitializeResult().Instructions, "screen_view") {
		t.Fatal("server instructions suggest an unavailable camera")
	}
	for _, source := range []string{"hdmi", "screen", "webcam"} {
		r, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "display_select", Arguments: map[string]any{"source": source}})
		if err != nil || r.IsError != (source != "hdmi") {
			t.Fatal(source, r, err)
		}
	}
	r, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "display_snapshot", Arguments: map[string]any{}})
	if err != nil || r.IsError || len(r.Content) != 2 || !strings.Contains(r.Content[0].(*mcp.TextContent).Text, `"source":"hdmi"`) {
		t.Fatal("camera selection should leave KVM video active", r, err)
	}
}

func TestCombinedAndNoVideoTools(t *testing.T) {
	cam := webcam.New(webcam.Config{Device: "http://camera.invalid"}, nil)
	_, _, both := connectTools(t, eye.New(cam, stillVideo{}, eye.Options{}, nil))
	if !both["hdmi_screenshot"] || !both["webcam_snapshot"] || both["compare"] != vision.Available || both["display_compare"] != vision.Available {
		t.Fatal("combined video tools", both)
	}
	_, _, none := connectTools(t, eye.New(nil, nil, eye.Options{}, nil))
	if none["display_snapshot"] || none["read_screen_text"] || none["webcam_snapshot"] || !none["connection_diagnostics"] {
		t.Fatal("unexpected tools without video", none)
	}
}
