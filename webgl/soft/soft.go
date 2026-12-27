// Package soft retains the WebGL entry point to Scout's software driver.
// New users can import github.com/adrianliechti/scout/gpu/soft directly.
package soft

import "github.com/adrianliechti/scout/gpu/soft"

type Driver = soft.Driver

func New() *Driver                      { return soft.New() }
func PackRGB9E5(r, g, b float32) uint32 { return soft.PackRGB9E5(r, g, b) }
