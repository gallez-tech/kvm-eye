package display

import (
	"bytes"
	"context"
	"errors"
	"time"
)

type WaitOptions struct {
	Timeout   int     `json:"timeout,omitempty" jsonschema:"Timeout in seconds (default 30; maximum 300)."`
	Threshold float64 `json:"threshold,omitempty" jsonschema:"Fraction of changed patches (0 to 1; default 0.025)."`
	StableMS  int     `json:"stable_for_ms,omitempty" jsonschema:"Require this many milliseconds of stability after matching."`
	Region    *Region `json:"region,omitempty" jsonschema:"Rectangle in selected display pixels for change or stability checks."`
}

func (o WaitOptions) Validate() error {
	if o.Timeout < 0 || o.Timeout > 300 || o.Threshold < 0 || o.Threshold > 1 || o.StableMS < 0 || o.StableMS > 300000 {
		return errors.New("invalid wait options")
	}
	if o.StableMS > int(o.Duration().Milliseconds()) {
		return errors.New("stability interval exceeds timeout")
	}
	if o.Region != nil {
		return o.Region.Validate()
	}
	return nil
}

func (o WaitOptions) Duration() time.Duration {
	if o.Timeout == 0 {
		return 30 * time.Second
	}
	return time.Duration(o.Timeout) * time.Second
}

func (m *Monitor) Wait(ctx context.Context, event string, o WaitOptions) (Frame, error) {
	return m.wait(ctx, event, o, Frame{}, time.Time{})
}

// WaitAfter verifies a change on the original display against a pre-action
// baseline. Selection changes and a moving alternate screen are not evidence.
func (m *Monitor) WaitAfter(ctx context.Context, o WaitOptions, baseline Frame, sent time.Time) (Frame, error) {
	return m.wait(ctx, "change", o, baseline, sent)
}

func (m *Monitor) wait(ctx context.Context, event string, o WaitOptions, baseline Frame, sent time.Time) (Frame, error) {
	if err := o.Validate(); err != nil {
		return Frame{}, err
	}
	switch event {
	case "region":
		if o.Region == nil {
			return Frame{}, errors.New("region is required")
		}
		event = "change"
	case "change", "stable":
	case "black", "hdmi":
		if o.Region != nil {
			return Frame{}, errors.New("region requires a change or stability wait")
		}
	default:
		return Frame{}, errors.New("unknown display event")
	}
	if o.Threshold == 0 {
		o.Threshold = sensitivity
	}
	if event == "stable" && o.StableMS == 0 {
		o.StableMS = 1000
	}
	ctx, cancel := context.WithTimeout(ctx, o.Duration())
	defer cancel()

	// Work on copies so the shared display and history retain their original
	// fingerprints and images even when clients watch different regions.
	primaryOnly := o.Region != nil || !sent.IsZero()
	var last Frame
	watched := func(f Frame) (Frame, error) {
		if primaryOnly {
			f.Alternate, f.other = "", nil
		}
		if o.Region != nil {
			if last.sig != nil && bytes.Equal(f.Image, last.Image) {
				f.sig = last.sig
				return f, nil
			}
			img, err := o.Region.Decode(f.Image)
			if err != nil {
				return Frame{}, err
			}
			f.sig = sample(img)
			last = f
		}
		return f, nil
	}
	if baseline.Image != nil {
		var err error
		baseline, err = watched(baseline)
		if err != nil {
			return Frame{}, err
		}
	}
	var candidate Frame
	prev := baseline
	for {
		f, err := m.next(ctx, prev.ID, event == "hdmi")
		if err != nil {
			return Frame{}, err
		}
		if f.ID != prev.ID+1 || f.At.Sub(prev.At) > 2*time.Second || !f.Live {
			candidate = Frame{}
		}
		prev = f
		if !f.Live || !f.CapturedAt.After(sent) {
			continue
		}
		if primaryOnly && baseline.Image != nil && (baseline.Source != f.Source || baseline.Width != f.Width || baseline.Height != f.Height) {
			return Frame{}, errors.New("display source or resolution changed during wait")
		}
		view, err := watched(f)
		if err != nil {
			return Frame{}, err
		}
		if baseline.Image == nil {
			baseline = view
		}
		diff := delta(baseline, view)
		matched := event == "stable" || event == "hdmi" && f.HDMI || event == "black" && f.Black || event == "change" && diff >= o.Threshold
		if !matched {
			candidate = Frame{}
			continue
		}
		if candidate.Image == nil || delta(candidate, view) >= o.Threshold {
			candidate = view
		}
		stable := f.StableSince(candidate)
		if stable >= time.Duration(o.StableMS)*time.Millisecond {
			f.Change, f.Region, f.StableMS = diff, o.Region, stable.Milliseconds()
			return f, nil
		}
	}
}
