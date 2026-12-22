package eye

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestAdaptiveScreenshots(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		var calls atomic.Int32
		var unavailable, changed atomic.Bool
		e := New(nil, screenshotFunc(func(context.Context) ([]byte, error) {
			calls.Add(1)
			if unavailable.Load() {
				return nil, errors.New("offline")
			}
			if changed.Load() {
				return []byte("second"), nil
			}
			return []byte("first"), nil
		}), Options{}, nil)
		gap := time.Second / 8
		var at time.Time
		poll := func(want time.Duration) {
			t.Helper()
			start := time.Now()
			img, next, err := e.NextScreenshot(ctx, at, gap)
			if time.Since(start) != want || !next.After(at) || (err != nil) != unavailable.Load() {
				t.Fatalf("expected gap %s, got %s, err %v", want, time.Since(start), err)
			}
			count := calls.Load()
			for range 4 {
				other, stamp, _ := e.NextScreenshot(ctx, at, gap)
				if stamp != next || string(other) != string(img) {
					t.Fatal("viewer got a different capture")
				}
			}
			if calls.Load() != count {
				t.Fatal("viewers multiplied requests")
			}
			at = next
		}
		poll(0)
		for range 17 {
			poll(gap)
		}
		poll(500 * time.Millisecond)
		changed.Store(true)
		poll(500 * time.Millisecond)
		poll(gap)
		unavailable.Store(true)
		poll(gap)
		poll(500 * time.Millisecond)
		unavailable.Store(false)
		poll(time.Second)
		poll(gap)
	})
}
