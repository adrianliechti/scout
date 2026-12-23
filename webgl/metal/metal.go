// Package metal implements webgl.Driver on Apple silicon Macs. It translates
// linked GLSL ES shaders to Metal Shading Language and draws offscreen.
//
// Use browser.Options{WebGL: metal.New} to request a GPU for each context.
// Metal is loaded at run time. No cgo, window or main-thread event loop is
// needed.
package metal

import (
	"errors"

	"github.com/adrianliechti/scout/webgl"
)

// ErrUnavailable means that the platform or device does not support this backend.
var ErrUnavailable = errors.New("metal: an Apple silicon Mac with Metal is required")

// New opens a driver. Its caller owns the driver and must call Close when done.
// This is also the signature of browser.Options.WebGL.
func New() (webgl.Driver, error) {
	return newDriver()
}
