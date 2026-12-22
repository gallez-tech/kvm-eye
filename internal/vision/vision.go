//go:build cgo && !nocv

// Package vision finds a computer screen in a camera frame and compares it
// with the HDMI capture. It wraps a small C++ layer over OpenCV 5
// (contours, brightness, ORB features, perspective warp) and runs YOLO
// (Ultralytics v8/11 ONNX export) through the OpenCV dnn module.
package vision

/*
#cgo CXXFLAGS: -std=c++17 -O2 -I/usr/include/opencv5
#cgo LDFLAGS: -lopencv_core -lopencv_imgproc -lopencv_imgcodecs -lopencv_dnn -lopencv_features -lopencv_geometry -lopencv_flann
#include <stdlib.h>
#include "vision.h"
*/
import "C"

import (
	"errors"
	"unsafe"
)

// Available reports whether the OpenCV backend is compiled in.
const Available = true

func cbytes(b []byte) (*C.uchar, C.int) {
	if len(b) == 0 {
		return nil, 0
	}
	return (*C.uchar)(unsafe.Pointer(&b[0])), C.int(len(b))
}

func fromQuad(q *C.kve_quad) Quad {
	var r Quad
	for i := 0; i < 4; i++ {
		r.Points[i] = Point{X: float64(q.pts[2*i]), Y: float64(q.pts[2*i+1])}
	}
	r.Found = q.found == 1
	r.Score = float64(q.score)
	r.Method = methodName(int(q.method))
	if q.box[2] > 0 {
		r.Box = &Box{X: float64(q.box[0]), Y: float64(q.box[1]), W: float64(q.box[2]), H: float64(q.box[3]),
			Class: className(int(q.cls)), Confidence: float64(q.conf)}
	}
	r.Inliers = int(q.inliers)
	r.Refined = q.refined == 1
	r.Note = C.GoString(&q.err[0])
	return r
}

func toQuad(q Quad) C.kve_quad {
	var c C.kve_quad
	for i := 0; i < 4; i++ {
		c.pts[2*i] = C.float(q.Points[i].X)
		c.pts[2*i+1] = C.float(q.Points[i].Y)
	}
	if q.Found {
		c.found = 1
	}
	c.cls = -1
	if q.Box != nil {
		c.box[0], c.box[1], c.box[2], c.box[3] = C.float(q.Box.X), C.float(q.Box.Y), C.float(q.Box.W), C.float(q.Box.H)
		c.conf = C.float(q.Box.Confidence)
		switch q.Box.Class {
		case "laptop":
			c.cls = 63
		case "tv":
			c.cls = 62
		}
	}
	return c
}

// Detect finds the screen in a JPEG frame. model is the path of a YOLO ONNX
// file, or "" for the OpenCV-only detector.
func Detect(jpeg []byte, model string, minConf float64) (Quad, error) {
	p, n := cbytes(jpeg)
	var cm *C.char
	if model != "" {
		cm = C.CString(model)
		defer C.free(unsafe.Pointer(cm))
	}
	var q C.kve_quad
	C.kve_detect(p, n, cm, C.float(minConf), &q)
	r := fromQuad(&q)
	if !r.Found && r.Note != "" {
		return r, errors.New(r.Note)
	}
	return r, nil
}

// Locate finds the reference image (HDMI capture) inside the scene (webcam
// frame) by feature matching. Found is false when the match is weak.
func Locate(scene, ref []byte) (Quad, error) {
	sp, sn := cbytes(scene)
	rp, rn := cbytes(ref)
	var q C.kve_quad
	C.kve_locate(sp, sn, rp, rn, &q)
	r := fromQuad(&q)
	if !r.Found && r.Inliers == 0 && r.Note != "" {
		return r, errors.New(r.Note)
	}
	return r, nil
}

func takeBuf(b *C.kve_buf) ([]byte, error) {
	if b.data == nil {
		msg := C.GoString(&b.err[0])
		if msg == "" {
			msg = "no output"
		}
		return nil, errors.New(msg)
	}
	defer C.kve_free(b.data)
	return C.GoBytes(unsafe.Pointer(b.data), b.len), nil
}

// Warp returns the quad of the frame, straightened to w x h.
func Warp(jpeg []byte, q Quad, w, h, quality int) ([]byte, error) {
	p, n := cbytes(jpeg)
	var pts [8]C.float
	for i := 0; i < 4; i++ {
		pts[2*i] = C.float(q.Points[i].X)
		pts[2*i+1] = C.float(q.Points[i].Y)
	}
	var b C.kve_buf
	C.kve_warp(p, n, &pts[0], C.int(w), C.int(h), C.int(quality), &b)
	return takeBuf(&b)
}

// Overlay draws the quad and the YOLO box over the frame.
func Overlay(jpeg []byte, q Quad, quality int) ([]byte, error) {
	p, n := cbytes(jpeg)
	cq := toQuad(q)
	var b C.kve_buf
	C.kve_overlay(p, n, &cq, C.int(quality), &b)
	return takeBuf(&b)
}

// Compare returns the similarity of two images (same framing expected).
func Compare(a, b []byte) (Similarity, error) {
	ap, an := cbytes(a)
	bp, bn := cbytes(b)
	var ncc, edge C.float
	var errBuf [256]C.char
	C.kve_compare(ap, an, bp, bn, &ncc, &edge, &errBuf[0])
	if msg := C.GoString(&errBuf[0]); msg != "" {
		return Similarity{}, errors.New(msg)
	}
	return newSimilarity(float64(ncc), float64(edge)), nil
}
