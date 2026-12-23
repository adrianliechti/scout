//go:build metal && !ios

package browser

import (
	"github.com/adrianliechti/scout/webgl"
	"github.com/adrianliechti/scout/webgl/metal"
)

// If no device or queue is available, newGL can still create a software
// context. Applications requiring hardware can set Options.WebGL to metal.New.
func defaultWebGL() (webgl.Driver, error) {
	d, _ := metal.New()
	return d, nil
}
