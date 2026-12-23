package boot

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gallez-tech/kvm-eye/internal/activity"
	"github.com/gallez-tech/kvm-eye/internal/display"
	"github.com/gallez-tech/kvm-eye/internal/jetkvm"
	"github.com/gallez-tech/kvm-eye/internal/ocr"
)

type Config struct {
	Host, Path string
	Display    *display.Monitor
	OCR        *ocr.Engine
	Jet        *jetkvm.Client
	Activity   *activity.Log
}

// Health contains only derived signals. Keep raw text and endpoints out
// of dashboard responses and support exports.
type Health struct {
	LastReady time.Time `json:"last_ready,omitzero"`
	At        time.Time `json:"at,omitzero"`
	Frame     time.Time `json:"frame,omitzero"`
	Video     string    `json:"video"`
	Power     string    `json:"power"`
	SSH       string    `json:"ssh"`
	TCP       string    `json:"tcp"`
	LatencyMS int64     `json:"latency_ms"`
	Stage     string    `json:"stage"`
	Ready     bool      `json:"ready"`
	Watching  bool      `json:"watching"`
	Session   string    `json:"session,omitempty"`
	Started   time.Time `json:"started,omitzero"`
	Ended     time.Time `json:"ended,omitzero"`
	Outcome   string    `json:"outcome,omitempty"`
	Storage   string    `json:"storage"`
}

type Monitor struct {
	cfg               Config
	j                 *journal
	mu                sync.Mutex
	h                 Health
	wake              chan struct{}
	last              [32]byte
	retryOCR          bool
	seenBoot, sshDown bool
	cycles            int
	lastBoot          string
	failures          int
	snapshot          atomic.Pointer[Health]
	lastBackground    time.Time
}

func New(c Config) *Monitor {
	m := &Monitor{cfg: c, wake: make(chan struct{}, 1)}
	m.h = Health{Storage: "memory", Stage: "idle", Video: "unknown", TCP: "unknown", SSH: "unknown", Power: "unknown"}
	if c.Path != "" {
		m.h.Storage = "disk"
	}
	var err error
	m.j, err = open(c.Path)
	if err != nil {
		m.h.Storage = "unavailable"
	} else {
		var ms int64
		if m.j.db.QueryRow("SELECT at FROM events WHERE kind='watch' AND detail='ready' ORDER BY id DESC LIMIT 1").Scan(&ms) == nil {
			m.h.LastReady = time.UnixMilli(ms).UTC()
		}
	}
	m.publish()
	return m
}

// Dashboard reads never wait behind SQLite writes.
func (m *Monitor) publish()       { h := m.h; m.snapshot.Store(&h) }
func (m *Monitor) Status() Health { return *m.snapshot.Load() }

// Configuration records only public profile metadata, never connections.
func (m *Monitor) Configuration(metadata string) {
	if m.cfg.Path == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	defer m.publish()
	m.record("configuration", "Machine settings", metadata, nil)
}

func (m *Monitor) record(kind, detail, text string, img []byte) {
	if m.j == nil {
		return
	}
	id := ""
	if m.h.Watching {
		id = m.h.Session
	}
	if err := m.j.add(id, kind, detail, text, img); err != nil {
		m.h.Storage = "write error"
	}
}

func (m *Monitor) Watch(start bool) Health {
	m.mu.Lock()
	defer m.mu.Unlock()
	defer m.publish()
	if start && !m.h.Watching {
		m.failures = 0
		m.h.Session = rand.Text()
		m.h.Started = time.Now()
		m.h.Ended = time.Time{}
		m.h.Watching = true
		m.h.Outcome = ""
		m.h.Stage = "waiting for reboot"
		m.h.Ready = false
		m.last = [32]byte{}
		m.retryOCR = false
		m.seenBoot, m.sshDown, m.cycles, m.lastBoot = false, false, 0, ""
		m.record("watch", "started", "", nil)
		select {
		case m.wake <- struct{}{}:
		default:
		}
	} else if !start && m.h.Watching {
		m.finish("stopped")
	}
	return m.h
}

func (m *Monitor) finish(outcome string) {
	m.record("watch", outcome, "", nil)
	m.h.Watching = false
	m.h.Ended = time.Now()
	if outcome == "ready" {
		m.h.LastReady = m.h.Ended
	}
	m.h.Outcome = outcome
}

func (m *Monitor) Wait(ctx context.Context, seconds int) (Health, error) {
	if seconds == 0 {
		seconds = 120
	}
	if seconds < 1 || seconds > 600 {
		return Health{}, errors.New("timeout must be 1–600 seconds")
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(seconds)*time.Second)
	defer cancel()
	h := m.Status()
	if h.Session == "" {
		h = m.Watch(true)
	}
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	for {
		s := m.Status()
		if h.Session != s.Session {
			return s, errors.New("watch replaced")
		}
		if !s.Watching {
			return s, nil
		}
		select {
		case <-ctx.Done():
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				s.Outcome = "waiting"
				return s, nil
			}
			return s, ctx.Err()
		case <-tick.C:
		}
	}
}

func classify(text string) string {
	t := strings.ToLower(text)
	for _, p := range []struct {
		name  string
		terms []string
	}{
		{"kernel panic", []string{"kernel panic", "not syncing:"}},
		{"filesystem error", []string{"filesystem error", "file system errors", "unexpected inconsistency", "ext4-fs error", "failed to mount"}},
		{"emergency mode", []string{"emergency mode", "rescue mode", "maintenance password"}},
		{"disk unlock", []string{"enter passphrase", "unlock disk", "cryptsetup:"}},
		{"login", []string{"login:", "sign in to", "login prompt"}},
		{"kernel", []string{"loading linux", "loading initial ramdisk", "linux version ", "starting kernel"}},
		{"bootloader", []string{"gnu grub", "grub>", "systemd-boot", "boot menu"}},
		{"firmware", []string{"uefi bios", "bios setup", "american megatrends", "press del to enter"}},
	} {
		for _, term := range p.terms {
			if strings.Contains(t, term) {
				return p.name
			}
		}
	}
	return ""
}

func probe(ctx context.Context, host string) (tcp, ssh string, ms int64) {
	if host == "" {
		return "disabled", "disabled", 0
	}
	start := time.Now()
	c, err := (&net.Dialer{Timeout: 1200 * time.Millisecond}).DialContext(ctx, "tcp", net.JoinHostPort(host, "22"))
	if err != nil {
		return "unreachable", "unknown", 0
	}
	defer c.Close()
	ms = time.Since(start).Milliseconds()
	c.SetReadDeadline(time.Now().Add(time.Second))
	line, err := bufio.NewReaderSize(c, 512).ReadSlice('\n')
	if err == nil && strings.HasPrefix(string(line), "SSH-") {
		return "open", "available", ms
	}
	return "open", "no banner", ms
}

func (m *Monitor) sample(parent context.Context) {
	ctx, cancel := context.WithTimeout(parent, 6*time.Second)
	defer cancel()
	prev := m.Status()
	h := prev
	var wg sync.WaitGroup
	// Network timeouts must not consume the OCR budget.
	wg.Go(func() {
		h.Power = "unknown"
		if m.cfg.Jet != nil {
			t, stop := context.WithTimeout(ctx, time.Second)
			data, err := m.cfg.Jet.Call(t, "getATXState", nil)
			stop()
			var state struct {
				Power *bool `json:"power"`
			}
			if err == nil && json.Unmarshal(data, &state) == nil && state.Power != nil {
				h.Power = "off"
				if *state.Power {
					h.Power = "on"
				}
			}
		}
	})
	wg.Go(func() {
		if prev.Watching {
			h.TCP, h.SSH, h.LatencyMS = probe(ctx, m.cfg.Host)
		} else if m.cfg.Host != "" {
			h.TCP, h.SSH, h.LatencyMS = "idle", "idle", 0
		} else {
			h.TCP, h.SSH = "disabled", "disabled"
		}
	})
	h.Video = "disabled"
	var f display.Frame
	var text string
	retry := false
	var hash [32]byte
	if m.cfg.Display != nil {
		h.Video = "no signal"
		t, stop := context.WithTimeout(ctx, 2*time.Second)
		f, _ = m.cfg.Display.Current(t)
		stop()
		if f.Live && !f.Stale && len(f.Image) > 0 {
			h.Video = f.Source
			if f.Black {
				h.Video = "black"
			}
			h.Frame = f.CapturedAt
			hash = sha256.Sum256(f.Image)
			m.mu.Lock()
			changed := hash != m.last || m.retryOCR
			if !prev.Watching && (!m.lastBackground.IsZero() && (time.Since(m.lastBackground) < time.Minute || f.Change < 0.025 && time.Since(m.lastBackground) < 5*time.Minute)) {
				changed = false
				f.Image = nil
				hash = m.last
				retry = m.retryOCR
			}
			m.mu.Unlock()
			if changed && (prev.Watching || m.cfg.Path != "") && !f.Black && m.cfg.OCR != nil && m.cfg.OCR.Available {
				ocrCtx, stop := context.WithTimeout(parent, 6*time.Second)
				doc, err := m.cfg.OCR.Read(ocrCtx, f.Image, nil)
				stop()
				if err == nil {
					text = doc.Text
				} else {
					retry = true
				}
			}
		} else {
			f.Image = nil
		}
	}
	wg.Wait()
	if parent.Err() != nil {
		return
	}
	m.observe(h, text, f.Image, hash, retry)
}

func (m *Monitor) observe(h Health, text string, img []byte, hash [32]byte, retry bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	defer m.publish()
	old := m.h
	if old.Session != h.Session || old.Watching != h.Watching {
		return
	}
	h.At = time.Now()
	h.Storage = old.Storage
	m.h = h
	if old.SSH != h.SSH || old.Video != h.Video || old.Power != h.Power || old.TCP != h.TCP {
		m.record("health", "Video "+h.Video+" · Power "+h.Power+" · TCP "+h.TCP+" · SSH "+h.SSH, "", nil)
	}
	stage := classify(text)
	// Keep evidence even if recognition fails. Repeated failures on the
	// same picture should not fill the archive.
	if (hash != m.last || m.retryOCR && !retry && text != "") && len(img) > 0 && (h.Watching || m.cfg.Path != "") {
		m.record("screen", stage, text, img)
		if !h.Watching && !retry {
			m.lastBackground = h.At
		}
	}
	m.last, m.retryOCR = hash, retry
	if !h.Watching {
		return
	}
	if old.Video != "unknown" && old.Video != "disabled" && old.Video != "no signal" && h.Video == "no signal" {
		m.seenBoot = true
		m.h.Stage = "signal lost"
	}
	if stage != "" && stage != h.Stage {
		if stage == "firmware" || stage == "bootloader" || stage == "kernel" {
			m.seenBoot = true
			if m.lastBoot == "kernel" && stage != "kernel" {
				m.cycles++
			}
			m.lastBoot = stage
		}
		m.h.Stage = stage
		m.record("stage", stage, "", nil)
	}
	if h.TCP == "unreachable" {
		m.failures++
		if m.failures >= 3 || m.seenBoot || h.Power == "off" {
			m.sshDown = true
		}
	} else {
		m.failures = 0
	}
	if m.cycles >= 2 {
		m.finish("possible boot loop")
		return
	}
	if stage == "kernel panic" {
		m.finish(stage)
		return
	}
	// A banner already present when the watch starts is not evidence of
	// a reboot. Require a port outage or a boot sequence followed by login.
	returned := m.sshDown && h.SSH == "available"
	loggedIn := m.seenBoot && m.h.Stage == "login" && (h.SSH == "disabled" || h.SSH == "available")
	if returned || loggedIn {
		m.h.Ready = true
		m.finish("ready")
	} else if time.Since(h.Started) > 10*time.Minute {
		m.finish("timed out")
	}
}

func (m *Monitor) Run(ctx context.Context) {
	if m.j != nil {
		defer m.j.close()
	}
	var events <-chan activity.Event
	if m.cfg.Activity != nil && m.cfg.Path != "" {
		ch, cancel := m.cfg.Activity.Subscribe()
		defer cancel()
		events = ch
	}
	timer := time.NewTimer(0)
	defer timer.Stop()
	prune := time.NewTicker(time.Hour)
	defer prune.Stop()
	for {
		select {
		case <-ctx.Done():
			m.mu.Lock()
			if m.h.Watching {
				m.finish("interrupted")
				m.publish()
			}
			m.mu.Unlock()
			return
		case <-prune.C:
			if m.j != nil {
				_ = m.j.prune()
			}
			continue
		case e, ok := <-events:
			if !ok {
				events = nil
				continue
			}
			detail := e.Source + " " + e.Tool
			if e.Error {
				detail += " failed"
			}
			m.mu.Lock()
			m.record("activity", detail, "", nil)
			m.mu.Unlock()
			continue
		case <-timer.C:
		case <-m.wake:
		}
		m.sample(ctx)
		interval := 15 * time.Second
		if m.Status().Watching {
			interval = time.Second
		} else if m.cfg.Path != "" {
			interval = 5 * time.Second
		}
		timer.Reset(interval)
	}
}
