// Package machines keeps the public inventory separate from connection
// details. A machine ID is a URL component, never an address or credential.
package machines

import (
	"crypto/rand"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/gallez-tech/kvm-eye/internal/ocr"
)

// Zero values inherit host defaults. Keep settings comparable for Store.Save.
type Settings struct {
	Archive        bool   `json:"archive,omitempty"`
	Size           string `json:"size,omitempty"`
	FPS            int    `json:"fps,omitempty"`
	VDOInterface   string `json:"vdoInterface,omitempty"`
	OCRLang        string `json:"ocrLang,omitempty"`
	Confidence     int    `json:"confidence,omitempty"`
	ActivityImages string `json:"activityImages,omitempty"`
	UploadMiB      int    `json:"uploadMiB,omitempty"`
}

var sizePattern = regexp.MustCompile(`^[1-9][0-9]{0,3}x[1-9][0-9]{0,3}$`)
var interfacePattern = regexp.MustCompile(`^[a-zA-Z0-9_.:-]{1,15}$`)

func (s Settings) validate() error {
	switch {
	case s.Size != "" && !sizePattern.MatchString(s.Size):
		return errors.New("use a capture size such as 1920x1080")
	case s.FPS < 0 || s.FPS > 240:
		return errors.New("capture rate must be 1–240 FPS or zero to inherit")
	case s.VDOInterface != "" && !interfacePattern.MatchString(s.VDOInterface):
		return errors.New("use auto or a network interface name such as eth0")
	case s.OCRLang != "" && !ocr.ValidLanguage(s.OCRLang):
		return errors.New("use OCR language codes such as eng or eng+fra")
	case s.Confidence < 0 || s.Confidence > 100:
		return errors.New("detection confidence must be 1–100 percent or zero to inherit")
	case s.ActivityImages != "" && s.ActivityImages != "on" && s.ActivityImages != "off":
		return errors.New("invalid activity screenshot setting")
	case s.UploadMiB < 0 || s.UploadMiB > 2147483647:
		return errors.New("invalid upload limit in MiB")
	}
	return nil
}

type Info struct {
	ArchiveRef string   `json:"archiveRef,omitempty"`
	Broken     bool     `json:"-"`
	Settings   Settings `json:"settings,omitzero"`
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	Revision   string   `json:"revision"`
	Video      string   `json:"video"`
	Input      string   `json:"input"`
	Camera     string   `json:"camera"`
	History    string   `json:"history,omitempty"`
}

// URLs can include passwords, private IPs and viewer IDs. Give them the same
// protection as tokens, including in browser responses and diagnostic reports.
type Connections struct {
	SSHHost    string `json:"sshHost,omitempty"`
	ArchiveID  string `json:"archiveID,omitempty"`
	JetKVM     string `json:"jetkvm,omitempty"`
	JetToken   string `json:"jetToken,omitempty"`
	Video      string `json:"video,omitempty"`
	Input      string `json:"input,omitempty"`
	InputToken string `json:"inputToken,omitempty"`
	Camera     string `json:"camera,omitempty"`
}

type Profile struct {
	Info
	Connections Connections `json:"-"`
}

type Draft struct {
	Info
	Connections     Connections `json:"connections"`
	ClearSSH        bool        `json:"clearSSH,omitempty"`
	ClearJetToken   bool        `json:"clearJetToken,omitempty"`
	ClearInputToken bool        `json:"clearInputToken,omitempty"`
}

var (
	idPattern       = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,47}$`)
	devicePattern   = regexp.MustCompile(`^/dev/(video[0-9]+|v4l/by-(id|path)/[a-zA-Z0-9_][a-zA-Z0-9:_.+-]*)$`)
	revisionPattern = regexp.MustCompile(`^[A-Z2-7]{26,64}$`)
)

func endpoint(raw string, base bool) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || strings.HasSuffix(u.Host, ":") || u.Fragment != "" || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	return !base || u.User == nil && u.RawQuery == "" && !u.ForceQuery
}

func feed(kind, address string, video bool) error {
	switch kind {
	case "none":
		return nil
	case "jetkvm":
		if video {
			return nil
		}
	case "v4l2":
		if devicePattern.MatchString(address) {
			return nil
		}
		return errors.New("use /dev/videoN or a /dev/v4l/by-id or by-path device")
	case "http":
		if endpoint(address, false) {
			return nil
		}
		return errors.New("enter an HTTP or HTTPS JPEG or MJPEG URL")
	case "vdo":
		if strings.HasPrefix(address, "vdo:") && len(address) > 4 || endpoint(address, false) {
			return nil
		}
		return errors.New("enter a VDO.Ninja viewer link or vdo:streamID")
	}
	return errors.New("unknown source type")
}

var hostname = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9.-]{0,252}$`)

func (p Profile) Validate() error {
	if !idPattern.MatchString(p.ID) {
		return errors.New("use a machine ID of 1–48 lowercase letters, digits, hyphens or underscores, starting with a letter or digit")
	}
	if strings.TrimSpace(p.Name) == "" || utf8.RuneCountInString(p.Name) > 80 || strings.IndexFunc(p.Name, unicode.IsControl) >= 0 {
		return errors.New("enter a machine name of 1–80 characters")
	}
	if !revisionPattern.MatchString(p.Revision) {
		return errors.New("invalid machine revision")
	}
	if err := p.Settings.validate(); err != nil {
		return err
	}
	if p.History != "" {
		if t, err := time.ParseDuration(p.History); err != nil || t < 0 {
			return errors.New("history must be a nonnegative duration such as 2m")
		}
	}
	c := p.Connections
	if c.SSHHost != "" && !hostname.MatchString(c.SSHHost) {
		if ip, err := netip.ParseAddr(c.SSHHost); err != nil || ip.Zone() != "" {
			return errors.New("enter an SSH host name or IP without a port")
		}
	}
	if p.ArchiveRef != c.ArchiveID || p.Settings.Archive != (c.ArchiveID != "") || c.ArchiveID != "" && !revisionPattern.MatchString(c.ArchiveID) {
		return errors.New("invalid event archive identity")
	}
	if p.Video == "none" && p.Input == "none" && p.Camera == "none" {
		return errors.New("choose video, input or a panel camera")
	}
	if (p.Video == "jetkvm" || p.Input == "jetkvm") && !endpoint(c.JetKVM, true) {
		return errors.New("enter the JetKVM address without credentials or a query string")
	}
	if err := feed(p.Video, c.Video, true); err != nil {
		return fmt.Errorf("video: %w", err)
	}
	if err := feed(p.Camera, c.Camera, false); err != nil {
		return fmt.Errorf("camera: %w", err)
	}
	switch p.Input {
	case "none", "jetkvm":
	case "http":
		if !endpoint(c.Input, true) {
			return errors.New("enter an HTTP(S) input base URL without credentials or a query string")
		}
	default:
		return errors.New("unknown input type")
	}
	if strings.ContainsAny(c.InputToken+c.JetToken, "\r\n") {
		return errors.New("tokens must be a single line")
	}
	return nil
}

// Build keeps blank connection fields on edit. A saved token must never
// follow a changed address, including in a connection test.
func (d Draft) Build(old Profile) (Profile, error) {
	d.Broken = false
	d.Name = strings.TrimSpace(d.Name)
	d.Revision = rand.Text()
	c, prev := d.Connections, old.Connections
	c.Video = source(d.Video, old.Video, c.Video, prev.Video)
	c.Camera = source(d.Camera, old.Camera, c.Camera, prev.Camera)
	if d.Video == "jetkvm" || d.Input == "jetkvm" {
		c.JetKVM = address(c.JetKVM, prev.JetKVM)
		if c.JetKVM != "" && !strings.Contains(c.JetKVM, "://") {
			c.JetKVM = "http://" + c.JetKVM
		}
		c.JetToken = token(c.JetToken, prev.JetToken, c.JetKVM == prev.JetKVM, d.ClearJetToken)
	} else {
		c.JetKVM, c.JetToken = "", ""
	}
	if d.Input == "http" {
		c.Input = address(c.Input, prev.Input)
		c.InputToken = token(c.InputToken, prev.InputToken, c.Input == prev.Input, d.ClearInputToken)
	} else {
		c.Input, c.InputToken = "", ""
	}
	c.SSHHost = strings.TrimSpace(c.SSHHost)
	if d.ClearSSH {
		c.SSHHost = ""
	} else if c.SSHHost == "" {
		c.SSHHost = prev.SSHHost
	}
	c.ArchiveID = ""
	if d.Settings.Archive {
		c.ArchiveID = prev.ArchiveID
		if old.Broken || c.ArchiveID == "" || c.Video != prev.Video || c.Camera != prev.Camera || c.JetKVM != prev.JetKVM || c.Input != prev.Input || c.SSHHost != prev.SSHHost {
			c.ArchiveID = rand.Text()
		}
	}
	d.ArchiveRef = c.ArchiveID
	p := Profile{d.Info, c}
	return p, p.Validate()
}

func address(value, saved string) string {
	if v := strings.TrimSpace(value); v != "" {
		if strings.HasSuffix(v, "://") {
			return v
		}
		return strings.TrimRight(v, "/")
	}
	return saved
}

func token(value, saved string, same, clear bool) string {
	if clear {
		return ""
	}
	if v := strings.TrimSpace(value); v != "" || !same {
		return v
	}
	return saved
}

func source(kind, oldKind, value, saved string) string {
	if kind == "none" || kind == "jetkvm" {
		return ""
	}
	value = strings.TrimSpace(value)
	if value == "" && kind == oldKind {
		return saved
	}
	if value != "" && kind == "vdo" && !strings.HasPrefix(value, "vdo:") {
		return "vdo:" + value
	}
	return value
}
