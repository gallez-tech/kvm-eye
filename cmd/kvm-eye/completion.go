package main

import (
	"flag"
	"fmt"
	"io"
	"slices"
	"strings"
)

// Generate static shell scripts. Pressing Tab never needs to run the binary
// or access its settings.
func writeCompletion(w io.Writer, shell string) {
	switch shell {
	case "bash":
		bashCompletion(w)
	case "zsh":
		zshCompletion(w)
	case "fish":
		fishCompletion(w)
	}
}

func positionalChoices(cmd string) []string {
	switch cmd {
	case "completion":
		return shells
	case "help":
		return commandNames
	case "snapshot":
		return snapshotSources()
	}
	return nil
}

func fileOption(name string) bool {
	switch name {
	case "config", "auth-file", "token-file", "vdo-ice-file", "calibration-dir", "model", "ffmpeg", "tesseract", "webcam", "kvm-video":
		return true
	}
	return false
}

func bashCompletion(w io.Writer) {
	fmt.Fprintf(w, `_kvm_eye() {
    local -a words=("${COMP_WORDS[@]}")
    local cword=$COMP_CWORD flags choices cur word i
    if declare -F _get_comp_words_by_ref >/dev/null; then
        _get_comp_words_by_ref -n ':=' -w words -i cword
    fi
    cur=${words[cword]}
    COMPREPLY=()
    if (( cword == 1 )); then
        choices='%s -h --help -v --version'
    else
        case "${words[1]}" in
`, strings.Join(commandNames, " "))
	var booleans []string
	for _, cmd := range commandNames {
		fs, _ := flags(cmd)
		var names []string
		for _, f := range commandFlags(fs) {
			names = append(names, "-"+f.Name, "--"+f.Name)
			if value, _ := flag.UnquoteUsage(f); value == "" && !slices.Contains(booleans, "-"+f.Name) {
				booleans = append(booleans, "-"+f.Name, "--"+f.Name)
			}
		}
		fmt.Fprintf(w, "            %s) flags='%s' ; choices='%s' ;;\n", cmd, strings.Join(names, " "), strings.Join(positionalChoices(cmd), " "))
	}
	fmt.Fprintf(w, `            *) return ;;
        esac
        for ((i=2; i<cword; i++)); do
            word=${words[i]}
            case "$word" in
                --) (( i+1 == cword )) || return; break ;;
                -*=*|%s) ;;
                -*) ((++i)) ;;
                *) return ;;
            esac
        done
        (( i <= cword )) || return
        [[ $cur == -* ]] && choices="$flags -h --help"
    fi
    mapfile -t COMPREPLY < <(compgen -W "$choices" -- "$cur")
}
complete -o default -F _kvm_eye kvm-eye
`, strings.Join(booleans, "|"))
}

func zshCompletion(w io.Writer) {
	fmt.Fprintf(w, `#compdef kvm-eye
_kvm_eye() {
    if (( CURRENT == 2 )); then
        compadd -- %s -h --help -v --version
        return
    fi
    local -a options
    shift words
    (( CURRENT-- ))
    case "$words[1]" in
`, strings.Join(commandNames, " "))
	for _, cmd := range commandNames {
		fs, _ := flags(cmd)
		fmt.Fprintf(w, "        %s) options=(\n", cmd)
		for _, f := range commandFlags(fs) {
			var suffix string
			if value, _ := flag.UnquoteUsage(f); value != "" {
				suffix = "=:" + value + ":"
				if fileOption(f.Name) {
					suffix += "_files"
				}
			}
			fmt.Fprintf(w, "            '-%s' '--%s'\n", f.Name+suffix, f.Name+suffix)
		}
		if choices := positionalChoices(cmd); choices != nil {
			fmt.Fprintf(w, "            '1:choice:(%s)'\n", strings.Join(choices, " "))
		}
		if cmd == "snapshot" {
			fmt.Fprintln(w, "            '2:output file:_files'")
		}
		fmt.Fprintln(w, "        ) ;;")
	}
	fmt.Fprintln(w, `        *) return 1 ;;
    esac
    _arguments -M 'r:|=*' '-h' '--help' "${options[@]}"
}
if [[ $funcstack[1] == _kvm-eye ]]; then
    _kvm_eye
else
    compdef _kvm_eye kvm-eye
fi`)
}

func fishCompletion(w io.Writer) {
	fmt.Fprintln(w, "complete -c kvm-eye -f")
	fmt.Fprintln(w, "complete -c kvm-eye -s h -l help")
	fmt.Fprintln(w, "complete -c kvm-eye -n __fish_use_subcommand -s v -l version")
	for _, cmd := range commands {
		fmt.Fprintf(w, "complete -c kvm-eye -n __fish_use_subcommand -a %s -d '%s'\n", cmd.name, cmd.summary)
		fs, _ := flags(cmd.name)
		when := "contains -- " + cmd.name + " (commandline -opc)[2]"
		for _, f := range commandFlags(fs) {
			fmt.Fprintf(w, "complete -c kvm-eye -n '%s' -o %s -l %s", when, f.Name, f.Name)
			if value, _ := flag.UnquoteUsage(f); value != "" {
				fmt.Fprint(w, " -r")
				if fileOption(f.Name) {
					fmt.Fprint(w, " -F")
				}
			}
			fmt.Fprintln(w)
		}
		if choices := positionalChoices(cmd.name); choices != nil {
			if cmd.name == "snapshot" {
				sources := "__fish_seen_subcommand_from " + strings.Join(choices, " ")
				fmt.Fprintf(w, "complete -c kvm-eye -n '%s; and %s' -F\n", when, sources)
				when += "; and not " + sources
			}
			fmt.Fprintf(w, "complete -c kvm-eye -n '%s' -a '%s'\n", when, strings.Join(choices, " "))
		}
	}
}
