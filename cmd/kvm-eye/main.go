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
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/gallez-tech/kvm-eye/internal/activity"
	"github.com/gallez-tech/kvm-eye/internal/console"
	"github.com/gallez-tech/kvm-eye/internal/display"
	"github.com/gallez-tech/kvm-eye/internal/eye"
	"github.com/gallez-tech/kvm-eye/internal/jetkvm"
	"github.com/gallez-tech/kvm-eye/internal/machines"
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
	sshHost, archivePath                                     string
	configPath, machine, jetToken, inputToken                string
	noInput, useDashboard                                    bool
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
	configDir, _ := os.UserConfigDir()
	defaultPath := ""
	if configDir != "" {
		defaultPath = filepath.Join(configDir, "kvm-eye", "machines.json")
	}
	fs.StringVar(&c.configPath, "config", env("KVM_EYE_CONFIG", defaultPath), "machine inventory file (KVM_EYE_CONFIG, default $XDG_CONFIG_HOME/kvm-eye/machines.json)")
	fs.StringVar(&c.machine, "machine", "", "use one saved machine by ID instead of device flags or environment settings")
	state := env("XDG_STATE_HOME", filepath.Join(home, ".local", "state"))
	fs.StringVar(&c.calibrationDir, "calibration-dir", env("KVM_EYE_CALIBRATION_DIR", filepath.Join(state, "kvm-eye", "calibration")), "camera calibration directory (empty disables persistence)")
	fs.DurationVar(&c.history, "history", 0, "retain changed display frames in memory, e.g. 2m (default disabled)")
	fs.Int64Var(&c.maxUploadBytes, "max-upload-bytes", server.DefaultMaxUploadBytes, "maximum HTTP upload size in bytes (default 16 GiB)")
	fs.StringVar(&c.listen, "listen", env("KVM_EYE_LISTEN", "127.0.0.1:8090"), "HTTP address (KVM_EYE_LISTEN, default 127.0.0.1:8090)")
	fs.StringVar(&c.video, "kvm-video", "", "V4L2 device, JPEG/MJPEG URL, VDO.Ninja link or none (KVM_EYE_KVM_VIDEO, default JetKVM)")
	fs.StringVar(&c.input, "kvm-input", "", "HTTP input base URL (KVM_EYE_KVM_INPUT, default JetKVM)")
	fs.StringVar(&c.ffmpeg, "ffmpeg", env("KVM_EYE_FFMPEG", "ffmpeg"), "FFmpeg executable for VDO.Ninja and JetKVM live view")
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
	fs.StringVar(&c.authFile, "auth-file", env("KVM_EYE_AUTH_FILE", ""), "private file with a bearer token or JSON accounts for the web UI and /mcp (KVM_EYE_AUTH_FILE)")
	fs.StringVar(&c.device, "webcam", "", "optional panel camera, e.g. /dev/video0, HTTP URL, vdo:ID or none (KVM_EYE_WEBCAM, default off)")
	// PrintDefaults includes registration-time values. Load private viewer
	// URLs afterwards so neither help nor parse errors print them.
	c.jetToken = os.Getenv("JETKVM_TOKEN")
	c.inputToken = os.Getenv("KVM_EYE_INPUT_TOKEN")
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
	explicitDevice := false
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "jetkvm", "kvm-video", "kvm-input", "webcam", "token-file":
			explicitDevice = true
		case "config":
			c.useDashboard = true
		}
	})
	if explicitDevice && (c.machine != "" || cmd == "serve" && c.useDashboard) {
		return usageError("choose a saved configuration or direct device flags")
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
	defer stop()
	failed := func(err error) int {
		log.Error("configuration", "err", err)
		if cmd == "doctor" {
			hint := err.Error()
			if strings.HasPrefix(hint, "JetKVM:") {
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
			return failed(fmt.Errorf("auth file: %w", err))
		}
		auth = strings.TrimSpace(string(b))
		if err := server.ValidateAccess(auth); err != nil {
			return failed(err)
		}
		if auth == "" {
			return failed(errors.New("auth file contains no token"))
		}
	}
	store := machines.Store(c.configPath)
	if c.machine != "" {
		profiles, err := store.Dashboard()
		if err != nil {
			return failed(err)
		}
		p, ok := profiles[c.machine]
		if !ok {
			return failed(fmt.Errorf("machine %q not found in %s", c.machine, store))
		}
		if p.Broken {
			return failed(errors.New("repair this machine in the dashboard"))
		}
		c = c.forMachine(p)
	}
	var engine *ocr.Engine
	var picture string
	if cmd == "snapshot" {
		picture = args[0]
	} else {
		engine = ocr.New(ctx, c.tesseract, c.language)
	}
	if cmd == "serve" && c.dashboard() {
		if store == "" {
			return failed(errors.New("set -config or KVM_EYE_CONFIG to a writable file path"))
		}
		if auth == "" && !server.LocalAddress(c.listen) {
			return failed(errors.New("the dashboard requires -auth-file when listening beyond localhost"))
		}
		build := func(p machines.Profile, reuse *console.Console) (*server.Server, error) {
			machineLog := log.With("machine", p.ID)
			return c.profileServer(p, engine, reuse, auth, machineLog)
		}
		d, err := server.NewDashboard(ctx, store, build, auth, version, log)
		if err != nil {
			return failed(err)
		}
		defer d.Close()
		return c.listenHTTP(ctx, d.Handler(), log.With("dashboard", true, "auth", auth != ""))
	}

	con, err := c.devices(picture, engine, nil, log)
	if err != nil {
		return failed(err)
	}
	if cmd == "serve" {
		srv := c.server(con, auth, log)
		rt := srv.Start(ctx)
		defer rt.Close()
		if auth == "" && !server.LocalAddress(c.listen) {
			log.Warn("listening beyond localhost without -auth-file: anyone on the network can drive the computer")
		}
		return c.listenHTTP(ctx, rt.Handler(), log.With("video", con.VideoKind, "webcam", con.CameraKind, "auth", auth != ""))
	}

	wait := con.StartFeeds(ctx, nil)
	defer func() { stop(); wait() }()
	switch cmd {
	case "snapshot":
		if picture == "hdmi" {
			if feed, ok := con.Eye.VideoSource().(eye.FrameSource); ok {
				initial, cancel := context.WithTimeout(ctx, 30*time.Second)
				_, _, err := feed.Next(initial, 0)
				cancel()
				if err != nil {
					return failed(err)
				}
			}
		}
		return snapshot(ctx, args, con.Eye)
	case "doctor":
		initial, cancel := context.WithTimeout(ctx, c.timeout)
		con.WaitReady(initial)
		cancel()
		report := con.Diagnose(ctx)
		if err := json.NewEncoder(os.Stdout).Encode(report); err != nil || !report.OK {
			return 1
		}
	case "read":
		return readText(ctx, con, c, log)
	case "mcp":
		go con.Eye.Run(ctx)
		srv := c.server(con, "", log)
		srv.ArchivePath = "" // The dashboard owns the disk journal.
		con.Boot = srv.NewMonitor()
		monitorDone := make(chan struct{})
		go func() { defer close(monitorDone); con.Boot.Run(ctx) }()
		defer func() { stop(); <-monitorDone }()
		s := mcpserver.New(ctx, con, srv.Media, srv.Activity, log)
		if err := s.Run(ctx, &mcp.StdioTransport{}); err != nil && !errors.Is(err, context.Canceled) {
			log.Error("mcp", "err", err)
			return 1
		}
	}
	return 0
}

func (c *config) dashboard() bool {
	return c.machine == "" && (c.useDashboard || c.jetkvm == "" && c.input == "" && c.video == "" && c.webcamDevice() == "")
}

func (c *config) server(con *console.Console, auth string, log *slog.Logger) *server.Server {
	images := 0
	if c.activityImages {
		images = 60
	}
	s := &server.Server{SSHHost: c.sshHost, ArchivePath: c.archivePath, Console: con, MaxUploadBytes: c.maxUploadBytes, Activity: activity.New(300, images), AuthToken: auth, Log: log, Version: version}
	if jet := con.Controls.Jet; jet != nil {
		s.Media = &media.Manager{KVM: jet}
		s.KVMURL = jet.BaseURL
	}
	return s
}

func (c *config) listenHTTP(ctx context.Context, h http.Handler, log *slog.Logger) int {
	hs := &http.Server{Addr: c.listen, Handler: h, ReadHeaderTimeout: 10 * time.Second, BaseContext: func(net.Listener) context.Context { return ctx }}
	done := make(chan struct{})
	detach := context.AfterFunc(ctx, func() {
		defer close(done)
		sctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if hs.Shutdown(sctx) != nil {
			_ = hs.Close()
		}
	})
	log.Info("kvm-eye listening", "addr", c.listen)
	err := hs.ListenAndServe()
	if !detach() {
		<-done
	}
	if err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Error("http", "err", err)
		return 1
	}
	return 0
}

func (c *config) kvmClient() (*jetkvm.Client, error) {
	if c.jetkvm == "" {
		return nil, nil
	}
	tok := c.jetToken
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
