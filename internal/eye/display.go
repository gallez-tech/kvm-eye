package eye

import (
	"context"
	"time"

	"github.com/gallez-tech/kvm-eye/internal/display"
)

func (e *Eye) captureDisplay(ctx context.Context) display.Input {
	ctx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	e.RestoreCalibration()
	result := e.CompareImages(ctx)
	in := display.Input{HDMI: result.HDMI, Screen: result.Screen}
	if s := result.Report.Similarity; s != nil {
		in.Different = s.Verdict == "different"
	}
	if e.Cam != nil {
		if img, _, err := e.Cam.Frame(); err == nil {
			in.Webcam = img
		}
	}
	return in
}
