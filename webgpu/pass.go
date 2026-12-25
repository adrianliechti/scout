package webgpu

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"

	"github.com/adrianliechti/scout/gpu"
	"github.com/adrianliechti/scout/webgpu/wgsl"
)

type ColorAttachment struct {
	View, Resolve   *TextureView
	LoadOp, StoreOp string
	Clear           [4]float64
}
type DepthStencilAttachment struct {
	View                                             *TextureView
	DepthLoad, DepthStore, StencilLoad, StencilStore string
	DepthClear                                       float32
	StencilClear                                     uint8
	DepthReadOnly, StencilReadOnly                   bool
}

type RenderPassDescriptor struct {
	Colors          []ColorAttachment
	DepthStencil    *DepthStencilAttachment
	Occlusion       *QuerySet
	TimestampWrites *TimestampWrites
}

type drawState struct {
	target            *gpu.Target
	viewport, scissor gpu.Rect
	depth             [2]float32
	stencil           uint8
	blend             [4]float32
	counter           *gpu.Counter
}

// Pass snapshots pipeline and binding state for each draw or dispatch.
// A render bundle captures the draws independently of the render target.
type Pass struct {
	scope                          usageScope
	e                              *Encoder
	compute                        bool
	bundle                         *RenderBundle
	pipeline                       *Pipeline
	groups                         [MaxGroups]boundGroup
	vertices                       [MaxVertexBuffers]BufferBinding
	index                          BufferBinding
	indexFormat                    string
	layout                         RenderLayout
	state                          drawState
	attachments                    []gpu.Surface
	depthReadOnly, stencilReadOnly bool
	after                          []func()
	debug                          int
	queries                        *QuerySet
	usedQueries                    map[int]bool
	endTiming                      func()
	indexed                        *indexedBatch
}

func (e *Encoder) begin(compute bool) *Pass {
	p := &Pass{e: e, compute: compute}
	if e.ready() {
		e.pass = p
	}
	return p
}
func (e *Encoder) BeginComputePass(w *TimestampWrites) *Pass {
	p := e.begin(true)
	p.timestamps(w)
	return p
}
func (p *Pass) Invalidate(err error) { p.e.Invalidate(err) }
func (p *Pass) active() bool {
	if p.e.pass != p || p.e.finished {
		p.e.fail("pass is not active")
	}
	return p.e.err == nil
}
func (p *Pass) DebugGroup(delta int) {
	if p.active() {
		p.debug += delta
		if p.debug < 0 {
			p.e.fail("no debug group to pop")
		}
	}
}

func (p *Pass) attachment(v *TextureView, resolve bool) bool {
	e := p.e
	if v == nil || v.MipLevelCount != 1 || v.ArrayLayerCount != 1 || v.Dimension != "2d" || v.Usage&RenderAttachment == 0 {
		e.fail("invalid render attachment view")
		return false
	}
	t := v.Texture
	if !e.texture(t, RenderAttachment, true) {
		return false
	}
	s, target := t.extent(v.BaseMipLevel), p.state.target
	if target.W == 0 {
		target.W, target.H = s.Width, s.Height
		p.layout.Samples = t.SampleCount
	}
	if target.W != s.Width || target.H != s.Height || !resolve && p.layout.Samples != t.SampleCount || resolve && (p.layout.Samples != 4 || t.SampleCount != 1) {
		e.fail("incompatible attachment dimensions or sample counts")
		return false
	}
	surf := v.surface()
	for _, other := range p.attachments {
		if surf.Texture == other.Texture && surf.Level == other.Level && surf.Layer == other.Layer {
			e.fail("overlapping render attachments")
			return false
		}
	}
	p.attachments = append(p.attachments, surf)
	return true
}

func validOps(load, store string, readOnly bool) bool {
	if readOnly {
		return load == "" && store == ""
	}
	return (load == "load" || load == "clear") && (store == "discard" || store == "store")
}

func (e *Encoder) BeginRenderPass(desc RenderPassDescriptor) *Pass {
	p := e.begin(false)
	p.timestamps(desc.TimestampWrites)
	if !p.active() {
		return p
	}
	if len(desc.Colors) > MaxColorAttachments {
		e.fail("too many color attachments")
		return p
	}
	t := &gpu.Target{Colors: make([]gpu.Surface, len(desc.Colors))}
	if drv, ok := e.device.driver.(gpu.IndexedIndirectDriver); ok {
		b := &indexedBatch{driver: drv}
		p.indexed = b
		e.add(b.prepare)
	}
	p.state.target = t
	p.layout.Colors = make([]string, len(t.Colors))
	p.queries = desc.Occlusion
	if p.queries != nil {
		if !e.query(p.queries) {
			return p
		}
		if p.queries.timestamps {
			e.fail("occlusionQuerySet requires occlusion queries")
			return p
		}
		p.usedQueries = map[int]bool{}
	}
	d := e.device.driver
	var discard []func()
	for i, a := range desc.Colors {
		if a.View == nil {
			continue
		}
		if !p.attachment(a.View, false) {
			return p
		}
		info := a.View.Texture.format.Info()
		if info.Depth || info.Stencil || !validOps(a.LoadOp, a.StoreOp, false) {
			e.fail("invalid color attachment")
			return p
		}
		t.Colors[i] = a.View.surface()
		p.layout.Colors[i] = a.View.Format
		r := gpu.Rect{W: t.W, H: t.H}
		clear := gpu.Clear{Target: t, Scissor: r, Color: make([]bool, len(t.Colors)), Write: [4]bool{true, true, true, true}}
		clear.Color[i] = true
		if a.LoadOp == "clear" {
			c := clear
			for k, x := range a.Clear {
				switch info.Class {
				case gpu.ClassFloat:
					c.Value[k] = math.Float32bits(float32(x))
				case gpu.ClassInt:
					c.Value[k] = uint32(int32(x))
				case gpu.ClassUint:
					c.Value[k] = uint32(x)
				}
			}
			e.add(func() { d.Clear(&c) })
		}
		if a.Resolve != nil {
			if !p.attachment(a.Resolve, true) {
				return p
			}
			if a.Resolve.Format != a.View.Format || !blendable(a.View.Texture.format) {
				e.fail("incompatible resolve format")
				return p
			}
			from := &gpu.Target{Colors: []gpu.Surface{t.Colors[i]}, W: t.W, H: t.H}
			to := &gpu.Target{Colors: []gpu.Surface{a.Resolve.surface()}, W: t.W, H: t.H}
			p.after = append(p.after, func() { d.Blit(&gpu.Blit{From: from, To: to, Src: r, Dst: r, Scissor: r, Color: true}) })
		}
		if a.StoreOp == "discard" {
			discard = append(discard, func() { d.Clear(&clear) })
		}
	}
	if a := desc.DepthStencil; a != nil {
		if !p.attachment(a.View, false) {
			return p
		}
		info := a.View.Texture.format.Info()
		if a.View.Format != a.View.Texture.Format || !info.Depth && !info.Stencil || info.Depth && (!validOps(a.DepthLoad, a.DepthStore, a.DepthReadOnly) || a.DepthClear < 0 || a.DepthClear > 1) || info.Stencil && !validOps(a.StencilLoad, a.StencilStore, a.StencilReadOnly) {
			e.fail("invalid depth/stencil attachment")
			return p
		}
		p.depthReadOnly, p.stencilReadOnly = a.DepthReadOnly, a.StencilReadOnly
		p.layout.DepthStencil = a.View.Format
		if info.Depth {
			t.Depth = a.View.surface()
		}
		if info.Stencil {
			t.Stencil = a.View.surface()
		}
		clear := gpu.Clear{Target: t, Scissor: gpu.Rect{W: t.W, H: t.H}, Depth: info.Depth && a.DepthLoad == "clear", DepthValue: a.DepthClear, Stencil: info.Stencil && a.StencilLoad == "clear", StencilValue: a.StencilClear, StencilMask: 255}
		if clear.Depth || clear.Stencil {
			e.add(func() { d.Clear(&clear) })
		}
		zero := gpu.Clear{Target: t, Scissor: clear.Scissor, Depth: info.Depth && a.DepthStore == "discard", Stencil: info.Stencil && a.StencilStore == "discard", StencilMask: 255}
		if zero.Depth || zero.Stencil {
			discard = append(discard, func() { d.Clear(&zero) })
		}
	}
	p.after = append(p.after, discard...)
	p.state.viewport = gpu.Rect{W: t.W, H: t.H}
	p.state.scissor = p.state.viewport
	p.state.depth = [2]float32{0, 1}
	e.Invalidate(p.layout.check(e.device))
	return p
}

func (p *Pass) End() {
	if !p.active() {
		return
	}
	if p.debug != 0 || p.state.counter != nil {
		p.e.fail("unclosed debug group or occlusion query")
	}
	for _, f := range p.after {
		p.e.add(f)
	}
	if p.indexed != nil && len(p.indexed.draws) > 0 {
		p.e.add(p.indexed.free)
	}
	// A subsequent pass or copy can consume fragment storage writes,
	// even when the render attachments stay the same.
	if p.endTiming != nil {
		p.e.add(p.endTiming)
	} else if !p.compute && p.bundle == nil && p.scope.writes {
		p.e.add(p.e.device.driver.Flush)
	}
	p.e.pass = nil
}

func (p *Pass) SetPipeline(pipeline *Pipeline) {
	if !p.active() {
		return
	}
	if pipeline == nil || pipeline.device != p.e.device || p.compute != (pipeline.render == nil) {
		p.e.fail("invalid pipeline")
		return
	}
	if r := pipeline.render; r != nil && (!r.RenderLayout.compatible(p.layout) || p.depthReadOnly && r.DepthWrite || p.stencilReadOnly && (r.StencilFront.WriteMask|r.StencilBack.WriteMask) != 0) {
		p.e.fail("pipeline is incompatible with render pass")
		return
	}
	p.pipeline = pipeline
}

func (p *Pass) SetBindGroup(index int, g *BindGroup, offsets []int) {
	if !p.active() {
		return
	}
	if index < 0 || index >= len(p.groups) {
		p.e.fail("bind group index out of range")
		return
	}
	b, err := p.e.device.bindGroup(g, offsets)
	if err != nil {
		p.Invalidate(err)
		return
	}
	if !p.compute && !p.useGroup(b) {
		return
	}
	p.groups[index] = b
}

func (p *Pass) binding(r *wgsl.Resource) Binding { return p.groups[r.Group].entries[r.Binding] }

// A read-only depth/stencil aspect can be sampled in the same pass.
// Color and writable aspects must be disjoint from every sampled view.
func (p *Pass) sample(view *TextureView) bool {
	for _, a := range p.attachments {
		if a.Texture != view.Texture.tex || !contains(view.MipLevelCount, a.Level-view.BaseMipLevel, 1) || !contains(view.ArrayLayerCount, a.Layer-view.BaseArrayLayer, 1) {
			continue
		}
		info := view.Texture.format.Info()
		depth := info.Depth && view.Aspect != "stencil-only"
		stencil := info.Stencil && view.Aspect != "depth-only"
		if (depth || stencil) && (!depth || p.depthReadOnly) && (!stencil || p.stencilReadOnly) {
			continue
		}
		p.e.fail("writable attachment also bound as a texture")
		return false
	}
	return true
}

func (p *Pass) bindings() *gpu.Dispatch {
	if !p.active() {
		return nil
	}
	e, pipe := p.e, p.pipeline
	if pipe == nil {
		e.fail("pipeline not set")
		return nil
	}
	if p.compute {
		p.scope = usageScope{}
	}
	for i, l := range pipe.layout.groups {
		if l == nil || len(l.entries) == 0 {
			continue
		}
		if g := p.groups[i].group; g == nil || !l.compatible(g.layout) {
			e.fail(fmt.Sprintf("missing or incompatible bind group %d", i))
			return nil
		}
		if p.compute && !p.useGroup(p.groups[i]) {
			return nil
		}
	}
	for _, stage := range pipe.stages {
		if !p.disjoint(pipe.layout, stage.Stage) {
			return nil
		}
	}
	link := pipe.linked
	r := &gpu.Dispatch{Program: pipe.program, Uniforms: make([]uint32, link.Words), Blocks: make([]gpu.BufferRange, len(link.Blocks)), Textures: make([]gpu.TextureUse, len(link.Samplers))}
	for _, stage := range pipe.stages {
		for _, v := range stage.Resources {
			b := p.binding(v)
			if v.Block != nil {
				if b.Size < v.Block.Size {
					e.fail("buffer binding is smaller than shader declaration")
					return nil
				}
				r.Blocks[link.BlockIndex(v.Block)] = gpu.BufferRange{Buffer: b.Buffer.buf, At: b.Offset, Bytes: b.Size}
				if v.Count != nil {
					r.Uniforms[link.Slot(v.Count)] = uint32((b.Size - v.Start) / v.Stride)
				}
			} else if v.Kind == "texture" || v.Kind == "storageTexture" {
				view := b.View
				if v.Levels != nil && link.Slot(v.Levels) >= 0 {
					r.Uniforms[link.Slot(v.Levels)] = uint32(view.MipLevelCount)
				}
			}
		}
		for _, pair := range stage.Textures {
			view := p.binding(pair.Texture).View
			var s gpu.SamplerState
			if pair.Sampler != nil {
				s = p.binding(pair.Sampler).Sampler.state
			}
			s.BaseLevel, s.MaxLevel = view.BaseMipLevel, view.BaseMipLevel+view.MipLevelCount-1
			slot := link.SamplerAt(link.Slot(pair.Unit))
			r.Textures[slot] = view.use(s)
		}
	}
	return r
}

// Indirect arguments are read when the command executes. A preceding
// compute pass in the same submission can be their producer.
func (p *Pass) indirect(b *Buffer, offset, words int) bool {
	if !p.useBuffer(b, Indirect, false) {
		return false
	}
	if offset%4 != 0 || !contains(b.Size, offset, 4*words) {
		p.e.fail("invalid indirect arguments")
		return false
	}
	return true
}

func (p *Pass) DispatchWorkgroups(groups [3]int, indirect *Buffer, offset int) {
	if !p.compute {
		p.e.fail("dispatch requires a compute pass")
		return
	}
	r := p.bindings()
	if r == nil {
		return
	}
	if indirect != nil && !p.indirect(indirect, offset, 3) {
		return
	}
	d := p.e.device.driver
	size := p.pipeline.linked.Compute.WorkgroupSize
	valid := func(g [3]int) bool {
		// Bound one submission from an untrusted script, in addition to
		// the per-dimension limit. Divide before multiplying grid sizes.
		n := 1 << 26 / (size[0] * size[1] * size[2])
		for _, x := range g {
			if x < 0 || x > MaxWorkgroups || x > n {
				return false
			}
			n /= max(1, x)
		}
		return true
	}
	if indirect == nil && !valid(groups) {
		p.e.fail("workgroup count exceeds dispatch limits")
		return
	}
	p.e.add(func() {
		if indirect != nil {
			data := indirect.buf.Bytes()[offset:]
			for i := range groups {
				groups[i] = int(binary.LittleEndian.Uint32(data[4*i:]))
			}
			if !valid(groups) {
				return
			}
		}
		r.Groups = groups
		d.Dispatch(r)
	})
}

type RenderBundle struct {
	layout                         RenderLayout
	scope                          usageScope
	depthReadOnly, stencilReadOnly bool
	draws                          []func(drawState)
	device                         *Device
}

func (d *Device) CreateRenderBundleEncoder(layout RenderLayout, depthReadOnly, stencilReadOnly bool) *Pass {
	e := d.CreateCommandEncoder()
	p := e.begin(false)
	p.layout, p.depthReadOnly, p.stencilReadOnly = layout, depthReadOnly, stencilReadOnly
	p.bundle = &RenderBundle{device: d, layout: layout, depthReadOnly: depthReadOnly, stencilReadOnly: stencilReadOnly}
	e.Invalidate(layout.check(d))
	return p
}
func (p *Pass) FinishBundle() (*RenderBundle, error) {
	if p.bundle == nil {
		return nil, errors.New("not a render bundle encoder")
	}
	p.End()
	if _, err := p.e.Finish(); err != nil {
		return nil, err
	}
	p.bundle.scope = p.scope
	return p.bundle, nil
}

func (p *Pass) ExecuteBundles(bundles []*RenderBundle) {
	if !p.active() {
		return
	}
	for _, b := range bundles {
		if b == nil || b.device != p.e.device || !b.layout.compatible(p.layout) || p.depthReadOnly && !b.depthReadOnly || p.stencilReadOnly && !b.stencilReadOnly {
			p.e.fail("incompatible render bundle")
			return
		}
		for v, write := range b.scope.buffers {
			if !p.useBuffer(v, 0, write) {
				return
			}
		}
		for view, write := range b.scope.views {
			if !p.useView(view, write) {
				return
			}
		}
		state := p.state
		p.e.add(func() {
			for _, draw := range b.draws {
				draw(state)
			}
		})
	}
	p.pipeline = nil
	p.groups = [MaxGroups]boundGroup{}
	p.vertices = [MaxVertexBuffers]BufferBinding{}
	p.index = BufferBinding{}
}
