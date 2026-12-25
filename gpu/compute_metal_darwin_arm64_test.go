//go:build metal

package gpu_test

import (
	"testing"

	"github.com/adrianliechti/scout/gpu"
	"github.com/adrianliechti/scout/gpu/metal"
)

func TestMetalCompute(t *testing.T) {
	d, err := metal.New()
	if err == metal.ErrUnavailable {
		t.Skip(err)
	}
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	checkCompute(t, d.(gpu.ComputeDriver))
}
