package eye

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/gallez-tech/kvm-eye/internal/display"
	"github.com/gallez-tech/kvm-eye/internal/vision"
)

func (e *Eye) HasDisplay() bool { return e.HasVideo() || e.Cam != nil }
func (e *Eye) HasScreen() bool  { return e.Cam != nil && vision.Available }

// DisplaySources reports configured modes, even while a feed is reconnecting.
func (e *Eye) DisplaySources() []string {
	sources := []string{"auto"}
	if e.HasVideo() {
		sources = append(sources, "hdmi")
	}
	if e.HasScreen() {
		sources = append(sources, "screen")
	}
	if e.Cam != nil {
		sources = append(sources, "webcam")
	}
	return sources
}

func (e *Eye) SelectDisplay(mode string) error {
	if sources := e.DisplaySources(); !slices.Contains(sources, mode) {
		return fmt.Errorf("unavailable display source (choose %s)", strings.Join(sources, ", "))
	}
	return e.Display.Select(mode)
}

func (e *Eye) captureDisplay(ctx context.Context) display.Input {
	ctx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	if e.Cam == nil {
		img, at, err := e.HDMIFrame(ctx)
		if err != nil {
			return display.Input{}
		}
		return display.Input{HDMI: img, HDMIAt: at}
	}
	e.RestoreCalibration()
	result := e.CompareImages(ctx)
	in := display.Input{HDMI: result.HDMI, Screen: result.Screen, Webcam: result.Webcam,
		HDMIAt: result.HDMIAt, CameraAt: result.CameraAt}
	if s := result.Report.Similarity; s != nil {
		in.Different = s.Verdict == "different"
	}
	return in
}
