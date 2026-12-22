package console

import (
	"context"
	"errors"
	"fmt"
	"image"
	"strings"
	"time"

	"github.com/gallez-tech/kvm-eye/internal/display"
	"github.com/gallez-tech/kvm-eye/internal/ocr"
)

type Verification struct {
	display.WaitOptions
	UntilText string `json:"until_text,omitempty" jsonschema:"Wait for this text to appear. If omitted, wait for a visual change."`
}

type Press struct {
	Verification
	Keys string `json:"keys" jsonschema:"Key or combination, for example f12 or ctrl+alt+delete."`
}

type Click struct {
	Verification
	X *int `json:"x" jsonschema:"Horizontal KVM video pixel coordinate."`
	Y *int `json:"y" jsonschema:"Vertical KVM video pixel coordinate."`
}

// Delivery is "unknown" if the controller could have acted before returning
// an error. A caller must be able to distinguish that from a validation failure.
type Action struct {
	Delivery string         `json:"delivery"`
	Verified bool           `json:"verified"`
	BeforeID uint64         `json:"before_id,omitempty"`
	SentAt   time.Time      `json:"sent_at,omitzero"`
	Frame    *display.Frame `json:"frame,omitempty"`
	Matches  []ocr.Span     `json:"matches,omitempty"`
	Error    string         `json:"error,omitempty"`
}

var ErrDelivery = errors.New("input delivery unknown")
var ErrUnverified = errors.New("input sent but not verified")

func (c *Console) Press(ctx context.Context, p Press) (Action, error) {
	if strings.TrimSpace(p.Keys) == "" || len(p.Keys) > 256 {
		return Action{Delivery: "not_sent"}, errors.New("keys must contain between 1 and 256 bytes")
	}
	return c.verify(ctx, p.Verification, p.Keys, nil)
}

func (c *Console) Click(ctx context.Context, p Click) (Action, error) {
	if !c.Controls.Pointer {
		return Action{Delivery: "not_sent"}, errors.New("controller does not support KVM video coordinates")
	}
	if p.X == nil || p.Y == nil || *p.X < 0 || *p.Y < 0 {
		return Action{Delivery: "not_sent"}, errors.New("click requires nonnegative x and y coordinates")
	}
	point := image.Pt(*p.X, *p.Y)
	return c.verify(ctx, p.Verification, "", &point)
}

// verify runs under the same exclusive operation guard as raw input. The
// controller is called at most once, even if a signal drops during the wait.
func (c *Console) verify(ctx context.Context, v Verification, keys string, click *image.Point) (Action, error) {
	a := Action{Delivery: "not_sent"}
	if c.Controls.Input == nil {
		return a, errors.New("no input controller")
	}
	if err := v.Validate(); err != nil {
		return a, err
	}
	if v.UntilText != "" {
		if err := c.checkText(v.UntilText); err != nil {
			return a, err
		}
		if v.Threshold != 0 {
			return a, errors.New("threshold only applies to visual change")
		}
	}
	ctx, cancel := context.WithTimeout(ctx, v.Duration())
	defer cancel()
	before, err := c.Eye.Display.Fresh(ctx)
	if err != nil {
		return a, err
	}
	if !before.Live {
		return a, ErrNoDisplay
	}
	a.BeforeID = before.ID
	if v.Region != nil {
		if _, err := v.Region.Bounds(before.Image); err != nil {
			return a, err
		}
	}
	tool, args := "press_key", map[string]any{"keys": keys}
	if click != nil {
		if before.Source != "hdmi" {
			return a, errors.New("click requires KVM video as the selected display")
		}
		if !click.In(image.Rect(0, 0, before.Width, before.Height)) {
			return a, errors.New("click outside KVM video")
		}
		tool, args = "click", map[string]any{"x": click.X, "y": click.Y}
	}
	if v.UntilText != "" {
		doc, err := c.OCR.Read(ctx, before.Image, v.Region)
		if err != nil {
			return a, err
		}
		if len(doc.Find(v.UntilText)) > 0 {
			return a, errors.New("target text already visible, no input sent")
		}
	}
	if err := ctx.Err(); err != nil {
		return a, err
	}
	if _, err := c.Controls.Send(ctx, tool, args); err != nil {
		a.Delivery = "unknown"
		return a, fmt.Errorf("%w: %w", ErrDelivery, err)
	}
	a.SentAt, a.Delivery = time.Now(), "sent"
	var f display.Frame
	if v.UntilText == "" {
		f, err = c.Eye.Display.WaitAfter(ctx, v.WaitOptions, before, a.SentAt)
	} else {
		opts := TextWait{FindOptions: FindOptions{ReadOptions: ReadOptions{Region: v.Region}, Text: v.UntilText}, StableMS: v.StableMS}
		var match Search
		match, err = c.waitText(ctx, opts, before, a.SentAt)
		f, a.Matches = match.Frame, match.Matches
	}
	if err != nil {
		return a, fmt.Errorf("%w: %w", ErrUnverified, err)
	}
	a.Verified, a.Frame = true, &f
	return a, nil
}
