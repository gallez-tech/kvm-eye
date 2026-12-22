package main

import (
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/gallez-tech/kvm-eye/internal/vision"
)

var shells = []string{"bash", "zsh", "fish"}

func snapshotSources() []string {
	sources := []string{"display", "hdmi", "webcam"}
	if vision.Available {
		sources = append(sources, "screen", "overlay")
	}
	return sources
}

type command struct {
	name, args, summary, example string
}

var commands = []command{
	{"serve", "[flags]", "Open the machine dashboard or serve a single Web console and MCP.", "serve -jetkvm 192.168.1.50"},
	{"mcp", "[flags]", "Run an MCP server over stdin and stdout.", "mcp -jetkvm 192.168.1.50"},
	{"doctor", "[flags]", "Check configured devices and dependencies and print JSON.", "doctor -jetkvm 192.168.1.50 -timeout 15s"},
	{"snapshot", "[flags] " + strings.Join(snapshotSources(), "|") + " FILE.jpg", "Save a JPEG from the selected display or a specific source.", "snapshot -jetkvm 192.168.1.50 display desktop.jpg"},
	{"read", "[flags]", "Read text from the selected display as JSON using Tesseract.", "read -jetkvm 192.168.1.50 -find 'Boot Menu'"},
	{"version", "", "Print the version and vision build status.", ""},
	{"completion", strings.Join(shells, "|"), "Print a shell completion script.", "completion zsh"},
	{"help", "[command]", "Show general or command-specific help.", "help serve"},
}

var commandNames = func() []string {
	var names []string
	for _, cmd := range commands {
		names = append(names, cmd.name)
	}
	return names
}()

func rootHelp(w io.Writer) {
	fmt.Fprintln(w, "kvm-eye — Web console and MCP server for JetKVM or independent devices")
	fmt.Fprintln(w, "\nUsage\n  kvm-eye <command> [flags]\n\nCommands")
	for _, cmd := range commands {
		fmt.Fprintf(w, "  %-12s %s\n", cmd.name, cmd.summary)
	}
	fmt.Fprintln(w, `
Quick start
  kvm-eye serve
  kvm-eye doctor -machine desktop

For a single device, run kvm-eye serve -jetkvm 192.168.1.50.

Open http://127.0.0.1:8090 for the Web UI. The webcam is off by default.
Run 'kvm-eye help <command>' for flags and examples. Both -flag and --flag work.`)
}

// Keep accepting shared flags from existing scripts, but only advertise
// options that affect the requested command. Completion uses the same list.
func commandFlags(fs *flag.FlagSet) []*flag.Flag {
	var options []*flag.Flag
	name := fs.Name()
	fs.VisitAll(func(f *flag.Flag) {
		switch f.Name {
		case "listen", "auth-file", "max-upload-bytes":
			if name != "serve" {
				return
			}
		case "activity-images":
			if name != "serve" && name != "mcp" {
				return
			}
		case "history", "kvm-input":
			if name == "snapshot" || name == "read" {
				return
			}
		case "ocr-lang", "tesseract":
			if name == "snapshot" {
				return
			}
		case "calibration-dir", "model", "min-conf":
			if name == "doctor" || !vision.Available {
				return
			}
		}
		options = append(options, f)
	})
	return options
}

func commandHelp(w io.Writer, fs *flag.FlagSet) {
	for _, cmd := range commands {
		if cmd.name != fs.Name() {
			continue
		}
		fmt.Fprintf(w, "%s\n\nUsage\n  kvm-eye %s\n", cmd.summary, strings.TrimSpace(cmd.name+" "+cmd.args))
		if cmd.example != "" {
			fmt.Fprintf(w, "\nExample\n  kvm-eye %s\n", cmd.example)
		}
		break
	}
	switch fs.Name() {
	case "serve":
		fmt.Fprintln(w, "\nRun kvm-eye serve and open http://127.0.0.1:8090 to add machines.\nDashboard MCP endpoints use /machines/ID/mcp. A single device uses /mcp.\nUse -auth-file for network access.")
	case "snapshot":
		fmt.Fprintln(w, "\nPlace flags before the source and file. Use display for automatic selection.")
		fmt.Fprintln(w, "Use -webcam to configure a panel camera.")
		if vision.Available {
			fmt.Fprintln(w, "Use screen for the straightened panel or overlay for detected corners.")
		}
	case "completion":
		fmt.Fprintln(w, `
Load in the current shell
  Bash   source <(kvm-eye completion bash)
  Zsh    source <(kvm-eye completion zsh)    # after compinit
  Fish   kvm-eye completion fish | source`)
	}
	options := commandFlags(fs)
	if len(options) == 0 {
		return
	}
	fmt.Fprintln(w, "\nFlags")
	// Never include environment values (addresses, viewer URLs or key paths).
	for _, f := range options {
		value, usage := flag.UnquoteUsage(f)
		fmt.Fprintf(w, "  %-24s %s\n", strings.TrimSpace("-"+f.Name+" "+value), usage)
	}
	fmt.Fprintln(w, "  -h, --help               Show this help.")
}
