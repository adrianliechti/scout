package webgpu_test

import (
	"errors"
	"flag"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/gpu"
	"github.com/adrianliechti/scout/gpu/metal"
)

var wllama = flag.String("wllama", "", "run the live wllama Space with a small chat model on wasm, metal or cuda")

var wllamaDrivers = map[string]func() (gpu.Driver, error){
	"wasm":  func() (gpu.Driver, error) { return nil, errors.New("WebGPU disabled for the Wasm baseline") },
	"metal": metal.New,
}

// Count completed Dispatch calls on the actual driver, separately from
// pipeline setup, model loading and any warm-up work during initialization.
type wllamaDriver struct {
	gpu.ComputeDriver
	calls *atomic.Int64
}

func (d wllamaDriver) Dispatch(grid *gpu.Dispatch) {
	d.ComputeDriver.Dispatch(grid)
	if len(grid.Textures) == 0 {
		// The CUDA driver still runs texture shaders in software.
		d.calls.Add(1)
	}
}

func (d wllamaDriver) Fence() *gpu.Fence {
	if f, ok := d.ComputeDriver.(gpu.FenceDriver); ok {
		return f.Fence()
	}
	d.Finish()
	return nil
}

func TestWllama(t *testing.T) {
	if *wllama == "" {
		t.Skip("set -wllama to download the live Space and model")
	}
	factory := wllamaDrivers[*wllama]
	if factory == nil {
		t.Fatalf("unknown or unavailable backend %q (CUDA needs Linux, cgo and -tags cuda)", *wllama)
	}
	src, err := os.ReadFile("wllama.js")
	if err != nil {
		t.Fatal(err)
	}
	store, err := browser.DirCache(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.(interface{ Close() error }).Close() })
	var calls atomic.Int64
	opts := browser.Options{
		Storage: store, NavigationTimeout: 2 * time.Minute, ScriptTimeout: 2 * time.Minute,
		WebGPU: func() (gpu.Driver, error) {
			d, err := factory()
			if err != nil {
				if *wllama != "wasm" {
					t.Error(err)
				}
				return nil, err
			}
			if d.Info().Software {
				d.Close()
				return nil, errors.New("unexpected software adapter")
			}
			t.Logf("adapter %s", d.Info().Name)
			return wllamaDriver{d.(gpu.ComputeDriver), &calls}, nil
		},
	}
	// The Hugging Face page embeds this origin in its Space iframe.
	p, done, failed := loadPage(t, opts, "https://ngxson-wllama.static.hf.space/", "("+string(src)+")()", 4*time.Minute)
	initial := calls.Load()
	start := time.Now()
	var evalErr error
	if err := p.Do(func(c *browser.Context) { _, evalErr = c.Evaluate("scoutChat().catch(e => scoutGPUFailed(String(e)))") }); err != nil {
		t.Fatal(err)
	}
	if evalErr != nil {
		t.Fatal(evalErr)
	}
	select {
	case err := <-failed:
		t.Fatal(err)
	case result := <-done:
		generated := calls.Load() - initial
		t.Logf("%s generated 20 tokens in %v, %d startup and %d generation dispatches: %q", *wllama, time.Since(start), initial, generated, result)
		if *wllama != "wasm" && generated == 0 {
			t.Fatal("chat completed without GPU compute")
		}
	case <-time.After(90 * time.Second):
		t.Fatal("chat completion timed out")
	}
}
