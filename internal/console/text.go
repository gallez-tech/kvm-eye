package console

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"time"

	"github.com/gallez-tech/kvm-eye/internal/display"
	"github.com/gallez-tech/kvm-eye/internal/ocr"
)

// ErrNoDisplay indicates the selected source has no usable live picture.
var ErrNoDisplay = errors.New("no live selected display")

type ReadOptions struct {
	Region *display.Region `json:"region,omitempty" jsonschema:"Optional rectangle in selected display pixels."`
}

type FindOptions struct {
	ReadOptions
	Text string `json:"text" jsonschema:"Literal text to find, ignoring case and whitespace differences."`
}

type TextWait struct {
	FindOptions
	Timeout  int `json:"timeout,omitempty" jsonschema:"Seconds to wait (default 30, maximum 300)."`
	StableMS int `json:"stable_for_ms,omitempty" jsonschema:"Require the text to remain visible for this long in milliseconds."`
}

type Reading struct {
	Frame display.Frame `json:"frame"`
	ocr.Document
}

type Search struct {
	Frame   display.Frame `json:"frame"`
	Found   bool          `json:"found"`
	Matches []ocr.Span    `json:"matches"`
}

func (c *Console) checkText(text string) error {
	if strings.TrimSpace(text) == "" || len(text) > 1024 {
		return errors.New("text must contain between 1 and 1024 bytes")
	}
	if c.OCR == nil || !c.OCR.Available {
		return ocr.ErrUnavailable
	}
	return nil
}

func (c *Console) Read(ctx context.Context, o ReadOptions) (Reading, error) {
	if c.OCR == nil || !c.OCR.Available {
		return Reading{}, ocr.ErrUnavailable
	}
	f, err := c.Eye.Display.Current(ctx)
	if err != nil {
		return Reading{}, err
	}
	if !f.Live {
		return Reading{}, ErrNoDisplay
	}
	f.Region = o.Region
	d, err := c.OCR.Read(ctx, f.Image, o.Region)
	return Reading{Frame: f, Document: d}, err
}

func (c *Console) Find(ctx context.Context, o FindOptions) (Search, error) {
	if err := c.checkText(o.Text); err != nil {
		return Search{}, err
	}
	d, err := c.Read(ctx, o.ReadOptions)
	if err != nil {
		return Search{}, err
	}
	matches := d.Find(o.Text)
	return Search{Frame: d.Frame, Found: len(matches) > 0, Matches: matches}, nil
}

func (c *Console) WaitText(ctx context.Context, o TextWait) (Search, error) {
	if err := c.checkText(o.Text); err != nil {
		return Search{}, err
	}
	w := display.WaitOptions{Region: o.Region, Timeout: o.Timeout, StableMS: o.StableMS}
	if err := w.Validate(); err != nil {
		return Search{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, w.Duration())
	defer cancel()
	return c.waitText(ctx, o, display.Frame{}, time.Time{})
}

func (c *Console) waitText(ctx context.Context, o TextWait, prev display.Frame, sent time.Time) (Search, error) {
	var matches []ocr.Span
	var since display.Frame
	source, width, height := prev.Source, prev.Width, prev.Height
	for {
		f, err := c.Eye.Display.Next(ctx, prev.ID)
		if err != nil {
			return Search{}, err
		}
		same := prev.Live && prev.Source == f.Source && bytes.Equal(prev.Image, f.Image) && prev.CapturedAt.After(sent)
		if !f.Live || prev.Source != f.Source || f.ID != prev.ID+1 || f.At.Sub(prev.At) > 2*time.Second {
			since = display.Frame{}
		}
		prev = f
		if !f.Live || !f.CapturedAt.After(sent) {
			continue
		}
		if source == "" {
			source, width, height = f.Source, f.Width, f.Height
		}
		if o.Region != nil && (source != f.Source || width != f.Width || height != f.Height) {
			return Search{}, errors.New("display source or resolution changed during region wait")
		}
		if !same {
			d, err := c.OCR.Read(ctx, f.Image, o.Region)
			if err != nil {
				return Search{}, err
			}
			matches = d.Find(o.Text)
		}
		if len(matches) == 0 {
			since = display.Frame{}
			continue
		}
		if since.ID == 0 {
			since = f
		}
		if f.StableSince(since) >= time.Duration(o.StableMS)*time.Millisecond {
			f.Region = o.Region
			return Search{Frame: f, Found: true, Matches: matches}, nil
		}
	}
}
