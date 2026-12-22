package eye

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"image/jpeg"
	"os"
	"path/filepath"
	"time"

	"github.com/gallez-tech/kvm-eye/internal/vision"
)

// Use the complete camera identity without writing a viewer URL or password.
func CalibrationPath(dir, device string) string {
	if dir == "" || device == "" {
		return ""
	}
	return filepath.Join(dir, fmt.Sprintf("%x.json", sha256.Sum256([]byte(device))))
}

type calibrationState struct {
	width, height int
	saved         time.Time
}

type calibrationFile struct {
	Width, Height int
	Quad          vision.Quad
	Manual        bool
	Saved         time.Time
}

func (e *Eye) dimensions() (int, int) {
	if e.Cam == nil {
		return 0, 0
	}
	data, _, err := e.Cam.Frame()
	if err != nil {
		return 0, 0
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return 0, 0
	}
	return cfg.Width, cfg.Height
}

func validCorners(q vision.Quad, w, h int) bool {
	if !q.Found || w <= 0 || h <= 0 {
		return false
	}
	for i, a := range q.Points {
		b, c := q.Points[(i+1)%4], q.Points[(i+2)%4]
		if a.X < 0 || a.Y < 0 || a.X > float64(w) || a.Y > float64(h) || (b.X-a.X)*(c.Y-b.Y)-(b.Y-a.Y)*(c.X-b.X) <= 0 {
			return false
		}
	}
	return true
}

// RestoreCalibration checks the actual frame size, including after reconnects.
// Automatic estimates are provisional until the next successful detection.
func (e *Eye) RestoreCalibration() {
	if e.opts.Calibration == "" {
		return
	}
	w, h := e.dimensions()
	if w == 0 {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.calibration.width == w && e.calibration.height == h {
		return
	}
	if e.calibration.width != 0 {
		e.quad, e.quadAt, e.pinned = vision.Quad{}, time.Time{}, false
	}
	e.calibration = calibrationState{width: w, height: h}
	if e.quad.Found {
		e.saveCalibration()
		return
	}
	data, err := os.ReadFile(e.opts.Calibration)
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	var f calibrationFile
	if err != nil || json.Unmarshal(data, &f) != nil {
		e.lastErr = "cannot read saved calibration"
		return
	}
	if f.Width != w || f.Height != h || !validCorners(f.Quad, w, h) {
		return
	}
	e.quad, e.pinned, e.quadAt = f.Quad, f.Manual, f.Saved
	if !f.Manual {
		e.quad.Score = 0
	}
}

// Caller holds e.mu. Avoid writing every small detection adjustment.
func (e *Eye) saveCalibration() {
	if e.opts.Calibration == "" || (!e.pinned && time.Since(e.calibration.saved) < time.Minute) {
		return
	}
	w, h := e.dimensions()
	if !validCorners(e.quad, w, h) {
		return
	}
	f := calibrationFile{w, h, e.quad, e.pinned, e.quadAt}
	if err := writeCalibration(e.opts.Calibration, f); err != nil {
		e.lastErr = "cannot save calibration: " + err.Error()
		return
	}
	e.calibration = calibrationState{w, h, time.Now()}
}

func writeCalibration(path string, f calibrationFile) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".calibration-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	err = json.NewEncoder(tmp).Encode(f)
	closeErr := tmp.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(tmp.Name(), path)
}

func (e *Eye) clearCalibration() {
	if e.opts.Calibration == "" {
		return
	}
	e.calibration.saved = time.Time{}
	if err := os.Remove(e.opts.Calibration); err != nil && !errors.Is(err, os.ErrNotExist) {
		e.lastErr = err.Error()
	}
}
