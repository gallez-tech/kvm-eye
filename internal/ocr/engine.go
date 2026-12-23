// Package ocr reads display text locally using an optional Tesseract executable.
package ocr

import (
	"bytes"
	"context"
	"errors"
	"image/png"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/gallez-tech/kvm-eye/internal/display"
)

var ErrUnavailable = errors.New("OCR unavailable: install Tesseract and the configured language data or check -tesseract and -ocr-lang")
var langPattern = regexp.MustCompile(`^[a-zA-Z0-9_]+(\+[a-zA-Z0-9_]+)*$`)

type Status struct {
	Available bool   `json:"available"`
	Language  string `json:"language"`
	Reason    string `json:"reason,omitempty"`
}

type Engine struct {
	Status
	path      string
	slot      chan struct{}
	installed []string
}

// New probes once at startup. Missing OCR never prevents other tools from running.
func New(ctx context.Context, binary, lang string) *Engine {
	e := &Engine{Status: Status{Language: lang}, slot: make(chan struct{}, 1)}
	if binary == "" || binary == "none" {
		e.Reason = "disabled"
		return e
	}

	path, err := exec.LookPath(binary)
	if err != nil {
		e.Reason = "Tesseract executable not found"
		return e
	}
	e.path = path
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	out, err := e.run(ctx, nil, "--list-langs")
	if err != nil {
		e.Reason = "could not query Tesseract languages"
		return e
	}
	_, languages, _ := strings.Cut(string(out), "\n")
	e.installed = strings.Fields(languages)
	return e.WithLanguage(lang)
}

func ValidLanguage(lang string) bool { return len(lang) <= 80 && langPattern.MatchString(lang) }

// WithLanguage shares the startup probe and process limit across machines.
func (base *Engine) WithLanguage(lang string) *Engine {
	if base == nil {
		return nil
	}
	e := &Engine{Status: Status{Language: lang}, path: base.path, slot: base.slot, installed: base.installed}
	if lang == "none" {
		e.Reason = "disabled"
		return e
	}
	if !ValidLanguage(lang) {
		e.Reason = "invalid OCR language"
		return e
	}
	if base.installed == nil {
		e.Reason = base.Reason
		return e
	}
	for _, l := range strings.Split(lang, "+") {
		if !slices.Contains(e.installed, l) {
			e.Reason = "missing language data for " + l
			return e
		}
	}
	e.Available = true
	return e
}

type limitedBuffer struct{ buf bytes.Buffer }

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if b.buf.Len()+len(p) > 2<<20 {
		return 0, errors.New("too much OCR output")
	}
	return b.buf.Write(p)
}

func (e *Engine) run(ctx context.Context, data []byte, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, e.path, args...)
	cmd.Env = []string{"LANG=C.UTF-8", "OMP_THREAD_LIMIT=1"}
	if dir := os.Getenv("TESSDATA_PREFIX"); dir != "" {
		cmd.Env = append(cmd.Env, "TESSDATA_PREFIX="+dir)
	}
	cmd.Stdin = bytes.NewReader(data)
	var out limitedBuffer
	cmd.Stdout = &out
	cmd.WaitDelay = time.Second
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("Tesseract failed to read the image")
	}
	return out.buf.Bytes(), nil
}

// Read uses pipes, never temporary screenshots or a shell. At most one process
// runs at a time, including when multiple agents are waiting for text.
func (e *Engine) Read(ctx context.Context, data []byte, r *display.Region) (Document, error) {
	if e == nil || !e.Available {
		return Document{}, ErrUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	select {
	case e.slot <- struct{}{}:
		defer func() { <-e.slot }()
	case <-ctx.Done():
		return Document{}, ctx.Err()
	}
	rect, err := r.Bounds(data)
	if err != nil {
		return Document{}, err
	}
	if r != nil {
		crop, err := r.Decode(data)
		if err != nil {
			return Document{}, err
		}
		var buf bytes.Buffer
		encoder := png.Encoder{CompressionLevel: png.BestSpeed}
		if err := encoder.Encode(&buf, crop); err != nil {
			return Document{}, err
		}
		data = buf.Bytes()
	}
	out, err := e.run(ctx, data, "stdin", "stdout", "-l", e.Language, "--psm", "11", "tsv")
	if err != nil {
		return Document{}, err
	}
	return parse(out, rect)
}
