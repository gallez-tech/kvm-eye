// Package eye combines the webcam, the JetKVM and the vision package: it
// keeps track of where the screen is in the webcam picture, straightens it,
// and compares it with the HDMI capture of the JetKVM.
package eye

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"sync"
	"time"

	"github.com/gallez-tech/kvm-eye/internal/display"
	"github.com/gallez-tech/kvm-eye/internal/vision"
)

// Options tune the screen tracking.
type Options struct {
	History     time.Duration
	Calibration string
	Model       string        // YOLO ONNX path, "" for OpenCV only
	MinConf     float64       // YOLO minimum confidence (0.25)
	Interval    time.Duration // detection period (1 s)
	OutWidth    int           // straightened screen size (1280x720)
	OutHeight   int
	JPEGQuality int // 85
}

// Eye is safe for concurrent use.
type Eye struct {
	Display     *display.Monitor
	calibration calibrationState
	Cam         FrameSource // may be nil

	opts Options
	log  *slog.Logger

	mu      sync.Mutex
	quad    vision.Quad
	quadAt  time.Time
	pinned  bool // corners set by hand
	lastErr string

	hdmi            screenshotCache
	screen, overlay renderCache
}

// New returns an Eye. Call Run to track the screen in the background.
func New(cam FrameSource, video ScreenshotSource, opts Options, log *slog.Logger) *Eye {
	if opts.MinConf == 0 {
		opts.MinConf = 0.25
	}
	if opts.Interval <= 0 {
		opts.Interval = time.Second
	}
	if opts.OutWidth <= 0 {
		opts.OutWidth = 1280
	}
	if opts.OutHeight <= 0 {
		opts.OutHeight = 720
	}
	if opts.JPEGQuality <= 0 {
		opts.JPEGQuality = 85
	}
	e := &Eye{Cam: cam, opts: opts, log: log}
	e.hdmi.source = video
	e.Display = display.New(e.captureDisplay, opts.History)
	return e
}

// Run detects the screen periodically until ctx ends.
func (e *Eye) Run(ctx context.Context) {
	e.hdmi.mu.Lock()
	e.hdmi.lifetime = ctx
	e.hdmi.mu.Unlock()
	var wg sync.WaitGroup
	wg.Go(func() { e.Display.Run(ctx) })
	defer wg.Wait()
	if !e.HasScreen() {
		return
	}
	t := time.NewTicker(e.opts.Interval)
	defer t.Stop()
	n := 0
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		n++
		e.RestoreCalibration()
		e.mu.Lock()
		pinned := e.pinned
		e.mu.Unlock()
		if pinned {
			continue
		}
		// Every 5th round, try to match the HDMI picture: when the screen
		// shows the HDMI output, feature matching gives exact corners.
		if n%5 == 0 && e.HasVideo() {
			if q, err := e.locateHDMI(ctx); err == nil && q.Found && q.Inliers >= 25 {
				e.setQuad(q)
				continue
			}
		}
		if _, err := e.Detect(); err != nil {
			e.mu.Lock()
			e.lastErr = err.Error()
			e.mu.Unlock()
		}
	}
}

// Detect runs the detector on the latest webcam frame and updates the quad.
func (e *Eye) Detect() (vision.Quad, error) {
	if e.Cam == nil {
		return vision.Quad{}, errors.New("no webcam")
	}
	frame, _, err := e.Cam.Frame()
	if err != nil {
		return vision.Quad{}, err
	}
	q, err := vision.Detect(frame, e.opts.Model, e.opts.MinConf)
	if err != nil && !q.Found {
		return q, err
	}
	if q.Found {
		e.setQuad(q)
	}
	return q, nil
}

func (e *Eye) locateHDMI(ctx context.Context) (vision.Quad, error) {
	hdmi, err := e.HDMI(ctx)
	if err != nil {
		return vision.Quad{}, err
	}
	frame, _, err := e.Cam.Frame()
	if err != nil {
		return vision.Quad{}, err
	}
	return vision.Locate(frame, hdmi)
}

// setQuad smooths small moves (detection jitter) and jumps on big moves.
func (e *Eye) setQuad(q vision.Quad) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.pinned {
		return
	}
	if e.quad.Found && time.Since(e.quadAt) < 10*time.Minute {
		// Keep a better recent quad over a weaker new one: a screen that goes
		// dark (sleep, reboot) is hard to find, but it has not moved.
		if q.Score+0.1 < e.quad.Score && q.Method != "feature-match" {
			return
		}
		d := 0.0
		for i := range q.Points {
			d = math.Max(d, math.Hypot(q.Points[i].X-e.quad.Points[i].X, q.Points[i].Y-e.quad.Points[i].Y))
		}
		if d < 25 {
			for i := range q.Points {
				q.Points[i].X = 0.7*e.quad.Points[i].X + 0.3*q.Points[i].X
				q.Points[i].Y = 0.7*e.quad.Points[i].Y + 0.3*q.Points[i].Y
			}
		}
	}
	e.quad, e.quadAt, e.lastErr = q, time.Now(), ""
	e.saveCalibration()
}

// Pin sets the corners by hand (webcam pixels) and stops automatic tracking.
func (e *Eye) Pin(pts [4]vision.Point) error {
	q := vision.Quad{Found: true, Points: pts, Score: 1, Method: "manual"}
	w, h := e.dimensions()
	if w == 0 {
		// Before the first camera frame, only JPEG's coordinate limit is known.
		w, h = math.MaxUint16, math.MaxUint16
	}
	if !validCorners(q, w, h) {
		return errors.New("screen corners must form a clockwise convex quadrilateral within the webcam picture")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.quad = q
	e.quadAt, e.pinned, e.lastErr = time.Now(), true, ""
	e.saveCalibration()
	return nil
}

// Unpin returns to automatic tracking.
func (e *Eye) Unpin() {
	e.mu.Lock()
	e.clearCalibration()
	if e.pinned {
		e.quad = vision.Quad{}
		e.quadAt = time.Time{}
		e.pinned = false
	}
	e.mu.Unlock()
}

// Quad returns the current screen corners.
func (e *Eye) Quad() (vision.Quad, time.Time, bool, string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.quad, e.quadAt, e.pinned, e.lastErr
}

// Webcam returns the latest webcam frame, with the detection drawn when overlay is set.
func (e *Eye) Webcam(overlay bool) ([]byte, error) {
	if e.Cam == nil {
		return nil, errors.New("no webcam")
	}
	frame, _, err := e.Cam.Frame()
	if err != nil || !overlay {
		return frame, err
	}
	q, _, _, _ := e.Quad()
	return vision.Overlay(frame, q, e.opts.JPEGQuality)
}

func (e *Eye) screenInput() ([]byte, time.Time, vision.Quad, error) {
	if e.Cam == nil {
		return nil, time.Time{}, vision.Quad{}, errors.New("no webcam")
	}
	frame, at, err := e.Cam.Frame()
	if err != nil {
		return nil, at, vision.Quad{}, err
	}
	q, _, _, _ := e.Quad()
	if !q.Found {
		err = errors.New("screen not found in the webcam picture yet")
	}
	return frame, at, q, err
}

// Screen returns the straightened screen from the webcam.
func (e *Eye) Screen() ([]byte, error) {
	frame, _, q, err := e.screenInput()
	if err != nil {
		return nil, err
	}
	return vision.Warp(frame, q, e.opts.OutWidth, e.opts.OutHeight, e.opts.JPEGQuality)
}
