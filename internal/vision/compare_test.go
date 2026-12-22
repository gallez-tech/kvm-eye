package vision

import (
	"bytes"
	"image"
	"image/jpeg"
	"os"
	"testing"
)

func TestCompareSolidFrames(t *testing.T) {
	if !Available {
		t.Skip("requires OpenCV")
	}
	encode := func(value byte, pattern bool) []byte {
		t.Helper()
		img := image.NewGray(image.Rect(0, 0, 320, 180))
		for i := range img.Pix {
			img.Pix[i] = value
			if pattern && (i%320/16+i/320/16)%2 == 0 {
				img.Pix[i] = 255 - value
			}
		}
		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, img, nil); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}
	black, white := encode(0, false), encode(255, false)
	solid, patterned := encode(128, false), encode(20, true)
	for _, tc := range []struct {
		name string
		a, b []byte
		want string
	}{
		{"black and white", black, white, "different"},
		{"same brightness, different detail", solid, patterned, "different"},
		{"blank panel", patterned, solid, "different"},
		{"matching flat frames", solid, solid, "same"},
		{"small exposure difference", solid, encode(140, false), "same"},
		{"matching detail", patterned, patterned, "same"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, err := Compare(tc.a, tc.b)
			if err != nil || s.Verdict != tc.want {
				t.Fatalf("want %s, got %+v, %v", tc.want, s, err)
			}
			quad := Quad{Found: true, Points: [4]Point{{}, {X: 320}, {X: 320, Y: 180}, {Y: 180}}}
			_, warped, err := WarpCompare(tc.b, tc.a, quad, 320, 180, 0)
			if err != nil || warped == nil || warped.Verdict != tc.want {
				t.Fatalf("after warp, want %s, got %+v, %v", tc.want, warped, err)
			}
		})
	}
}

// KVE_A and KVE_B: two JPEG files to compare (manual check).
func TestCompareFiles(t *testing.T) {
	a, b := os.Getenv("KVE_A"), os.Getenv("KVE_B")
	if a == "" || b == "" {
		t.Skip("set KVE_A and KVE_B")
	}
	ia, _ := os.ReadFile(a)
	ib, _ := os.ReadFile(b)
	s, err := Compare(ia, ib)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%+v", s)
}
