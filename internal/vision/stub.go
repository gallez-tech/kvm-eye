//go:build !cgo || nocv

package vision

import "errors"

// Available reports whether the OpenCV backend is compiled in.
const Available = false

var errNoCV = errors.New("vision: built without OpenCV (cgo disabled or nocv tag)")

func Detect(jpeg []byte, model string, minConf float64) (Quad, error) { return Quad{}, errNoCV }
func Locate(scene, ref []byte) (Quad, error)                          { return Quad{}, errNoCV }
func Warp(jpeg []byte, q Quad, w, h, quality int) ([]byte, error)     { return nil, errNoCV }
func Overlay(jpeg []byte, q Quad, quality int) ([]byte, error)        { return jpeg, nil }
func Compare(a, b []byte) (Similarity, error)                         { return Similarity{}, errNoCV }

var _ = newSimilarity

func WarpCompare(jpeg, ref []byte, q Quad, w, h, quality int) ([]byte, *Similarity, error) {
	return nil, nil, errNoCV
}
