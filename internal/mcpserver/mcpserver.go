// Package mcpserver exposes kvm-eye to AI agents over MCP: the webcam and
// the straightened built-in screen, the HDMI versus webcam comparison,
// virtual media, any JetKVM method, and every tool of the JetKVM MCP server
// (relayed with the prefix "kvm_").
package mcpserver

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/gallez-tech/kvm-eye/internal/activity"
	"github.com/gallez-tech/kvm-eye/internal/eye"
	"github.com/gallez-tech/kvm-eye/internal/jetkvm"
	"github.com/gallez-tech/kvm-eye/internal/media"
	"github.com/gallez-tech/kvm-eye/internal/vision"
)

// Version is set by main.
var Version = "dev"

// New builds the MCP server. JetKVM tools are listed once at start; when the
// JetKVM is unreachable they are left out.
func New(ctx context.Context, e *eye.Eye, m *media.Manager, act *activity.Log, log *slog.Logger) *mcp.Server {
	s := mcp.NewServer(&mcp.Implementation{Name: "kvm-eye", Version: Version}, &mcp.ServerOptions{
		Instructions: "kvm-eye sees a computer through a JetKVM (HDMI capture, keyboard, mouse, virtual media) " +
			"and a webcam pointed at its built-in screen. Use hdmi_screenshot first; when it reports no HDMI " +
			"picture (firmware, boot menu, installer on the built-in panel), use screen_view. compare tells which " +
			"one to trust. kvm_* tools are the tools of the JetKVM itself; their coordinates are HDMI pixels.",
	})
	add := func(name, desc string, schema map[string]any, h func(context.Context, json.RawMessage) (*mcp.CallToolResult, error)) {
		if schema == nil {
			schema = map[string]any{"type": "object", "properties": map[string]any{}}
		}
		s.AddTool(&mcp.Tool{Name: name, Description: desc, InputSchema: schema},
			record(act, name, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
				var args json.RawMessage
				if req.Params != nil {
					args = req.Params.Arguments
				}
				res, err := h(ctx, args)
				if err != nil {
					return errResult(err), nil
				}
				return res, nil
			}))
	}
	obj := func(props map[string]any, required ...string) map[string]any {
		m := map[string]any{"type": "object", "properties": props}
		if len(required) > 0 {
			m["required"] = required
		}
		return m
	}
	str := func(d string) map[string]any { return map[string]any{"type": "string", "description": d} }
	boolean := func(d string) map[string]any { return map[string]any{"type": "boolean", "description": d} }

	add("webcam_snapshot", "Photo from the webcam. With overlay, the detected screen is outlined in green and the YOLO box in orange.",
		obj(map[string]any{"overlay": boolean("Draw the detection (default true).")}),
		func(ctx context.Context, raw json.RawMessage) (*mcp.CallToolResult, error) {
			var a struct {
				Overlay *bool `json:"overlay"`
			}
			_ = json.Unmarshal(raw, &a)
			img, err := e.Webcam(a.Overlay == nil || *a.Overlay)
			if err != nil {
				return nil, err
			}
			q, at, pinned, _ := e.Quad()
			return imageResult(img, fmt.Sprintf("screen found=%v method=%s score=%.2f pinned=%v detected %s ago",
				q.Found, q.Method, q.Score, pinned, time.Since(at).Round(time.Second))), nil
		})

	add("screen_view", "The built-in screen of the computer as the webcam sees it, straightened to 1280x720. Works when HDMI shows nothing.",
		nil, func(ctx context.Context, _ json.RawMessage) (*mcp.CallToolResult, error) {
			img, err := e.Screen()
			if err != nil {
				return nil, err
			}
			return imageResult(img, "straightened webcam view of the built-in screen"), nil
		})

	add("hdmi_screenshot", "Screenshot of the HDMI output from the JetKVM (max 1280x720). Fails when the computer sends no HDMI picture.",
		obj(map[string]any{"region": str("Optional x,y,width,height in screenshot pixels, to read small text.")}),
		func(ctx context.Context, raw json.RawMessage) (*mcp.CallToolResult, error) {
			var a struct {
				Region string `json:"region"`
			}
			_ = json.Unmarshal(raw, &a)
			if e.KVM == nil {
				return nil, fmt.Errorf("no JetKVM configured")
			}
			var img []byte
			var err error
			if a.Region != "" {
				img, err = e.KVM.Screenshot(ctx, a.Region)
			} else {
				img, err = e.HDMI(ctx)
			}
			if err != nil {
				return nil, err
			}
			return imageResult(img, "HDMI picture"), nil
		})

	add("compare", "Compare the HDMI output with the built-in screen seen by the webcam. Returns both pictures and a verdict.",
		nil, func(ctx context.Context, _ json.RawMessage) (*mcp.CallToolResult, error) {
			c := e.Compare(ctx)
			j, _ := json.MarshalIndent(c, "", "  ")
			res := &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(j)}}}
			if c.HDMISignal {
				if img, err := e.HDMI(ctx); err == nil {
					res.Content = append(res.Content, &mcp.TextContent{Text: "HDMI:"}, &mcp.ImageContent{Data: img, MIMEType: "image/jpeg"})
				}
			}
			if c.ScreenFound {
				if img, err := e.Screen(); err == nil {
					res.Content = append(res.Content, &mcp.TextContent{Text: "Webcam (built-in screen):"}, &mcp.ImageContent{Data: img, MIMEType: "image/jpeg"})
				}
			}
			return res, nil
		})

	add("detect_screen", "Run the screen detector now (YOLO + OpenCV) on the latest webcam frame and return the corners.",
		nil, func(ctx context.Context, _ json.RawMessage) (*mcp.CallToolResult, error) {
			q, err := e.Detect()
			if err != nil {
				return nil, err
			}
			j, _ := json.MarshalIndent(q, "", "  ")
			img, _ := e.Webcam(true)
			res := &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(j)}}}
			if img != nil {
				res.Content = append(res.Content, &mcp.ImageContent{Data: img, MIMEType: "image/jpeg"})
			}
			return res, nil
		})

	add("set_screen_corners", "Set the screen corners by hand, in webcam pixels (top-left, top-right, bottom-right, bottom-left). Send no points to go back to automatic detection.",
		obj(map[string]any{"points": map[string]any{"type": "array", "items": map[string]any{"type": "array", "items": map[string]any{"type": "number"}}, "description": "[[x,y] x 4]"}}),
		func(ctx context.Context, raw json.RawMessage) (*mcp.CallToolResult, error) {
			var a struct {
				Points [][]float64 `json:"points"`
			}
			if err := json.Unmarshal(raw, &a); err != nil {
				return nil, err
			}
			if len(a.Points) == 0 {
				e.Unpin()
				return textResult("automatic detection on"), nil
			}
			if len(a.Points) != 4 {
				return nil, fmt.Errorf("need 4 points")
			}
			var p [4]vision.Point
			for i, xy := range a.Points {
				if len(xy) != 2 {
					return nil, fmt.Errorf("point %d needs x and y", i)
				}
				p[i] = vision.Point{X: xy[0], Y: xy[1]}
			}
			e.Pin(p)
			return textResult("corners set"), nil
		})

	add("jetkvm_rpc", "Call any JSON-RPC method of the JetKVM web UI (see the JetKVM API.md method tables), e.g. getVideoState, getUsbDevices, setATXPowerAction.",
		obj(map[string]any{"method": str("Method name."), "params": map[string]any{"type": "object", "description": "Named parameters."}}, "method"),
		func(ctx context.Context, raw json.RawMessage) (*mcp.CallToolResult, error) {
			var a struct {
				Method string         `json:"method"`
				Params map[string]any `json:"params"`
			}
			if err := json.Unmarshal(raw, &a); err != nil {
				return nil, err
			}
			if e.KVM == nil {
				return nil, fmt.Errorf("no JetKVM configured")
			}
			var params any
			if len(a.Params) > 0 {
				params = a.Params
			}
			r, err := e.KVM.Call(ctx, a.Method, params)
			if err != nil {
				return nil, err
			}
			if len(r) == 0 {
				r = []byte("null")
			}
			return textResult(string(r)), nil
		})

	if m != nil {
		add("media_list", "List the disk images stored on the JetKVM and the mounted one.", nil,
			func(ctx context.Context, _ json.RawMessage) (*mcp.CallToolResult, error) {
				st, err := m.Status(ctx)
				if err != nil {
					return nil, err
				}
				j, _ := json.MarshalIndent(st, "", "  ")
				return textResult(string(j)), nil
			})
		add("media_upload", "Upload a local ISO or IMG file (on the kvm-eye host) to the JetKVM storage. Resumes an interrupted upload.",
			obj(map[string]any{"path": str("Absolute path on the kvm-eye host."), "name": str("Name on the JetKVM (default: file name).")}, "path"),
			func(ctx context.Context, raw json.RawMessage) (*mcp.CallToolResult, error) {
				var a struct{ Path, Name string }
				if err := json.Unmarshal(raw, &a); err != nil {
					return nil, err
				}
				if a.Name == "" {
					a.Name = filepath.Base(a.Path)
				}
				if _, err := os.Stat(a.Path); err != nil {
					return nil, err
				}
				if err := m.UploadFile(ctx, a.Path, a.Name); err != nil {
					return nil, err
				}
				return textResult("uploaded " + a.Name), nil
			})
		add("media_mount", "Mount a stored image (CDROM or Disk). Turns on the USB mass storage function when it is off and remembers to restore it at unmount.",
			obj(map[string]any{"filename": str("Stored image name."), "url": str("Or an http(s) URL of an image."), "mode": str("CDROM (default) or Disk.")}),
			func(ctx context.Context, raw json.RawMessage) (*mcp.CallToolResult, error) {
				var a struct{ Filename, URL, Mode string }
				if err := json.Unmarshal(raw, &a); err != nil {
					return nil, err
				}
				if err := m.Mount(ctx, a.Filename, a.URL, a.Mode); err != nil {
					return nil, err
				}
				return textResult("mounted"), nil
			})
		add("media_unmount", "Unmount the virtual media and restore the USB functions changed by media_mount.", nil,
			func(ctx context.Context, _ json.RawMessage) (*mcp.CallToolResult, error) {
				if err := m.Unmount(ctx); err != nil {
					return nil, err
				}
				return textResult("unmounted"), nil
			})
	}

	// Relay the JetKVM MCP tools.
	if e.KVM != nil {
		lctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		tools, err := e.KVM.MCPTools(lctx)
		cancel()
		if err != nil {
			log.Warn("JetKVM MCP tools not relayed", "err", err)
		}
		for _, t := range tools {
			name := t.Name
			var schema any = map[string]any{"type": "object"}
			if len(t.InputSchema) > 0 {
				var sc map[string]any
				if json.Unmarshal(t.InputSchema, &sc) == nil {
					schema = sc
				}
			}
			s.AddTool(&mcp.Tool{Name: "kvm_" + name, Description: "[JetKVM] " + t.Description, InputSchema: schema},
				record(act, "kvm_"+name, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
					var args any = map[string]any{}
					if req.Params != nil && len(req.Params.Arguments) > 0 {
						_ = json.Unmarshal(req.Params.Arguments, &args)
					}
					r, err := e.KVM.MCPCall(ctx, name, args)
					if err != nil {
						return errResult(err), nil
					}
					return convert(r), nil
				}))
		}
	}
	return s
}

func convert(r *jetkvm.MCPResult) *mcp.CallToolResult {
	out := &mcp.CallToolResult{IsError: r.IsError}
	for _, c := range r.Content {
		switch c.Type {
		case "image":
			if b, err := base64.StdEncoding.DecodeString(c.Data); err == nil {
				out.Content = append(out.Content, &mcp.ImageContent{Data: b, MIMEType: c.MIMEType})
			}
		default:
			out.Content = append(out.Content, &mcp.TextContent{Text: c.Text})
		}
	}
	if len(out.Content) == 0 {
		out.Content = []mcp.Content{&mcp.TextContent{Text: "ok"}}
	}
	return out
}

// record logs each tool call (name, arguments, first text, first picture)
// in the activity log, so a person can follow the agent live.
func record(act *activity.Log, name string, h mcp.ToolHandler) mcp.ToolHandler {
	if act == nil {
		return h
	}
	return func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		start := time.Now()
		res, err := h(ctx, req)
		ev := activity.Event{Source: "mcp", Tool: name, Duration: float64(time.Since(start).Microseconds()) / 1000}
		if req.Params != nil {
			ev.Args = req.Params.Arguments
		}
		if req.Session != nil {
			if ip := req.Session.InitializeParams(); ip != nil && ip.ClientInfo != nil {
				ev.Client = ip.ClientInfo.Name
			}
		}
		var img []byte
		if err != nil {
			ev.Error, ev.Result = true, err.Error()
		} else if res != nil {
			ev.Error = res.IsError
			for _, c := range res.Content {
				switch v := c.(type) {
				case *mcp.TextContent:
					if ev.Result == "" {
						ev.Result = v.Text
					}
				case *mcp.ImageContent:
					if img == nil {
						img = v.Data
					}
				}
			}
		}
		act.Add(ev, img)
		return res, err
	}
}

func textResult(t string) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: t}}}
}

func imageResult(img []byte, caption string) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{
		&mcp.TextContent{Text: caption},
		&mcp.ImageContent{Data: img, MIMEType: "image/jpeg"},
	}}
}

func errResult(err error) *mcp.CallToolResult {
	return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: err.Error()}}}
}
