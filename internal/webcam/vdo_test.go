package webcam

import (
	"bytes"
	"context"
	"image/jpeg"
	"log/slog"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"
	"github.com/pion/webrtc/v4/pkg/media"
	"github.com/pion/webrtc/v4/pkg/media/ivfreader"
	vdoninja "github.com/steveseguin/ninjasdk/go"
	"github.com/steveseguin/ninjasdk/go/signalserver"
)

func TestViewerOptions(t *testing.T) {
	c := New(Config{Device: "vdo:https://video.example.org/?view=cam&room=lab&password=one%2520two&wss=signal.example.org"}, nil)
	u, err := c.viewer()
	if err != nil {
		t.Fatal(err)
	}
	o, err := c.viewerOptions(u)
	if err != nil || o.Password != "one two" || o.Salt != "example.org" || o.Host != "wss://signal.example.org" || u.Query().Get("room") != "lab" {
		t.Fatal("incorrect viewer settings", err)
	}
	c.cfg.Device = "https://vdo.ninja/?v=cam&nopassword"
	u, err = c.viewer()
	if err != nil {
		t.Fatal(err)
	}
	o, err = c.viewerOptions(u)
	if err != nil || !o.NoPassword || o.Salt != "vdo.ninja" || o.API != nil {
		t.Fatal("incorrect passwordless settings")
	}
	c.cfg.VDOInterface = "missing-vdo-interface"
	if err := c.Validate(); err == nil || !strings.Contains(err.Error(), c.cfg.VDOInterface) {
		t.Fatal("missing interface should fail at startup", err)
	}
	c.cfg.Device = "/dev/video0"
	if err := c.Validate(); err != nil {
		t.Fatal("VDO.Ninja interface affected local camera", err)
	}
}

func TestReceiver(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip(err)
	}
	for _, tc := range []struct{ codec, encoder, format string }{
		{"VP8", "libvpx", "ivf"}, {"H264", "libx264", "h264"}, {"VP9", "libvpx-vp9", "ivf"}, {"AV1", "libaom-av1", "ivf"},
	} {
		t.Run(tc.codec, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, "ffmpeg", "-v", "error", "-f", "lavfi", "-i", "testsrc2=size=160x96", "-frames:v", "1", "-threads", "1", "-c:v", tc.encoder, "-f", tc.format, "pipe:1")
			data, err := cmd.Output()
			if err != nil {
				t.Skipf("test encoder %s unavailable: %v", tc.encoder, err)
			}
			if tc.format == "ivf" {
				reader, _, err := ivfreader.NewWith(bytes.NewReader(data))
				if err != nil {
					t.Fatal(err)
				}
				data, _, err = reader.ParseNextFrame()
				if err != nil {
					t.Fatal(err)
				}
			}
			srv := httptest.NewServer(signalserver.New())
			defer srv.Close()
			c := New(Config{Device: "https://vdo.ninja/?view=cam&password=test+password", VDOInterface: "lo"}, slog.Default())
			u, err := c.viewer()
			if err != nil {
				t.Fatal(err)
			}
			opts, err := c.viewerOptions(u)
			if err != nil {
				t.Fatal(err)
			}
			opts.Host = "ws" + strings.TrimPrefix(srv.URL, "http")
			opts.TURN, opts.STUNServers = vdoninja.TURNDisabled, []string{}
			pub := vdoninja.New(opts)
			defer pub.Disconnect()
			if err := pub.Connect(ctx); err != nil {
				t.Fatal(err)
			}
			track, err := webrtc.NewTrackLocalStaticSample(webrtc.RTPCodecCapability{MimeType: "video/" + tc.codec}, "video", "cam")
			if err != nil {
				t.Fatal(err)
			}
			room := "lab"
			if tc.codec == "VP8" {
				room = ""
			}
			if _, err = pub.Publish(ctx, []webrtc.TrackLocal{track}, vdoninja.PublishOptions{StreamID: "cam", Room: room}); err != nil {
				t.Fatal(err)
			}
			changed := c.changed
			done := make(chan error, 1)
			go func() { done <- c.view(ctx, "cam", room, opts) }()
			ticker := time.NewTicker(50 * time.Millisecond)
			defer ticker.Stop()
			for {
				select {
				case <-ticker.C:
					if err := track.WriteSample(media.Sample{Data: data, Duration: 50 * time.Millisecond}); err != nil {
						t.Fatal(err)
					}
				case err := <-done:
					t.Fatalf("receiver ended: %v", err)
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				case <-changed:
					frame, _, err := c.Frame()
					if err != nil {
						t.Fatal(err)
					}
					img, err := jpeg.Decode(bytes.NewReader(frame))
					if err != nil || img.Bounds().Dx() != 160 || img.Bounds().Dy() != 96 {
						t.Fatal("invalid decoded frame", err)
					}
					c.mu.Lock()
					seq := c.seq
					changed = c.changed
					c.mu.Unlock()
					if seq < 2 {
						continue
					}
					stats := c.Stats()
					if stats.Link == nil || stats.Interface != "lo" || stats.State != "live" || !strings.EqualFold(stats.Codec, "video/"+tc.codec) || stats.Frames < 2 {
						t.Fatalf("incomplete WebRTC diagnostics: %+v", stats)
					}
					cancel()
					select {
					case <-done:
					case <-time.After(3 * time.Second):
						t.Fatal("receiver failed to stop")
					}
					return
				}
			}
		})
	}
}

func TestFFmpegOnlyRequiredForVDO(t *testing.T) {
	c := New(Config{Device: "vdo:cam", FFmpeg: t.TempDir() + "/missing"}, nil)
	if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "-ffmpeg") {
		t.Fatal(err)
	}
	c.cfg.Device = "/dev/video0"
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
}
