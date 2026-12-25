package metal

import (
	"fmt"
	"runtime"
	"unsafe"

	"github.com/adrianliechti/scout/gpu"
	"github.com/adrianliechti/scout/gpu/shader"
)

var _ gpu.ComputeDriver = (*driver)(nil)

type computeProgram struct {
	*resource
	linked *shader.Program
	state  object
}

func (d *driver) NewComputeProgram(p *shader.Program) (gpu.Program, error) {
	source, err := computeSource(p)
	if err != nil {
		return nil, err
	}
	defer pool().drain()
	state, err := d.device.computeState(source, "computeMain")
	if err != nil {
		return nil, err
	}
	size := p.Compute.WorkgroupSize
	if size[0]*size[1]*size[2] > int(state.send("maxTotalThreadsPerThreadgroup")) {
		state.release()
		return nil, fmt.Errorf("metal: compute workgroup exceeds pipeline limit")
	}
	c := &computeProgram{linked: p}
	c.resource = track(d, c)
	c.state = c.own(state)
	return c, nil
}

func (device object) computeState(source, name string) (object, error) {
	lib, err := device.library(source)
	if err != nil {
		return 0, err
	}
	defer lib.release()
	fn := lib.send("newFunctionWithName:", nsString(name))
	if fn == 0 {
		return 0, fmt.Errorf("metal: missing compute entry point %s", name)
	}
	defer fn.release()
	var cause object
	state := device.send("newComputePipelineStateWithFunction:error:", fn, object(unsafe.Pointer(&cause)))
	if state == 0 {
		return 0, metalError("compute pipeline", cause)
	}
	return state, nil
}

func (d *driver) Dispatch(grid *gpu.Dispatch) {
	if grid.Groups[0] == 0 || grid.Groups[1] == 0 || grid.Groups[2] == 0 {
		return
	}
	d.drainDraws()
	defer runtime.KeepAlive(grid)
	defer pool().drain()
	defer d.batch()
	p := grid.Program.(*computeProgram)
	// Resolving a texture may encode a deferred clear. Do it before
	// opening the compute encoder in this command buffer.
	var images, samplers [16]object
	for i, s := range p.linked.Samplers {
		images[i], samplers[i] = d.sample(grid.Textures[i], s.Type)
	}
	d.end()
	enc := d.commands().send("computeCommandEncoder")
	enc.send("setComputePipelineState:", p.state)
	if len(grid.Uniforms) > 0 {
		enc.send(computeStage.bytes, object(unsafe.Pointer(&grid.Uniforms[0])), object(4*len(grid.Uniforms)), uniformSlot)
	}
	slot := object(0)
	for i, b := range p.linked.Compute.Blocks {
		if b.Shared {
			continue
		}
		r := grid.Blocks[i]
		buf := r.Buffer.(*buffer)
		enc.send(computeStage.buffer, buf.use(), object(r.At), slot)
		if b.Writable {
			buf.written = d.serial
		}
		slot++
	}
	for i := range p.linked.Samplers {
		enc.send(computeStage.texture, images[i], object(i))
		enc.send(computeStage.sampler, samplers[i], object(i))
	}
	var groups, threads [3]object
	for i := range 3 {
		groups[i], threads[i] = object(grid.Groups[i]), object(p.linked.Compute.WorkgroupSize[i])
	}
	enc.send("dispatchThreadgroups:threadsPerThreadgroup:", object(unsafe.Pointer(&groups)), object(unsafe.Pointer(&threads)))
	enc.send("endEncoding")
}
