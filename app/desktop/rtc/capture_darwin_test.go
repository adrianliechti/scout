//go:build cgo

package rtc

import (
	"os/exec"
	"path/filepath"
	"testing"
)

// Exercise the native encoder with generated frames. No camera, microphone
// or system authorization is required.
func TestVideoToolboxCapture(t *testing.T) {
	probe := filepath.Join(t.TempDir(), "encode")
	build := exec.CommandContext(t.Context(), "xcrun", "clang", "-fobjc-arc",
		"-framework", "AVFoundation", "-framework", "AudioToolbox", "-framework", "CoreMedia",
		"-framework", "CoreVideo", "-framework", "Foundation", "-framework", "VideoToolbox",
		"testdata/encode.m", "-o", probe)
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("compile encoder test: %v\n%s", err, out)
	}
	if out, err := exec.CommandContext(t.Context(), probe).CombinedOutput(); err != nil {
		t.Fatalf("encode camera frames: %v\n%s", err, out)
	}
}
