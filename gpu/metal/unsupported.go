//go:build !darwin || !arm64

package metal

import "github.com/adrianliechti/scout/gpu"

func newDriver() (gpu.Driver, error) { return nil, ErrUnavailable }
