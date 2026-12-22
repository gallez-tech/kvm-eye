//go:build cgo && !nocv

package vision

import (
	"bytes"
	"image"
	"image/jpeg"
	"testing"
)

func BenchmarkComparison(b *testing.B) {
	const w, h = 1280, 720
	img := image.NewGray(image.Rect(0, 0, w, h))
	for i := range img.Pix {
		img.Pix[i] = byte((i%w)/8 + (i/w)/4)
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, nil); err != nil {
		b.Fatal(err)
	}
	frame := buf.Bytes()
	q := Quad{Found: true, Points: [4]Point{{}, {X: w}, {X: w, Y: h}, {Y: h}}}
	b.Run("JPEG-round-trip", func(b *testing.B) {
		for b.Loop() {
			warped, err := Warp(frame, q, w, h, 85)
			if err != nil {
				b.Fatal(err)
			}
			if _, err := Compare(frame, warped); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("JPEG-round-trip-and-second-warp", func(b *testing.B) {
		for b.Loop() {
			warped, err := Warp(frame, q, w, h, 85)
			if err != nil {
				b.Fatal(err)
			}
			if _, err := Compare(frame, warped); err != nil {
				b.Fatal(err)
			}
			if _, err := Warp(frame, q, w, h, 85); err != nil {
				b.Fatal(err)
			}
		}
	})
	for name, quality := range map[string]int{"with-image": 85, "report-only": 0} {
		b.Run(name, func(b *testing.B) {
			for b.Loop() {
				if _, _, err := WarpCompare(frame, frame, q, w, h, quality); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
