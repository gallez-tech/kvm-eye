package eye

import (
	"context"
	"errors"
	"time"

	"github.com/gallez-tech/kvm-eye/internal/vision"
)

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

type ComparisonResult struct {
	Report               Comparison
	HDMI, Screen, Webcam []byte
	HDMIAt, CameraAt     time.Time
}

func (e *Eye) Compare(ctx context.Context) Comparison             { return e.compare(ctx, false).Report }
func (e *Eye) CompareImages(ctx context.Context) ComparisonResult { return e.compare(ctx, true) }

func (e *Eye) compare(ctx context.Context, images bool) ComparisonResult {
	c := Comparison{At: time.Now()}
	hdmi, hdmiAt, herr := e.HDMIFrame(ctx)
	if herr != nil {
		c.HDMIError = herr.Error()
		hdmi = nil
	} else {
		c.HDMISignal = true
	}
	frame, cameraAt, q, serr := e.screenInput()
	var screen []byte
	if serr == nil {
		quality := 0
		if images {
			quality = e.opts.JPEGQuality
		}
		screen, c.Similarity, serr = vision.WarpCompare(frame, hdmi, q, e.opts.OutWidth, e.opts.OutHeight, quality)
	}
	result := ComparisonResult{HDMI: hdmi, Screen: screen, Webcam: frame, HDMIAt: hdmiAt, CameraAt: cameraAt}
	if errors.Is(serr, vision.ErrComparison) {
		c.ScreenFound = true
		c.Summary = serr.Error()
		result.Report = c
		return result
	}
	if serr != nil {
		c.ScreenError = serr.Error()
	}
	c.ScreenFound = serr == nil
	switch {
	case c.HDMISignal && c.ScreenFound:
		switch c.Similarity.Verdict {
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
	result.Report = c
	return result
}
