//go:build cuda && cgo

package gpu_test

import (
	"testing"

	"github.com/adrianliechti/scout/gpu"
	"github.com/adrianliechti/scout/gpu/cuda"
)

func TestCUDACompute(t *testing.T) {
	d, err := cuda.New()
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	checkCompute(t, d.(gpu.ComputeDriver))
}
