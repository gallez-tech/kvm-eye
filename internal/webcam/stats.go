package webcam

import (
	"bytes"
	"context"
	"image/jpeg"
	"time"

	vdoninja "github.com/steveseguin/ninjasdk/go"
)

// Stats deliberately excludes source URLs, stream names, ICE addresses and
// raw upstream errors. Only return fields safe for a diagnostic report.
type Stats struct {
	Kind       string `json:"kind"`
	State      string `json:"state"`
	Frames     uint64 `json:"frames"`
	Reconnects uint64 `json:"reconnects"`
	AgeMS      *int64 `json:"age_ms,omitempty"`
	Width      int    `json:"width,omitempty"`
	Height     int    `json:"height,omitempty"`
	Interface  string `json:"interface,omitempty"`
	CustomICE  bool   `json:"custom_ice,omitempty"`
	Codec      string `json:"codec,omitempty"`
	Link       *Link  `json:"link,omitempty"`
}

type Link struct {
	Pair     string   `json:"pair,omitempty"`
	Relayed  bool     `json:"relayed"`
	RTT      float64  `json:"rtt_ms,omitempty"`
	Loss     *float64 `json:"loss_rate,omitempty"`
	Received uint64   `json:"bytes_received"`
}

type receiverStats struct {
	reconnects   uint64
	iface, codec string
	quality      func() *vdoninja.PeerQuality
}

func (c *Camera) Stats() Stats {
	c.mu.Lock()
	data, at, seq, err, stats := c.frame, c.at, c.seq, c.err, c.stats
	c.mu.Unlock()
	s := Stats{Kind: c.Kind(), State: "waiting", Frames: seq, Reconnects: stats.reconnects, Interface: stats.iface, Codec: stats.codec}
	if s.Kind == "vdo" {
		s.CustomICE = c.cfg.ICEFile != ""
	}
	if !at.IsZero() {
		age := time.Since(at).Milliseconds()
		s.AgeMS = &age
		cfg, decodeErr := jpeg.DecodeConfig(bytes.NewReader(data))
		switch {
		case decodeErr != nil:
			s.State = "invalid"
		case age > 5000:
			s.State = "stale"
		default:
			s.State = "live"
		}
		s.Width, s.Height = cfg.Width, cfg.Height
	}
	if err != nil {
		s.State = "reconnecting"
	}
	if stats.quality != nil {
		if q := stats.quality(); q != nil {
			s.Link = &Link{Pair: q.CandidatePairType, Relayed: q.Relayed, RTT: q.RTTMs, Loss: q.LossRate, Received: q.BytesReceived}
		}
	}
	return s
}

// WaitReady waits for either an initial frame or the first connection error.
func (c *Camera) WaitReady(ctx context.Context) {
	c.mu.Lock()
	ch, ready := c.changed, c.frame != nil || c.err != nil
	c.mu.Unlock()
	if !ready {
		select {
		case <-ctx.Done():
		case <-ch:
		}
	}
}
