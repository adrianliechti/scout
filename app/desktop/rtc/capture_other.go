//go:build (!darwin || !cgo) && !windows

package rtc

import (
	"context"
	"errors"

	"github.com/adrianliechti/scout/browser"
)

func captureAvailable() bool { return false }

func captureDevices(bool) ([]browser.CaptureDevice, error) { return nil, nil }

func captureNative(context.Context, string, string, browser.CaptureSink) error {
	return errors.New("native media capture is unavailable")
}
