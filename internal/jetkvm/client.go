// Package jetkvm is a client for the HTTP API of a JetKVM (firmware 0.5.13
// and later): JSON-RPC methods (/api/rpc), screenshots (/api/screenshot),
// the built-in MCP server (/api/mcp) and image uploads (/storage/upload).
//
// See https://github.com/jetkvm/kvm/blob/dev/API.md. A token is created in the
// web UI: Settings > Access > Agents and API.
package jetkvm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"time"
)

// ErrNoSignal is returned by Screenshot when the computer sends no picture.
var ErrNoSignal = errors.New("jetkvm: no HDMI picture")

// Client talks to one JetKVM.
type Client struct {
	BaseURL string // e.g. http://192.168.1.50
	Token   string // jk_...
	HTTP    *http.Client
	id      atomic.Int64
}

// New returns a client. baseURL may omit the scheme.
func New(baseURL, token string) *Client {
	if !strings.Contains(baseURL, "://") {
		baseURL = "http://" + baseURL
	}
	return &Client{
		BaseURL: strings.TrimRight(baseURL, "/"),
		Token:   strings.TrimSpace(token),
		HTTP:    &http.Client{Timeout: 60 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
	}
}

// RPCError is a JSON-RPC error from the JetKVM.
type RPCError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *RPCError) Error() string {
	if len(e.Data) > 0 {
		return fmt.Sprintf("jetkvm rpc %d: %s (%s)", e.Code, e.Message, string(e.Data))
	}
	return fmt.Sprintf("jetkvm rpc %d: %s", e.Code, e.Message)
}

// Forbidden identifies a JetKVM role restriction, distinct from an invalid token.
func Forbidden(err error) bool {
	var rpc *RPCError
	return errors.As(err, &rpc) && rpc.Code == -32002
}

// Busy reports whether a person has priority on the input (-32005).
func (e *RPCError) Busy() bool { return e.Code == -32005 }

func (c *Client) do(ctx context.Context, method, path string, body io.Reader, ctype string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, body)
	if err != nil {
		return nil, err
	}
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	return c.HTTP.Do(req)
}

// Call runs one JSON-RPC method. params is nil or a struct/map with named
// parameters. The raw result is returned.
func (c *Client) Call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	return c.rpc(ctx, "/api/rpc", method, params)
}

func (c *Client) rpc(ctx context.Context, path, method string, params any) (json.RawMessage, error) {
	req := map[string]any{"jsonrpc": "2.0", "id": c.id.Add(1), "method": method}
	if params != nil {
		req["params"] = params
	}
	b, err := json.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("encode %s: %w", method, err)
	}
	resp, err := c.do(ctx, http.MethodPost, path, bytes.NewReader(b), "application/json")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var r struct {
		Result json.RawMessage `json:"result"`
		Error  *RPCError       `json:"error"`
	}
	const limit = 32 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", method, err)
	}
	if len(data) > limit {
		return nil, fmt.Errorf("%s: response exceeds %d bytes", method, limit)
	}
	decodeErr := json.Unmarshal(data, &r)
	if decodeErr == nil && r.Error != nil {
		return nil, r.Error
	}
	if resp.StatusCode/100 != 2 {
		return nil, fmt.Errorf("jetkvm %s: HTTP %d: %.512s", method, resp.StatusCode, data)
	}
	if decodeErr != nil {
		return nil, fmt.Errorf("decode %s: %w", method, decodeErr)
	}
	if len(r.Result) == 0 {
		return nil, fmt.Errorf("jetkvm %s: missing result", method)
	}
	return r.Result, nil
}

// CallInto runs a method and decodes the result into out.
func (c *Client) CallInto(ctx context.Context, method string, params, out any) error {
	raw, err := c.Call(ctx, method, params)
	if err != nil {
		return err
	}
	if out == nil || len(raw) == 0 {
		return nil
	}
	return json.Unmarshal(raw, out)
}

// Screenshot returns the HDMI picture as JPEG (at most 1280x720). region is
// "" or "x,y,w,h" in screenshot pixels.
func (c *Client) Screenshot(ctx context.Context, region string) ([]byte, error) {
	p := "/api/screenshot"
	if region != "" {
		p += "?region=" + url.QueryEscape(region)
	}
	resp, err := c.do(ctx, http.MethodGet, p, nil, "")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return nil, err
	}
	switch {
	case resp.StatusCode == http.StatusOK:
		return data, nil
	case resp.StatusCode == http.StatusServiceUnavailable:
		return nil, fmt.Errorf("%w: %s", ErrNoSignal, apiMessage(data))
	default:
		return nil, fmt.Errorf("jetkvm screenshot: HTTP %d: %s", resp.StatusCode, apiMessage(data))
	}
}

func apiMessage(data []byte) string {
	var r struct {
		Error *RPCError `json:"error"`
	}
	if json.Unmarshal(data, &r) == nil && r.Error != nil {
		return r.Error.Message
	}
	return strings.TrimSpace(string(data))
}

// MCPTool is a tool of the JetKVM MCP server.
type MCPTool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"`
}

// MCPContent is one item of an MCP tool result.
type MCPContent struct {
	Type     string `json:"type"`
	Text     string `json:"text,omitempty"`
	Data     string `json:"data,omitempty"` // base64
	MIMEType string `json:"mimeType,omitempty"`
}

// MCPResult is the result of an MCP tool call.
type MCPResult struct {
	Content []MCPContent `json:"content"`
	IsError bool         `json:"isError"`
}

func (c *Client) mcp(ctx context.Context, method string, params any, out any) error {
	raw, err := c.rpc(ctx, "/api/mcp", method, params)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, out)
}

// MCPTools lists the tools of the JetKVM MCP server for this token.
func (c *Client) MCPTools(ctx context.Context) ([]MCPTool, error) {
	var r struct {
		Tools []MCPTool `json:"tools"`
	}
	if err := c.mcp(ctx, "tools/list", map[string]any{}, &r); err != nil {
		return nil, err
	}
	return r.Tools, nil
}

// MCPCall calls a tool of the JetKVM MCP server (type_text, press_key, click…).
func (c *Client) MCPCall(ctx context.Context, tool string, args any) (*MCPResult, error) {
	if args == nil {
		args = map[string]any{}
	}
	var r MCPResult
	if err := c.mcp(ctx, "tools/call", map[string]any{"name": tool, "arguments": args}, &r); err != nil {
		return nil, err
	}
	return &r, nil
}

// StorageFile is an image stored on the JetKVM.
type StorageFile struct {
	Filename  string    `json:"filename"`
	Size      int64     `json:"size"`
	CreatedAt time.Time `json:"createdAt"`
}

// ListImages lists the images stored on the JetKVM.
func (c *Client) ListImages(ctx context.Context) ([]StorageFile, error) {
	var r struct {
		Files []StorageFile `json:"files"`
	}
	err := c.CallInto(ctx, "listStorageFiles", nil, &r)
	return r.Files, err
}

// Upload stores an image on the JetKVM (Admin token). An interrupted upload
// of the same name resumes where it stopped. progress may be nil.
func (c *Client) Upload(ctx context.Context, filename string, src io.ReaderAt, size int64, progress func(done, total int64)) error {
	var start struct {
		AlreadyUploadedBytes int64  `json:"alreadyUploadedBytes"`
		DataChannel          string `json:"dataChannel"`
	}
	if err := c.CallInto(ctx, "startStorageFileUpload", map[string]any{"filename": filename, "size": size}, &start); err != nil {
		return err
	}
	off := start.AlreadyUploadedBytes
	if off < 0 || off > size || start.DataChannel == "" {
		return fmt.Errorf("invalid upload session for %q", filename)
	}
	body := io.NewSectionReader(src, off, size-off)
	var r io.Reader = body
	if progress != nil {
		r = &progressReader{r: body, done: off, total: size, fn: progress}
	}
	hc := *c.HTTP
	hc.Timeout = 0 // large images
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		c.BaseURL+"/storage/upload?uploadId="+url.QueryEscape(start.DataChannel), r)
	if err != nil {
		return err
	}
	req.ContentLength = size - off
	req.Header.Set("Content-Type", "application/octet-stream")
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("jetkvm upload: HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(data)))
	}
	return nil
}

type progressReader struct {
	r           io.Reader
	done, total int64
	last        time.Time
	fn          func(done, total int64)
}

func (p *progressReader) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	p.done += int64(n)
	if time.Since(p.last) > 500*time.Millisecond || err == io.EOF {
		p.last = time.Now()
		p.fn(p.done, p.total)
	}
	return n, err
}

// USBDevices is the set of USB functions the JetKVM presents to the computer.
type USBDevices map[string]bool

// GetUSBDevices reads the USB functions (Admin token).
func (c *Client) GetUSBDevices(ctx context.Context) (USBDevices, error) {
	var d USBDevices
	err := c.CallInto(ctx, "getUsbDevices", nil, &d)
	return d, err
}

// SetUSBDevices changes the USB functions (Admin token).
func (c *Client) SetUSBDevices(ctx context.Context, d USBDevices) error {
	_, err := c.Call(ctx, "setUsbDevices", map[string]any{"devices": d})
	return err
}

// EnsureMassStorage turns on the mass storage function if it is off and
// returns a restore function only if it changed USB. Call it even on
// cancellation during re-enumeration. Mounting an image fails
// while mass storage is off ("failed to eject before setting mass storage mode").
func (c *Client) EnsureMassStorage(ctx context.Context) (restore func(context.Context) error, err error) {
	before, err := c.GetUSBDevices(ctx)
	// Control can mount directly if mass storage is already enabled. Only
	// Admin can inspect or change the USB switches.
	if Forbidden(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if before == nil {
		return nil, errors.New("missing USB configuration")
	}
	if before["mass_storage"] {
		return nil, nil
	}
	after := maps.Clone(before)
	after["mass_storage"] = true
	if err := c.SetUSBDevices(ctx, after); err != nil {
		return nil, err
	}
	restore = func(ctx context.Context) error { return c.SetUSBDevices(ctx, before) }
	select {
	case <-ctx.Done():
		return restore, ctx.Err()
	case <-time.After(2 * time.Second):
		return restore, nil // USB re-enumeration
	}
}

// MountStorage mounts a stored image. mode is "CDROM" or "Disk".
func (c *Client) MountStorage(ctx context.Context, filename, mode string) error {
	if mode == "" {
		mode = "CDROM"
	}
	_, err := c.Call(ctx, "mountWithStorage", map[string]any{"filename": filename, "mode": mode})
	return err
}

// MountURL mounts an image served over HTTP(S).
func (c *Client) MountURL(ctx context.Context, u, mode string) error {
	if mode == "" {
		mode = "CDROM"
	}
	_, err := c.Call(ctx, "mountWithHTTP", map[string]any{"url": u, "mode": mode})
	return err
}

// Unmount removes the virtual media.
func (c *Client) Unmount(ctx context.Context) error {
	_, err := c.Call(ctx, "unmountImage", nil)
	return err
}
