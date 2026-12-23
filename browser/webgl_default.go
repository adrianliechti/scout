//go:build !metal || !darwin || !arm64

package browser

import "github.com/adrianliechti/scout/webgl"

// A nil factory leaves the choice to newGL's software fallback.
var defaultWebGL func() (webgl.Driver, error)
