package display

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/jpeg"
	"math"
	"testing"
	"time"
)

func halves(left, right byte) []byte {
	img := image.NewGray(image.Rect(0, 0, 128, 72))
	for i := range img.Pix {
		img.Pix[i] = left
		if i%128 >= 64 {
			img.Pix[i] = right
		}
	}
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, nil); err != nil {
		panic(err)
	}
	return b.Bytes()
}

func TestRegionBounds(t *testing.T) {
	img := picture(70)
	for _, r := range []Region{{-1, 0, 5, 6}, {0, 0, 129, 1}, {0, 0, 1, 0}, {math.MaxInt, 1, 1, 2}, {32, 0, math.MaxInt, 10}} {
		if _, err := r.Decode(img); err == nil {
			t.Fatal("accepted invalid region", r)
		}
	}
	if _, err := (&Region{127, 71, 1, 1}).Decode(img); err != nil {
		t.Fatal(err)
	}
	m := New(nil, 0)
	if _, err := m.Wait(t.Context(), "region", WaitOptions{}); err == nil {
		t.Fatal("missing region")
	}
}

func TestRegionWait(t *testing.T) {
	m := New(nil, 0)
	now := time.Now()
	base := m.observe(Input{HDMI: halves(40, 100)}, now)
	r := &Region{64, 0, 64, 72}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		f, err := m.Wait(ctx, "region", WaitOptions{Region: r})
		if err == nil && (f.ID != base.ID+2 || f.Change < .99 || f.Region != r) {
			err = errors.New("matched outside region or wrong fraction")
		}
		done <- err
	}()
	for i, in := range []Input{{HDMI: halves(150, 100), Screen: picture(50), Different: true}, {HDMI: halves(150, 200), Screen: picture(50), Different: true}} {
		select {
		case <-m.wake:
			m.observe(in, now.Add(time.Duration(i+1)*period))
		case err := <-done:
			t.Fatal("early result", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if m.current.Region != nil || m.current.Change > .6 {
		t.Fatal("region check altered global view")
	}
}

func TestCaptureTimeAndActionBoundary(t *testing.T) {
	now := time.Now()
	m := New(nil, 0)
	in := Input{HDMI: picture(110), HDMIAt: now.Add(-time.Second), Screen: picture(70), CameraAt: now.Add(-time.Millisecond), Different: true}
	base := m.observe(in, now)
	repeated := m.observe(in, now.Add(period))
	if base.CapturedAt != in.HDMIAt || base.OtherCapturedAt != in.CameraAt || repeated.StableMS != 0 {
		t.Fatal("stale capture advanced clock")
	}
	in.HDMI = picture(220)
	m.observe(in, now.Add(2*period))
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if _, err := m.WaitAfter(ctx, WaitOptions{}, base, now); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("pre-action picture confirmed input", err)
	}
	in.HDMIAt = now.Add(time.Millisecond)
	m.observe(in, now.Add(3*period))
	if f, err := m.WaitAfter(t.Context(), WaitOptions{}, base, now); err != nil || f.Change < .99 {
		t.Fatal(err)
	}
}

func TestVerificationRejectsDisplaySwitch(t *testing.T) {
	m := New(nil, 0)
	now := time.Now()
	base := m.observe(Input{HDMI: picture(65)}, now)
	for _, next := range []Input{{Webcam: picture(180)}, {HDMI: resizedPicture(t)}} {
		m.observe(next, now.Add(time.Millisecond))
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		_, err := m.WaitAfter(ctx, WaitOptions{}, base, now)
		cancel()
		if err == nil || errors.Is(err, context.DeadlineExceeded) {
			t.Fatal("display switch must stop verification", err)
		}
	}
}

func resizedPicture(t *testing.T) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := jpeg.Encode(&b, image.NewGray(image.Rect(0, 0, 320, 180)), nil); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}
