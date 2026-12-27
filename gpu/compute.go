package gpu

import (
	"errors"

	"github.com/adrianliechti/scout/gpu/shader"
)

// Interruptible drivers can stop long-running synchronous work. The
// callback must be safe for concurrent use by the driver's workers.
// On interruption the driver aborts with ErrInterrupted and must be closed.
type Interruptible interface {
	SetInterrupt(func() bool)
}

var ErrInterrupted = errors.New("GPU submission interrupted")

// ComputeDriver extends a drawing driver with compute pipelines sharing
// the same queue, buffers and textures. WebGPU uses both interfaces.
type ComputeDriver interface {
	Driver
	NewComputeProgram(*shader.Program) (Program, error)
	Dispatch(*Dispatch)
}

// Dispatch runs one grid of workgroups. Resource slots are those of the
// linked program, as for Draw. Shared blocks have no buffer binding.
type Dispatch struct {
	Program  Program
	Groups   [3]int
	Uniforms []uint32
	Blocks   []BufferRange
	Textures []TextureUse
}
