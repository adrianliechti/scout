package webgpu_test

import (
	"flag"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/adrianliechti/scout/browser"
)

var threeDir = flag.String("three", os.Getenv("SCOUT_THREE"), "directory with three.webgpu.js and three.core.js from the Three.js build")

func three(t testing.TB, call string) func() {
	t.Helper()
	if *threeDir == "" {
		t.Skip("set -three to a Three.js build directory")
	}
	mux := http.NewServeMux()
	for _, name := range []string{"three.webgpu.js", "three.core.js", "three.nodes.js"} {
		path := filepath.Join(*threeDir, name)
		if _, err := os.Stat(path); err != nil {
			if name == "three.nodes.js" && os.IsNotExist(err) { // optional before r188
				continue
			}
			t.Fatal(err)
		}
		mux.HandleFunc("GET /"+name, func(w http.ResponseWriter, r *http.Request) { http.ServeFile(w, r, path) })
	}
	mux.HandleFunc("GET /three.html", func(w http.ResponseWriter, r *http.Request) { http.ServeFile(w, r, "three.html") })
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	p, complete, failure := loadPage(t, browser.Options{ViewportWidth: 400, ViewportHeight: 300}, server.URL+"/three.html", "", 30*time.Second)
	src := call + "().then(()=>scoutGPUReady(''), e=>scoutGPUFailed(String(e)))"
	return func() {
		var evalErr error
		if err := p.Do(func(c *browser.Context) { _, evalErr = c.Evaluate(src) }); err != nil {
			t.Fatal(err)
		}
		if evalErr != nil {
			t.Fatal(evalErr)
		}
		select {
		case err := <-failure:
			t.Fatal(err)
		case <-complete:
		case <-time.After(10 * time.Second):
			t.Fatal("Three.js frame timed out")
		}
	}
}

func TestThreeWebGPU(t *testing.T) {
	frame := three(t, "drawFrame")
	frame()
}

// Setup, warm-up, shader compilation and result verification all precede
// b.Loop. Each iteration finishes when the page's queue has drained.
func BenchmarkThreeWebGPU(b *testing.B) {
	b.Run("Render", func(b *testing.B) {
		frame := three(b, "drawFrame")
		for b.Loop() {
			frame()
		}
		b.ReportMetric(float64(b.N)/b.Elapsed().Seconds(), "frames/s")
	})
	b.Run("ComputeRender", func(b *testing.B) {
		frame := three(b, "drawWave")
		for b.Loop() {
			frame()
		}
		b.ReportMetric(float64(b.N)/b.Elapsed().Seconds(), "frames/s")
	})
	b.Run("Compute", func(b *testing.B) {
		compute := three(b, "runCompute")
		for b.Loop() {
			compute()
		}
		b.ReportMetric(float64(b.N)/b.Elapsed().Seconds(), "dispatches/s")
	})
}
