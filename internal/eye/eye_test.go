package eye

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/jpeg"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gallez-tech/kvm-eye/internal/vision"
)

func TestPinProtectsAgainstLateDetection(t *testing.T) {
	e := new(Eye)
	if err := e.Pin([4]vision.Point{{}, {X: 100}, {X: 100, Y: 60}, {Y: 60}}); err != nil {
		t.Fatal(err)
	}
	e.setQuad(vision.Quad{Found: true, Method: "feature-match"})
	if q, _, p, _ := e.Quad(); !p || q.Method != "manual" {
		t.Fatal(q)
	}
	e.Unpin()
	e.setQuad(vision.Quad{Found: true, Method: "contour", Score: .6})
	if q, _, p, _ := e.Quad(); p || q.Method != "contour" {
		t.Fatal(q)
	}
}

type screenshotFunc func(context.Context) ([]byte, error)

func (f screenshotFunc) Screenshot(ctx context.Context, _ string) ([]byte, error) { return f(ctx) }

func TestSharedHDMICancellation(t *testing.T) {
	e := new(Eye)
	started, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	e.hdmi.source = screenshotFunc(func(ctx context.Context) ([]byte, error) {
		if calls.Add(1) == 1 {
			close(started)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-release:
			return []byte("frame"), nil
		}
	})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	result := make(chan error, 1)
	go func() { _, err := e.HDMI(ctx); result <- err }()
	<-started
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("blocked on network")
	}
	close(release)
	for range 2 {
		b, err := e.HDMI(t.Context())
		if err != nil || string(b) != "frame" || calls.Load() != 1 {
			t.Fatal(err, calls.Load())
		}
	}
}

type camera struct {
	data  []byte
	calls int
}

func (c *camera) Frame() ([]byte, time.Time, error)                    { c.calls++; return c.data, time.Now(), nil }
func (c *camera) Next(context.Context, uint64) ([]byte, uint64, error) { panic("unexpected Next") }

func TestComparisonAndStream(t *testing.T) {
	if !vision.Available {
		t.Skip("requires OpenCV")
	}
	var buf bytes.Buffer
	gray := image.NewGray(image.Rect(0, 0, 320, 180))
	for i := range gray.Pix {
		gray.Pix[i] = byte(i/7 + i%31)
	}
	if err := jpeg.Encode(&buf, gray, nil); err != nil {
		t.Fatal(err)
	}
	cam := &camera{data: buf.Bytes()}
	e := New(cam, nil, Options{OutWidth: 320, OutHeight: 180}, nil)
	e.hdmi.source = screenshotFunc(func(context.Context) ([]byte, error) { return cam.data, nil })
	pts := [4]vision.Point{{}, {X: 320}, {X: 320, Y: 180}, {Y: 180}}
	if err := e.Pin(pts); err != nil {
		t.Fatal(err)
	}
	cam.calls = 0
	result := e.CompareImages(t.Context())
	if cam.calls != 1 || result.Report.Similarity == nil || result.Report.Similarity.Verdict != "same" || !bytes.Equal(result.HDMI, cam.data) {
		t.Fatalf("%+v", result.Report)
	}
	if _, err := jpeg.Decode(bytes.NewReader(result.Screen)); err != nil {
		t.Fatal(err)
	}
	report := e.Compare(t.Context())
	if report.Similarity == nil || *report.Similarity != *result.Report.Similarity {
		t.Fatalf("%+v", report)
	}
	bad := New(cam, nil, Options{}, nil)
	bad.Pin(pts)
	bad.hdmi.source = screenshotFunc(func(context.Context) ([]byte, error) { return []byte("invalid JPEG"), nil })
	if r := bad.Compare(t.Context()); !r.ScreenFound || r.Similarity != nil || r.ScreenError != "" {
		t.Fatalf("bad reference lost valid screen: %+v", r)
	}
	for _, screen := range []bool{true, false} {
		first, err := e.StreamFrame(cam.data, 1, screen)
		if err != nil {
			t.Fatal(err)
		}
		next, err := e.StreamFrame(cam.data, 1, screen)
		if err != nil || &first[0] != &next[0] {
			t.Fatal("render not shared")
		}
		pts[0].X += 10
		e.Pin(pts)
		next, err = e.StreamFrame(cam.data, 1, screen)
		if err != nil || &first[0] == &next[0] {
			t.Fatal("stale calibration")
		}
	}
}

func TestCalibrationLifecycle(t *testing.T) {
	dir := t.TempDir()
	path := CalibrationPath(dir, "vdo:private-feed")
	if path == CalibrationPath(dir, "/dev/video1") {
		t.Fatal("camera collision")
	}
	cam := new(camera)
	resize := func(w int) {
		var buf bytes.Buffer
		jpeg.Encode(&buf, image.NewGray(image.Rect(0, 0, w, 100)), nil)
		cam.data = buf.Bytes()
	}
	resize(200)
	fresh := func() *Eye { return New(cam, nil, Options{Calibration: path}, nil) }
	pts := [4]vision.Point{{X: 1, Y: 1}, {X: 190, Y: 1}, {X: 190, Y: 99}, {X: 1, Y: 99}}
	e := fresh()
	if err := e.Pin(pts); err != nil {
		t.Fatal(err)
	}
	for _, invalid := range [][4]vision.Point{
		{},
		{pts[0], pts[1], pts[3], pts[2]},
		{pts[0], {X: 201, Y: 1}, pts[2], pts[3]},
	} {
		if err := e.Pin(invalid); err == nil {
			t.Fatal("invalid manual corners accepted", invalid)
		}
		if q, _, pinned, _ := e.Quad(); !pinned || q.Points != pts {
			t.Fatal("invalid corners replaced the current calibration")
		}
	}
	restored := fresh()
	restored.RestoreCalibration()
	if q, _, p, _ := restored.Quad(); !p || q.Points != pts {
		t.Fatal(q)
	}
	resize(300)
	restored.RestoreCalibration()
	if q, _, p, _ := restored.Quad(); p || q.Found {
		t.Fatal("wrong resolution")
	}
	resize(200)
	restored.RestoreCalibration()
	restored.Unpin()
	next := fresh()
	next.RestoreCalibration()
	if q, _, _, _ := next.Quad(); q.Found {
		t.Fatal("manual corners resurrected")
	}
	next.setQuad(vision.Quad{Found: true, Method: "contour", Score: .98, Points: pts})
	auto := fresh()
	auto.RestoreCalibration()
	if q, _, p, _ := auto.Quad(); p || !q.Found || q.Points != pts || q.Score != 0 {
		t.Fatal(q)
	}
}
