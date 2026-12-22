package webcam

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"strings"

	"github.com/pion/stun/v4"
	"github.com/pion/webrtc/v4"
	vdoninja "github.com/steveseguin/ninjasdk/go"
)

// Supplying a file replaces both hosted defaults. An omitted or empty list
// means disabled, so a private deployment never falls back to public servers.
func configureICE(path string, opts *vdoninja.Options) error {
	if path == "" {
		return nil
	}
	f, err := os.Open(path)
	if err != nil {
		return errors.New("cannot open VDO.Ninja ICE settings")
	}
	defer f.Close()
	const limit = 64 << 10
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || len(data) > limit {
		return errors.New("invalid or oversized ICE settings")
	}
	var config *struct {
		STUN []string `json:"stun"`
		TURN []struct {
			URLs       []string `json:"urls"`
			Username   string   `json:"username"`
			Credential string   `json:"credential"`
		} `json:"turn"`
		RelayOnly bool `json:"relay_only"`
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if d.Decode(&config) != nil || config == nil || d.Decode(new(any)) != io.EOF {
		return errors.New("expected VDO.Ninja ICE settings with stun, turn and relay_only")
	}
	valid := func(raw string, turn bool) bool {
		if strings.ContainsAny(raw, "@# \t\r\n") {
			return false
		}
		u, err := stun.ParseURI(raw)
		return err == nil && u.Port > 0 && u.Port <= 65535 && (u.Scheme == stun.SchemeTypeTURN || u.Scheme == stun.SchemeTypeTURNS) == turn
	}
	opts.STUNServers = []string{}
	for _, u := range config.STUN {
		if !valid(u, false) {
			return errors.New("invalid STUN server URL")
		}
		opts.STUNServers = append(opts.STUNServers, u)
	}
	opts.TURN = vdoninja.TURNDisabled
	for _, s := range config.TURN {
		if len(s.URLs) == 0 || s.Username == "" || s.Credential == "" {
			return errors.New("TURN requires urls, username and credential")
		}
		for _, u := range s.URLs {
			if !valid(u, true) {
				return errors.New("invalid TURN server URL")
			}
		}
		opts.TURN = vdoninja.TURNCustom
		opts.TURNServers = append(opts.TURNServers, webrtc.ICEServer{URLs: s.URLs, Username: s.Username, Credential: s.Credential})
	}
	if config.RelayOnly && len(config.TURN) == 0 {
		return errors.New("relay_only requires a TURN server")
	}
	opts.ForceTURN = config.RelayOnly
	return nil
}

// routeInterface asks the kernel which local address it would use for an
// off-link destination. Connecting a UDP socket does not send any datagrams.
func routeInterface() string {
	for _, addr := range []string{"192.0.2.1:9", "[2001:db8::1]:9"} {
		conn, err := net.Dial("udp", addr)
		if err != nil {
			continue
		}
		ip := conn.LocalAddr().(*net.UDPAddr).IP
		conn.Close()
		ifaces, _ := net.Interfaces()
		for _, iface := range ifaces {
			addrs, _ := iface.Addrs()
			for _, a := range addrs {
				if n, ok := a.(*net.IPNet); ok && n.IP.Equal(ip) {
					return iface.Name
				}
			}
		}
	}
	return ""
}
