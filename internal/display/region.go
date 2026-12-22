package display

import (
	"bytes"
	"errors"
	"image"
	"image/jpeg"
	"strconv"
	"strings"
)

// Region is a rectangle in pixels of the selected display, from the top left.
type Region struct {
	X      int `json:"x"`
	Y      int `json:"y"`
	Width  int `json:"width"`
	Height int `json:"height"`
}

func (r Region) Validate() error {
	if r.X < 0 || r.Y < 0 || r.Width <= 0 || r.Height <= 0 || r.X > 65535-r.Width || r.Y > 65535-r.Height {
		return errors.New("invalid region: use nonnegative x and y and positive width and height in display pixels")
	}
	return nil
}

// Bounds checks the image size before allocating for a full decode. A nil
// region means the entire frame.
func (r *Region) Bounds(data []byte) (image.Rectangle, error) {
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width < 1 || cfg.Height < 1 || int64(cfg.Width)*int64(cfg.Height) > 32<<20 {
		return image.Rectangle{}, errors.New("invalid or oversized JPEG")
	}
	b := image.Rect(0, 0, cfg.Width, cfg.Height)
	if r == nil {
		return b, nil
	}
	if err := r.Validate(); err != nil {
		return image.Rectangle{}, err
	}
	rect := image.Rect(r.X, r.Y, r.X+r.Width, r.Y+r.Height)
	if !rect.In(b) {
		return image.Rectangle{}, errors.New("region outside selected display")
	}
	return rect, nil
}

// Decode returns a view into the original pixels, retaining the absolute origin.
func (r *Region) Decode(data []byte) (image.Image, error) {
	rect, err := r.Bounds(data)
	if err != nil {
		return nil, err
	}
	img, err := jpeg.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	if r == nil {
		return img, nil
	}
	return img.(interface {
		SubImage(image.Rectangle) image.Image
	}).SubImage(rect), nil
}

// ParseRegion parses the CLI and screenshot query syntax x,y,width,height.
func ParseRegion(raw string) (*Region, error) {
	if raw == "" {
		return nil, nil
	}
	parts := strings.Split(raw, ",")
	if len(parts) != 4 {
		return nil, errors.New("region requires x,y,width,height")
	}
	var v [4]int
	for i, part := range parts {
		n, err := strconv.Atoi(strings.TrimSpace(part))
		if err != nil {
			return nil, errors.New("invalid region")
		}
		v[i] = n
	}
	r := &Region{v[0], v[1], v[2], v[3]}
	return r, r.Validate()
}
