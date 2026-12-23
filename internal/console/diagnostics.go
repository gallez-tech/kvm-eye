package console

import (
	"context"
	"errors"
	"os/exec"
	"time"

	"github.com/gallez-tech/kvm-eye/internal/display"
	"github.com/gallez-tech/kvm-eye/internal/jetkvm"
	"github.com/gallez-tech/kvm-eye/internal/kvm"
	"github.com/gallez-tech/kvm-eye/internal/ocr"
	"github.com/gallez-tech/kvm-eye/internal/vision"
	"github.com/gallez-tech/kvm-eye/internal/webcam"
)

type Diagnostics struct {
	OK          bool          `json:"ok"`
	Video       *webcam.Stats `json:"video,omitempty"`
	Camera      *webcam.Stats `json:"camera,omitempty"`
	JetKVM      string        `json:"jetkvm"`
	Input       string        `json:"input"`
	InputStatus string        `json:"inputStatus,omitempty"`
	Pointer     bool          `json:"pointer"`
	Vision      bool          `json:"vision"`
	FFmpeg      bool          `json:"ffmpeg"`
	OCR         ocr.Status    `json:"ocr"`
	History     bool          `json:"history"`
	Hints       []string      `json:"hints,omitempty"`
}

// Diagnose probes configured picture sources and JetKVM RPC. A controller
// without a read-only API is reported as configured, never tested with input.
func (c *Console) Diagnose(ctx context.Context) Diagnostics {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	_, fferr := exec.LookPath(c.FFmpeg)
	r := Diagnostics{OK: true, JetKVM: "disabled", Input: "disabled", Pointer: c.Controls.Pointer, Vision: vision.Available, FFmpeg: fferr == nil, History: c.Eye.Display.Enabled()}
	if c.OCR != nil {
		r.OCR = c.OCR.Status
	}
	if c.Controls.Input != nil {
		r.Input = "http"
		if _, ok := c.Controls.Input.(kvm.JetInput); ok {
			r.Input = "jetkvm"
		}
	}
	jet := c.Controls.Jet
	if jet == nil {
		jet, _ = c.Eye.VideoSource().(*jetkvm.Client)
	}
	if jet != nil {
		r.JetKVM = "connected"
		if _, err := jet.Call(ctx, "getLocalVersion", nil); err != nil {
			r.JetKVM = "unavailable"
			r.OK = false
			r.Hints = append(r.Hints, "Check the JetKVM address, network and API token.")
		}
	}
	if cam, ok := c.Eye.Cam.(*webcam.Camera); ok {
		stats := cam.Stats()
		r.Camera = &stats
	}
	if feed, ok := c.Eye.VideoSource().(*webcam.Camera); ok {
		stats := feed.Stats()
		r.Video = &stats
	} else if c.Eye.HasVideo() {
		r.Video = &webcam.Stats{Kind: c.VideoKind, State: "unavailable"}
		data, at, err := c.Eye.HDMIFrame(ctx)
		if errors.Is(err, jetkvm.ErrNoSignal) {
			r.Video.State = "no_signal"
		}
		if err == nil {
			if b, err := (*display.Region)(nil).Bounds(data); err == nil {
				age := time.Since(at).Milliseconds()
				r.Video.AgeMS = &age
				r.Video.Width, r.Video.Height = b.Dx(), b.Dy()
				r.Video.State = "live"
			}
		}
	}
	if input, ok := c.Controls.Input.(*kvm.HTTPInput); ok {
		r.InputStatus = input.Probe(ctx)
		if r.InputStatus != "reachable" {
			r.OK = false
			r.Hints = append(r.Hints, "Check the HTTP controller address, network and bearer token.")
		}
	}
	if r.Camera == nil && r.Video == nil && c.Controls.Input == nil {
		r.OK = false
		r.Hints = append(r.Hints, "Configure a device with -jetkvm, -kvm-video, -kvm-input or -webcam.")
	}
	for i, feed := range []*webcam.Stats{r.Video, r.Camera} {
		if feed == nil || feed.State == "live" {
			continue
		}
		r.OK = false
		label := []string{"KVM video", "Webcam"}[i]
		switch feed.Kind {
		case "vdo":
			r.Hints = append(r.Hints, label+" is offline. Check FFmpeg, the publisher, viewer settings and ICE routing.")
		case "v4l2":
			r.Hints = append(r.Hints, label+" is offline. Check device access, MJPEG support and capture size.")
		case "http":
			r.Hints = append(r.Hints, label+" is offline. Check the URL, access and JPEG or MJPEG response.")
		default:
			r.Hints = append(r.Hints, "Check the KVM video signal and screenshot access.")
		}
	}
	return r
}

// Report deliberately excludes machine names, addresses, errors, OCR and images.
func (c *Console) Report() map[string]any {
	return map[string]any{"health": c.Boot.Status(), "video": c.VideoKind, "camera": c.CameraKind, "ocr": c.OCR != nil && c.OCR.Available, "vision": vision.Available, "control": c.Control.Status(Owner{})}
}
