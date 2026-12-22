// Command kvm-eye watches and controls a computer through a JetKVM or
// independent video and input devices. A panel camera is optional.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/gallez-tech/kvm-eye/internal/activity"
	"github.com/gallez-tech/kvm-eye/internal/console"
	"github.com/gallez-tech/kvm-eye/internal/display"
	"github.com/gallez-tech/kvm-eye/internal/eye"
	"github.com/gallez-tech/kvm-eye/internal/jetkvm"
	"github.com/gallez-tech/kvm-eye/internal/kvm"
	"github.com/gallez-tech/kvm-eye/internal/mcpserver"
	"github.com/gallez-tech/kvm-eye/internal/media"
	"github.com/gallez-tech/kvm-eye/internal/ocr"
	"github.com/gallez-tech/kvm-eye/internal/server"
	"github.com/gallez-tech/kvm-eye/internal/vision"
	"github.com/gallez-tech/kvm-eye/internal/webcam"
)

var version string // -ldflags "-X main.version=..." takes precedence over Go module metadata.

func moduleVersion(info *debug.BuildInfo) string {
	if info == nil || info.Main.Version == "" || info.Main.Version == "(devel)" {
		return "dev"
	}
	return strings.TrimPrefix(info.Main.Version, "v")
}

type config struct {
	iceFile, tesseract, language, region, find               string
	activityImages                                           bool
	timeout                                                  time.Duration
	calibrationDir                                           string
	history                                                  time.Duration
	video, input, ffmpeg, vdoInterface                       string
	maxUploadBytes                                           int64
	listen, jetkvm, tokenFile, authFile, device, size, model string
	fps                                                      int
	minConf                                                  float64
	noWebcam, debug                                          bool
}

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func flags(name string) (*flag.FlagSet, *config) {
	c := &config{}
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.Usage = func() { commandHelp(fs.Output(), fs) }
	if name == "completion" || name == "version" || name == "help" {
		return fs, c
	}
	home, _ := os.UserHomeDir()
	state := env("XDG_STATE_HOME", filepath.Join(home, ".local", "state"))
	fs.StringVar(&c.calibrationDir, "calibration-dir", env("KVM_EYE_CALIBRATION_DIR", filepath.Join(state, "kvm-eye", "calibration")), "camera calibration directory (empty disables persistence)")
	fs.DurationVar(&c.history, "history", 0, "retain changed display frames in memory, e.g. 2m (default disabled)")
	fs.Int64Var(&c.maxUploadBytes, "max-upload-bytes", server.DefaultMaxUploadBytes, "maximum HTTP upload size in bytes (default 16 GiB)")
	fs.StringVar(&c.listen, "listen", env("KVM_EYE_LISTEN", "127.0.0.1:8090"), "HTTP address (KVM_EYE_LISTEN, default 127.0.0.1:8090)")
	fs.StringVar(&c.video, "kvm-video", "", "V4L2 device, JPEG/MJPEG URL, VDO.Ninja link or none (KVM_EYE_KVM_VIDEO, default JetKVM)")
	fs.StringVar(&c.input, "kvm-input", "", "HTTP input base URL (KVM_EYE_KVM_INPUT, default JetKVM)")
	fs.StringVar(&c.ffmpeg, "ffmpeg", env("KVM_EYE_FFMPEG", "ffmpeg"), "FFmpeg executable for VDO.Ninja")
	fs.StringVar(&c.iceFile, "vdo-ice-file", env("KVM_EYE_VDO_ICE_FILE", ""), "private JSON file replacing VDO.Ninja STUN and TURN defaults")
	fs.StringVar(&c.tesseract, "tesseract", env("KVM_EYE_TESSERACT", "tesseract"), "local Tesseract executable, or none to disable OCR")
	fs.StringVar(&c.language, "ocr-lang", env("KVM_EYE_OCR_LANG", "eng"), "Tesseract languages, e.g. eng+fra (default eng)")
	fs.BoolVar(&c.activityImages, "activity-images", false, "retain up to 60 MCP screenshots in the activity log")
	if name == "read" {
		fs.StringVar(&c.region, "region", "", "read only x,y,width,height in selected display pixels")
		fs.StringVar(&c.find, "find", "", "return only matches for this literal text")
	}
	if name == "doctor" {
		fs.DurationVar(&c.timeout, "timeout", 30*time.Second, "maximum wait for initial video frames (default 30s)")
	}
	fs.StringVar(&c.vdoInterface, "vdo-interface", env("KVM_EYE_VDO_INTERFACE", ""), "VDO.Ninja network interface, e.g. eth0, or auto for the default route")
	fs.StringVar(&c.jetkvm, "jetkvm", "", "JetKVM address, e.g. 192.168.1.50 (KVM_EYE_JETKVM)")
	fs.StringVar(&c.tokenFile, "token-file", env("KVM_EYE_TOKEN_FILE", home+"/.config/kvm-eye/jetkvm.token"), "JetKVM token file (KVM_EYE_TOKEN_FILE, overridden by JETKVM_TOKEN)")
	fs.StringVar(&c.authFile, "auth-file", env("KVM_EYE_AUTH_FILE", ""), "file with a token required by the web UI and /mcp (KVM_EYE_AUTH_FILE)")
	fs.StringVar(&c.device, "webcam", "", "optional panel camera, e.g. /dev/video0, HTTP URL, vdo:ID or none (KVM_EYE_WEBCAM, default off)")
	// PrintDefaults includes registration-time values. Load private viewer
	// URLs afterwards so neither help nor parse errors print them.
	c.input = env("KVM_EYE_KVM_INPUT", c.input)
	c.jetkvm = env("KVM_EYE_JETKVM", c.jetkvm)
	c.video = env("KVM_EYE_KVM_VIDEO", c.video)
	c.device = env("KVM_EYE_WEBCAM", c.device)
	fs.BoolVar(&c.noWebcam, "no-webcam", false, "disable the panel camera even if configured")
	fs.StringVar(&c.size, "size", env("KVM_EYE_SIZE", "1920x1080"), "V4L2 MJPEG size (KVM_EYE_SIZE, default 1920x1080)")
	fs.IntVar(&c.fps, "fps", 30, "capture frame rate (default 30)")
	fs.StringVar(&c.model, "model", env("KVM_EYE_MODEL", home+"/.local/share/kvm-eye/models/yolo11n.onnx"), "optional YOLO ONNX model (KVM_EYE_MODEL)")
	fs.Float64Var(&c.minConf, "min-conf", 0.25, "YOLO minimum confidence (default 0.25)")
	fs.BoolVar(&c.debug, "debug", false, "debug logs")
	return fs, c
}

func (c *config) webcamDevice() string {
	if c.noWebcam || c.device == "none" {
		return ""
	}
	return c.device
}

func main() {
	if version == "" {
		info, _ := debug.ReadBuildInfo()
		version = moduleVersion(info)
	}
	os.Exit(cli(os.Args[1:], os.Stdout, os.Stderr))
}

func cli(args []string, out, errOut io.Writer) int {
	if len(args) == 0 {
		rootHelp(errOut)
		return 2
	}
	cmd, args := args[0], args[1:]
	switch cmd {
	case "-v", "-version", "--version":
		cmd = "version"
	case "-h", "-help", "--help":
		cmd = "help"
	}
	if cmd == "help" {
		if len(args) == 0 {
			rootHelp(out)
			return 0
		}
		if len(args) != 1 {
			fmt.Fprintln(errOut, "Usage\n  kvm-eye help [command]")
			return 2
		}
		cmd, args = args[0], []string{"--help"}
		if cmd == "-h" || cmd == "-help" || cmd == "--help" || cmd == "help" {
			rootHelp(out)
			return 0
		}
	}
	if !slices.Contains(commandNames, cmd) {
		fmt.Fprintf(errOut, "Unknown command %q. Run 'kvm-eye help' to list commands.\n", cmd)
		return 2
	}
	fs, c := flags(cmd)
	fs.SetOutput(io.Discard)
	usageError := func(msg string) int {
		fmt.Fprintf(errOut, "kvm-eye %s: %s\nRun 'kvm-eye help %s' for usage.\n", cmd, msg, cmd)
		return 2
	}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fs.SetOutput(out)
			fs.Usage()
			return 0
		}
		return usageError(err.Error())
	}
	switch cmd {
	case "completion":
		if fs.NArg() != 1 || !slices.Contains(shells, fs.Arg(0)) {
			return usageError("choose a shell (" + strings.Join(shells, ", ") + ")")
		}
		writeCompletion(out, fs.Arg(0))
		return 0
	case "snapshot":
		if !vision.Available && (fs.Arg(0) == "screen" || fs.Arg(0) == "overlay") {
			return usageError("screen and overlay snapshots require a vision build")
		}
		pictures := snapshotSources()
		if fs.NArg() != 2 || !slices.Contains(pictures, fs.Arg(0)) {
			return usageError("expected " + strings.Join(pictures, "|") + " FILE.jpg")
		}
	default:
		if fs.NArg() != 0 {
			return usageError("unexpected positional argument")
		}
	}
	if cmd == "version" {
		fmt.Fprintf(out, "kvm-eye %s (vision: %v)\n", version, vision.Available)
		return 0
	}
	if c.history < 0 {
		return usageError("history must be nonnegative")
	}
	level := slog.LevelInfo
	if c.debug {
		level = slog.LevelDebug
	}
	// MCP on stdio: logs must not go to stdout.
	log := slog.New(slog.NewTextHandler(errOut, &slog.HandlerOptions{Level: level}))
	mcpserver.Version = version

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	return run(ctx, cmd, fs.Args(), c, log)
}

func run(parent context.Context, cmd string, args []string, c *config, log *slog.Logger) int {
	ctx, stop := context.WithCancel(parent)
	var receivers sync.WaitGroup
	defer func() { stop(); receivers.Wait() }()
	configError := func(part string, err error) int {
		log.Error(part, "err", err)
		if cmd == "doctor" {
			hint := part + " configuration failed. " + err.Error()
			if part == "JetKVM" {
				hint = "Check the configured JetKVM API token file."
			}
			_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"ok": false, "hints": []string{hint}})
		}
		return 1
	}
	var auth string
	if cmd == "serve" && c.authFile != "" {
		b, err := os.ReadFile(c.authFile)
		if err != nil {
			log.Error("auth file", "err", err)
			return 1
		}
		auth = strings.TrimSpace(string(b))
		if auth == "" {
			log.Error("auth file contains no token")
			return 1
		}
	}
	jet, err := c.kvmClient()
	if err != nil {
		return configError("JetKVM", err)
	}
	controls := kvm.Controls{Jet: jet}
	var video eye.ScreenshotSource
	var cam eye.FrameSource
	var videoKind, camKind string
	if jet != nil {
		video = jet
		videoKind = "jetkvm"
		controls.Input = kvm.JetInput{Client: jet}
		controls.Pointer = c.video == ""
	}
	if c.input != "" {
		input, err := kvm.NewHTTPInput(c.input, os.Getenv("KVM_EYE_INPUT_TOKEN"))
		if err != nil {
			return configError("KVM input", err)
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
	start := func(device string) (*webcam.Camera, error) {
		if f := feeds[device]; f != nil {
			return f, nil
		}
		f := webcam.New(webcam.Config{Device: device, Width: w, Height: h, FPS: c.fps, FFmpeg: c.ffmpeg, VDOInterface: c.vdoInterface, ICEFile: c.iceFile}, log)
		if err := f.Validate(); err != nil {
			return nil, err
		}
		feeds[device] = f
		if f.Kind() == "vdo" {
			receivers.Go(func() { f.Run(ctx) })
		} else {
			go f.Run(ctx)
		}
		return f, nil
	}
	displayOnly := cmd == "snapshot" && len(args) > 0 && args[0] == "display"
	hdmiOnly := cmd == "snapshot" && len(args) > 0 && args[0] == "hdmi"
	opts := eye.Options{MinConf: c.minConf, History: c.history}
	if device := c.webcamDevice(); !hdmiOnly && device != "" {
		f, err := start(device)
		if err != nil {
			return configError("webcam", err)
		}
		cam, camKind = f, f.Kind()
		if vision.Available {
			opts.Calibration = eye.CalibrationPath(c.calibrationDir, device)
			opts.Model = c.model
		}
	}
	if c.video == "none" {
		video = nil
		videoKind = ""
	} else if c.video != "" && (cmd != "snapshot" || hdmiOnly || displayOnly) {
		f, err := start(c.video)
		if err != nil {
			return configError("KVM video", err)
		}
		video, videoKind = f, f.Kind()
		if hdmiOnly {
			wait, cancel := context.WithTimeout(ctx, 30*time.Second)
			_, _, err = f.Next(wait, 0)
			cancel()
			if err != nil {
				log.Error("waiting for KVM video", "err", err)
				return 1
			}
		}
	}
	if opts.Model != "" {
		if _, err := os.Stat(opts.Model); err != nil {
			log.Warn("YOLO model not found, OpenCV detector only", "model", opts.Model)
			opts.Model = ""
		}
	}
	e := eye.New(cam, video, opts, log)
	if cmd == "snapshot" {
		return snapshot(ctx, args, e)
	}
	con := &console.Console{Eye: e, Controls: controls, VideoKind: videoKind, CameraKind: camKind, FFmpeg: c.ffmpeg, OCR: ocr.New(ctx, c.tesseract, c.language)}
	if cmd == "doctor" {
		wait, cancel := context.WithTimeout(ctx, c.timeout)
		defer cancel()
		for _, feed := range feeds {
			feed.WaitReady(wait)
		}
		report := con.Diagnose(ctx)
		if err := json.NewEncoder(os.Stdout).Encode(report); err != nil || !report.OK {
			return 1
		}
		return 0
	}
	if cmd == "read" {
		return readText(ctx, con, c, log)
	}
	images := 0
	if c.activityImages {
		images = 60
	}
	act := activity.New(300, images)
	var mm *media.Manager
	if jet != nil {
		mm = &media.Manager{KVM: jet}
	}

	switch cmd {
	case "mcp":
		go e.Run(ctx)
		s := mcpserver.New(ctx, con, mm, act, log)
		if err := s.Run(ctx, &mcp.StdioTransport{}); err != nil && !errors.Is(err, context.Canceled) {
			log.Error("mcp", "err", err)
			return 1
		}
	case "serve":
		go e.Run(ctx)
		srv := &server.Server{
			Console: con, UploadContext: ctx, MaxUploadBytes: c.maxUploadBytes,
			Media: mm, Activity: act, MCP: mcpserver.New(ctx, con, mm, act, log),
			AuthToken: auth, Log: log, Version: version,
		}
		if jet != nil {
			srv.KVMURL = jet.BaseURL
		}
		hs := &http.Server{Addr: c.listen, Handler: srv.Handler(), ReadHeaderTimeout: 10 * time.Second}
		go func() {
			<-ctx.Done()
			sctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			_ = hs.Shutdown(sctx)
		}()
		if cam != nil {
			log = log.With("webcam", camKind, "yolo", opts.Model != "")
		}
		log.Info("kvm-eye listening", "addr", c.listen, "jetkvm", jet != nil, "video", videoKind, "auth", auth != "")
		if !e.HasDisplay() && controls.Input == nil {
			log.Warn("no devices configured (use -jetkvm, -kvm-video, -kvm-input or -webcam)")
		}
		if auth == "" && !strings.HasPrefix(c.listen, "127.") && !strings.HasPrefix(c.listen, "localhost") {
			log.Warn("listening beyond localhost without -auth-file: anyone on the network can drive the computer")
		}
		if err := hs.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("http", "err", err)
			return 1
		}
	}
	return 0
}

func (c *config) kvmClient() (*jetkvm.Client, error) {
	if c.jetkvm == "" {
		return nil, nil
	}
	tok := os.Getenv("JETKVM_TOKEN")
	if tok == "" && c.tokenFile != "" {
		b, err := os.ReadFile(c.tokenFile)
		if err != nil {
			return nil, fmt.Errorf("token: %w (create one in the JetKVM web UI: Settings > Access > Agents and API)", err)
		}
		tok = strings.TrimSpace(string(b))
	}
	return jetkvm.New(c.jetkvm, tok), nil
}

// A one-shot command has no periodic detector. Reuse manual corners and
// keep the last automatic estimate if the current picture is too dark.
func snapshotCorners(e *eye.Eye) (vision.Quad, error) {
	e.RestoreCalibration()
	q, _, pinned, _ := e.Quad()
	if pinned {
		return q, nil
	}
	detected, err := e.Detect()
	if !detected.Found && q.Found {
		return q, nil
	}
	return detected, err
}

func displaySnapshot(ctx context.Context, e *eye.Eye) (display.Frame, error) {
	if !e.HasDisplay() {
		return display.Frame{}, errors.New("no video source configured (use -jetkvm, -kvm-video or -webcam)")
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	for {
		f := e.Display.Capture(ctx)
		tryPanel := e.HasScreen() && (f.Source == "webcam" || f.Source == "hdmi" && f.Black)
		if f.Live && !tryPanel {
			return f, nil
		}
		if f.Live {
			// Wait for a starting camera, but keep the live fallback if it
			// has already failed or no screen can be found.
			_, _, err := e.Cam.Frame()
			if err == nil {
				if q, _ := snapshotCorners(e); q.Found {
					if next := e.Display.Capture(ctx); next.Live {
						return next, nil
					}
				}
				return f, nil
			}
			if !errors.Is(err, webcam.ErrNotReady) {
				return f, nil
			}
		}
		select {
		case <-ctx.Done():
			if f.Live && errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return f, nil
			}
			return display.Frame{}, ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
}

func snapshot(ctx context.Context, args []string, e *eye.Eye) int {
	what, file := args[0], args[1]
	var img []byte
	var err error
	if what != "hdmi" && what != "display" {
		if e.Cam == nil {
			fmt.Fprintln(os.Stderr, "no panel camera configured (use -webcam or choose a display or hdmi snapshot)")
			return 1
		}
		wctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		_, _, err = e.Cam.Next(wctx, 0)
		cancel()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		// Let the exposure settle.
		time.Sleep(700 * time.Millisecond)
	}
	switch what {
	case "display":
		f, err := displaySnapshot(ctx, e)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		img = f.Image
		fmt.Fprintln(os.Stderr, "selected", f.Source)
	case "hdmi":
		img, err = e.HDMI(ctx)
	case "webcam":
		img, err = e.Webcam(false)
	case "overlay", "screen":
		var q vision.Quad
		q, err = snapshotCorners(e)
		if err == nil {
			fmt.Fprintf(os.Stderr, "screen found=%v method=%s score=%.2f\n", q.Found, q.Method, q.Score)
			if what == "overlay" {
				img, err = e.Webcam(true)
			} else {
				img, err = e.Screen()
			}
		}
	default:
		fmt.Fprintln(os.Stderr, "unknown picture:", what)
		return 2
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if err := os.WriteFile(file, img, 0o644); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}

func readText(ctx context.Context, con *console.Console, c *config, log *slog.Logger) int {
	if !con.OCR.Available {
		log.Error("OCR unavailable", "reason", con.OCR.Reason)
		return 1
	}
	region, err := display.ParseRegion(c.region)
	if err != nil {
		log.Error("region", "err", err)
		return 2
	}
	f, err := displaySnapshot(ctx, con.Eye)
	if err != nil {
		log.Error("display", "err", err)
		return 1
	}
	doc, err := con.OCR.Read(ctx, f.Image, region)
	if err != nil {
		log.Error("OCR", "err", err)
		return 1
	}
	f.Region = region
	var result any = console.Reading{Frame: f, Document: doc}
	if c.find != "" {
		matches := doc.Find(c.find)
		result = console.Search{Frame: f, Matches: matches, Found: len(matches) > 0}
	}
	if err := json.NewEncoder(os.Stdout).Encode(result); err != nil {
		log.Error("writing OCR result", "err", err)
		return 1
	}
	return 0
}
