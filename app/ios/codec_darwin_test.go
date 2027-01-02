//go:build !ios

package main

import (
	"os/exec"
	"path/filepath"
	"testing"
)

// Run the app's own decoder on the Mac, which has the same AudioToolbox.
func TestAudioDecoder(t *testing.T) {
	probe := filepath.Join(t.TempDir(), "decode")
	build := exec.CommandContext(t.Context(), "xcrun", "clang", "-fobjc-arc", "-Wno-deprecated-declarations", "-Itestdata",
		"-framework", "AVFoundation", "-framework", "AudioToolbox", "-framework", "CoreMedia",
		"-framework", "CoreVideo", "-framework", "Foundation", "-framework", "QuartzCore", "-framework", "VideoToolbox",
		"testdata/decode.m", "-o", probe)
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("compile decoder test: %v\n%s", err, out)
	}
	if out, err := exec.CommandContext(t.Context(), probe).CombinedOutput(); err != nil {
		t.Fatalf("decode audio: %v\n%s", err, out)
	}
}
