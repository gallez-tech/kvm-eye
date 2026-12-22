package webcam

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os/exec"
	"strings"
	"time"

	"github.com/pion/webrtc/v4"
	vdoninja "github.com/steveseguin/ninjasdk/go"
)

func (c *Camera) viewer() (*url.URL, error) {
	raw := c.cfg.Device
	if id, ok := strings.CutPrefix(raw, "vdo:"); ok {
		id = strings.TrimPrefix(id, "//")
		if strings.HasPrefix(id, "https://") || strings.HasPrefix(id, "http://") {
			raw = id
		} else {
			raw = "https://vdo.ninja/?view=" + url.QueryEscape(id)
		}
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || (u.Scheme != "https" && !(u.Scheme == "http" && u.Hostname() == "127.0.0.1")) {
		return nil, errors.New("expected an HTTPS VDO.Ninja viewer link")
	}
	q := u.Query()
	if !q.Has("view") {
		for _, key := range []string{"v", "V", "streamid", "pull"} {
			if id := q.Get(key); id != "" {
				q.Set("view", id)
				break
			}
		}
	}
	for _, key := range []string{"v", "V", "streamid", "pull"} {
		q.Del(key)
	}
	if len(q["view"]) != 1 || strings.TrimSpace(q.Get("view")) == "" || strings.Contains(q.Get("view"), ",") || q.Has("push") {
		return nil, errors.New("VDO.Ninja requires one ?view=streamID (use the viewer link)")
	}
	u.RawQuery = q.Encode()
	return u, nil
}

func (c *Camera) ffmpeg() (string, error) {
	name := c.cfg.FFmpeg
	if name == "" {
		name = "ffmpeg"
	}
	path, err := exec.LookPath(name)
	if err != nil {
		return "", errors.New("VDO.Ninja requires FFmpeg (set -ffmpeg)")
	}
	return path, nil
}

func (c *Camera) viewerOptions(u *url.URL) (vdoninja.Options, error) {
	q := u.Query()
	opts := vdoninja.Options{Salt: q.Get("salt"), ViewRetryInterval: 10 * time.Second}
	if opts.Salt == "" {
		labels := strings.Split(u.Hostname(), ".")
		opts.Salt = strings.Join(labels[max(0, len(labels)-2):], ".")
	}
	opts.NoPassword = q.Has("nopassword") || q.Has("nopass") || q.Has("nopw") || q.Has("p0")
	for _, key := range []string{"password", "pass", "pw", "p"} {
		if !q.Has(key) {
			continue
		}
		pass := q.Get(key)
		if pass == "" {
			return opts, errors.New("VDO.Ninja password prompt requires a password in the viewer link")
		}
		opts.NoPassword = pass == "false" || pass == "off" || pass == "0"
		// Browser links may encode the password twice. The SDK takes raw text.
		if raw, err := url.PathUnescape(pass); err == nil {
			pass = raw
		}
		opts.Password = pass
		break
	}
	if host := q.Get("wss"); host != "" {
		if !strings.Contains(host, "://") {
			host = "wss://" + host
		}
		endpoint, err := url.Parse(host)
		if err != nil || endpoint.Hostname() == "" || endpoint.User != nil || endpoint.Fragment != "" || (endpoint.Scheme != "wss" && endpoint.Scheme != "ws") {
			return opts, errors.New("invalid VDO.Ninja signaling endpoint")
		}
		opts.Host = host
	}
	if err := configureICE(c.cfg.ICEFile, &opts); err != nil {
		return opts, err
	}
	name := c.cfg.VDOInterface
	if name == "auto" {
		name = routeInterface()
	}
	c.mu.Lock()
	c.stats.iface = name
	c.mu.Unlock()
	if name != "" {
		iface, err := net.InterfaceByName(name)
		if err != nil {
			return opts, fmt.Errorf("VDO.Ninja interface %q: %w", name, err)
		}
		var se webrtc.SettingEngine
		se.SetIncludeLoopbackCandidate(iface.Flags&net.FlagLoopback != 0)
		se.SetInterfaceFilter(func(candidate string) bool { return candidate == name })
		opts.API = webrtc.NewAPI(webrtc.WithSettingEngine(se))
	}
	return opts, nil
}

func (c *Camera) receiveVDO(ctx context.Context) error {
	u, err := c.viewer()
	if err != nil {
		return err
	}
	opts, err := c.viewerOptions(u)
	if err != nil {
		return err
	}
	return c.view(ctx, u.Query().Get("view"), u.Query().Get("room"), opts)
}

func (c *Camera) view(ctx context.Context, id, room string, opts vdoninja.Options) error {
	sdk := vdoninja.New(opts)
	defer sdk.Disconnect()
	video := make(chan vdoninja.Event, 1)
	sdk.On(vdoninja.EventTrack, func(ev vdoninja.Event) {
		if ev.Track.Kind() == webrtc.RTPCodecTypeVideo {
			select {
			case video <- ev:
			default:
			}
		}
	})
	if err := sdk.Connect(ctx); err != nil {
		return errors.New("VDO.Ninja signaling connection failed")
	}
	if room != "" {
		if err := sdk.JoinRoom(ctx, room); err != nil {
			return errors.New("VDO.Ninja room join failed")
		}
	}
	_, err := sdk.View(ctx, id, vdoninja.ViewOptions{Audio: vdoninja.Bool(false), Downloads: vdoninja.Bool(false)})
	if err != nil && !errors.Is(err, vdoninja.ErrStreamNotYetAvailable) {
		return errors.New("VDO.Ninja stream request failed")
	}
	// The SDK keeps pending requests alive even when View times out.
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(45 * time.Second):
		return errors.New("VDO.Ninja: no video track")
	case ev := <-video:
		conn := sdk.Connection(ev.UUID, ev.ConnectionType)
		if conn == nil {
			return errors.New("VDO.Ninja peer disconnected")
		}
		c.mu.Lock()
		c.stats.codec = ev.Track.Codec().MimeType
		c.stats.quality = func() *vdoninja.PeerQuality { return sdk.PeerQualityOf(ev.UUID) }
		c.mu.Unlock()
		defer func() {
			c.mu.Lock()
			c.stats.quality = nil
			c.stats.codec = ""
			c.mu.Unlock()
		}()
		return c.decodeTrack(ctx, ev.Track, conn.PeerConnection())
	}
}
