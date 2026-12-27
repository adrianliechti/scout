//go:build metal

package browser

import (
	"github.com/adrianliechti/scout/gpu"
	"github.com/adrianliechti/scout/gpu/metal"
)

// A missing Metal device or queue falls back to software. Applications
// requiring hardware can set Options.WebGPU to metal.New.
func defaultGPU() (gpu.Driver, error) {
	d, _ := metal.New()
	return d, nil
}
