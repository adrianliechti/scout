package browser

// GPU objects have Web IDL prototypes from gpu.js and private Go handles.
// Only validated descriptors and commands cross into package webgpu.

import (
	"errors"
	"fmt"
	"math"
	"runtime"
	"slices"
	"strings"
	"weak"

	"github.com/adrianliechti/scout/gpu"
	"github.com/adrianliechti/scout/js"
	"github.com/adrianliechti/scout/webgpu"
	"github.com/adrianliechti/scout/webgpu/wgsl"
)

type gpuState struct {
	protos                            map[string]*js.Object
	makeError, fire, features, source callable
	live                              []weak.Pointer[webgpu.Device]
	frame                             []*gpuCanvas
}

var gpuClass = js.NewClass(js.ClassSpec{Name: "GPUObject", NoToStringTag: true})

type gpuObject struct {
	name, label string
	device      *gpuDevice
	value       any
	props       map[string]js.Value
}

type gpuAdapter struct {
	core         *webgpu.Device
	info, limits js.Value
	used         bool
}
type gpuDevice struct {
	features []string
	mapped   map[weak.Pointer[gpuBuffer]]bool
	canvases map[weak.Pointer[gpuCanvas]]bool
	waits    []gpuWait
	c        *Context
	core     *webgpu.Device
	self     js.Value
	lost     func(js.Value)
	scopes   []gpuScope
}
type gpuScope struct {
	filter string
	err    js.Value
}

func (c *Context) gpuWrap(o *gpuObject) js.Value {
	v := c.realm().NewInstance(gpuClass, o)
	_ = v.SetPrototype(c.gpu.protos[o.name])
	return v.Value()
}
func (c *Context) gpuRecord(name string, props map[string]js.Value) js.Value {
	return c.gpuWrap(&gpuObject{name: name, props: props})
}
func (d *gpuDevice) wrap(name, label string, value any) js.Value {
	return d.c.gpuWrap(&gpuObject{name: name, label: label, value: value, device: d})
}
func (c *Context) installWebGPU(n *js.Object) {
	vm := c.realm()
	def := func(name string, f func(*js.Call) js.Value) {
		_ = n.Set(name, newFn(vm, name, func(call *js.Call) (js.Value, error) { return f(call), nil }))
	}
	_ = n.Set("wgslLanguageFeatures", strArray(vm, wgsl.LanguageFeatures()).Value())
	def("gpuMembers", func(call *js.Call) js.Value { return c.gpuMembers(call.String(0), call.String(1)) })
	def("gpuSetup", func(call *js.Call) js.Value {
		c.gpu.protos = map[string]*js.Object{}
		classes := call.Object(0)
		for _, name := range keysOf(classes) {
			if strings.HasPrefix(name, "GPU") {
				c.gpu.protos[name] = jsGetv(jsGet(classes, name), "prototype").Object()
			}
		}
		c.gpu.makeError, _ = assertFunction(call.Arg(1))
		c.gpu.fire, _ = assertFunction(call.Arg(2))
		c.gpu.features, _ = assertFunction(call.Arg(3))
		c.gpu.source, _ = assertFunction(call.Arg(4))
		return js.Undefined
	})
	def("gpuRequest", func(call *js.Call) js.Value { return c.gpuRequest(call.Bool(0)) })
	def("gpuNewCanvas", func(call *js.Call) js.Value {
		s := c.cvSurfaceArg(call.Arg(1))
		if s == nil {
			return js.Null
		}
		s.gpu = &gpuCanvas{canvasBuffers: canvasBuffers{surface: s}}
		return c.gpuWrap(&gpuObject{name: "GPUCanvasContext", value: s.gpu, props: map[string]js.Value{"canvas": call.Arg(0)}})
	})
}

var gpuLimits = map[string]int{
	"maxTextureDimension1D": 8192, "maxTextureDimension2D": 8192, "maxTextureDimension3D": 2048, "maxTextureArrayLayers": 256,
	"maxBindGroups": webgpu.MaxGroups, "maxBindGroupsPlusVertexBuffers": 24, "maxBindingsPerBindGroup": 1000,
	"maxDynamicUniformBuffersPerPipelineLayout": 8, "maxDynamicStorageBuffersPerPipelineLayout": 4,
	"maxSampledTexturesPerShaderStage": 16, "maxSamplersPerShaderStage": 16, "maxStorageBuffersPerShaderStage": 8,
	"maxStorageTexturesPerShaderStage": 4, "maxUniformBuffersPerShaderStage": 12, "maxUniformBufferBindingSize": webgpu.MaxUniformBinding,
	"maxStorageBufferBindingSize": webgpu.MaxStorageBinding, "minUniformBufferOffsetAlignment": webgpu.BufferAlignment,
	"minStorageBufferOffsetAlignment": webgpu.BufferAlignment, "maxVertexBuffers": webgpu.MaxVertexBuffers,
	"maxBufferSize": webgpu.MaxBufferSize, "maxVertexAttributes": webgpu.MaxAttributes, "maxVertexBufferArrayStride": 2048,
	"maxInterStageShaderVariables": 16, "maxColorAttachments": webgpu.MaxColorAttachments, "maxColorAttachmentBytesPerSample": 32,
	"maxComputeWorkgroupStorageSize": 16384, "maxComputeInvocationsPerWorkgroup": 256, "maxComputeWorkgroupSizeX": 256,
	"maxComputeWorkgroupSizeY": 256, "maxComputeWorkgroupSizeZ": 64, "maxComputeWorkgroupsPerDimension": webgpu.MaxWorkgroups,
	"maxImmediateSize": 0, "maxStorageBuffersInFragmentStage": 8, "maxStorageTexturesInFragmentStage": 4,
	"maxStorageBuffersInVertexStage": 8, "maxStorageTexturesInVertexStage": 0,
}

func gpuOptionalFeatures(d *webgpu.Device) []string {
	features := []string{"primitive-index", "indirect-first-instance", "bgra8unorm-storage", "depth32float-stencil8", "rg11b10ufloat-renderable"}
	if d.SupportsFloat32Filtering() {
		features = append(features, "float32-filterable")
	}
	if d.SupportsShaderF16() {
		features = append(features, "shader-f16")
	}
	if d.SupportsTimestamps() {
		features = append(features, "timestamp-query")
	}
	return features
}

func (c *Context) gpuFeatures(names []string) js.Value {
	return must(c.gpu.features(js.Undefined, strArray(c.realm(), names).Value()))
}

func (c *Context) gpuRequest(fallback bool) js.Value {
	driver := openGPU(c.page.b.opts.WebGPU, fallback)
	if driver == nil {
		return js.Null
	}
	compute, ok := driver.(gpu.ComputeDriver)
	if !ok {
		driver.Close()
		return js.Null
	}
	// Do not keep inactive adapters (or their command queues) alive
	// through the document's lifetime.
	g := &c.gpu
	if g.live == nil {
		c.onDispose = append(c.onDispose, func() {
			for _, w := range g.live {
				if d := w.Value(); d != nil {
					d.Close()
				}
			}
			g.live = nil
		})
	}
	g.live = slices.DeleteFunc(g.live, func(w weak.Pointer[webgpu.Device]) bool { d := w.Value(); return d == nil || d.Destroyed() })
	if len(g.live) >= 32 {
		driver.Close()
		return js.Null
	}
	core := webgpu.New(compute)
	core.Interrupted = c.rt.InterruptPending
	runtime.AddCleanup(core, gpu.Driver.Close, driver)
	g.live = append(g.live, weak.Make(core))
	i := driver.Info()
	description := "Scout software renderer"
	if !i.Software {
		description = strings.TrimSpace("Scout " + i.Backend)
	}
	info := c.gpuRecord("GPUAdapterInfo", map[string]js.Value{
		"vendor": js.Str(strings.ToLower(i.Vendor)), "architecture": js.Str(""), "device": js.Str(""),
		"description": js.Str(description), "isFallbackAdapter": js.Bool(i.Software),
		"subgroupMinSize": js.Int(0), "subgroupMaxSize": js.Int(0),
	})
	props := make(map[string]js.Value, len(gpuLimits))
	for name, n := range gpuLimits {
		props[name] = js.Int(int64(n))
	}
	limits := c.gpuRecord("GPUSupportedLimits", props)
	return c.gpuWrap(&gpuObject{name: "GPUAdapter", value: &gpuAdapter{core: core, info: info, limits: limits},
		props: map[string]js.Value{"info": info, "limits": limits, "features": c.gpuFeatures(gpuOptionalFeatures(core))}})
}

func (k *gpuCall) requestDevice(a *gpuAdapter) js.Value {
	desc := k.dict(k.Arg(0))
	var features []string
	for _, v := range desc.list("requiredFeatures") {
		name := toStr(v)
		if !slices.Contains(gpuOptionalFeatures(a.core), name) {
			k.failType("Unsupported feature '%s'.", name)
		}
		if !slices.Contains(features, name) {
			features = append(features, name)
		}
	}
	if limits := desc.get("requiredLimits").Object(); limits != nil {
		for _, key := range keysOf(limits) {
			v := jsGet(limits, key)
			if v.IsUndefined() {
				continue
			}
			n := k.number(v, 0)
			limit, ok := gpuLimits[key]
			if !ok || strings.HasPrefix(key, "min") && n < limit || !strings.HasPrefix(key, "min") && n > limit {
				k.c.throwDOM("OperationError", fmt.Sprintf("Unsupported required limit %s: %d", key, n))
			}
		}
	}
	label, queueLabel := desc.label(), k.dict(desc.get("defaultQueue")).label()
	if a.used {
		k.c.throwDOM("OperationError", "This GPUAdapter has already been used to request a device.")
	}
	a.used = true
	promise, resolve, _ := k.c.realm().NewPromise()
	d := &gpuDevice{c: k.c, core: a.core, lost: resolve, features: features}
	d.core.Depth32FloatStencil8 = slices.Contains(features, "depth32float-stencil8")
	d.core.BGRA8Storage = slices.Contains(features, "bgra8unorm-storage")
	d.core.RG11B10Renderable = slices.Contains(features, "rg11b10ufloat-renderable")
	d.core.Float32Filterable = slices.Contains(features, "float32-filterable")
	d.core.TimestampQuery = slices.Contains(features, "timestamp-query")
	d.core.IndirectFirstInstance = slices.Contains(features, "indirect-first-instance")
	d.self = k.c.gpuWrap(&gpuObject{name: "GPUDevice", device: d, value: d, label: label, props: map[string]js.Value{
		"adapterInfo": a.info, "features": k.c.gpuFeatures(features), "limits": a.limits, "lost": promise.Value(), "queue": d.wrap("GPUQueue", queueLabel, d),
	}})
	return d.self
}

func (d *gpuDevice) lose(reason, message string) {
	if d == nil || d.lost == nil {
		return
	}
	resolve := d.lost
	d.lost = nil
	for ref := range d.mapped {
		if b := ref.Value(); b != nil {
			b.unmap(d, false)
		}
	}
	d.mapped = nil
	if !d.core.Destroyed() {
		for ref := range d.canvases {
			if g := ref.Value(); g != nil && g.device == d {
				g.show()
			}
		}
	}
	d.canvases = nil
	d.core.Close()
	resolve(d.c.gpuRecord("GPUDeviceLostInfo", map[string]js.Value{"reason": js.Str(reason), "message": js.Str(message)}))
}

func (c *Context) gpuError(kind, message string) js.Value {
	return must(c.gpu.makeError(js.Undefined, js.Str(kind), js.Str(message)))
}

func (d *gpuDevice) report(err error) {
	if err == nil || d == nil || d.lost == nil {
		return
	}
	kind := "validation"
	if errors.Is(err, webgpu.ErrOutOfMemory) {
		kind = "out-of-memory"
	}
	v := d.c.gpuError(kind, err.Error())
	for i := len(d.scopes) - 1; i >= 0; i-- {
		s := &d.scopes[i]
		if s.filter == kind {
			if s.err.IsNull() {
				s.err = v
			}
			return
		}
	}
	d.c.queueTask(0, func() { _, _ = d.c.gpu.fire(js.Undefined, d.self, v) })
}

func gpuRequired(op string) int {
	switch op {
	case "requestDevice", "getMappedRange", "destroy", "unmap", "beginComputePass", "finish", "popDebugGroup", "end", "endOcclusionQuery", "createCommandEncoder", "createSampler", "popErrorScope", "createView", "onSubmittedWorkDone", "getCompilationInfo", "getConfiguration", "getCurrentTexture", "unconfigure":
		return 0
	case "setImmediates", "setIndexBuffer", "setVertexBuffer", "setBindGroup", "dispatchWorkgroupsIndirect", "writeTimestamp", "drawIndexedIndirect", "drawIndirect", "drawElementImageToTexture", "copyBufferToBuffer":
		return 2
	case "writeBuffer", "copyBufferToTexture", "copyTextureToBuffer", "copyTextureToTexture", "copyExternalImageToTexture":
		return 3
	case "setScissorRect", "writeTexture":
		return 4
	case "resolveQuerySet":
		return 5
	case "setViewport":
		return 6
	}
	return 1
}

func (c *Context) gpuMembers(iface, body string) js.Value {
	vm := c.realm()
	result := vm.NewObject()
	add := func(op string, n int) {
		_ = result.Set(op, newFnN(vm, op, n, func(call *js.Call) (js.Value, error) {
			o, ok := js.HostOf[*gpuObject](call.This(), gpuClass)
			if !ok || o.name != iface {
				return js.Undefined, js.TypeError("Illegal invocation")
			}
			k := gpuCall{Call: call, c: c, o: o, d: o.device, op: op}
			if call.Len() < n {
				s := "s"
				if n == 1 {
					s = ""
				}
				k.failType("%d argument%s required, but only %d present.", n, s, call.Len())
			}
			return k.run(), nil
		}))
	}
	for _, m := range strings.Fields(body) {
		if op, _, ok := strings.Cut(m, "("); ok {
			add(op, gpuRequired(op))
			continue
		}
		name := strings.TrimSuffix(m, "=")
		add("get "+name, 0)
		if name != m {
			add("set "+name, 1)
		}
	}
	return result.Value()
}

type gpuCall struct {
	*js.Call
	c  *Context
	d  *gpuDevice
	o  *gpuObject
	op string
}
type gpuValidation struct{ err error }

func (k *gpuCall) failType(format string, args ...any) {
	k.c.throwType("Failed to execute '%s' on '%s': %s", k.op, k.o.name, fmt.Sprintf(format, args...))
}
func (k *gpuCall) invalid(message string) { panic(gpuValidation{errors.New(message)}) }
func (k *gpuCall) check(err error) {
	if err != nil {
		panic(gpuValidation{err})
	}
}

func (k *gpuCall) run() (result js.Value) {
	result = js.Undefined
	defer func() {
		switch v := recover().(type) {
		case nil:
		case *hostThrow, *js.Exception, *js.InterruptedError, *js.GoPanic:
			panic(v)
		case gpuValidation:
			if k.d == nil {
				k.c.throwDOM("OperationError", v.err.Error())
			}
			if strings.HasSuffix(k.op, "PipelineAsync") {
				throwValue(k.c.gpuError("pipeline", v.err.Error()))
			}
			switch x := k.o.value.(type) {
			case *webgpu.Encoder:
				x.Invalidate(v.err)
				// Even an invalid descriptor returns an encoder. Further
				// commands on it are ignored until finish reports the error.
				if k.op == "beginRenderPass" {
					result = k.d.wrap("GPURenderPassEncoder", "", x.BeginRenderPass(webgpu.RenderPassDescriptor{}))
				} else if k.op == "beginComputePass" {
					result = k.d.wrap("GPUComputePassEncoder", "", x.BeginComputePass(nil))
				}
			case *webgpu.Pass:
				x.Invalidate(v.err)
			default:
				k.d.report(v.err)
			}
			if name, ok := strings.CutPrefix(k.op, "create"); ok {
				if name == "View" {
					name = "TextureView"
				}
				result = k.d.wrap("GPU"+name, "", nil)
			} else if k.op == "getBindGroupLayout" {
				result = k.d.wrap("GPUBindGroupLayout", "", nil)
			}
		default:
			// A backend failure loses this device, not the whole page.
			if k.d == nil {
				panic(v)
			}
			k.d.lose("unknown", fmt.Sprintf("WebGPU %s: %v", k.op, v))
		}
	}()
	o := k.o
	if name, ok := strings.CutPrefix(k.op, "get "); ok {
		if name == "label" {
			return js.Str(o.label)
		}
		if v, ok := o.props[name]; ok {
			return v
		}
		if name == "mapState" {
			if b, ok := o.value.(*gpuBuffer); ok {
				return js.Str(b.state)
			}
			return js.Str("unmapped")
		}
		return js.Undefined
	}
	if k.op == "set label" {
		o.label = toStr(k.Arg(0))
		return js.Undefined
	}
	if o.value == nil {
		k.invalid("invalid " + o.name)
	}
	switch o.name {
	case "GPUAdapter":
		return k.requestDevice(o.value.(*gpuAdapter))
	case "GPUDevice":
		return k.deviceCall()
	case "GPUQueue":
		return k.queueCall()
	case "GPUBuffer":
		return k.bufferCall(o.value.(*gpuBuffer))
	case "GPUTexture":
		return k.textureCall(o.value.(*webgpu.Texture))
	case "GPUCanvasContext":
		return k.canvasCall(o.value.(*gpuCanvas))
	case "GPUQuerySet":
		o.value.(*webgpu.QuerySet).Destroy()
	case "GPUShaderModule":
		return o.props["compilation"]
	case "GPUComputePipeline", "GPURenderPipeline":
		l, err := o.value.(*webgpu.Pipeline).BindGroupLayout(k.uint(k.Arg(0), 0))
		k.check(err)
		return k.d.wrap("GPUBindGroupLayout", "", l)
	case "GPUCommandEncoder":
		return k.encoderCall(o.value.(*webgpu.Encoder))
	case "GPURenderPassEncoder", "GPUComputePassEncoder", "GPURenderBundleEncoder":
		return k.passCall(o.value.(*webgpu.Pass))
	}
	return result
}

// Web IDL converts dictionary and sequence members before validation.
// A bad JS type throws synchronously, while a WebGPU rule violation is
// captured by the current device error scope.
type gpuDict struct {
	k *gpuCall
	o *js.Object
}

func (k *gpuCall) dict(v js.Value) gpuDict {
	if v.Object() == nil && !isNullish(v) {
		k.failType("Expected a dictionary.")
	}
	return gpuDict{k, v.Object()}
}
func (a gpuDict) get(name string) js.Value {
	if a.o == nil {
		return js.Undefined
	}
	return jsGet(a.o, name)
}
func (a gpuDict) required(name string) js.Value {
	v := a.get(name)
	if v.IsUndefined() {
		a.k.failType("Required member '%s' is undefined.", name)
	}
	return v
}
func (a gpuDict) label() string { return a.str("label", "") }
func (a gpuDict) str(name, def string) string {
	v := a.get(name)
	if v.IsUndefined() {
		return def
	}
	return toStr(v)
}
func (a gpuDict) flag(name string) bool                  { return a.get(name).Truthy() }
func (a gpuDict) uint(name string, def int) int          { return a.k.uint(a.get(name), def) }
func (a gpuDict) size(name string, def int) int          { return a.k.number(a.get(name), def) }
func (a gpuDict) float(name string, def float64) float64 { return a.k.float(a.get(name), def) }
func (a gpuDict) list(name string) []js.Value            { return a.k.list(a.get(name)) }
func (k *gpuCall) list(v js.Value) []js.Value {
	if v.IsUndefined() {
		return nil
	}
	if o := v.Object(); o != nil && o.IsArray() {
		if n := toInt(jsGet(o, "length")); n > 1<<20 {
			k.failType("Sequence is too large.")
		}
		return must(o.Elements())
	}
	return k.c.sequenceArg(v, k.op, k.o.name)
}
func (k *gpuCall) float(v js.Value, def float64) float64 {
	if v.IsUndefined() {
		return def
	}
	x := toNum(v)
	if math.IsNaN(x) || math.IsInf(x, 0) {
		k.failType("Expected a finite number.")
	}
	return x
}
func (k *gpuCall) number(v js.Value, def int) int {
	if v.IsUndefined() {
		return def
	}
	x := math.Trunc(k.float(v, 0))
	if x < 0 || x > 1<<53-1 {
		k.failType("Value is outside the accepted unsigned integer range.")
	}
	return int(x)
}
func (k *gpuCall) uint(v js.Value, def int) int {
	n := k.number(v, def)
	if n > math.MaxUint32 {
		k.failType("Value is outside the accepted unsigned long range.")
	}
	return n
}
func (k *gpuCall) object(v js.Value, iface string) *gpuObject {
	o, ok := js.HostOf[*gpuObject](v, gpuClass)
	if !ok || o.name != iface {
		k.failType("Failed to convert value to '%s'.", iface)
	}
	if o.value == nil {
		k.invalid("invalid " + iface)
	}
	if k.d != nil && o.device != nil && o.device != k.d {
		k.invalid("object belongs to another GPUDevice")
	}
	return o
}

func gpuArg[T any](k *gpuCall, v js.Value, iface string) T {
	return k.object(v, iface).value.(T)
}
