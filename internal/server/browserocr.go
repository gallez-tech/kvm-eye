package server

import (
	"net/http"
	"os"
	"path/filepath"
)

func browserOCRAsset(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("file")
	switch name {
	case "tesseract.min.js", "worker.min.js", "tesseract-core-lstm.wasm.js", "eng.traineddata.gz":
	default:
		http.NotFound(w, r)
		return
	}
	root := os.Getenv("XDG_DATA_HOME")
	if root == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			http.NotFound(w, r)
			return
		}
		root = filepath.Join(home, ".local", "share")
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, max-age=3600")
	http.ServeFile(w, r, filepath.Join(root, "kvm-eye", "ocr", name))
}
