// Command kvm-eye watches a computer through a JetKVM and a webcam pointed
// at its built-in screen: web UI, MJPEG streams, HDMI versus webcam
// comparison, virtual media, and an MCP server for AI agents.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/gallez-tech/kvm-eye/internal/activity"
	"github.com/gallez-tech/kvm-eye/internal/eye"
	"github.com/gallez-tech/kvm-eye/internal/jetkvm"
	"github.com/gallez-tech/kvm-eye/internal/mcpserver"
	"github.com/gallez-tech/kvm-eye/internal/media"
	"github.com/gallez-tech/kvm-eye/internal/server"
	"github.com/gallez-tech/kvm-eye/internal/vision"
	"github.com/gallez-tech/kvm-eye/internal/webcam"
)

var version = "dev" // set by -ldflags

const usage = `kvm-eye: JetKVM + webcam screen view, comparison and MCP server.

Usage:
  kvm-eye serve    [flags]   web UI, streams, JSON API and MCP (Streamable HTTP at /mcp)
  kvm-eye mcp      [flags]   MCP server on stdin/stdout
  kvm-eye snapshot [flags] hdmi|webcam|screen|overlay FILE.jpg
  kvm-eye version

Flags (also from the environment):
`

type config struct {
	listen, jetkvm, tokenFile, authFile, device, size, model string
	fps                                                       int
	minConf                                                   float64
	noWebcam, debug                                           bool
}

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func flags(name string) (*flag.FlagSet, *config) {
	c := &config{}
	fs := flag.NewFlagSet(name, flag.ExitOnError)
	home, _ := os.UserHomeDir()
	fs.StringVar(&c.listen, "listen", env("KVM_EYE_LISTEN", "127.0.0.1:8090"), "HTTP address (KVM_EYE_LISTEN)")
	fs.StringVar(&c.jetkvm, "jetkvm", env("KVM_EYE_JETKVM", ""), "JetKVM address, e.g. 192.168.1.50; empty for none (KVM_EYE_JETKVM)")
	fs.StringVar(&c.tokenFile, "token-file", env("KVM_EYE_TOKEN_FILE", home+"/.config/kvm-eye/jetkvm.token"), "file with the JetKVM API token; JETKVM_TOKEN wins (KVM_EYE_TOKEN_FILE)")
	fs.StringVar(&c.authFile, "auth-file", env("KVM_EYE_AUTH_FILE", ""), "file with a token required by the web UI and /mcp (KVM_EYE_AUTH_FILE)")
	fs.StringVar(&c.device, "webcam", env("KVM_EYE_WEBCAM", "/dev/video0"), "V4L2 device (KVM_EYE_WEBCAM)")
	fs.BoolVar(&c.noWebcam, "no-webcam", false, "run without a webcam")
	fs.StringVar(&c.size, "size", env("KVM_EYE_SIZE", "1920x1080"), "webcam size (MJPEG)")
	fs.IntVar(&c.fps, "fps", 30, "webcam frame rate")
	fs.StringVar(&c.model, "model", env("KVM_EYE_MODEL", home+"/.local/share/kvm-eye/models/yolo11n.onnx"), "YOLO ONNX model; empty or missing file for OpenCV only (KVM_EYE_MODEL)")
	fs.Float64Var(&c.minConf, "min-conf", 0.25, "YOLO minimum confidence")
	fs.BoolVar(&c.debug, "debug", false, "debug logs")
	fs.Usage = func() {
		fmt.Fprint(os.Stderr, usage)
		fs.PrintDefaults()
	}
	return fs, c
}

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	cmd := os.Args[1]
	switch cmd {
	case "version", "-v", "--version":
		fmt.Printf("kvm-eye %s (vision: %v)\n", version, vision.Available)
		return
	case "serve", "mcp", "snapshot":
	default:
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	fs, c := flags(cmd)
	_ = fs.Parse(os.Args[2:])
	level := slog.LevelInfo
	if c.debug {
		level = slog.LevelDebug
	}
	// MCP on stdio: logs must not go to stdout.
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}))
	mcpserver.Version = version

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	kvm, err := c.kvmClient()
	if err != nil {
		log.Error("JetKVM", "err", err)
		os.Exit(1)
	}
	var cam *webcam.Camera
	if !c.noWebcam && c.device != "" {
		w, h := 1920, 1080
		if parts := strings.SplitN(c.size, "x", 2); len(parts) == 2 {
			w, _ = strconv.Atoi(parts[0])
			h, _ = strconv.Atoi(parts[1])
		}
		cam = webcam.New(webcam.Config{Device: c.device, Width: w, Height: h, FPS: c.fps}, log)
		go cam.Run(ctx)
	}
	model := c.model
	if model != "" {
		if _, err := os.Stat(model); err != nil {
			log.Warn("YOLO model not found, OpenCV detector only", "model", model)
			model = ""
		}
	}
	e := eye.New(cam, kvm, eye.Options{Model: model, MinConf: c.minConf}, log)
	act := activity.New(300, 60)
	var mm *media.Manager
	if kvm != nil {
		mm = &media.Manager{KVM: kvm}
	}

	switch cmd {
	case "snapshot":
		os.Exit(snapshot(ctx, fs.Args(), e))
	case "mcp":
		go e.Run(ctx)
		s := mcpserver.New(ctx, e, mm, act, log)
		if err := s.Run(ctx, &mcp.StdioTransport{}); err != nil && !errors.Is(err, context.Canceled) {
			log.Error("mcp", "err", err)
			os.Exit(1)
		}
	case "serve":
		go e.Run(ctx)
		auth := ""
		if c.authFile != "" {
			b, err := os.ReadFile(c.authFile)
			if err != nil {
				log.Error("auth file", "err", err)
				os.Exit(1)
			}
			auth = strings.TrimSpace(string(b))
		}
		srv := &server.Server{Eye: e, Media: mm, Activity: act, MCP: mcpserver.New(ctx, e, mm, act, log), AuthToken: auth,
			Log: log, Version: version}
		if kvm != nil {
			srv.KVMURL = kvm.BaseURL
		}
		hs := &http.Server{Addr: c.listen, Handler: srv.Handler(), ReadHeaderTimeout: 10 * time.Second}
		go func() {
			<-ctx.Done()
			sctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			_ = hs.Shutdown(sctx)
		}()
		log.Info("kvm-eye listening", "addr", c.listen, "jetkvm", c.jetkvm, "webcam", c.device, "yolo", model != "", "auth", auth != "")
		if auth == "" && !strings.HasPrefix(c.listen, "127.") && !strings.HasPrefix(c.listen, "localhost") {
			log.Warn("listening beyond localhost without -auth-file: anyone on the network can drive the computer")
		}
		if err := hs.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("http", "err", err)
			os.Exit(1)
		}
	}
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

func snapshot(ctx context.Context, args []string, e *eye.Eye) int {
	if len(args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: kvm-eye snapshot [flags] hdmi|webcam|screen|overlay FILE.jpg")
		return 2
	}
	what, file := args[0], args[1]
	var img []byte
	var err error
	if what != "hdmi" {
		if e.Cam == nil {
			fmt.Fprintln(os.Stderr, "no webcam")
			return 1
		}
		wctx, cancel := context.WithTimeout(ctx, 10*time.Second)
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
	case "hdmi":
		img, err = e.HDMI(ctx)
	case "webcam":
		img, err = e.Webcam(false)
	case "overlay", "screen":
		var q vision.Quad
		if q, err = e.Detect(); err == nil {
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
