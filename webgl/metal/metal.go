// Package metal retains the WebGL entry point to Scout's Metal driver.
// New users can import github.com/adrianliechti/scout/gpu/metal directly.
package metal

import (
	"github.com/adrianliechti/scout/gpu"
	"github.com/adrianliechti/scout/gpu/metal"
)

var ErrUnavailable = metal.ErrUnavailable

func New() (gpu.Driver, error) { return metal.New() }
