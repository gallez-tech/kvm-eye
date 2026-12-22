package console

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/jpeg"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gallez-tech/kvm-eye/internal/display"
	"github.com/gallez-tech/kvm-eye/internal/eye"
	"github.com/gallez-tech/kvm-eye/internal/kvm"
	"github.com/gallez-tech/kvm-eye/internal/ocr"
)

type fakeInput struct {
	calls atomic.Int32
	send  func(string, map[string]any) error
}

func (i *fakeInput) Send(_ context.Context, tool string, args map[string]any) (string, error) {
	i.calls.Add(1)
	if i.send != nil {
		return "", i.send(tool, args)
	}
	return "", nil
}

func pictures(t *testing.T) ([]byte, []byte) {
	t.Helper()
	var blank bytes.Buffer
	if err := jpeg.Encode(&blank, image.NewGray(image.Rect(0, 0, 640, 180)), nil); err != nil {
		t.Fatal(err)
	}
	boot, err := os.ReadFile("../ocr/testdata/boot.jpg")
	if err != nil {
		t.Fatal(err)
	}
	return blank.Bytes(), boot
}

func newConsole(t *testing.T, input *fakeInput, feed func() display.Input) *Console {
	t.Helper()
	e := eye.New(nil, nil, eye.Options{}, nil)
	e.Display = display.New(func(context.Context) display.Input { return feed() }, 0)
	go e.Display.Run(t.Context())
	return &Console{Eye: e, Controls: kvm.Controls{Input: input, Pointer: true}}
}

func TestVerifiedActions(t *testing.T) {
	blank, boot := pictures(t)
	for _, kind := range []string{"click", "press_key"} {
		t.Run(kind, func(t *testing.T) {
			in := &fakeInput{}
			in.send = func(tool string, args map[string]any) error {
				if tool != kind || kind == "click" && (args["x"] != 0 || args["y"] != 50) || kind == "press_key" && args["keys"] != "f12" {
					t.Fatal(tool, args)
				}
				return nil
			}
			c := newConsole(t, in, func() display.Input {
				if in.calls.Load() == 0 {
					return display.Input{HDMI: blank}
				}
				return display.Input{HDMI: boot}
			})
			o := Verification{WaitOptions: display.WaitOptions{Timeout: 4, Region: &display.Region{X: 170, Y: 30, Width: 400, Height: 130}}}
			var a Action
			var err error
			if kind == "click" {
				x, y := 0, 50
				a, err = c.Click(t.Context(), Click{Verification: o, X: &x, Y: &y})
			} else {
				c.OCR = ocr.New(t.Context(), "tesseract", "eng")
				if !c.OCR.Available {
					t.Skip(c.OCR.Reason)
				}
				o.UntilText = "Boot Menu"
				a, err = c.Press(t.Context(), Press{Verification: o, Keys: "f12"})
				if err == nil && (len(a.Matches) != 1 || a.Matches[0].X < 200) {
					t.Fatal("missing verification boxes")
				}
			}
			if err != nil || !a.Verified || a.Delivery != "sent" || a.Frame == nil || a.Frame.ID <= a.BeforeID || !a.Frame.CapturedAt.After(a.SentAt) || in.calls.Load() != 1 {
				t.Fatalf("unexpected action result %+v, %v", a, err)
			}
		})
	}
}

func TestActionsFailBeforeInput(t *testing.T) {
	_, boot := pictures(t)
	in := &fakeInput{}
	c := newConsole(t, in, func() display.Input { return display.Input{Webcam: boot} })
	x, y := 0, 0
	for _, p := range []Click{{}, {X: &x, Y: &y}} {
		if a, err := c.Click(t.Context(), p); err == nil || a.Delivery != "not_sent" {
			t.Fatal("webcam click", err)
		}
	}
	for _, v := range []Verification{
		{WaitOptions: display.WaitOptions{Timeout: 301}},
		{WaitOptions: display.WaitOptions{Threshold: 2}},
		{WaitOptions: display.WaitOptions{Region: &display.Region{X: 500, Width: 200, Height: 15}}},
		{UntilText: "Boot Menu"},
	} {
		a, err := c.Press(t.Context(), Press{Verification: v, Keys: "f12"})
		if err == nil || a.Delivery != "not_sent" {
			t.Fatal("invalid options sent", err)
		}
	}
	c.OCR = ocr.New(t.Context(), "tesseract", "eng")
	if c.OCR.Available {
		a, err := c.Press(t.Context(), Press{Verification: Verification{UntilText: "Boot Menu"}, Keys: "f12"})
		if err == nil || a.Delivery != "not_sent" {
			t.Fatal("confirmed text already present")
		}
	}
	c = newConsole(t, in, func() display.Input { return display.Input{HDMI: boot} })
	x = 640
	if _, err := c.Click(t.Context(), Click{X: &x, Y: &y}); err == nil {
		t.Fatal("out of bounds")
	}
	if in.calls.Load() != 0 {
		t.Fatal("sent invalid input")
	}
}

func TestNoRetryOrCachedConfirmation(t *testing.T) {
	blank, boot := pictures(t)
	for _, fail := range []bool{false, true} {
		in := &fakeInput{}
		if fail {
			in.send = func(string, map[string]any) error { return errors.New("unreachable") }
		}
		early := time.Now()
		c := newConsole(t, in, func() display.Input {
			if in.calls.Load() > 0 {
				return display.Input{HDMI: boot, HDMIAt: early}
			}
			return display.Input{HDMI: blank}
		})
		a, err := c.Press(t.Context(), Press{Keys: "enter", Verification: Verification{WaitOptions: display.WaitOptions{Timeout: 1}}})
		if a.Verified || in.calls.Load() != 1 {
			t.Fatal("duplicate send or false positive")
		}
		if fail {
			if !errors.Is(err, ErrDelivery) || a.Delivery != "unknown" {
				t.Fatal(a, err)
			}
		} else if !errors.Is(err, ErrUnverified) || !errors.Is(err, context.DeadlineExceeded) || a.Delivery != "sent" {
			t.Fatal(a, err)
		}
	}
}

func TestReadFindWait(t *testing.T) {
	_, boot := pictures(t)
	c := newConsole(t, &fakeInput{}, func() display.Input { return display.Input{HDMI: boot} })
	c.OCR = ocr.New(t.Context(), "tesseract", "eng")
	if !c.OCR.Available {
		t.Skip(c.OCR.Reason)
	}
	if d, err := c.Read(t.Context(), ReadOptions{}); err != nil || d.Text != "Boot Menu" || len(d.Words) != 2 {
		t.Fatal(d.Text, err)
	}
	if d, err := c.Find(t.Context(), FindOptions{Text: "missing"}); err != nil || d.Found || len(d.Matches) > 0 {
		t.Fatal(err)
	}
	if d, err := c.WaitText(t.Context(), TextWait{FindOptions: FindOptions{Text: "BOOT menu"}, StableMS: 300, Timeout: 3}); err != nil || !d.Found {
		t.Fatal(err)
	}
}

func TestFrozenBaselineNeverSendsInput(t *testing.T) {
	_, boot := pictures(t)
	early := time.Now().Add(-time.Second)
	in := &fakeInput{}
	c := newConsole(t, in, func() display.Input { return display.Input{HDMI: boot, HDMIAt: early} })
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	a, err := c.Press(ctx, Press{Keys: "enter"})
	if !errors.Is(err, context.DeadlineExceeded) || a.Delivery != "not_sent" || in.calls.Load() != 0 {
		t.Fatal("sent input based on cached screen", a, err)
	}
}
