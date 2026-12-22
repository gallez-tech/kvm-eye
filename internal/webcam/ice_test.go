package webcam

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	vdoninja "github.com/steveseguin/ninjasdk/go"
)

func TestICEOverrides(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ice.json")
	configure := func(data string) (vdoninja.Options, error) {
		t.Helper()
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		var o vdoninja.Options
		return o, configureICE(path, &o)
	}
	defaults := vdoninja.Options{}
	if err := configureICE("", &defaults); err != nil || defaults.STUNServers != nil || defaults.TURN != vdoninja.TURNAuto {
		t.Fatal("SDK defaults changed")
	}
	o, err := configure("{}")
	if err != nil || o.STUNServers == nil || len(o.STUNServers) != 0 || o.TURN != vdoninja.TURNDisabled {
		t.Fatal("empty config must disable hosted services", err)
	}
	o, err = configure(`{"stun":["stun:private.example:3478"],"turn":[{"urls":["turns:private.example:5349?transport=tcp"],"username":"private-user","credential":"private-pass"}],"relay_only":true}`)
	if err != nil || !o.ForceTURN || o.TURN != vdoninja.TURNCustom || len(o.TURNServers) != 1 || o.TURNServers[0].Credential != "private-pass" || len(o.STUNServers) != 1 {
		t.Fatal("incorrect private configuration", err)
	}
	for _, s := range []string{"null", "{}{}", "`private`", `{"invalid":"private"}`, `{"relay_only":true}`, `{"stun":["turn:private"]}`, `{"stun":["stun:private:65536"]}`, `{"turn":[{"urls":["turn:private"]}]}`, `{"turn":[{"urls":["turn:private@host"],"username":"u","credential":"p"}]}`} {
		if _, err := configure(s); err == nil || strings.Contains(err.Error(), "private") {
			t.Fatal("invalid configuration accepted or disclosed", err)
		}
	}
}

func TestCameraStats(t *testing.T) {
	c := New(Config{Device: "vdo:private-feed", ICEFile: "private-file"}, nil)
	if s := c.Stats(); s.State != "waiting" || s.Kind != "vdo" || !s.CustomICE {
		t.Fatal(s)
	}
	data, err := os.ReadFile("../ocr/testdata/boot.jpg")
	if err != nil {
		t.Fatal(err)
	}
	c.publishAt(data, time.Now().Add(-time.Minute))
	if s := c.Stats(); s.State != "stale" || s.AgeMS == nil || *s.AgeMS < 59000 || s.Width != 640 {
		t.Fatal(s)
	}
	c.publish(data)
	s := c.Stats()
	b, err := json.Marshal(s)
	if err != nil || strings.Contains(string(b), "private") || s.State != "live" || s.Frames != 2 {
		t.Fatal(string(b), err)
	}
}
