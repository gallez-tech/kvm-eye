package webcam

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image/jpeg"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gallez-tech/kvm-eye/internal/display"
)

const maxJPEG = 16 << 20

// Kind deliberately excludes credentials and stream identifiers.
func (c *Camera) Kind() string {
	if strings.HasPrefix(c.cfg.Device, "vdo:") {
		return "vdo"
	}
	u, err := url.Parse(c.cfg.Device)
	if err == nil && (u.Scheme == "http" || u.Scheme == "https") {
		if strings.EqualFold(u.Hostname(), "vdo.ninja") || strings.HasSuffix(strings.ToLower(u.Hostname()), ".vdo.ninja") {
			return "vdo"
		}
		return "http"
	}
	return "v4l2"
}

func (c *Camera) Validate() error {
	if c.cfg.Device == "" || c.cfg.Device == "none" {
		return errors.New("no video source configured")
	}
	switch c.Kind() {
	case "vdo":
		u, err := c.viewer()
		if err != nil {
			return err
		}
		if _, err = c.viewerOptions(u); err != nil {
			return err
		}
		_, err = c.ffmpeg()
		return err
	case "http":
		u, err := url.Parse(c.cfg.Device)
		if err != nil || u.Hostname() == "" {
			return errors.New("invalid HTTP feed")
		}
	default:
		if strings.Contains(c.cfg.Device, "://") {
			return errors.New("unsupported video source")
		}
	}
	return nil
}

func (c *Camera) readJPEG(r io.Reader, at time.Time) error {
	data, err := io.ReadAll(io.LimitReader(r, maxJPEG+1))
	if err != nil || len(data) > maxJPEG || !bytes.HasSuffix(data, []byte{0xff, 0xd9}) {
		return errors.New("invalid or oversized JPEG frame")
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 || int64(cfg.Width)*int64(cfg.Height) > 32<<20 {
		return errors.New("invalid JPEG dimensions")
	}
	c.publishAt(data, at)
	return nil
}

func (c *Camera) receiveHTTP(ctx context.Context) error {
	client := &http.Client{}
	for ctx.Err() == nil {
		start := time.Now()
		if err := c.requestFrames(ctx, client); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second/time.Duration(c.cfg.FPS) - time.Since(start)):
		}
	}
	return ctx.Err()
}

func (c *Camera) requestFrames(parent context.Context, client *http.Client) error {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	timeout := time.AfterFunc(15*time.Second, cancel)
	defer timeout.Stop()
	req, err := http.NewRequestWithContext(ctx, "GET", c.cfg.Device, nil)
	if err != nil {
		return errors.New("invalid HTTP feed URL")
	}
	start := time.Now()
	resp, err := client.Do(req)
	if err != nil {
		return errors.New("cannot connect to HTTP video feed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("video feed: HTTP %d", resp.StatusCode)
	}
	typ, params, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if typ != "multipart/x-mixed-replace" {
		return c.readJPEG(resp.Body, start)
	}
	if params["boundary"] == "" {
		return errors.New("missing MJPEG boundary")
	}
	reader := multipart.NewReader(resp.Body, params["boundary"])
	for {
		part, err := reader.NextPart()
		if err != nil {
			return errors.New("MJPEG stream ended")
		}
		if err = c.readJPEG(part, time.Now()); err != nil {
			return err
		}
		timeout.Reset(15 * time.Second)
	}
}

// Screenshot adapts any feed to the KVM picture API. Regions use source pixels.
func (c *Camera) Screenshot(ctx context.Context, region string) ([]byte, error) {
	if _, _, err := c.Next(ctx, 0); err != nil {
		return nil, err
	}
	data, _, err := c.Frame()
	if err != nil || region == "" {
		return data, err
	}
	r, err := display.ParseRegion(region)
	if err != nil {
		return nil, err
	}
	crop, err := r.Decode(data)
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	err = jpeg.Encode(&out, crop, &jpeg.Options{Quality: 90})
	return out.Bytes(), err
}
