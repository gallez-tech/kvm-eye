// Package kvm composes optional control capabilities independently of video.
package kvm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gallez-tech/kvm-eye/internal/jetkvm"
)

type Input interface {
	Send(context.Context, string, map[string]any) (string, error)
}

// Controls keeps device-specific administration separate from input.
// A replacement image need not use the controller's pointer coordinates.
type Controls struct {
	Jet     *jetkvm.Client
	Input   Input
	Pointer bool
}

func IsPointer(tool string) bool {
	switch tool {
	case "click", "double_click", "move_mouse", "scroll", "drag":
		return true
	}
	return false
}

func IsInput(tool string) bool {
	switch tool {
	case "keypress", "type_text", "press_key", "paste_text", "power":
		return true
	}
	return IsPointer(tool)
}

func (c Controls) Send(ctx context.Context, tool string, args map[string]any) (string, error) {
	if c.Input == nil {
		return "", errors.New("no input controller")
	}
	if !IsInput(tool) {
		return "", errors.New("unknown input tool")
	}
	if IsPointer(tool) && !c.Pointer {
		return "", errors.New("input coordinates do not match the selected video")
	}
	return c.Input.Send(ctx, tool, args)
}

type JetInput struct{ Client *jetkvm.Client }

func (j JetInput) Send(ctx context.Context, tool string, args map[string]any) (string, error) {
	if tool == "keypress" {
		_, err := j.Client.Call(ctx, "keypressReport", args)
		return "", err
	}
	result, err := j.Client.MCPCall(ctx, tool, args)
	if err != nil {
		return "", err
	}
	var text []string
	for _, c := range result.Content {
		if c.Type == "text" {
			text = append(text, c.Text)
		}
	}
	msg := strings.Join(text, "\n")
	if result.IsError {
		return "", fmt.Errorf("JetKVM input failed: %s", msg)
	}
	return msg, nil
}

// HTTPInput sends the kvm-eye /api/input contract to a compatible controller.
type HTTPInput struct {
	base, token string
	client      *http.Client
}

func NewHTTPInput(base, token string) (*HTTPInput, error) {
	u, err := url.Parse(base)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, errors.New("expected an HTTP(S) input base URL")
	}
	return &HTTPInput{strings.TrimRight(base, "/"), strings.TrimSpace(token), &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}

// Probe checks HTTP reachability without posting input. A controller can
// legitimately expose POST /<tool> only, so a missing OPTIONS route cannot
// prove whether a specific command or credential will work.
func (c *HTTPInput) Probe(ctx context.Context) string {
	req, err := http.NewRequestWithContext(ctx, http.MethodOptions, c.base, nil)
	if err != nil {
		return "unavailable"
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return "unavailable"
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		return "unauthorized"
	case http.StatusMethodNotAllowed, http.StatusNotFound, http.StatusNotImplemented:
		return "reachable"
	}
	if resp.StatusCode/100 == 2 {
		return "reachable"
	}
	return "unavailable"
}

func (c *HTTPInput) Send(ctx context.Context, tool string, args map[string]any) (string, error) {
	b, err := json.Marshal(args)
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", c.base+"/"+url.PathEscape(tool), bytes.NewReader(b))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 65536))
	if err != nil {
		return "", err
	}
	if resp.StatusCode/100 != 2 {
		return "", fmt.Errorf("input HTTP %d: %.512s", resp.StatusCode, data)
	}
	return strings.TrimSpace(string(data)), nil
}
