package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/gallez-tech/kvm-eye/internal/vision"
)

func addCameraTools(s *tools) {
	e := s.console.Eye
	addLocal(s, "webcam_snapshot", "Photo from the webcam. Vision builds can outline the detected screen and YOLO box.", func(ctx context.Context, a webcamArgs) (*mcp.CallToolResult, error) {
		img, err := e.Webcam(a.Overlay == nil || *a.Overlay)
		if err != nil {
			return nil, err
		}
		q, at, pinned, _ := e.Quad()
		if at.IsZero() {
			return imageResult(img, "webcam picture"), nil
		}
		return imageResult(img, fmt.Sprintf("screen found=%v method=%s score=%.2f pinned=%v detected %s ago",
			q.Found, q.Method, q.Score, pinned, time.Since(at).Round(time.Second))), nil
	})

	if !e.HasScreen() {
		return
	}
	addLocal(s, "screen_view", "The built-in screen of the computer as the webcam sees it, straightened to 1280x720. Works when HDMI shows nothing.", func(ctx context.Context, _ struct{}) (*mcp.CallToolResult, error) {
		img, err := e.Screen()
		if err != nil {
			return nil, err
		}
		return imageResult(img, "straightened webcam view of the built-in screen"), nil
	})

	addMutation(s, "detect_screen", "Run the screen detector now (YOLO + OpenCV) on the latest webcam frame and return the corners.", func(ctx context.Context, _ struct{}) (*mcp.CallToolResult, error) {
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

	addMutation(s, "set_screen_corners", "Set the screen corners by hand, in webcam pixels (top-left, top-right, bottom-right, bottom-left). Send no points to go back to automatic detection.", func(ctx context.Context, a cornerArgs) (*mcp.CallToolResult, error) {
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
		if err := e.Pin(p); err != nil {
			return nil, err
		}
		return textResult("corners set"), nil
	})

	if !e.HasVideo() {
		return
	}
	for _, name := range []string{"compare", "display_compare"} {
		addLocal(s, name, "Compare the HDMI output with the built-in screen seen by the webcam. Returns both pictures and a verdict.", func(ctx context.Context, _ struct{}) (*mcp.CallToolResult, error) {
			comparison := e.CompareImages(ctx)
			j, _ := json.MarshalIndent(comparison.Report, "", "  ")
			res := textResult(string(j))
			if img := comparison.HDMI; img != nil {
				res.Content = append(res.Content, &mcp.TextContent{Text: "HDMI:"}, &mcp.ImageContent{Data: img, MIMEType: "image/jpeg"})
			}
			if img := comparison.Screen; img != nil {
				res.Content = append(res.Content, &mcp.TextContent{Text: "Webcam (built-in screen):"}, &mcp.ImageContent{Data: img, MIMEType: "image/jpeg"})
			}
			return res, nil
		})
	}
}
