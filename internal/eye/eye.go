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

	"github.com/gallez-tech/kvm-eye/internal/jetkvm"
	"github.com/gallez-tech/kvm-eye/internal/vision"
	"github.com/gallez-tech/kvm-eye/internal/webcam"
)

// Options tune the screen tracking.
type Options struct {
	Model       string        // YOLO ONNX path, "" for OpenCV only
	MinConf     float64       // YOLO minimum confidence (0.25)
	Interval    time.Duration // detection period (1 s)
	OutWidth    int           // straightened screen size (1280x720)
	OutHeight   int
	JPEGQuality int // 85
}

// Eye is safe for concurrent use.
type Eye struct {
	Cam  *webcam.Camera // may be nil
	KVM  *jetkvm.Client // may be nil
	opts Options
	log  *slog.Logger

	mu      sync.Mutex
	quad    vision.Quad
	quadAt  time.Time
	pinned  bool // corners set by hand
	lastErr string

	hdmiMu  sync.Mutex
	hdmi    []byte
	hdmiAt  time.Time
	hdmiErr error
}

// New returns an Eye. Call Run to track the screen in the background.
func New(cam *webcam.Camera, kvm *jetkvm.Client, opts Options, log *slog.Logger) *Eye {
	if opts.MinConf == 0 {
		opts.MinConf = 0.25
	}
	if opts.Interval == 0 {
		opts.Interval = time.Second
	}
	if opts.OutWidth == 0 {
		opts.OutWidth, opts.OutHeight = 1280, 720
	}
	if opts.JPEGQuality == 0 {
		opts.JPEGQuality = 85
	}
	return &Eye{Cam: cam, KVM: kvm, opts: opts, log: log}
}

// Run detects the screen periodically until ctx ends.
func (e *Eye) Run(ctx context.Context) {
	if e.Cam == nil || !vision.Available {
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
		e.mu.Lock()
		pinned := e.pinned
		e.mu.Unlock()
		if pinned {
			continue
		}
		// Every 5th round, try to match the HDMI picture: when the screen
		// shows the HDMI output, feature matching gives exact corners.
		if n%5 == 0 && e.KVM != nil {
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
}

// Pin sets the corners by hand (webcam pixels) and stops automatic tracking.
func (e *Eye) Pin(pts [4]vision.Point) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.quad = vision.Quad{Found: true, Points: pts, Score: 1, Method: "manual"}
	e.quadAt, e.pinned = time.Now(), true
}

// Unpin returns to automatic tracking.
func (e *Eye) Unpin() {
	e.mu.Lock()
	e.pinned = false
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

// Screen returns the straightened screen from the webcam.
func (e *Eye) Screen() ([]byte, error) {
	return e.ScreenFrom(nil)
}

// ScreenFrom straightens the given webcam frame (or the latest one when nil).
func (e *Eye) ScreenFrom(frame []byte) ([]byte, error) {
	if e.Cam == nil {
		return nil, errors.New("no webcam")
	}
	if frame == nil {
		var err error
		if frame, _, err = e.Cam.Frame(); err != nil {
			return nil, err
		}
	}
	q, _, _, _ := e.Quad()
	if !q.Found {
		return nil, errors.New("screen not found in the webcam picture yet")
	}
	return vision.Warp(frame, q, e.opts.OutWidth, e.opts.OutHeight, e.opts.JPEGQuality)
}

// HDMI returns the JetKVM screenshot, cached for 400 ms.
func (e *Eye) HDMI(ctx context.Context) ([]byte, error) {
	if e.KVM == nil {
		return nil, errors.New("no JetKVM")
	}
	e.hdmiMu.Lock()
	defer e.hdmiMu.Unlock()
	if time.Since(e.hdmiAt) < 400*time.Millisecond {
		return e.hdmi, e.hdmiErr
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	e.hdmi, e.hdmiErr = e.KVM.Screenshot(ctx, "")
	e.hdmiAt = time.Now()
	return e.hdmi, e.hdmiErr
}

// Comparison is the HDMI versus webcam report.
type Comparison struct {
	HDMISignal  bool               `json:"hdmiSignal"`
	HDMIError   string             `json:"hdmiError,omitempty"`
	ScreenFound bool               `json:"screenFound"`
	ScreenError string             `json:"screenError,omitempty"`
	Similarity  *vision.Similarity `json:"similarity,omitempty"`
	Summary     string             `json:"summary"`
	At          time.Time          `json:"at"`
}

// Compare reports what the HDMI output and the built-in screen show.
func (e *Eye) Compare(ctx context.Context) Comparison {
	c := Comparison{At: time.Now()}
	hdmi, herr := e.HDMI(ctx)
	if herr != nil {
		c.HDMIError = herr.Error()
	} else {
		c.HDMISignal = true
	}
	screen, serr := e.Screen()
	if serr != nil {
		c.ScreenError = serr.Error()
	} else {
		c.ScreenFound = true
	}
	switch {
	case c.HDMISignal && c.ScreenFound:
		s, err := vision.Compare(hdmi, screen)
		if err != nil {
			c.Summary = "comparison failed: " + err.Error()
			break
		}
		c.Similarity = &s
		switch s.Verdict {
		case "same":
			c.Summary = "The built-in screen shows the HDMI picture."
		case "similar":
			c.Summary = "The built-in screen looks like the HDMI picture (partly hidden or another frame)."
		default:
			c.Summary = "The built-in screen shows something else than the HDMI output (second display, firmware or boot screen on the panel only)."
		}
	case !c.HDMISignal && c.ScreenFound:
		c.Summary = "No HDMI picture: use the webcam view of the built-in screen (firmware, boot menu and installers often show on the panel only)."
	case c.HDMISignal && !c.ScreenFound:
		c.Summary = "HDMI picture available; the screen is not found in the webcam picture."
	default:
		c.Summary = "No HDMI picture and no screen in the webcam picture."
	}
	return c
}
