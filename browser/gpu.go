package browser

import (
	"github.com/adrianliechti/scout/gpu"
	"github.com/adrianliechti/scout/gpu/soft"
)

// openGPU applies the same backend selection to WebGPU adapters and WebGL
// contexts. Each owns its own driver so a lost context cannot invalidate a
// second canvas's resources. A factory error explicitly disables the API.
func openGPU(factory func() (gpu.Driver, error), software bool) gpu.Driver {
	if factory != nil {
		driver, err := factory()
		if err != nil {
			return nil
		}
		if driver != nil {
			if !software || driver.Info().Software {
				return driver
			}
			driver.Close()
		}
	}
	return soft.New()
}
