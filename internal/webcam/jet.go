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
		return err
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
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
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
		return err
	}
	defer pc.Close()
	tr, err := pc.AddTransceiverFromKind(webrtc.RTPCodecTypeVideo, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly})
	if err != nil {
		return err
	}
	var codecs []webrtc.RTPCodecParameters
	for _, codec := range tr.Receiver().GetParameters().Codecs {
		if strings.EqualFold(codec.MimeType, webrtc.MimeTypeH264) {
			codecs = append(codecs, codec)
		}
	}
	if err = tr.SetCodecPreferences(codecs); err != nil {
		return err
	}
	if _, err = pc.CreateDataChannel("rpc", nil); err != nil {
		return err
	}
	var started atomic.Bool
	pc.OnTrack(func(t *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		if !started.CompareAndSwap(false, true) {
			return
		}
		defer cancel()
		_ = c.decodeTrack(ctx, t, pc)
	})
	pc.OnConnectionStateChange(func(s webrtc.PeerConnectionState) {
		if s == webrtc.PeerConnectionStateFailed || s == webrtc.PeerConnectionStateDisconnected {
			cancel()
		}
	})
	offer, err := pc.CreateOffer(nil)
	if err != nil {
		return err
	}
	gathered := webrtc.GatheringCompletePromise(pc)
	if err = pc.SetLocalDescription(offer); err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-gathered:
	}
	data, err := json.Marshal(pc.LocalDescription())
	if err != nil {
		return err
	}
	if err = ws.WriteJSON(map[string]any{"type": "offer", "data": map[string]string{"sd": base64.StdEncoding.EncodeToString(data)}}); err != nil {
		return err
	}
	for {
		var msg struct {
			Type  string
			Error json.RawMessage
			Data  json.RawMessage
		}
		if err = ws.ReadJSON(&msg); err != nil {
			return err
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
				return err
			}
		case "new-ice-candidate":
			var candidate webrtc.ICECandidateInit
			if err = json.Unmarshal(msg.Data, &candidate); err != nil {
				return err
			}
			if err = pc.AddICECandidate(candidate); err != nil {
				return err
			}
		case "error", "session-ended":
			return errors.New("JetKVM ended session")
		}
	}
}
