package console

import (
	"context"
	"slices"
	"sync"

	"github.com/gallez-tech/kvm-eye/internal/webcam"
)

// Feeds returns each receiver once, even when both views use the same camera.
func (c *Console) Feeds() []*webcam.Camera {
	if c == nil {
		return nil
	}
	var feeds []*webcam.Camera
	video, _ := c.Eye.VideoSource().(*webcam.Camera)
	camera, _ := c.Eye.Cam.(*webcam.Camera)
	if video != nil {
		feeds = append(feeds, video)
	}
	if camera != nil && camera != video {
		feeds = append(feeds, camera)
	}
	return feeds
}

func (c *Console) StartFeeds(ctx context.Context, reuse *Console) func() {
	var receivers sync.WaitGroup
	borrowed := reuse.Feeds()
	for _, f := range c.Feeds() {
		if !slices.Contains(borrowed, f) {
			receivers.Go(func() { f.Run(ctx) })
		}
	}
	return receivers.Wait
}

func (c *Console) WaitReady(ctx context.Context) {
	for _, feed := range c.Feeds() {
		feed.WaitReady(ctx)
	}
}
