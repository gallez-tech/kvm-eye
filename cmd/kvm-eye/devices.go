package main

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/gallez-tech/kvm-eye/internal/console"
	"github.com/gallez-tech/kvm-eye/internal/eye"
	"github.com/gallez-tech/kvm-eye/internal/kvm"
	"github.com/gallez-tech/kvm-eye/internal/machines"
	"github.com/gallez-tech/kvm-eye/internal/ocr"
	"github.com/gallez-tech/kvm-eye/internal/server"
	"github.com/gallez-tech/kvm-eye/internal/vision"
	"github.com/gallez-tech/kvm-eye/internal/webcam"
)

// A profile replaces all device and token settings together. In particular,
// a process-wide token must never be sent to a different machine.
func (c config) forMachine(p machines.Profile) *config {
	c.machine = p.ID
	c.sshHost = p.Connections.SSHHost
	c.archivePath = ""
	if p.Settings.Archive {
		c.archivePath = filepath.Join(c.configPath+".d", p.Connections.ArchiveID+".sqlite")
	}
	c.jetkvm, c.jetToken, c.tokenFile = p.Connections.JetKVM, p.Connections.JetToken, ""
	c.input, c.inputToken = p.Connections.Input, p.Connections.InputToken
	c.noInput = p.Input == "none"
	c.video, c.device = p.Connections.Video, p.Connections.Camera
	if p.Video == "none" {
		c.video = "none"
	}
	if c.calibrationDir != "" {
		c.calibrationDir = filepath.Join(c.calibrationDir, p.ID)
	}
	if p.History != "" {
		c.history, _ = time.ParseDuration(p.History)
	}
	s := p.Settings
	if s.Size != "" {
		c.size = s.Size
	}
	if s.FPS != 0 {
		c.fps = s.FPS
	}
	if s.VDOInterface != "" {
		c.vdoInterface = s.VDOInterface
	}
	if s.OCRLang != "" {
		c.language = s.OCRLang
		if s.OCRLang == "none" {
			c.tesseract = "none"
		}
	}
	if s.Confidence != 0 {
		c.minConf = float64(s.Confidence) / 100
	}
	if s.ActivityImages != "" {
		c.activityImages = s.ActivityImages == "on"
	}
	if s.UploadMiB > 0 {
		if c.maxUploadBytes <= 0 {
			c.maxUploadBytes = server.DefaultMaxUploadBytes
		}
		c.maxUploadBytes = min(c.maxUploadBytes, int64(s.UploadMiB)<<20)
	}
	return &c
}

// Construct devices without starting capture or doing network I/O. Tests of
// an existing profile can borrow unchanged cameras, including exclusive USB
// devices, without starting a second receiver or disturbing the live console.
func (c *config) devices(snapshot string, engine *ocr.Engine, reuse *console.Console, log *slog.Logger) (*console.Console, error) {
	jet, err := c.kvmClient()
	if err != nil {
		return nil, fmt.Errorf("JetKVM: %w", err)
	}
	controls := kvm.Controls{Jet: jet}
	var video eye.ScreenshotSource
	var cam eye.FrameSource
	var videoKind, camKind string
	if jet != nil {
		video, videoKind = jet, "jetkvm"
		controls.Input = kvm.JetInput{Client: jet}
		controls.Pointer = c.video == ""
	}
	if c.noInput {
		controls = kvm.Controls{}
	} else if c.input != "" {
		input, err := kvm.NewHTTPInput(c.input, c.inputToken)
		if err != nil {
			return nil, fmt.Errorf("KVM input: %w", err)
		}
		controls.Input = input
		controls.Pointer = true
	}

	w, h := 1920, 1080
	if parts := strings.SplitN(c.size, "x", 2); len(parts) == 2 {
		w, _ = strconv.Atoi(parts[0])
		h, _ = strconv.Atoi(parts[1])
	}
	feeds := map[string]*webcam.Camera{}
	prepare := func(device string) (*webcam.Camera, error) {
		if f := feeds[device]; f != nil {
			return f, nil
		}
		cfg := webcam.Config{Device: device, Width: w, Height: h, FPS: c.fps, FFmpeg: c.ffmpeg, VDOInterface: c.vdoInterface, ICEFile: c.iceFile}
		if reuse != nil {
			for _, f := range reuse.Feeds() {
				if f.Matches(cfg) {
					return f, nil
				}
			}
		}
		f := webcam.New(cfg, log)
		if err := f.Validate(); err != nil {
			return nil, err
		}
		feeds[device] = f
		return f, nil
	}
	opts := eye.Options{MinConf: c.minConf, History: c.history}
	if device := c.webcamDevice(); snapshot != "hdmi" && device != "" {
		f, err := prepare(device)
		if err != nil {
			return nil, fmt.Errorf("webcam: %w", err)
		}
		cam, camKind = f, f.Kind()
		if vision.Available {
			opts.Calibration = eye.CalibrationPath(c.calibrationDir, device)
			opts.Model = c.model
		}
	}
	if c.video == "none" {
		video, videoKind = nil, ""
	} else if c.video != "" && (snapshot == "" || snapshot == "hdmi" || snapshot == "display") {
		f, err := prepare(c.video)
		if err != nil {
			return nil, fmt.Errorf("KVM video: %w", err)
		}
		video, videoKind = f, f.Kind()
	}
	if opts.Model != "" {
		if _, err := os.Stat(opts.Model); err != nil {
			log.Warn("YOLO model not found, OpenCV detector only", "model", opts.Model)
			opts.Model = ""
		}
	}
	e := eye.New(cam, video, opts, log)
	return &console.Console{Eye: e, Controls: controls, VideoKind: videoKind, CameraKind: camKind, FFmpeg: c.ffmpeg, OCR: engine}, nil
}

func (c config) profileServer(p machines.Profile, engine *ocr.Engine, reuse *console.Console, auth string, log *slog.Logger) (*server.Server, error) {
	cfg := c.forMachine(p)
	con, err := cfg.devices("", engine.WithLanguage(cfg.language), reuse, log)
	if err != nil {
		return nil, err
	}
	matches := func(kind, selected string) bool { return kind == selected || kind == "" && selected == "none" }
	if !matches(con.VideoKind, p.Video) || !matches(con.CameraKind, p.Camera) {
		return nil, errors.New("source type does not match the address, use VDO.Ninja for viewer links")
	}
	srv := cfg.server(con, auth, log)
	srv.Machine = &p.Info
	srv.KVMURL = ""
	return srv, nil
}
