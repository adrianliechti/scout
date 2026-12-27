//go:build !metal || !darwin || !arm64

package browser

import "github.com/adrianliechti/scout/gpu"

// A nil factory leaves the choice to the software fallback.
var defaultGPU func() (gpu.Driver, error)
