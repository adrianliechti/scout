package metal

import (
	_ "embed"
	"runtime"
	"unsafe"

	"github.com/adrianliechti/scout/gpu"
)

//go:embed indirect.metal
var indirectSource string

const indexedBytes = 5 * 4

var _ gpu.IndexedIndirectDriver = (*driver)(nil)

func (d *driver) PrepareIndexed(draws []gpu.IndexedIndirect) gpu.Buffer {
	if len(draws) == 0 {
		return nil
	}
	d.drainDraws()
	defer pool().drain()
	defer runtime.KeepAlive(draws)
	if d.validateIndexed == 0 {
		state, err := d.device.computeState(indirectSource, "validateIndexed")
		if err != nil {
			panic(err)
		}
		d.validateIndexed = d.states.own(state)
	}
	dst := d.NewBuffer().(*buffer)
	dst.Resize(len(draws) * indexedBytes)
	d.end()
	enc := d.commands().send("computeCommandEncoder")
	enc.send("setComputePipelineState:", d.validateIndexed)
	// Consecutive draws often refer to the same pair of buffers. Put
	// their limits in one setBytes (at most 4 KiB) and dispatch together.
	var limits [128][5]uint32
	for i := 0; i < len(draws); {
		first := draws[i]
		n := 0
		for _, x := range draws[i:] {
			if n == len(limits) || x.Args.Buffer != first.Args.Buffer || x.Indices.Buffer != first.Indices.Buffer || x.Indices.At != first.Indices.At {
				break
			}
			flags := flag(x.FirstInstance) | flag(x.IndexType == gpu.UnsignedInt)<<1
			limits[n] = [5]uint32{uint32(x.Args.At / 4), uint32(x.Indices.Bytes / x.IndexType.Size()), x.Vertices, x.Instances, uint32(flags)}
			n++
		}
		enc.send(computeStage.buffer, first.Args.Buffer.(*buffer).use(), 0, 0)
		enc.send(computeStage.buffer, first.Indices.Buffer.(*buffer).use(), object(first.Indices.At), 1)
		enc.send(computeStage.buffer, dst.use(), object(i*indexedBytes), 2)
		enc.send(computeStage.bytes, object(unsafe.Pointer(&limits[0])), object(n*indexedBytes), 3)
		groups, threads := triple{object(n), 1, 1}, triple{128, 1, 1}
		enc.send("dispatchThreadgroups:threadsPerThreadgroup:", object(unsafe.Pointer(&groups)), object(unsafe.Pointer(&threads)))
		i += n
	}
	enc.send("endEncoding")
	dst.written = d.serial
	d.transient += len(dst.data)
	d.batch()
	return dst
}

func (d *driver) DrawIndexed(c *gpu.Draw, args gpu.Buffer, slot int) {
	d.drainDraws()
	d.encode(c, 0, args.(*buffer), slot*indexedBytes)
}
