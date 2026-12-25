package rtc

import (
	"context"
	"fmt"

	"github.com/adrianliechti/go-shell"
	"github.com/adrianliechti/scout/browser"
)

func CaptureBackend() browser.MediaCapture {
	if !captureAvailable() {
		return nil
	}
	return &captureBackend{prompt: make(chan struct{}, 1)}
}

type captureBackend struct {
	prompt chan struct{}
}

func (c *captureBackend) Allow(ctx context.Context, origin string, audio, video bool) bool {
	select {
	case c.prompt <- struct{}{}:
	case <-ctx.Done():
		return false
	}
	defer func() { <-c.prompt }()
	if ctx.Err() != nil {
		return false
	}
	device := "your microphone"
	switch {
	case audio && video:
		device = "your camera and microphone"
	case video:
		device = "your camera"
	}
	ok, err := shell.Confirm("Allow media access?", fmt.Sprintf("Allow %s to use %s?", origin, device))
	return ok && err == nil && ctx.Err() == nil
}

func (*captureBackend) Capture(ctx context.Context, kind string, emit func(browser.MediaTrack, browser.MediaSample)) error {
	return captureNative(ctx, kind, emit)
}
