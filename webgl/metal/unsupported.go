//go:build !darwin || !arm64 || ios

package metal

import "github.com/adrianliechti/scout/webgl"

func newDriver() (webgl.Driver, error) { return nil, ErrUnavailable }
