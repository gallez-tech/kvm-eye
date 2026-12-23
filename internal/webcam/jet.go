package webcam

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
	"github.com/pion/webrtc/v4"
)

// ReceiveJet opens a single local JetKVM session. A new offer can displace
// another viewer, so never reconnect without an explicit user request.
func (c *Camera) ReceiveJet(ctx context.Context, base, session string) error {
	if _, err := c.ffmpeg(); err != nil {
		return errors.New("JetKVM live view requires FFmpeg (set -ffmpeg)")
	}
	u, err := url.Parse(base)
	if err != nil || u.Host == "" || u.User != nil || u.Scheme != "http" && u.Scheme != "https" {
		return errors.New("invalid JetKVM endpoint")
	}
	name := "authToken"
	if u.Scheme == "https" {
		u.Scheme = "wss"
		name = "__Secure-authToken"
	} else {
		u.Scheme = "ws"
	}
	u.RawQuery = ""
	u.Fragment = ""
	header := http.Header{}
	if session != "" {
		cookie := http.Cookie{Name: name, Value: session}
		if cookie.Valid() != nil || strings.HasPrefix(session, "jk_") {
			return errors.New("expected local web session")
		}
		header.Set("Cookie", cookie.String())
	}
	dial := websocket.Dialer{HandshakeTimeout: 6 * time.Second}
	ws, resp, err := dial.DialContext(ctx, u.JoinPath("webrtc/signaling/client").String(), header)
	if err != nil {
		if resp != nil {
			resp.Body.Close()
		}
		return errors.New("JetKVM signaling unavailable, check local session")
	}
	defer ws.Close()
	ws.SetReadLimit(1 << 20)
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	defer context.AfterFunc(ctx, func() { ws.Close() })()
	var setting webrtc.SettingEngine
	// Restrict host candidates to the signaling route, including on hosts
	// with many container networks. Don't advertise unrelated addresses.
	if local, ok := ws.LocalAddr().(*net.TCPAddr); ok {
		setting.SetIncludeLoopbackCandidate(local.IP.IsLoopback())
		setting.SetIPFilter(func(ip net.IP) bool { return ip.Equal(local.IP) })
	}
	pc, err := webrtc.NewAPI(webrtc.WithSettingEngine(setting)).NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		return errors.New("JetKVM WebRTC negotiation failed")
	}
	defer pc.Close()
	tr, err := pc.AddTransceiverFromKind(webrtc.RTPCodecTypeVideo, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly})
	if err != nil {
		return errors.New("JetKVM WebRTC negotiation failed")
	}
	var codecs []webrtc.RTPCodecParameters
	for _, codec := range tr.Receiver().GetParameters().Codecs {
		if strings.EqualFold(codec.MimeType, webrtc.MimeTypeH264) {
			codecs = append(codecs, codec)
		}
	}
	if err = tr.SetCodecPreferences(codecs); err != nil {
		return errors.New("JetKVM WebRTC negotiation failed")
	}
	if _, err = pc.CreateDataChannel("rpc", nil); err != nil {
		return errors.New("JetKVM WebRTC negotiation failed")
	}
	var started atomic.Bool
	pc.OnTrack(func(t *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		if !started.CompareAndSwap(false, true) {
			return
		}
		if err := c.decodeTrack(ctx, t, pc); err != nil {
			cancel(errors.New("JetKVM H.264 decoder stopped, check FFmpeg and video signal"))
		}
	})
	pc.OnConnectionStateChange(func(s webrtc.PeerConnectionState) {
		if s == webrtc.PeerConnectionStateFailed || s == webrtc.PeerConnectionStateDisconnected {
			cancel(errors.New("JetKVM ICE connection lost"))
		}
	})
	offer, err := pc.CreateOffer(nil)
	if err != nil {
		return errors.New("JetKVM WebRTC negotiation failed")
	}
	gathered := webrtc.GatheringCompletePromise(pc)
	if err = pc.SetLocalDescription(offer); err != nil {
		return errors.New("JetKVM WebRTC negotiation failed")
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-gathered:
	}
	data, err := json.Marshal(pc.LocalDescription())
	if err != nil {
		return errors.New("JetKVM WebRTC negotiation failed")
	}
	if err = ws.WriteJSON(map[string]any{"type": "offer", "data": map[string]string{"sd": base64.StdEncoding.EncodeToString(data)}}); err != nil {
		return errors.New("JetKVM WebRTC negotiation failed")
	}
	for {
		var msg struct {
			Type  string
			Error json.RawMessage
			Data  json.RawMessage
		}
		if err = ws.ReadJSON(&msg); err != nil {
			if cause := context.Cause(ctx); cause != nil {
				return cause
			}
			switch {
			case websocket.IsCloseError(err, 4003):
				return errors.New("JetKVM local session expired")
			case websocket.IsCloseError(err, 4421):
				return errors.New("JetKVM rejected the host name")
			}
			return errors.New("JetKVM signaling connection closed")
		}
		if len(msg.Error) > 0 {
			return errors.New("JetKVM rejected session")
		}
		switch msg.Type {
		case "answer":
			var raw []byte
			var answer webrtc.SessionDescription
			if json.Unmarshal(msg.Data, &raw) != nil || json.Unmarshal(raw, &answer) != nil || answer.Type != webrtc.SDPTypeAnswer {
				return errors.New("invalid JetKVM answer")
			}
			if err = pc.SetRemoteDescription(answer); err != nil {
				return errors.New("JetKVM WebRTC negotiation failed")
			}
		case "new-ice-candidate":
			var candidate webrtc.ICECandidateInit
			if json.Unmarshal(msg.Data, &candidate) != nil || candidate.Candidate == "" || pc.AddICECandidate(candidate) != nil {
				c.log.Warn("skipping invalid JetKVM ICE candidate")
			}
		case "error", "session-ended":
			return errors.New("JetKVM ended session")
		}
	}
}
