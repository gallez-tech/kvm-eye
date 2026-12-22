package main

import (
	"bytes"
	"os/exec"
	"strings"
	"testing"

	"github.com/gallez-tech/kvm-eye/internal/vision"
)

func invokeCLI(t *testing.T, want int, args ...string) string {
	t.Helper()
	var out, diag bytes.Buffer
	got := cli(args, &out, &diag)
	if got != want || (want == 0 && (out.Len() == 0 || diag.Len() != 0)) ||
		(want != 0 && (diag.Len() == 0 || out.Len() != 0)) {
		t.Fatalf("%q returned %d (want %d), stdout %q, stderr %q", args, got, want, out.String(), diag.String())
	}
	if want != 0 {
		return diag.String()
	}
	return out.String()
}

func TestCommandHelp(t *testing.T) {
	root := invokeCLI(t, 0, "help")
	for _, opt := range []string{"-h", "-help", "--help"} {
		if invokeCLI(t, 0, opt) != root {
			t.Errorf("%s does not show general help", opt)
		}
	}
	for _, name := range commandNames {
		if !strings.Contains(root, "  "+name+" ") {
			t.Errorf("missing %s in command list", name)
		}
		help := invokeCLI(t, 0, "help", name)
		if invokeCLI(t, 0, name, "--help") != help || invokeCLI(t, 0, name, "-h") != help {
			t.Errorf("inconsistent help for %s", name)
		}
	}
	for _, test := range []struct{ name, include, exclude string }{
		{"serve", "-listen", "-find"},
		{"mcp", "-jetkvm", "-listen"},
		{"doctor", "-timeout", "-auth-file"},
		{"read", "-find", "-timeout"},
		{"snapshot", "display|hdmi|webcam", "-tesseract"},
		{"completion", "bash|zsh|fish", "-jetkvm"},
	} {
		h := invokeCLI(t, 0, test.name, "--help")
		if !strings.Contains(h, test.include) || strings.Contains(h, test.exclude) {
			t.Fatalf("incorrect %s help: %s", test.name, h)
		}
	}
	snapshot := invokeCLI(t, 0, "snapshot", "--help")
	if strings.Contains(snapshot, "overlay") != vision.Available || strings.Contains(snapshot, "-model") != vision.Available {
		t.Fatal("snapshot help does not match the vision build")
	}
}

func TestMetaCommandsDoNotExposeSettings(t *testing.T) {
	for _, key := range []string{"JETKVM", "KVM_INPUT", "KVM_VIDEO", "WEBCAM", "TOKEN_FILE", "AUTH_FILE", "MODEL", "LISTEN", "OCR_LANG"} {
		t.Setenv("KVM_EYE_"+key, "private-value-"+key)
	}
	for _, name := range commandNames {
		if strings.Contains(invokeCLI(t, 0, name, "--help"), "private-value") {
			t.Errorf("%s help revealed an environment value", name)
		}
	}
	for _, shell := range shells {
		script := invokeCLI(t, 0, "completion", shell)
		if strings.Contains(script, "private-value") {
			t.Errorf("%s completion revealed an environment value", shell)
		}
		if strings.Contains(script, "overlay") != vision.Available {
			t.Errorf("%s completion does not match the vision build", shell)
		}
		for _, word := range []string{"doctor", "snapshot", "webcam", "kvm-video", "find", "timeout", "display"} {
			if !strings.Contains(script, word) {
				t.Errorf("%s script omitted %s", shell, word)
			}
		}
	}
}

func TestUsageErrorsBeforeDeviceSetup(t *testing.T) {
	t.Setenv("KVM_EYE_JETKVM", "unreachable.invalid")
	t.Setenv("KVM_EYE_TOKEN_FILE", "/nonexistent/jetkvm.token")
	for _, args := range [][]string{
		{}, {"unknown"}, {"help", "unknown"}, {"help", "read", "extra"},
		{"completion"}, {"completion", "invalid"}, {"completion", "zsh", "extra"},
		{"version", "extra"}, {"serve", "typo"}, {"serve", "--bad-flag"},
		{"doctor", "-timeout", "bad"}, {"mcp", "-history", "-1s"},
		{"snapshot"}, {"snapshot", "invalid", "out.jpg"}, {"snapshot", "display"},
	} {
		invokeCLI(t, 2, args...)
	}
}

func TestShellCompletion(t *testing.T) {
	for _, shell := range shells {
		t.Run(shell, func(t *testing.T) {
			bin, err := exec.LookPath(shell)
			if err != nil {
				t.Skip("shell not installed")
			}
			script := invokeCLI(t, 0, "completion", shell)
			run := func(script string, args ...string) string {
				t.Helper()
				cmd := exec.CommandContext(t.Context(), bin, args...)
				cmd.Stdin = strings.NewReader(script)
				cmd.Env = []string{"HOME=" + t.TempDir(), "PATH=/usr/bin:/bin"}
				data, err := cmd.CombinedOutput()
				if err != nil {
					t.Fatalf("%s %q: %v\n%s", shell, args, err, data)
				}
				return strings.TrimSpace(string(data))
			}
			if output := run(script, "-n"); output != "" {
				t.Fatal(output)
			}
			// Exercise each shell's native completion API without running kvm-eye.
			var got string
			switch shell {
			case "bash":
				got = run(script+`
check_completion() {
    COMP_WORDS=(kvm-eye "$@")
    COMP_CWORD=$#
    _kvm_eye
    printf '%s\n' "${COMPREPLY[@]}"
}
check_completion read --fi
check_completion snapshot -jetkvm desktop d
check_completion serve -activity-images --au
check_completion completion z
`, "--noprofile", "--norc")
			case "fish":
				got = run(script+`
complete -C 'kvm-eye read --fi'
complete -C 'kvm-eye snapshot -jetkvm desktop d'
complete -C 'kvm-eye serve -activity-images --au'
complete -C 'kvm-eye completion z'
`, "--no-config")
			case "zsh":
				got = run("autoload -Uz compinit; compinit -D -i\n"+script+"\nprint -r -- \"$_comps[kvm-eye]\"\n", "-f")
				if got != "_kvm_eye" {
					t.Fatal("completion was not registered", got)
				}
				return
			}
			if got != "--find\ndisplay\n--auth-file\nzsh" {
				t.Fatalf("unexpected completions: %q", got)
			}
		})
	}
}
