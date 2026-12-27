package webgpu_test

import (
	"flag"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/adrianliechti/scout/browser"
)

var live = flag.Bool("webgpu-live", false, "load WebGPU sample pages from the internet")

// Live compatibility checks complement the deterministic local tests. A
// successful navigation alone says little about shader or rendering support.
func TestWebGPULive(t *testing.T) {
	if !*live {
		t.Skip("set -webgpu-live to run external examples")
	}
	probe, err := os.ReadFile("live.js")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, url         string
		colors            int
		animated, compute bool
	}{
		{"helloTriangle", "", 2, false, false},
		{"rotatingCube", "", 100, true, false},
		{"texturedCube", "", 100, true, false},
		{"shadowMapping", "", 20, false, false},
		{"renderBundles", "", 50, false, false},
		{"computeBoids", "", 50, true, true},
		{"imageBlur", "", 100, false, true},
		{"threeParticles", "https://threejs.org/examples/webgpu_compute_particles.html", 300, true, true},
		{"aquarium", "https://greggman.github.io/webgpu-aquarium/?seed=151", 1000, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			url := tc.url
			if url == "" {
				url = "https://webgpu.github.io/webgpu-samples/sample/" + tc.name + "/"
			}
			script := fmt.Sprintf("(%s)(%d,%t,%t,%t)", probe, tc.colors, tc.animated, tc.compute, tc.name == "threeParticles")
			loadPage(t, browser.Options{ViewportWidth: 480, ViewportHeight: 270, LoadImages: true}, url, script, 2*time.Minute)
		})
	}
}
