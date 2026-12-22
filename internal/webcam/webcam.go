// Package webcam captures MJPEG frames from a V4L2 camera (pure Go, go4vl)
// and keeps the latest frame for snapshots and MJPEG streams.
package webcam

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/vladimirvivien/go4vl/device"
	"github.com/vladimirvivien/go4vl/v4l2"
)

// Config selects the camera and its format.
type Config struct {
	Device string // /dev/video0
	Width  int    // 1920
	Height int    // 1080
	FPS    int    // 30
}

// Camera runs the capture loop and shares the latest JPEG frame.
type Camera struct {
	cfg Config
	log *slog.Logger

	mu      sync.Mutex
	frame   []byte
	at      time.Time
	seq     uint64
	err     error
	changed chan struct{} // closed and replaced on each new frame
}

// New returns a camera; call Run to start capturing.
func New(cfg Config, log *slog.Logger) *Camera {
	if cfg.Device == "" {
		cfg.Device = "/dev/video0"
	}
	if cfg.Width == 0 {
		cfg.Width, cfg.Height = 1920, 1080
	}
	if cfg.FPS == 0 {
		cfg.FPS = 30
	}
	return &Camera{cfg: cfg, log: log, changed: make(chan struct{})}
}

// Run captures until ctx ends, reopening the device after errors.
func (c *Camera) Run(ctx context.Context) {
	for ctx.Err() == nil {
		err := c.capture(ctx)
		if ctx.Err() != nil {
			return
		}
		c.mu.Lock()
		c.err = err
		c.mu.Unlock()
		c.log.Warn("webcam capture stopped, retrying", "device", c.cfg.Device, "err", err)
		select {
		case <-ctx.Done():
			return
		case <-time.After(3 * time.Second):
		}
	}
}

func (c *Camera) capture(ctx context.Context) error {
	dev, err := device.Open(c.cfg.Device,
		device.WithPixFormat(v4l2.PixFormat{PixelFormat: v4l2.PixelFmtMJPEG, Width: uint32(c.cfg.Width), Height: uint32(c.cfg.Height)}),
		device.WithFPS(uint32(c.cfg.FPS)),
		device.WithBufferSize(4),
	)
	if err != nil {
		return fmt.Errorf("open %s: %w", c.cfg.Device, err)
	}
	defer dev.Close()
	pf, err := dev.GetPixFormat()
	if err == nil && pf.PixelFormat != v4l2.PixelFmtMJPEG {
		return errors.New("camera does not deliver MJPEG")
	}
	if err := dev.Start(ctx); err != nil {
		return fmt.Errorf("start: %w", err)
	}
	defer dev.Stop()
	c.log.Info("webcam started", "device", c.cfg.Device, "width", pf.Width, "height", pf.Height)
	for frame, err := range dev.Frames(ctx) {
		if err != nil {
			return err
		}
		if len(frame.Data) < 4 || frame.Data[0] != 0xFF || frame.Data[1] != 0xD8 {
			continue // incomplete frame
		}
		buf := make([]byte, len(frame.Data))
		copy(buf, frame.Data)
		c.mu.Lock()
		c.frame, c.at, c.err = buf, time.Now(), nil
		c.seq++
		close(c.changed)
		c.changed = make(chan struct{})
		c.mu.Unlock()
	}
	return ctx.Err()
}

// Frame returns the latest JPEG frame and its time.
func (c *Camera) Frame() ([]byte, time.Time, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.frame == nil {
		if c.err != nil {
			return nil, time.Time{}, c.err
		}
		return nil, time.Time{}, errors.New("webcam: no frame yet")
	}
	if time.Since(c.at) > 5*time.Second {
		return c.frame, c.at, fmt.Errorf("webcam: last frame is %s old (%v)", time.Since(c.at).Round(time.Second), c.err)
	}
	return c.frame, c.at, nil
}

// Next waits for a frame newer than seq and returns it with its sequence.
func (c *Camera) Next(ctx context.Context, seq uint64) ([]byte, uint64, error) {
	for {
		c.mu.Lock()
		if c.seq > seq && c.frame != nil {
			f, s := c.frame, c.seq
			c.mu.Unlock()
			return f, s, nil
		}
		ch := c.changed
		c.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, seq, ctx.Err()
		case <-ch:
		case <-time.After(10 * time.Second):
			return nil, seq, errors.New("webcam: no frame for 10 s")
		}
	}
}
