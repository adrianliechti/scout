//go:build (!darwin || !cgo) && !windows

package rtc

import (
	"context"
	"errors"

	"github.com/adrianliechti/scout/browser"
)

func captureAvailable() bool { return false }

func captureNative(context.Context, string, func(browser.MediaTrack, browser.MediaSample)) error {
	return errors.New("native media capture is unavailable")
}
