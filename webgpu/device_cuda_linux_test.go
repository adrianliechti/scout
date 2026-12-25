//go:build cuda && cgo

package webgpu

import (
	"testing"

	"github.com/adrianliechti/scout/gpu"
	"github.com/adrianliechti/scout/gpu/cuda"
)

func TestCUDA(t *testing.T) {
	driver, err := cuda.New()
	if err != nil {
		t.Fatal(err)
	}
	d := New(driver.(gpu.ComputeDriver))
	defer d.Close()
	checkDevice(t, d)
}
