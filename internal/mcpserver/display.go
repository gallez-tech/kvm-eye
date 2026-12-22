package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/gallez-tech/kvm-eye/internal/display"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type selectArgs struct {
	Source string `json:"source" jsonschema:"Choose a configured source. Shared until changed or restarted."`
}

type regionWaitArgs struct {
	Region    display.Region `json:"region" jsonschema:"Rectangle in selected display pixels."`
	Timeout   int            `json:"timeout,omitempty" jsonschema:"Seconds to wait (default 30, maximum 300)."`
	Threshold float64        `json:"threshold,omitempty" jsonschema:"Fraction of patches changed inside the region (default 0.025)."`
	StableMS  int            `json:"stable_for_ms,omitempty" jsonschema:"Milliseconds the change must persist."`
}

type historyArgs struct {
	Seconds       int  `json:"seconds,omitempty" jsonschema:"Look back this many seconds. Default all retained frames."`
	MaxFrames     int  `json:"max_frames,omitempty" jsonschema:"Most recent keyframes to return (default 6; maximum 12)."`
	KeyframesOnly bool `json:"keyframes_only,omitempty" jsonschema:"History always stores distinct keyframes."`
}

func displayResult(frames ...display.Frame) *mcp.CallToolResult {
	res := &mcp.CallToolResult{}
	for _, f := range frames {
		data, _ := json.Marshal(f)
		res.Content = append(res.Content, &mcp.TextContent{Text: string(data)})
		if f.Image != nil {
			res.Content = append(res.Content, &mcp.ImageContent{Data: f.Image, MIMEType: "image/jpeg"})
		}
		if f.Other != nil {
			res.Content = append(res.Content, &mcp.ImageContent{Data: f.Other, MIMEType: "image/jpeg"})
		}
	}
	return res
}

func addDisplayTools(s *tools) {
	e := s.console.Eye
	m := e.Display
	if e.HasVideo() {
		addLocal(s, "hdmi_screenshot", "Screenshot of the configured KVM video, in source pixels.", func(ctx context.Context, a hdmiArgs) (*mcp.CallToolResult, error) {
			img, err := e.Screenshot(ctx, a.Region)
			if err != nil {
				return nil, err
			}
			return imageResult(img, "HDMI picture"), nil
		})
	}

	addLocal(s, "display_snapshot", "Selected display and source metadata. A second image shows a differing display. Never act on stale images.", func(ctx context.Context, _ struct{}) (*mcp.CallToolResult, error) {
		f, err := m.Current(ctx)
		if err != nil {
			return nil, err
		}
		if f.Image == nil {
			return nil, errors.New(f.Reason)
		}
		return displayResult(f), nil
	})
	addLocal(s, "display_status", "Selected source, availability, change fraction and stable time without images.", func(ctx context.Context, _ struct{}) (*mcp.CallToolResult, error) {
		f, err := m.Current(ctx)
		if err != nil {
			return nil, err
		}
		data, _ := json.Marshal(f)
		return textResult(string(data)), nil
	})
	selectDescription := "Set the shared display source (" + strings.Join(e.DisplaySources(), ", ") + "). Input routing stays the same."
	addMutation(s, "display_select", selectDescription, func(ctx context.Context, a selectArgs) (*mcp.CallToolResult, error) {
		if err := e.SelectDisplay(a.Source); err != nil {
			return nil, err
		}
		return textResult("display selection: " + a.Source), nil
	})
	addLocal(s, "wait_for_region_change", "Wait for a change inside a required pixel rectangle on the selected display. Ignore any alternate display.", func(ctx context.Context, a regionWaitArgs) (*mcp.CallToolResult, error) {
		f, err := m.Wait(ctx, "region", display.WaitOptions{Region: &a.Region, Timeout: a.Timeout, Threshold: a.Threshold, StableMS: a.StableMS})
		if err != nil {
			return nil, err
		}
		return displayResult(f), nil
	})
	for name, event := range map[string]string{"wait_for_screen_change": "change", "wait_for_stable_screen": "stable", "wait_for_hdmi": "hdmi", "wait_for_black_screen": "black"} {
		if event == "hdmi" && !e.HasVideo() {
			continue
		}
		addLocal(s, name, fmt.Sprintf("Wait for %s on the display monitor. Returns the matching frame. Timeout is in seconds.", event), func(ctx context.Context, a display.WaitOptions) (*mcp.CallToolResult, error) {
			f, err := m.Wait(ctx, event, a)
			if err != nil {
				return nil, err
			}
			return displayResult(f), nil
		})
	}
	addLocal(s, "get_screen_history", "Return retained keyframes oldest first. Enable with -history 2m.", func(ctx context.Context, a historyArgs) (*mcp.CallToolResult, error) {
		if !m.Enabled() {
			return nil, errors.New("history disabled; start with -history 2m")
		}
		if a.Seconds < 0 || a.MaxFrames < 0 || a.MaxFrames > 12 {
			return nil, errors.New("invalid history range")
		}
		if a.MaxFrames == 0 {
			a.MaxFrames = 6
		}
		frames := m.History(a.Seconds, a.MaxFrames)
		if len(frames) == 0 {
			return textResult("no retained frames in range"), nil
		}
		return displayResult(frames...), nil
	})
}
