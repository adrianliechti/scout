package browser

import (
	"encoding/binary"
	"math"

	"github.com/adrianliechti/scout/gpu"
	"github.com/adrianliechti/scout/js"
	"github.com/adrianliechti/scout/webgpu"
)

func (k *gpuCall) textureCopy(v js.Value) webgpu.TextureCopy {
	a := k.dict(v)
	return webgpu.TextureCopy{Texture: gpuArg[*webgpu.Texture](k, a.required("texture"), "GPUTexture"), Level: a.uint("mipLevel", 0), Origin: k.origin(a.get("origin")), Aspect: a.str("aspect", "all")}
}
func (a gpuDict) dataLayout() webgpu.DataLayout {
	return webgpu.DataLayout{Offset: a.size("offset", 0), BytesPerRow: a.uint("bytesPerRow", 0), RowsPerImage: a.uint("rowsPerImage", 0)}
}

func (k *gpuCall) data(v js.Value) []byte {
	if o := v.Object(); o != nil && !o.IsDetached() {
		if data, ok := o.Bytes(); ok {
			return data
		}
	}
	k.failType("Expected a BufferSource with attached storage.")
	return nil
}

// Map and queue promises are delivered in issue order, even if a
// later submission completes before the first waiter's task runs.
type gpuWait struct {
	fence     *gpu.Fence
	callbacks []func()
}

func (d *gpuDevice) afterWork(fn func()) {
	f := d.core.Fence()
	n := len(d.waits)
	if n > 0 && d.waits[n-1].fence == f {
		w := &d.waits[n-1]
		w.callbacks = append(w.callbacks, fn)
		return
	}
	d.waits = append(d.waits, gpuWait{f, []func(){fn}})
	if n == 0 {
		d.waitNext()
	}
}

func (d *gpuDevice) waitNext() {
	f := d.waits[0].fence
	if f == nil {
		d.c.queueTask(0, d.workDone)
		return
	}
	go func() {
		<-f.Done
		d.c.post(func() {
			if !d.c.disposed {
				d.c.queueTask(0, d.workDone)
			}
		})
	}()
}

func (d *gpuDevice) workDone() {
	w := d.waits[0]
	d.waits[0] = gpuWait{}
	d.waits = d.waits[1:]
	if len(d.waits) > 0 {
		d.waitNext()
	}
	if w.fence != nil && w.fence.Err != nil {
		d.lose("unknown", w.fence.Err.Error())
	}
	for _, fn := range w.callbacks {
		fn()
	}
}

func (k *gpuCall) queueCall() js.Value {
	d := k.d
	switch k.op {
	case "writeBuffer":
		b, at := k.buffer(k.Arg(0)), k.number(k.Arg(1), 0)
		v := k.Arg(2)
		first, size := k.number(k.Arg(3), 0), k.number(k.Arg(4), -1)
		data := k.data(v)
		unit := elementSize(v.Object())
		n := len(data) / unit
		if size < 0 {
			size = n - first
		}
		if first > n || size > n-first || (size*unit)%4 != 0 {
			k.c.throwDOM("OperationError", "Invalid writeBuffer data offset or size.")
		}
		k.check(d.core.WriteBuffer(b, at, data[first*unit:(first+size)*unit]))
	case "writeTexture":
		dst, l, size := k.textureCopy(k.Arg(0)), k.dict(k.Arg(2)).dataLayout(), k.extent(k.Arg(3))
		k.check(d.core.WriteTexture(dst, k.data(k.Arg(1)), l, size))
		d.present()
	case "copyExternalImageToTexture":
		k.uploadImage()
		d.present()
	case "submit":
		var list []*webgpu.CommandBuffer
		for _, v := range k.list(k.Arg(0)) {
			list = append(list, gpuArg[*webgpu.CommandBuffer](k, v, "GPUCommandBuffer"))
		}
		err := d.core.Submit(list)
		if err == gpu.ErrInterrupted {
			d.lose("unknown", err.Error())
			if reason := k.c.rt.CheckInterrupt(); reason != nil {
				panic(reason)
			}
			return js.Undefined
		}
		k.check(err)
		d.present()
	case "onSubmittedWorkDone":
		promise, resolve, _ := k.c.realm().NewPromise()
		d.afterWork(func() { resolve(js.Undefined) })
		return promise.Value()
	case "drawElementImageToTexture":
		k.c.throwDOM("NotSupportedError", "Element image uploads are unavailable.")
	}
	return js.Undefined
}

func (k *gpuCall) renderPass(a gpuDict) webgpu.RenderPassDescriptor {
	var desc webgpu.RenderPassDescriptor
	for _, v := range k.list(a.required("colorAttachments")) {
		var color webgpu.ColorAttachment
		if !isNullish(v) {
			o := k.dict(v)
			color.View = k.view(o.required("view"))
			if resolve := o.get("resolveTarget"); !isNullish(resolve) {
				color.Resolve = k.view(resolve)
			}
			color.LoadOp = toStr(o.required("loadOp"))
			color.StoreOp = toStr(o.required("storeOp"))
			color.Clear = k.color(o.get("clearValue"))
		}
		desc.Colors = append(desc.Colors, color)
	}
	if v := a.get("depthStencilAttachment"); !isNullish(v) {
		o := k.dict(v)
		desc.DepthStencil = &webgpu.DepthStencilAttachment{
			View: k.view(o.required("view")), DepthLoad: o.str("depthLoadOp", ""), DepthStore: o.str("depthStoreOp", ""),
			DepthClear: float32(o.float("depthClearValue", 0)), DepthReadOnly: o.flag("depthReadOnly"),
			StencilLoad: o.str("stencilLoadOp", ""), StencilStore: o.str("stencilStoreOp", ""), StencilClear: uint8(o.uint("stencilClearValue", 0)), StencilReadOnly: o.flag("stencilReadOnly"),
		}
	}
	if v := a.get("occlusionQuerySet"); !isNullish(v) {
		desc.Occlusion = gpuArg[*webgpu.QuerySet](k, v, "GPUQuerySet")
	}
	return desc
}

func (k *gpuCall) encoderCall(e *webgpu.Encoder) js.Value {
	switch k.op {
	case "beginRenderPass", "beginComputePass":
		a := k.dict(k.Arg(0))
		label := a.label()
		var writes *webgpu.TimestampWrites
		if v := a.get("timestampWrites"); !isNullish(v) {
			w := k.dict(v)
			writes = &webgpu.TimestampWrites{
				QuerySet: gpuArg[*webgpu.QuerySet](k, w.get("querySet"), "GPUQuerySet"),
				Begin:    w.uint("beginningOfPassWriteIndex", -1),
				End:      w.uint("endOfPassWriteIndex", -1),
			}
		}
		if k.op == "beginComputePass" {
			return k.d.wrap("GPUComputePassEncoder", label, e.BeginComputePass(writes))
		}
		desc := k.renderPass(a)
		desc.TimestampWrites = writes
		return k.d.wrap("GPURenderPassEncoder", label, e.BeginRenderPass(desc))
	case "finish":
		label := k.dict(k.Arg(0)).label()
		cmd, err := e.Finish()
		k.d.report(err)
		return k.d.wrap("GPUCommandBuffer", label, cmd)
	case "clearBuffer":
		r := k.rangeOf(k.Arg(0), k.Arg(1), k.Arg(2))
		e.ClearBuffer(r.Buffer, r.Offset, r.Size)
	case "copyBufferToBuffer":
		src := k.buffer(k.Arg(0))
		from, to, pos, sizeArg := 0, 0, 1, 2
		if k.Len() >= 4 {
			from, to, pos, sizeArg = k.number(k.Arg(1), 0), k.number(k.Arg(3), 0), 2, 4
		}
		dst := k.buffer(k.Arg(pos))
		size := k.number(k.Arg(sizeArg), src.Size-from)
		e.CopyBufferToBuffer(src, from, dst, to, size)
	case "copyBufferToTexture":
		src := k.dict(k.Arg(0))
		e.CopyBufferToTexture(k.buffer(src.required("buffer")), src.dataLayout(), k.textureCopy(k.Arg(1)), k.extent(k.Arg(2)))
	case "copyTextureToBuffer":
		dst := k.dict(k.Arg(1))
		e.CopyTextureToBuffer(k.textureCopy(k.Arg(0)), k.buffer(dst.required("buffer")), dst.dataLayout(), k.extent(k.Arg(2)))
	case "copyTextureToTexture":
		e.CopyTextureToTexture(k.textureCopy(k.Arg(0)), k.textureCopy(k.Arg(1)), k.extent(k.Arg(2)))
	case "resolveQuerySet":
		q := gpuArg[*webgpu.QuerySet](k, k.Arg(0), "GPUQuerySet")
		e.ResolveQuerySet(q, k.uint(k.Arg(1), 0), k.uint(k.Arg(2), 0), k.buffer(k.Arg(3)), k.number(k.Arg(4), 0))
	case "pushDebugGroup":
		_ = toStr(k.Arg(0))
		e.DebugGroup(1)
	case "insertDebugMarker":
		_ = toStr(k.Arg(0))
		e.DebugGroup(0)
	case "popDebugGroup":
		e.DebugGroup(-1)
	}
	return js.Undefined
}

func (k *gpuCall) offsets() []int {
	var out []int
	v := k.Arg(2)
	if k.Len() >= 5 {
		if o := v.Object(); o == nil || o.TypedArrayName() != "Uint32Array" {
			k.failType("Expected a Uint32Array of dynamic offsets.")
		}
		first, n := k.number(k.Arg(3), 0), k.uint(k.Arg(4), 0)
		b := k.data(v)
		if first > len(b)/4 || n > len(b)/4-first {
			k.c.throwDOM("OperationError", "Dynamic offsets exceed array length.")
		}
		if n > 12 {
			k.invalid("too many dynamic offsets")
		}
		for i := range n {
			out = append(out, int(binary.LittleEndian.Uint32(b[4*(first+i):])))
		}
	} else {
		for _, x := range k.list(v) {
			out = append(out, k.uint(x, 0))
		}
	}
	return out
}

func (k *gpuCall) passCall(p *webgpu.Pass) js.Value {
	u := func(i int) int { return k.uint(k.Arg(i), 0) }
	switch k.op {
	case "setPipeline":
		name := "GPURenderPipeline"
		if k.o.name == "GPUComputePassEncoder" {
			name = "GPUComputePipeline"
		}
		p.SetPipeline(gpuArg[*webgpu.Pipeline](k, k.Arg(0), name))
	case "setBindGroup":
		index := u(0)
		var g *webgpu.BindGroup
		if !k.Arg(1).IsNull() {
			g = gpuArg[*webgpu.BindGroup](k, k.Arg(1), "GPUBindGroup")
		}
		p.SetBindGroup(index, g, k.offsets())
	case "setVertexBuffer":
		var b webgpu.BufferBinding
		if !k.Arg(1).IsNull() {
			b = k.rangeOf(k.Arg(1), k.Arg(2), k.Arg(3))
		}
		p.SetVertexBuffer(u(0), b)
	case "setIndexBuffer":
		p.SetIndexBuffer(k.rangeOf(k.Arg(0), k.Arg(2), k.Arg(3)), toStr(k.Arg(1)))
	case "setScissorRect":
		p.SetScissorRect(gpu.Rect{X: u(0), Y: u(1), W: u(2), H: u(3)})
	case "setViewport":
		f := func(i int) float64 { return k.float(k.Arg(i), 0) }
		p.SetViewport(gpu.Rect{X: int(math.Round(f(0))), Y: int(math.Round(f(1))), W: int(math.Round(f(2))), H: int(math.Round(f(3)))}, float32(f(4)), float32(f(5)))
	case "setBlendConstant":
		col := k.color(k.Arg(0))
		p.SetBlendConstant([4]float32{float32(col[0]), float32(col[1]), float32(col[2]), float32(col[3])})
	case "setStencilReference":
		p.SetStencilReference(u(0))
	case "draw", "drawIndexed":
		a := webgpu.DrawArgs{Count: u(0), Instances: k.uint(k.Arg(1), 1), First: u(2), Indexed: k.op == "drawIndexed"}
		if a.Indexed {
			base := k.float(k.Arg(3), 0)
			if base < math.MinInt32 || base > math.MaxInt32 {
				k.failType("Invalid baseVertex.")
			}
			a.BaseVertex, a.FirstInstance = int(base), u(4)
		} else {
			a.FirstInstance = u(3)
		}
		p.Draw(a)
	case "drawIndirect", "drawIndexedIndirect":
		p.Draw(webgpu.DrawArgs{Indexed: k.op == "drawIndexedIndirect", Indirect: k.buffer(k.Arg(0)), Offset: k.number(k.Arg(1), 0)})
	case "dispatchWorkgroups":
		p.DispatchWorkgroups([3]int{u(0), k.uint(k.Arg(1), 1), k.uint(k.Arg(2), 1)}, nil, 0)
	case "dispatchWorkgroupsIndirect":
		p.DispatchWorkgroups([3]int{}, k.buffer(k.Arg(0)), k.number(k.Arg(1), 0))
	case "end":
		p.End()
	case "pushDebugGroup":
		_ = toStr(k.Arg(0))
		p.DebugGroup(1)
	case "popDebugGroup":
		p.DebugGroup(-1)
	case "insertDebugMarker":
		_ = toStr(k.Arg(0))
		p.DebugGroup(0)
	case "beginOcclusionQuery":
		p.BeginOcclusionQuery(u(0))
	case "endOcclusionQuery":
		p.EndOcclusionQuery()
	case "finish":
		label := k.dict(k.Arg(0)).label()
		b, err := p.FinishBundle()
		k.d.report(err)
		return k.d.wrap("GPURenderBundle", label, b)
	case "executeBundles":
		var bundles []*webgpu.RenderBundle
		for _, v := range k.list(k.Arg(0)) {
			bundles = append(bundles, gpuArg[*webgpu.RenderBundle](k, v, "GPURenderBundle"))
		}
		p.ExecuteBundles(bundles)
	case "setImmediates", "writeTimestamp":
		k.invalid("feature unavailable for " + k.op)
	}
	return js.Undefined
}
