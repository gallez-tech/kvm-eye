FROM golang:1.27-bookworm AS build
RUN apt-get update && apt-get install -y --no-install-recommends \
    libopencv-calib3d-dev libopencv-dnn-dev libopencv-imgcodecs-dev \
    && rm -rf /var/lib/apt/lists/*
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/ cmd/
COPY internal/ internal/
ARG VERSION=dev
RUN go build -tags opencv4 -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /kvm-eye ./cmd/kvm-eye

FROM debian:bookworm-slim
RUN apt-get update && apt-get install -y --no-install-recommends \
    ca-certificates ffmpeg tesseract-ocr tesseract-ocr-eng \
    libopencv-calib3d406 libopencv-dnn406 libopencv-imgcodecs406 \
    && rm -rf /var/lib/apt/lists/* \
    && install -d -o 65532 -g 65532 /data
COPY --from=build /kvm-eye /usr/local/bin/kvm-eye
ENV HOME=/data KVM_EYE_CONFIG=/data/machines.json KVM_EYE_CALIBRATION_DIR=/data/calibration KVM_EYE_LISTEN=0.0.0.0:8090
USER 65532:65532
EXPOSE 8090
ENTRYPOINT ["/usr/local/bin/kvm-eye"]
CMD ["serve"]
