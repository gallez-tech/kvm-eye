package webcam

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestDeviceMustBeExplicit(t *testing.T) {
	for _, device := range []string{"", "none"} {
		if err := New(Config{Device: device}, nil).Validate(); err == nil {
			t.Errorf("device %q unexpectedly enabled capture", device)
		}
	}
	if err := New(Config{Device: "/dev/video0"}, nil).Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestFrameFreshnessAndCancellation(t *testing.T) {
	c := New(Config{}, nil)
	if _, _, err := c.Frame(); err == nil {
		t.Fatal("missing frame accepted")
	}
	c.frame, c.seq, c.at = []byte("jpeg"), 1, time.Now()
	if b, n, err := c.Next(t.Context(), 0); err != nil || n != 1 || string(b) != "jpeg" {
		t.Fatal(n, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, _, err := c.Next(ctx, 1); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	c.at = time.Now().Add(-time.Minute)
	if _, _, err := c.Frame(); err == nil {
		t.Fatal("stale frame accepted")
	}
}
