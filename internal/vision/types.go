package vision

import "errors"

// ErrComparison means the warp succeeded but similarity could not be computed.
var ErrComparison = errors.New("comparison failed")

// Point is a pixel position in the source frame.
type Point struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

// Box is a YOLO detection.
type Box struct {
	X          float64 `json:"x"`
	Y          float64 `json:"y"`
	W          float64 `json:"w"`
	H          float64 `json:"h"`
	Class      string  `json:"class"`
	Confidence float64 `json:"confidence"`
}

// Quad is the screen found in a frame. Points are top-left, top-right,
// bottom-right, bottom-left.
type Quad struct {
	Found   bool     `json:"found"`
	Points  [4]Point `json:"points"`
	Score   float64  `json:"score"`
	Method  string   `json:"method,omitempty"`
	Box     *Box     `json:"box,omitempty"`
	Inliers int      `json:"inliers,omitempty"`
	Refined bool     `json:"refined"` // corners fitted to the screen edges
	Note    string   `json:"note,omitempty"`
}

// Similarity compares two frames of the same screen.
type Similarity struct {
	Grey    float64 `json:"grey"`    // correlation of grey levels, -1..1
	Edges   float64 `json:"edges"`   // correlation of edge maps, -1..1
	Score   float64 `json:"score"`   // combined, 0..1
	Verdict string  `json:"verdict"` // same, similar, different
}

func newSimilarity(grey, edges float64) Similarity {
	s := 0.4*grey + 0.6*edges
	if s < 0 {
		s = 0
	}
	if s > 1 {
		s = 1
	}
	v := "different"
	switch {
	case s >= 0.45:
		v = "same"
	case s >= 0.30:
		v = "similar"
	}
	return Similarity{Grey: grey, Edges: edges, Score: s, Verdict: v}
}

func methodName(m int) string {
	switch m {
	case 1:
		return "contour"
	case 2:
		return "yolo+contour"
	case 3:
		return "yolo-box"
	case 4:
		return "feature-match"
	}
	return ""
}

func className(c int) string {
	switch c {
	case 63:
		return "laptop"
	case 62:
		return "tv"
	}
	return ""
}
