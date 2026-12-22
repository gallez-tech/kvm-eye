// Command visiontest runs the vision package on image files (development aid).
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"time"

	"github.com/gallez-tech/kvm-eye/internal/vision"
)

func main() {
	if len(os.Args) < 3 {
		fmt.Println("usage: visiontest webcam.jpg outdir [model.onnx] [hdmi.jpg]")
		os.Exit(2)
	}
	img, err := os.ReadFile(os.Args[1])
	if err != nil {
		panic(err)
	}
	out := os.Args[2]
	model := ""
	if len(os.Args) > 3 {
		model = os.Args[3]
	}
	t := time.Now()
	q, err := vision.Detect(img, model, 0.25)
	j, _ := json.MarshalIndent(q, "", " ")
	fmt.Printf("detect %v err=%v\n%s\n", time.Since(t), err, j)
	ov, _ := vision.Overlay(img, q, 85)
	os.WriteFile(out+"/overlay.jpg", ov, 0o644)
	if q.Found {
		w, err := vision.Warp(img, q, 1280, 720, 90)
		if err == nil {
			os.WriteFile(out+"/warp.jpg", w, 0o644)
		}
		if len(os.Args) > 4 {
			h, _ := os.ReadFile(os.Args[4])
			s, err := vision.Compare(w, h)
			fmt.Printf("compare %+v err=%v\n", s, err)
			l, err := vision.Locate(img, h)
			lj, _ := json.Marshal(l)
			fmt.Printf("locate %s err=%v\n", lj, err)
		}
	}
}
