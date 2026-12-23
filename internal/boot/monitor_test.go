package boot

import (
	"context"
	"crypto/sha256"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func testMonitor(t *testing.T, path string) *Monitor {
	t.Helper()
	m := New(Config{Path: path})
	if m.j == nil {
		t.Fatal("database unavailable")
	}
	t.Cleanup(func() { m.j.close() })
	return m
}
func observe(m *Monitor, txt, tcp, ssh string) {
	h := m.Status()
	h.TCP, h.SSH = tcp, ssh
	m.observe(h, txt, []byte(txt), sha256.Sum256([]byte(txt)), false)
}
func TestEvidence(t *testing.T) {
	m := testMonitor(t, "")
	m.Watch(true)
	observe(m, "desktop login:", "open", "available")
	if m.Status().Ready {
		t.Fatal("pre-existing SSH treated as reboot")
	}
	observe(m, "GNU GRUB", "unreachable", "unknown")
	observe(m, "Loading Linux", "open", "no banner")
	if m.Status().Ready {
		t.Fatal("open TCP is not SSH")
	}
	observe(m, "", "open", "available")
	if h := m.Status(); !h.Ready || h.Watching || h.Outcome != "ready" {
		t.Fatal(h)
	}
	m.Watch(true)
	observe(m, "Boot Menu", "disabled", "disabled")
	observe(m, "login:", "disabled", "disabled")
	if !m.Status().Ready {
		t.Fatal(m.Status())
	}
	m.Watch(true)
	observe(m, "Kernel panic - not syncing: error", "disabled", "disabled")
	if h := m.Status(); h.Outcome != "kernel panic" || h.Ready || h.Watching {
		t.Fatal(h)
	}
	m.Watch(true)
	for range 3 {
		observe(m, "GNU GRUB", "disabled", "disabled")
		observe(m, "Loading Linux", "disabled", "disabled")
	}
	if m.Status().Outcome != "possible boot loop" {
		t.Fatal(m.Status())
	}
	for phrase, want := range map[string]string{"Emergency mode": "emergency mode", "Enter passphrase": "disk unlock", "EXT4-fs error": "filesystem error", "UEFI BIOS": "firmware"} {
		if classify(phrase) != want {
			t.Fatal(phrase)
		}
	}
}
func TestJournalRestartAndExpiry(t *testing.T) {
	path := filepath.Join(t.TempDir(), "private", "log ?#.sqlite")
	m := testMonitor(t, path)
	m.Watch(true)
	observe(m, "GNU GRUB", "disabled", "disabled")
	observe(m, "login:", "disabled", "disabled")
	m.Watch(false)
	m.j.close()
	st, err := os.Stat(path)
	if err != nil || st.Mode().Perm() != 0600 {
		t.Fatal(err)
	}
	n := testMonitor(t, path)
	if n.Status().LastReady.IsZero() {
		t.Fatal("missing last readiness timestamp")
	}
	rows, err := n.Events("grub", true)
	if err != nil || len(rows) != 1 || !rows[0].Image {
		t.Fatal(rows, err)
	}
	img, err := n.Image(rows[0].ID)
	if err != nil || string(img) != "GNU GRUB" {
		t.Fatal(err)
	}
	n.Watch(true)
	rows, err = n.Events("grub", true)
	if err != nil || len(rows) != 0 {
		t.Fatal("mixed sessions", rows, err)
	}
	if _, err = n.j.db.Exec("UPDATE events SET at=0"); err != nil {
		t.Fatal(err)
	}
	if err = n.j.prune(); err != nil {
		t.Fatal(err)
	}
	if rows, err = n.Events("", false); err != nil || len(rows) > 0 {
		t.Fatal("expiry failed", err)
	}
	n.j.close()
	os.Chmod(path, 0644)
	if bad := New(Config{Path: path}); bad.Status().Storage != "unavailable" {
		t.Fatal("unsafe database accepted")
	}
}
func TestWaitStopAndStaleSample(t *testing.T) {
	m := testMonitor(t, "")
	old := m.Watch(true)
	m.Watch(false)
	m.Watch(true)
	m.observe(old, "kernel panic", nil, [32]byte{}, false)
	if !m.Status().Watching {
		t.Fatal("stale observation")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	defer cancel()
	if _, err := m.Wait(ctx, 10); err == nil {
		t.Fatal("ignored cancellation")
	}
	m.Watch(false)
	if m.Status().Outcome != "stopped" {
		t.Fatal(m.Status())
	}
}

func TestEntryAndPayloadLimits(t *testing.T) {
	m := testMonitor(t, "")
	db := m.j.db
	if _, err := db.Exec(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i<2050)
 INSERT INTO events(at,session,kind,detail,content) SELECT ?,'','activity','','' FROM n`, time.Now().UnixMilli()); err != nil {
		t.Fatal(err)
	}
	if err := m.j.prune(); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := db.QueryRow("SELECT count(*) FROM events").Scan(&count); err != nil || count != 1000 {
		t.Fatal(count, err)
	}
	if err := m.j.add("", "screen", "", "", make([]byte, 8<<20+1)); err != nil {
		t.Fatal(err)
	}
	events, err := m.Events("", false)
	if err != nil || len(events) != 100 || events[0].Image {
		t.Fatal("oversized image retained or unbounded results", err)
	}
}

func TestTransientAndCompletedWatch(t *testing.T) {
	m := testMonitor(t, "")
	start := m.Watch(true)
	observe(m, "", "unreachable", "unknown")
	observe(m, "", "open", "available")
	if m.Status().Ready {
		t.Fatal("one failed probe ended watch")
	}
	for range 3 {
		observe(m, "", "unreachable", "unknown")
	}
	observe(m, "", "open", "available")
	h, err := m.Wait(t.Context(), 1)
	if err != nil || !h.Ready || h.Session != start.Session {
		t.Fatal(h, err)
	}
}

func TestOCRRetryKeepsEvidence(t *testing.T) {
	m := testMonitor(t, "")
	m.Watch(true)
	image := []byte("static screen")
	hash := sha256.Sum256(image)
	for range 3 {
		m.observe(m.Status(), "", image, hash, true)
	}
	events, err := m.Events("", true)
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, e := range events {
		if e.Image {
			count++
		}
	}
	if count != 1 || !m.retryOCR {
		t.Fatal("expected one image and pending retry", events)
	}
	m.observe(m.Status(), "GNU GRUB", image, hash, false)
	if m.retryOCR || m.Status().Stage != "bootloader" {
		t.Fatal(m.Status())
	}
}
