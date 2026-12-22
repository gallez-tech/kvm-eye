package display

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/jpeg"
	"testing"
	"time"
)

func picture(value byte) []byte {
	img := image.NewGray(image.Rect(0, 0, 128, 72))
	for i := range img.Pix {
		img.Pix[i] = value
	}
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, nil); err != nil {
		panic(err)
	}
	return b.Bytes()
}
func TestSelection(t *testing.T) {
	m := New(nil, 0)
	now := time.Now()
	h, p := picture(80), picture(150)
	for _, tc := range []struct {
		in                Input
		source, alternate string
		stale             bool
	}{
		{Input{HDMI: h, Screen: p}, "hdmi", "", false},
		{Input{HDMI: h, Screen: p, Different: true}, "hdmi", "screen", false},
		{Input{HDMI: picture(0), Screen: p}, "screen", "", false},
		{Input{Webcam: h}, "webcam", "", false},
		{Input{}, "webcam", "", true},
	} {
		m.observe(tc.in, now)
		f := m.current
		if f.Source != tc.source || f.Stale != tc.stale || f.Alternate != tc.alternate {
			t.Fatal(f.Source, f.Stale, f.Alternate)
		}
	}
	if len(m.History(0, 0)) != 0 {
		t.Fatal("history not opted in")
	}
	if m.Select("invalid") == nil {
		t.Fatal("bad mode")
	}
	m.Select("screen")
	m.observe(Input{HDMI: h}, now)
	if m.current.Image != nil {
		t.Fatal("manual selection fell back")
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if f, err := m.Wait(ctx, "hdmi", WaitOptions{}); err != nil || !bytes.Equal(f.Image, h) {
		t.Fatal("signal wait blocked by selected display", err)
	}
}
func TestFrozenAndStable(t *testing.T) {
	m := New(nil, time.Minute)
	now := time.Now().Add(-15 * time.Second)
	in := Input{HDMI: picture(120), Screen: picture(180), Different: true}
	for i := range 7 {
		m.observe(in, now.Add(time.Duration(i)*time.Second))
	}
	if m.current.Source != "hdmi" || m.current.StableMS != 6000 || len(m.history) != 1 {
		t.Fatal("static desktop marked frozen or duplicated")
	}
	for i := range 4 {
		in.Screen = picture(byte(80 + i*40))
		m.observe(in, now.Add(time.Duration(i+7)*time.Second))
	}
	if m.current.Source != "screen" || m.current.Alternate != "hdmi" {
		t.Fatal("changing panel ignored")
	}
	in.HDMI = picture(190)
	m.observe(in, now.Add(11*time.Second))
	if m.current.Source != "hdmi" {
		t.Fatal("HDMI did not recover")
	}
}
func TestHistory(t *testing.T) {
	m := New(nil, 30*time.Second)
	now := time.Now()
	for i, v := range []byte{30, 31, 100, 200} {
		m.observe(Input{HDMI: picture(v)}, now.Add(time.Duration(i-4)*time.Second))
	}
	if len(m.history) != 3 || len(m.History(0, 2)) != 2 || m.history[0].ID != 1 {
		t.Fatal("keyframe deduplication")
	}
	m.prune(now.Add(time.Minute))
	if m.size != 0 || len(m.history) != 0 {
		t.Fatal("expired history retained")
	}
}
func TestWait(t *testing.T) {
	m := New(nil, 0)
	now := time.Now().Add(-100 * time.Millisecond)
	m.observe(Input{HDMI: picture(60)}, now)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		f, err := m.Wait(ctx, "change", WaitOptions{Threshold: .15, StableMS: 500})
		if err == nil && (f.Source != "hdmi" || f.Change < .15 || f.StableMS < 500) {
			err = errors.New("returned early")
		}
		done <- err
	}()
	for i, v := range []byte{61, 150, 155} {
		select {
		case <-m.wake:
		case <-ctx.Done():
			t.Fatal("waiter did not request next sample")
		}
		m.observe(Input{HDMI: picture(v)}, now.Add(time.Duration(i+1)*period))
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if _, err := m.Wait(ctx, "hdmi", WaitOptions{}); err != nil {
		t.Fatal(err)
	}
	cancel()
	if _, err := m.Wait(ctx, "black", WaitOptions{}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
func TestProducer(t *testing.T) {
	blackFrame := picture(0)
	m := New(func(context.Context) Input { return Input{HDMI: blackFrame} }, 0)
	go m.Run(t.Context())
	if f, err := m.Wait(t.Context(), "black", WaitOptions{Timeout: 2}); err != nil || !f.Black {
		t.Fatal(err)
	}
	if _, err := m.Wait(t.Context(), "stable", WaitOptions{Timeout: 3, StableMS: 500}); err != nil {
		t.Fatal(err)
	}
}

func TestStaleFrameCannotSatisfyWait(t *testing.T) {
	m := New(func(context.Context) Input { return Input{} }, 0)
	m.observe(Input{HDMI: picture(0)}, time.Now())
	m.observe(Input{}, time.Now())
	go m.Run(t.Context())
	if _, err := m.Wait(t.Context(), "stable", WaitOptions{Timeout: 1, StableMS: 100}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
}
