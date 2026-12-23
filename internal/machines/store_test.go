package machines

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"testing"
)

func sampleDraft() Draft {
	return Draft{Info: Info{ID: "desktop", Name: "Desktop", Input: "http", Video: "jetkvm", Camera: "vdo", History: "3m"},
		Connections: Connections{JetKVM: "private-address", JetToken: "private-jet", Input: "http://private-host/api/input", InputToken: "private-http", Camera: "https://vdo.ninja/?view=private-id&password=private-pass"}}
}

func TestInventoryRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state", "machines.json")
	s := Store(path)
	current, err := s.Load()
	if err != nil || len(current) != 0 {
		t.Fatal(current, err)
	}
	p, err := sampleDraft().Build(Profile{})
	if err != nil {
		t.Fatal(err)
	}
	saved, err := s.Save(current, p.ID, &p)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{path, s.private(p.Revision)} {
		st, err := os.Stat(name)
		if err != nil || st.Mode().Perm() != 0600 {
			t.Fatal(name, st, err)
		}
	}
	meta, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(p)
	for _, data := range [][]byte{meta, encoded} {
		if bytes.Contains(data, []byte("private-")) || bytes.Contains(data, []byte("password")) {
			t.Fatal("connection details exposed")
		}
	}
	actual, err := s.Load()
	if err != nil || !maps.Equal(saved, actual) {
		t.Fatal("round trip", err)
	}
	draft := Draft{Info: p.Info}
	draft.Name = "New name"
	q, err := draft.Build(p)
	if err != nil || q.Revision == p.Revision || q.Connections != p.Connections {
		t.Fatal("edit dropped credentials", err)
	}
	if _, err := s.Save(current, p.ID, &q); !errors.Is(err, ErrConflict) {
		t.Fatal("stale write", err)
	}
	next, err := s.Save(saved, p.ID, &q)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(s.private(p.Revision)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("old secrets remain", err)
	}
	if _, err := s.Save(next, q.ID, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(s.private(q.Revision)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("secrets not removed", err)
	}
	if empty, err := s.Load(); err != nil || len(empty) != 0 {
		t.Fatal(err)
	}
}

func TestConnectionChanges(t *testing.T) {
	p, _ := sampleDraft().Build(Profile{})
	d := Draft{Info: p.Info, Connections: Connections{JetKVM: "new-host", Input: "http://new-host/input"}}
	q, err := d.Build(p)
	if err != nil || q.Connections.InputToken != "" || q.Connections.JetToken != "" {
		t.Fatal("credentials crossed machines", err)
	}
	d = Draft{Info: p.Info, ClearInputToken: true, ClearJetToken: true}
	q, err = d.Build(p)
	if err != nil || q.Connections.InputToken != "" || q.Connections.JetToken != "" {
		t.Fatal("credentials not cleared", err)
	}
	d = sampleDraft()
	d.Input = "none"
	d.Camera = "none"
	q, err = d.Build(p)
	if err != nil || q.Connections.Input != "" || q.Connections.InputToken != "" || q.Connections.Camera != "" {
		t.Fatal("disabled source retained", err)
	}
}

func TestInvalidProfile(t *testing.T) {
	for _, id := range []string{"", "..", "../../escape", "foo/bar", "a%2fb", "A", "white space", "-option"} {
		d := sampleDraft()
		d.ID = id
		if _, err := d.Build(Profile{}); err == nil {
			t.Errorf("accepted id %q", id)
		}
	}
	for _, bad := range []string{"/etc/passwd", "/dev/zero", "/dev/video1/../sda", "/dev/v4l/by-id/..", "/dev/v4l/by-path/../x"} {
		d := sampleDraft()
		d.Camera = "v4l2"
		d.Connections.Camera = bad
		if _, err := d.Build(Profile{}); err == nil {
			t.Errorf("accepted path %s", bad)
		}
	}
	for _, bad := range []string{"https://user:pass@host/", "http://host?key=value", "file:///tmp/x", "ssh://host", "http://"} {
		d := sampleDraft()
		d.Connections.JetKVM = bad
		if _, err := d.Build(Profile{}); err == nil {
			t.Errorf("accepted JetKVM URL %s", bad)
		}
	}
}

func TestCorruptInventoryCannotLoadSecretPaths(t *testing.T) {
	path := filepath.Join(t.TempDir(), "machines.json")
	for _, body := range []string{`{}`, `null`, `{"version":1,"machines":[]}{}`, `{"version":1,"machines":[{"id":"a","revision":"../../passwd"}]}`, `{"version":1,"machines":[],"token":"oops"}`} {
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := Store(path).Load(); err == nil {
			t.Fatal("accepted invalid inventory")
		}
	}
}

func TestMachineSettings(t *testing.T) {
	for _, invalid := range []Settings{
		{Size: "900x0"}, {Size: "../../file"}, {FPS: -1}, {FPS: 241}, {VDOInterface: "an interface"},
		{OCRLang: "--config"}, {ActivityImages: "yes"}, {Confidence: 101}, {UploadMiB: -1},
	} {
		draft := sampleDraft()
		draft.Settings = invalid
		if _, err := draft.Build(Profile{}); err == nil {
			t.Errorf("accepted %+v", invalid)
		}
	}
	store := Store(filepath.Join(t.TempDir(), "inventory.json"))
	draft := sampleDraft()
	draft.Settings = Settings{Size: "1280x720", FPS: 15, VDOInterface: "auto", OCRLang: "eng+fra", ActivityImages: "off", Confidence: 70, UploadMiB: 64}
	old, err := draft.Build(Profile{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Save(nil, old.ID, &old); err != nil {
		t.Fatal(err)
	}
	loaded, err := store.Load()
	if err != nil || loaded[old.ID] != old {
		t.Fatal("settings did not survive reload", err)
	}
	edit := Draft{Info: loaded[old.ID].Info}
	edit.Settings = Settings{}
	next, err := edit.Build(old)
	if err != nil || next.Connections != old.Connections {
		t.Fatal("settings reset changed saved connections", err)
	}
	if _, err := store.Save(loaded, old.ID, &next); err != nil {
		t.Fatal(err)
	}
	loaded, err = store.Load()
	if err != nil || loaded[old.ID] != next {
		t.Fatal("reset did not persist", err)
	}
}

func TestArchiveIdentity(t *testing.T) {
	d := sampleDraft()
	d.Settings.Archive = true
	d.Connections.ArchiveID = "../../other"
	d.Connections.SSHHost = "private.example"
	p, err := d.Build(Profile{})
	if err != nil || !revisionPattern.MatchString(p.Connections.ArchiveID) {
		t.Fatal(err)
	}
	keep := Draft{Info: p.Info}
	q, err := keep.Build(p)
	if err != nil || q.Connections != p.Connections {
		t.Fatal("edit changed private destination", err)
	}
	keep.Connections.SSHHost = "private.example:80"
	if _, err = keep.Build(p); err == nil {
		t.Fatal("accepted custom port")
	}
	keep.Connections.SSHHost = "other.example"
	q, err = keep.Build(p)
	if err != nil || q.Connections.ArchiveID == p.Connections.ArchiveID {
		t.Fatal("archive followed replacement", err)
	}
	keep.ClearSSH = true
	keep.Settings.Archive = false
	q, err = keep.Build(p)
	if err != nil || q.Connections.ArchiveID != "" || q.Connections.SSHHost != "" {
		t.Fatal(err)
	}
}
