package main

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"testing"
	"time"

	"github.com/gallez-tech/kvm-eye/internal/eye"
	"github.com/gallez-tech/kvm-eye/internal/vision"
)

func TestModuleVersion(t *testing.T) {
	if got := moduleVersion(nil); got != "dev" {
		t.Fatal(got)
	}
	for embedded, want := range map[string]string{
		"": "dev", "(devel)": "dev", "v0.3.1": "0.3.1",
		"v0.3.1-rc.1": "0.3.1-rc.1", "v0.3.0+dirty": "0.3.0+dirty",
	} {
		info := &debug.BuildInfo{Main: debug.Module{Version: embedded}}
		if got := moduleVersion(info); got != want {
			t.Errorf("module version %q: got %q, want %q", embedded, got, want)
		}
	}
}

func TestOptionalWebcam(t *testing.T) {
	for _, cmd := range []string{"serve", "mcp", "snapshot", "doctor", "read"} {
		t.Run(cmd, func(t *testing.T) {
			for _, tc := range []struct {
				env  string
				args []string
				want string
			}{
				{"", nil, ""},
				{"", []string{"-jetkvm", "desktop"}, ""},
				{"", []string{"-kvm-video", "/dev/video0"}, ""},
				{"", []string{"-kvm-video", "none", "-kvm-input", "http://controller"}, ""},
				{"none", nil, ""},
				{"vdo:panel", nil, "vdo:panel"},
				{"vdo:panel", []string{"-webcam", "none"}, ""},
				{"vdo:panel", []string{"-webcam="}, ""},
				{"vdo:panel", []string{"-no-webcam"}, ""},
				{"none", []string{"-webcam", "/dev/video0"}, "/dev/video0"},
				{"", []string{"-webcam", "http://camera/image.jpg", "-no-webcam"}, ""},
			} {
				t.Setenv("KVM_EYE_WEBCAM", tc.env)
				fs, cfg := flags(cmd)
				if err := fs.Parse(tc.args); err != nil {
					t.Fatal(err)
				}
				if got := cfg.webcamDevice(); got != tc.want {
					t.Fatalf("env=%q args=%q: got %q, want %q", tc.env, tc.args, got, tc.want)
				}
			}
		})
	}
}

func TestKVMVideoAlone(t *testing.T) {
	for _, key := range []string{"KVM_EYE_WEBCAM", "KVM_EYE_JETKVM", "KVM_EYE_KVM_INPUT", "KVM_EYE_KVM_VIDEO"} {
		t.Setenv(key, "")
	}
	frame, err := os.ReadFile("../../internal/ocr/testdata/boot.jpg")
	if err != nil {
		t.Fatal(err)
	}
	video := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "image/jpeg")
		w.Write(frame)
	}))
	defer video.Close()
	for _, cmd := range []string{"doctor", "snapshot"} {
		fs, cfg := flags(cmd)
		if err := fs.Parse([]string{"-kvm-video", video.URL, "-tesseract", "none"}); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		var args []string
		if cmd == "snapshot" {
			args = []string{"display", filepath.Join(t.TempDir(), "display.jpg")}
		}
		code := run(ctx, cmd, args, cfg, slog.New(slog.DiscardHandler))
		cancel()
		if code != 0 {
			t.Fatalf("%s failed without a panel camera", cmd)
		}
		if cmd == "snapshot" {
			if got, err := os.ReadFile(args[1]); err != nil || !bytes.Equal(got, frame) {
				t.Fatal("expected the original KVM picture", err)
			}
		}
	}
}

func TestHelpOmitsPrivateVideoURLs(t *testing.T) {
	const viewer = "https://vdo.ninja/?view=private-camera&password=private-password"
	t.Setenv("KVM_EYE_WEBCAM", viewer)
	t.Setenv("KVM_EYE_KVM_INPUT", "https://private-controller/api/input")
	t.Setenv("KVM_EYE_JETKVM", "private-address")
	t.Setenv("KVM_EYE_KVM_VIDEO", "vdo:private-video")
	fs, cfg := flags("serve")
	var output bytes.Buffer
	fs.SetOutput(&output)
	fs.Usage()
	if strings.Contains(output.String(), "private-") {
		t.Fatal("usage includes a private viewer URL")
	}
	if cfg.device != viewer || cfg.video != "vdo:private-video" {
		t.Fatal("environment settings were lost")
	}
	if err := fs.Parse([]string{"-webcam", "/dev/video2", "-kvm-video", "none"}); err != nil || cfg.device != "/dev/video2" || cfg.video != "none" {
		t.Fatal("explicit arguments should override environment settings", err)
	}
}

func TestRejectEmptyAuthFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "empty.token")
	if err := os.WriteFile(path, []byte(" \n\t"), 0600); err != nil {
		t.Fatal(err)
	}
	var log bytes.Buffer
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	cfg := &config{noWebcam: true, listen: "127.0.0.1:0", authFile: path}
	if code := run(ctx, "serve", nil, cfg, slog.New(slog.NewTextHandler(&log, nil))); code == 0 || !strings.Contains(log.String(), "auth file") {
		t.Fatal("empty auth file should prevent startup", code, log.String())
	}
}

type still []byte

func (s still) Frame() ([]byte, time.Time, error)                    { return s, time.Now(), nil }
func (s still) Next(context.Context, uint64) ([]byte, uint64, error) { return s, 1, nil }
func (s still) Screenshot(context.Context, string) ([]byte, error)   { return s, nil }

func TestDisplaySnapshotOnStartup(t *testing.T) {
	frame := image.NewGray(image.Rect(0, 0, 640, 360))
	encode := func() still {
		var b bytes.Buffer
		if err := jpeg.Encode(&b, frame, nil); err != nil {
			t.Fatal(err)
		}
		return b.Bytes()
	}
	black := encode()
	draw.Draw(frame, image.Rect(64, 36, 576, 324), image.NewUniform(color.White), image.Point{}, draw.Src)
	panel := encode()
	for _, tc := range []struct {
		name     string
		video    eye.ScreenshotSource
		portable still
	}{
		{"black HDMI", black, black},
		{"camera alone", nil, panel},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := eye.New(panel, tc.video, eye.Options{}, nil)
			path := filepath.Join(t.TempDir(), "display.jpg")
			if code := snapshot(t.Context(), []string{"display", path}, e); code != 0 {
				t.Fatal("snapshot failed", code)
			}
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if !vision.Available {
				if !bytes.Equal(data, tc.portable) {
					t.Fatal("incorrect portable fallback")
				}
				return
			}
			cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
			if err != nil || cfg.Width != 1280 || cfg.Height != 720 {
				t.Fatalf("expected straightened panel, got %dx%d, %v", cfg.Width, cfg.Height, err)
			}
		})
	}
}
