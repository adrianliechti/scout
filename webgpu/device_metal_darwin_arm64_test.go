//go:build metal

package webgpu

import (
	"github.com/adrianliechti/scout/gpu"
	"github.com/adrianliechti/scout/gpu/metal"
	"testing"
)

func TestMetal(t *testing.T) {
	driver, err := metal.New()
	if err == metal.ErrUnavailable {
		t.Skip(err)
	}
	if err != nil {
		t.Fatal(err)
	}
	d := New(driver.(gpu.ComputeDriver))
	defer d.Close()
	checkDevice(t, d)
}
