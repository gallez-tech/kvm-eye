VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
PREFIX  ?= /usr/local
MODEL_DIR ?= $(HOME)/.local/share/kvm-eye/models
MODEL_URL ?= https://github.com/ultralytics/assets/releases/download/v8.3.0/yolo11n.onnx

.PHONY: all test model install clean

all:
	go build -ldflags "-X main.version=$(VERSION)" -o bin/kvm-eye ./cmd/kvm-eye

test:
	go test ./...

model:
	install -d $(MODEL_DIR)
	curl -fL -o $(MODEL_DIR)/yolo11n.onnx $(MODEL_URL)

install: all
	install -Dm755 bin/kvm-eye $(DESTDIR)$(PREFIX)/bin/kvm-eye

clean:
	rm -rf bin
