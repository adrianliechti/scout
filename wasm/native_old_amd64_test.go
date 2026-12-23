//go:build linux || darwin || windows

package wasm

import (
	"os"
	"testing"
)

// TestNativeWithoutAVX runs random functions with the code for processors
// that lack AVX and BMI.
func TestNativeWithoutAVX(t *testing.T) {
	avx, bmi := hasAVX, hasBMI
	defer func() { hasAVX, hasBMI = avx, bmi }()
	hasAVX, hasBMI = false, false
	checkRandomFrom(t, 1<<20, 200)
	if os.Getenv("WASM_SPECTEST") != "" {
		t.Run("spec", TestSpec)
	}
}
