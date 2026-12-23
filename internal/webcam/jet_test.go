package webcam

import (
	"bytes"
	"context"
	"encoding/json"
	"image/jpeg"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/pion/webrtc/v4"
	"github.com/pion/webrtc/v4/pkg/media"
)

func TestJetVideo(t *testing.T) {
	data, err := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "testsrc2=size=160x96", "-frames:v", "1", "-threads", "1", "-c:v", "libx264", "-f", "h264", "pipe:1").Output()
	if err != nil {
		t.Skip("requires ffmpeg with libx264")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/webrtc/signaling/client" || r.Header.Get("Cookie") != "authToken=test" {
			t.Error("wrong endpoint or cookie")
			return
		}
		up := websocket.Upgrader{}
		ws, err := up.Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer ws.Close()
		var req struct {
			Type string
			Data struct{ SD []byte }
		}
		var offer webrtc.SessionDescription
		if ws.ReadJSON(&req) != nil || req.Type != "offer" || json.Unmarshal(req.Data.SD, &offer) != nil {
			t.Error("invalid offer")
			return
		}
		var setting webrtc.SettingEngine
		setting.SetIncludeLoopbackCandidate(true)
		setting.SetInterfaceFilter(func(name string) bool { return name == "lo" })
		pc, err := webrtc.NewAPI(webrtc.WithSettingEngine(setting)).NewPeerConnection(webrtc.Configuration{})
		if err != nil {
			t.Error(err)
			return
		}
		defer pc.Close()
		track, err := webrtc.NewTrackLocalStaticSample(webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeH264}, "video", "kvm")
		if err != nil {
			t.Error(err)
			return
		}
		if _, err = pc.AddTrack(track); err != nil {
			t.Error(err)
			return
		}
		if err = pc.SetRemoteDescription(offer); err != nil {
			t.Error(err)
			return
		}
		answer, err := pc.CreateAnswer(nil)
		if err != nil {
			t.Error(err)
			return
		}
		// JetKVM sends its answer first and trickles the remaining candidates.
		candidates := make(chan webrtc.ICECandidateInit, 8)
		pc.OnICECandidate(func(candidate *webrtc.ICECandidate) {
			if candidate != nil {
				candidates <- candidate.ToJSON()
			}
		})
		if err = pc.SetLocalDescription(answer); err != nil {
			t.Error(err)
			return
		}
		payload, _ := json.Marshal(answer)
		if err = ws.WriteJSON(map[string]any{"type": "answer", "data": payload}); err != nil {
			t.Error(err)
			return
		}
		ticker := time.NewTicker(50 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case candidate := <-candidates:
				if err = ws.WriteJSON(map[string]any{"type": "new-ice-candidate", "data": candidate}); err != nil {
					return
				}
			case <-ticker.C:
				_ = track.WriteSample(media.Sample{Data: data, Duration: 50 * time.Millisecond})
			}
		}
	}))
	defer srv.Close()
	defer cancel()
	c := New(Config{}, slog.Default())
	done := make(chan error, 1)
	changed := c.changed
	go func() { done <- c.ReceiveJet(ctx, srv.URL, "test") }()
	select {
	case err := <-done:
		t.Fatal(err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	case <-changed:
	}
	frame, _, err := c.Frame()
	if err != nil {
		t.Fatal(err)
	}
	img, err := jpeg.Decode(bytes.NewReader(frame))
	if err != nil || img.Bounds().Dx() != 160 {
		t.Fatal("failed to decode", err)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("stuck receiver")
	}
}
