// Package metal implements gpu.ComputeDriver on Apple silicon Macs.
// It translates linked WGSL and GLSL ES shaders to Metal Shading Language
// for compute and offscreen rendering. It loads Metal at run time without
// cgo, a window or a main-thread event loop.
package metal

import (
	"errors"

	"github.com/adrianliechti/scout/gpu"
)

// ErrUnavailable means that the platform or device does not support this backend.
var ErrUnavailable = errors.New("metal: an Apple silicon Mac with Metal is required")

// New opens a driver. Its caller owns the driver and must call Close when done.
// This is also the signature of browser.Options.WebGPU.
func New() (gpu.Driver, error) {
	return newDriver()
}
