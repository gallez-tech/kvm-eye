package main

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gallez-tech/kvm-eye/internal/machines"
)

func TestSavedMachineOverridesAmbientDevices(t *testing.T) {
	t.Setenv("KVM_EYE_JETKVM", "unreachable.invalid")
	t.Setenv("KVM_EYE_WEBCAM", "/dev/video99")
	t.Setenv("KVM_EYE_KVM_INPUT", "https://unreachable.invalid")
	t.Setenv("KVM_EYE_KVM_VIDEO", "http://unreachable.invalid/image")
	t.Setenv("KVM_EYE_INPUT_TOKEN", "unrelated")
	t.Setenv("JETKVM_TOKEN", "unrelated")
	frame, err := os.ReadFile("../../internal/ocr/testdata/boot.jpg")
	if err != nil {
		t.Fatal(err)
	}
	jet := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/api/screenshot" || r.Header.Get("Authorization") != "Bearer saved" {
			t.Errorf("wrong target, request or credentials: %s %s", r.Method, r.URL.Path)
		}
		w.Write(frame)
	}))
	defer jet.Close()
	dir := t.TempDir()
	s := machines.Store(filepath.Join(dir, "config.json"))
	p, err := (machines.Draft{Info: machines.Info{ID: "desktop", Name: "Desktop", Input: "none", Video: "jetkvm", Camera: "none", History: "2m"}, Connections: machines.Connections{JetKVM: jet.URL, JetToken: "saved"}}).Build(machines.Profile{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Save(machines.Inventory{}, p.ID, &p); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "display.jpg")
	if code := cli([]string{"snapshot", "-config", string(s), "-machine", "desktop", "hdmi", path}, io.Discard, io.Discard); code != 0 {
		t.Fatal("snapshot failed")
	}
	if data, err := os.ReadFile(path); err != nil || !bytes.Equal(frame, data) {
		t.Fatal("wrong picture", err)
	}
	_, cfg := flags("serve")
	if cfg.dashboard() {
		t.Fatal("ambient device should keep direct mode")
	}
	log := slog.New(slog.DiscardHandler)
	con, err := cfg.profileServer(p, nil, nil, "", log)
	if err != nil || !con.Eye.HasVideo() || con.Eye.Cam != nil || con.Controls.Input != nil || con.Controls.Jet != nil || con.Controls.Pointer || !con.Eye.Display.Enabled() {
		t.Fatal("view-only profile leaked controller capabilities", err)
	}
	first := cfg.forMachine(p)
	p.ID = "second"
	second := cfg.forMachine(p)
	if first.history != 2*time.Minute || first.calibrationDir == second.calibrationDir || cfg.calibrationDir == first.calibrationDir {
		t.Fatal("machine-specific settings not isolated")
	}
}

func TestProbeReusesCamera(t *testing.T) {
	_, cfg := flags("serve")
	log := slog.New(slog.DiscardHandler)
	p, err := (machines.Draft{Info: machines.Info{ID: "work", Name: "Laptop", Input: "none", Video: "v4l2", Camera: "v4l2"}, Connections: machines.Connections{Video: "/dev/video2", Camera: "/dev/video2"}}).Build(machines.Profile{})
	if err != nil {
		t.Fatal(err)
	}
	running, err := cfg.profileServer(p, nil, nil, "", log)
	if err != nil {
		t.Fatal(err)
	}
	probe, err := cfg.profileServer(p, nil, running.Console, "", log)
	if err != nil || len(probe.Feeds()) != 1 || probe.Feeds()[0] != running.Feeds()[0] {
		t.Fatal("duplicate USB receiver", err)
	}
	// No receiver should have to start for this probe.
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	wait := probe.StartFeeds(ctx, running.Console)
	wait()
	if ctx.Err() != nil {
		t.Fatal("borrowed camera was started again")
	}
}

func TestDashboardCLI(t *testing.T) {
	for _, k := range []string{"KVM_EYE_JETKVM", "KVM_EYE_KVM_VIDEO", "KVM_EYE_KVM_INPUT", "KVM_EYE_WEBCAM", "KVM_EYE_AUTH_FILE"} {
		t.Setenv(k, "")
	}
	_, cfg := flags("serve")
	if !cfg.dashboard() {
		t.Fatal("empty setup must use the dashboard")
	}
	for _, addr := range []string{"0.0.0.0:8090", ":8090", "[::]:8090", "127.attacker.invalid:8090", "localhost.example:8090"} {
		msg := invokeCLI(t, 1, "serve", "-listen", addr)
		if !strings.Contains(msg, "-auth-file") {
			t.Fatal("expected network authentication requirement", msg)
		}
	}
	invokeCLI(t, 2, "serve", "-config", "devices.json", "-jetkvm", "wrong")
	invokeCLI(t, 2, "doctor", "-machine", "one", "-kvm-input", "http://wrong")
	invokeCLI(t, 1, "serve", "-config", filepath.Join(t.TempDir(), "missing.json"), "-machine", "one")
	for _, shell := range shells {
		completion := invokeCLI(t, 0, "completion", shell)
		if !strings.Contains(completion, "machine") || !strings.Contains(completion, "config") {
			t.Fatal("missing completion", shell)
		}
	}
}

func TestMachineSettingsOverrides(t *testing.T) {
	_, cfg := flags("serve")
	cfg.maxUploadBytes = 50 << 20
	cfg.activityImages = true
	original := *cfg
	p := machines.Profile{Info: machines.Info{ID: "test", Settings: machines.Settings{
		Size: "640x480", FPS: 12, VDOInterface: "auto", Confidence: 65, OCRLang: "fra", UploadMiB: 80, ActivityImages: "off",
	}}}
	c := cfg.forMachine(p)
	if c.size != "640x480" || c.fps != 12 || c.vdoInterface != "auto" || c.minConf != 0.65 || c.language != "fra" || c.maxUploadBytes != 50<<20 || c.activityImages {
		t.Fatal("incorrect overrides")
	}
	p.Settings = machines.Settings{UploadMiB: 3, OCRLang: "none"}
	c = cfg.forMachine(p)
	if c.maxUploadBytes != 3<<20 || c.tesseract != "none" || !c.activityImages || c.fps != original.fps || *cfg != original {
		t.Fatal("settings leaked or failed to inherit host defaults")
	}
}
