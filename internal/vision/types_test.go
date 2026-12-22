package vision

import "testing"

func TestSimilarityVerdict(t *testing.T) {
	for _, c := range []struct {
		grey, edges float64
		want        string
	}{
		{0.73, 0.45, "same"},      // lock screen, HDMI vs webcam (measured)
		{0.67, 0.39, "same"},      // same screen, quad with some bezel
		{0.45, 0.25, "similar"},   // partly hidden
		{0.25, 0.14, "different"}, // lit HDMI vs dark panel
		{-0.5, -0.5, "different"},
	} {
		s := newSimilarity(c.grey, c.edges)
		if s.Verdict != c.want {
			t.Errorf("grey %.2f edges %.2f: %s (score %.2f), want %s", c.grey, c.edges, s.Verdict, s.Score, c.want)
		}
		if s.Score < 0 || s.Score > 1 {
			t.Errorf("score out of range: %v", s.Score)
		}
	}
}
