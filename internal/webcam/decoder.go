package webcam

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/pion/rtcp"
	"github.com/pion/webrtc/v4"
	"github.com/pion/webrtc/v4/pkg/media"
	"github.com/pion/webrtc/v4/pkg/media/h264writer"
	"github.com/pion/webrtc/v4/pkg/media/ivfwriter"
)

// Depacketize in Go. Only elementary video or IVF goes into the decoder,
// never a network address, signaling credentials, or the user's viewer URL.
func packetWriter(w io.Writer, codec string) (media.Writer, string, error) {
	switch strings.ToLower(codec) {
	case "video/h264":
		return h264writer.NewWith(w), "h264", nil
	case "video/vp8", "video/vp9", "video/av1":
		ivf, err := ivfwriter.NewWith(w, ivfwriter.WithCodec("video/"+strings.ToUpper(codec[6:])), ivfwriter.WithFrameRate(1, 90000), ivfwriter.WithDirectPTS())
		return ivf, "ivf", err
	default:
		return nil, "", fmt.Errorf("unsupported VDO.Ninja codec %q", codec)
	}
}

func (c *Camera) decodeTrack(parent context.Context, track *webrtc.TrackRemote, pc *webrtc.PeerConnection) error {
	binary, err := c.ffmpeg()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	input, pipe, err := os.Pipe()
	if err != nil {
		return err
	}
	defer input.Close()
	defer pipe.Close()
	writer, format, err := packetWriter(pipe, track.Codec().MimeType)
	if err != nil {
		return err
	}
	// Drop excess frames before JPEG encoding without duplicating slow feeds.
	filter := fmt.Sprintf("select='isnan(prev_selected_t)+gte(t-prev_selected_t,1/%d)'", c.cfg.FPS)
	cmd := exec.CommandContext(ctx, binary,
		"-nostdin", "-loglevel", "error", "-probesize", "32", "-analyzeduration", "1",
		"-threads", "2", "-f", format, "-i", "pipe:0", "-an",
		"-vf", filter, "-threads", "2", "-fps_mode", "passthrough",
		"-c:v", "mjpeg", "-q:v", "3", "-f", "mpjpeg", "-flush_packets", "1", "pipe:1")
	cmd.Stdin = input
	cmd.Env = []string{"LANG=C"}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err = cmd.Start(); err != nil {
		return err
	}
	input.Close()
	// A blocked pipe, missing keyframe or stalled sender must not prevent a
	// reconnect. Killing FFmpeg releases both pipes, the deadline releases RTP.
	watchdog := time.AfterFunc(15*time.Second, cancel)
	defer watchdog.Stop()
	sent := make(chan error, 1)
	go func() {
		err := forwardRTP(ctx, track, pc, writer)
		// The IVF writer tries to seek when closed on an *os.File. A pipe
		// cannot update its header, so signal EOF by closing the pipe directly.
		pipe.Close()
		sent <- err
	}()
	frames := multipart.NewReader(out, "ffmpeg")
	for {
		part, e := frames.NextPart()
		if e != nil {
			err = e
			break
		}
		if err = c.readJPEG(part, time.Now()); err != nil {
			break
		}
		watchdog.Reset(15 * time.Second)
	}
	cancel()
	track.SetReadDeadline(time.Now())
	waitErr := cmd.Wait()
	sendErr := <-sent
	if parent.Err() != nil {
		return parent.Err()
	}
	if sendErr != nil && !errors.Is(sendErr, io.EOF) {
		return fmt.Errorf("VDO.Ninja RTP: %w", sendErr)
	}
	if waitErr != nil {
		return fmt.Errorf("VDO.Ninja FFmpeg (%s): %w", track.Codec().MimeType, waitErr)
	}
	return fmt.Errorf("VDO.Ninja frame stream: %w", err)
}

func forwardRTP(ctx context.Context, track *webrtc.TrackRemote, pc *webrtc.PeerConnection, w media.Writer) error {
	var lastRequest time.Time
	var next uint16
	var frameBytes int
	for ctx.Err() == nil {
		pkt, _, err := track.ReadRTP()
		if err != nil {
			return err
		}
		if (lastRequest.IsZero() || pkt.SequenceNumber != next) && time.Since(lastRequest) > time.Second {
			_ = pc.WriteRTCP([]rtcp.Packet{&rtcp.PictureLossIndication{MediaSSRC: uint32(track.SSRC())}})
			lastRequest = time.Now()
		}
		next = pkt.SequenceNumber + 1
		frameBytes += len(pkt.Payload)
		if frameBytes > 16<<20 {
			return errors.New("oversized encoded frame")
		}
		if pkt.Marker {
			frameBytes = 0
		}
		if err = w.WriteRTP(pkt); err != nil {
			return err
		}
	}
	return ctx.Err()
}
