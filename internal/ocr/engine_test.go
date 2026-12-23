package ocr

import (
	"context"
	"errors"
	"image"
	"os"
	"strings"
	"testing"

	"github.com/gallez-tech/kvm-eye/internal/display"
)

func TestParseAndFind(t *testing.T) {
	tsv := "level\tpage_num\tblock_num\tpar_num\tline_num\tword_num\tleft\ttop\twidth\theight\tconf\ttext\n" +
		"4\t1\t1\t1\t1\t0\t5\t3\t27\t12\t-1\t\n" +
		"5\t1\t1\t1\t1\t1\t5\t3\t10\t12\t85.00\tBoot\n" +
		"5\t1\t1\t1\t1\t2\t19\t4\t13\t10\t95.00\tMenu\n" +
		"5\t1\t1\t1\t2\t1\t6\t20\t21\t10\t82.45\tReboot\n"
	d, err := parse([]byte(tsv), image.Rect(30, 50, 80, 90))
	if err != nil || d.Text != "Boot Menu\nReboot" || len(d.Words) != 3 {
		t.Fatal(d, err)
	}
	found := d.Find("  bOOT  \n MeNu ")
	if len(found) != 1 || found[0].Text != "Boot Menu" || found[0].Confidence != 90 || found[0].Region != (display.Region{X: 35, Y: 53, Width: 27, Height: 12}) {
		t.Fatal(found)
	}
	if len(d.Find("BOOt")) != 2 || len(d.Find("boot.*")) != 0 || len(d.Find("")) != 0 {
		t.Fatal("literal searches failed")
	}
	for _, data := range []string{"not tsv", tsv + "5\tbad", strings.Replace(tsv, "85.00", "NaN", 1), strings.Replace(tsv, "19", "123", 1)} {
		if _, err := parse([]byte(data), image.Rect(0, 0, 50, 40)); err == nil {
			t.Fatal("invalid OCR accepted")
		}
	}
}

func TestUnavailable(t *testing.T) {
	for _, e := range []*Engine{New(t.Context(), "none", "eng"), New(t.Context(), "missing-ocr-binary", "eng"), New(t.Context(), "tesseract", "--bad")} {
		if _, err := e.Read(t.Context(), nil, nil); !errors.Is(err, ErrUnavailable) || e.Reason == "" {
			t.Fatal(e, err)
		}
	}
}

func TestTesseract(t *testing.T) {
	e := New(t.Context(), "tesseract", "eng")
	if !e.Available {
		if os.Getenv("KVM_EYE_TEST_OCR") == "1" {
			t.Fatal(e.Reason)
		}
		t.Skip(e.Reason)
	}
	img, err := os.ReadFile("testdata/boot.jpg")
	if err != nil {
		t.Fatal(err)
	}
	for _, region := range []*display.Region{nil, {X: 170, Y: 30, Width: 400, Height: 130}} {
		d, err := e.Read(t.Context(), img, region)
		if err != nil {
			t.Fatal(err)
		}
		if m := d.Find("boot menu"); len(m) != 1 || m[0].X < 200 || m[0].Y < 70 || m[0].Width < 200 || m[0].Confidence <= 0 {
			t.Fatalf("unexpected result %+v", d)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := e.Read(ctx, img, nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestMachineLanguages(t *testing.T) {
	base := &Engine{Status: Status{Available: true, Language: "eng"}, installed: []string{"eng", "fra"}, slot: make(chan struct{}, 1)}
	both := base.WithLanguage("eng+fra")
	if !both.Available || both.slot != base.slot || both.Language != "eng+fra" {
		t.Fatal("expected shared OCR limit and separate languages")
	}
	for _, lang := range []string{"none", "spa", "--bad"} {
		if e := base.WithLanguage(lang); e.Available || e.Reason == "" {
			t.Fatal("unexpected OCR status", e.Status)
		}
	}
	if !base.Available || base.Language != "eng" || New(t.Context(), "none", "eng").WithLanguage("fra").Available {
		t.Fatal("host defaults changed")
	}
}
