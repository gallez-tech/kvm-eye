package main

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gallez-tech/kvm-eye/internal/eye"
	"github.com/gallez-tech/kvm-eye/internal/vision"
)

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
