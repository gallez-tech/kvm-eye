package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"regexp"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/gallez-tech/kvm-eye/internal/jetkvm"
	"github.com/gallez-tech/kvm-eye/internal/kvm"
)

// Only discovery is retried. Never replay a failed or unconfirmed input.
// The SDK notifies connected clients when a tool is added, changed or removed.
func (s *tools) discover(ctx context.Context, log *slog.Logger, ready chan struct{}, retry, refresh time.Duration) {
	var previous map[string]jetkvm.MCPTool
	var offline bool
	backoff := retry
	for ctx.Err() == nil {
		call, cancel := context.WithTimeout(ctx, 5*time.Second)
		list, err := s.console.Controls.Jet.MCPTools(call)
		cancel()
		if ctx.Err() != nil {
			return
		}
		delay := refresh
		if err != nil {
			if !offline && log != nil {
				log.Warn("JetKVM tool discovery failed, retrying")
			}
			offline = true
			delay, backoff = backoff, min(backoff*2, 15*time.Second)
			list = nil
		} else {
			if offline && log != nil {
				log.Info("JetKVM tool discovery restored")
			}
			offline, backoff = false, retry
		}
		previous = s.reconcile(previous, list)
		if ready != nil {
			close(ready)
			ready = nil
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
	}
}

var relayName = regexp.MustCompile(`^[a-zA-Z0-9._-]{1,124}$`)

func (s *tools) reconcile(previous map[string]jetkvm.MCPTool, list []jetkvm.MCPTool) map[string]jetkvm.MCPTool {
	controls := s.console.Controls
	_, native := controls.Input.(kvm.JetInput)
	next := make(map[string]jetkvm.MCPTool)
	for _, t := range list {
		name := t.Name
		if !relayName.MatchString(name) || name == "input" || !native && kvm.IsInput(name) || !controls.Pointer && kvm.IsPointer(name) {
			continue
		}
		if _, ok := next[name]; ok {
			continue
		}
		next[name] = t
		if old, ok := previous[name]; ok && old.Description == t.Description && bytes.Equal(old.InputSchema, t.InputSchema) {
			continue
		}
		var schema map[string]any
		if json.Unmarshal(t.InputSchema, &schema) != nil || schema["type"] != "object" {
			schema = map[string]any{"type": "object"}
		}
		s.AddTool(&mcp.Tool{Name: "kvm_" + name, Description: "[JetKVM] " + t.Description, InputSchema: schema},
			s.record("kvm_"+name, true, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
				var args any = map[string]any{}
				if req.Params != nil && len(req.Params.Arguments) > 0 {
					if err := json.Unmarshal(req.Params.Arguments, &args); err != nil {
						return errResult(err), nil
					}
				}
				r, err := controls.Jet.MCPCall(ctx, name, args)
				if err != nil {
					return errResult(err), nil
				}
				return convert(r), nil
			}))
	}
	var removed []string
	for name := range previous {
		if _, ok := next[name]; !ok {
			removed = append(removed, "kvm_"+name)
		}
	}
	if len(removed) > 0 {
		s.RemoveTools(removed...)
	}
	return next
}
