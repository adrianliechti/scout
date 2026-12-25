package webgpu

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/adrianliechti/scout/gpu"
	"github.com/adrianliechti/scout/gpu/shader"
	"github.com/adrianliechti/scout/webgpu/wgsl"
)

// A pipeline is immutable. The linked slots are shared by all draws or
// dispatches using it. Only the resource bindings and dynamic state change.
type Pipeline struct {
	device  *Device
	layout  *PipelineLayout
	stages  []*wgsl.Entry
	linked  *shader.Program
	program gpu.Program
	render  *RenderPipelineDescriptor
	attrs   []attribute
}

func (p *Pipeline) BindGroupLayout(index int) (*BindGroupLayout, error) {
	if p == nil || index < 0 || index >= len(p.layout.groups) || p.layout.groups[index] == nil {
		return nil, errors.New("invalid bind group layout index")
	}
	return p.layout.groups[index], nil
}

func (d *Device) CreateComputePipeline(layout *PipelineLayout, entry *wgsl.Entry) (*Pipeline, error) {
	if d.closed {
		return nil, ErrDestroyed
	}
	if entry == nil || entry.Stage != wgsl.Compute {
		return nil, errors.New("missing compute entry point")
	}
	p := &Pipeline{device: d, stages: []*wgsl.Entry{entry}}
	l, err := d.pipelineLayout(layout, p.stages)
	if err != nil {
		return nil, err
	}
	p.layout = l
	p.linked = shader.LinkCompute(entry.Shader)
	p.program, err = d.driver.NewComputeProgram(p.linked)
	if err != nil {
		return nil, err
	}
	return p, nil
}

type RenderLayout struct {
	Colors       []string
	DepthStencil string
	Samples      int
}

func (l RenderLayout) compatible(r RenderLayout) bool {
	return l.Samples == r.Samples && l.DepthStencil == r.DepthStencil && slices.Equal(l.Colors, r.Colors)
}

func (l RenderLayout) check(d *Device) error {
	if l.Samples != 1 && l.Samples != 4 || len(l.Colors) > MaxColorAttachments {
		return errors.New("invalid color attachment count or sample count")
	}
	bytes := 0
	for _, name := range l.Colors {
		if name == "" {
			continue
		}
		f, ok := Format(name)
		if !ok || f.Info().Depth || f.Info().Stencil || !d.renderable(f, l.Samples) {
			return errors.New("invalid color target format")
		}
		// Attachment byte cost includes per-component alignment and
		// the internal precision specified for normalized and packed formats.
		cost, alignment := f.Info().Bytes, f.Info().Bytes/f.Info().Comps
		switch f {
		case gpu.RGBA8, gpu.SRGB8A8:
			cost = 8
		case gpu.RGB10A2, gpu.RGB10A2UI, gpu.RG11B10F:
			cost, alignment = 8, 4
		}
		bytes = (bytes+alignment-1)/alignment*alignment + cost
	}
	if bytes > 32 {
		return errors.New("color attachments exceed 32 bytes per sample")
	}
	if l.DepthStencil != "" {
		f, ok := Format(l.DepthStencil)
		if !ok || f == gpu.Depth32FStencil8 && !d.Depth32FloatStencil8 || !f.Info().Depth && !f.Info().Stencil {
			return errors.New("invalid depth/stencil format")
		}
	} else if bytes == 0 {
		return errors.New("render pipeline needs at least one attachment")
	}
	return nil
}

type RenderPipelineDescriptor struct {
	Layout           *PipelineLayout
	Vertex, Fragment *wgsl.Entry
	Buffers          []VertexBufferLayout
	RenderLayout
	Topology                  gpu.Primitive
	StripIndexFormat          string
	FrontCW                   bool // winding in WebGPU clip space
	Cull                      gpu.Cull
	Blend                     []gpu.BlendState
	DepthWrite                bool
	DepthCompare              gpu.Func
	DepthBias                 [2]float32
	StencilFront, StencilBack gpu.StencilState
	AlphaToCoverage           bool
	SampleMask                uint32
}

type VertexBufferLayout struct {
	Stride     int
	Instance   bool
	Attributes []VertexAttribute
}
type VertexAttribute struct {
	Format           string
	Offset, Location int
}
type attribute struct {
	gpu.Attrib
	location, slot, bytes int
	kind                  shader.Basic
}

func vertexFormat(format string) (attribute, error) {
	var a attribute
	base, n, _ := strings.Cut(format, "x")
	a.Size = 1
	switch n {
	case "":
	case "2":
		a.Size = 2
	case "3":
		a.Size = 3
	case "4":
		a.Size = 4
	default:
		return a, errors.New("invalid vertex format")
	}
	switch base {
	case "uint8", "unorm8":
		a.Type = gpu.UnsignedByte
	case "sint8", "snorm8":
		a.Type = gpu.Byte
	case "uint16", "unorm16":
		a.Type = gpu.UnsignedShort
	case "sint16", "snorm16":
		a.Type = gpu.Short
	case "uint32":
		a.Type = gpu.UnsignedInt
	case "sint32":
		a.Type = gpu.Int
	case "float16":
		a.Type = gpu.HalfFloat
	case "float32":
		a.Type = gpu.Float
	case "unorm10-10-10-2":
		a.Type, a.Size = gpu.UnsignedInt2101010, 4
	default:
		return a, fmt.Errorf("unsupported vertex format %q", format)
	}
	a.Normalized = strings.Contains(base, "norm")
	a.Integer = !a.Normalized && a.Type != gpu.Float && a.Type != gpu.HalfFloat
	a.kind = shader.Float
	if a.Integer {
		a.kind = shader.Uint
		if base[0] == 's' {
			a.kind = shader.Int
		}
	}
	a.bytes = a.Size * a.Type.Size()
	if a.Type == gpu.UnsignedInt2101010 {
		a.bytes = 4
	}
	return a, nil
}

func (p *Pipeline) vertexLayout(buffers []VertexBufferLayout) error {
	if len(buffers) > MaxVertexBuffers {
		return errors.New("too many vertex buffers")
	}
	kinds := [MaxAttributes]shader.Basic{}
	for slot, b := range buffers {
		if b.Stride < 0 || b.Stride > 2048 || b.Stride%4 != 0 {
			return errors.New("invalid vertex stride")
		}
		for _, v := range b.Attributes {
			if v.Location < 0 || v.Location >= MaxAttributes || kinds[v.Location] != 0 {
				return errors.New("duplicate or out-of-range attribute location")
			}
			a, err := vertexFormat(v.Format)
			if err != nil {
				return err
			}
			limit := b.Stride
			if limit == 0 {
				limit = 2048
			}
			if v.Offset%min(4, a.bytes) != 0 || !contains(limit, v.Offset, a.bytes) {
				return errors.New("invalid vertex attribute offset")
			}
			a.Offset, a.Stride, a.location, a.slot = v.Offset, b.Stride, v.Location, slot
			if b.Instance {
				a.Divisor = 1
			}
			kinds[v.Location] = a.kind
			p.attrs = append(p.attrs, a)
		}
	}
	for _, v := range p.linked.Attribs {
		if v.Location >= 0 && kinds[v.Location] != v.Type.Basic {
			return fmt.Errorf("missing or incompatible vertex attribute at location %d", v.Location)
		}
	}
	return nil
}

func (d *Device) CreateRenderPipeline(desc RenderPipelineDescriptor) (*Pipeline, error) {
	if d.closed {
		return nil, ErrDestroyed
	}
	if desc.Vertex == nil || desc.Vertex.Stage != wgsl.Vertex {
		return nil, errors.New("missing vertex entry point")
	}
	if err := desc.RenderLayout.check(d); err != nil {
		return nil, err
	}
	if len(desc.Blend) != len(desc.Colors) {
		return nil, errors.New("missing color write state")
	}
	for i, b := range desc.Blend {
		if name := desc.Colors[i]; b.Enabled && name != "" && !blendable(formats[name]) {
			return nil, errors.New("color target does not support blending")
		}
	}
	if desc.StripIndexFormat != "" && (desc.Topology != gpu.TriangleStrip && desc.Topology != gpu.LineStrip || desc.StripIndexFormat != "uint16" && desc.StripIndexFormat != "uint32") {
		return nil, errors.New("invalid strip index format")
	}
	if desc.AlphaToCoverage && desc.Samples != 4 {
		return nil, errors.New("alpha-to-coverage requires multisampling")
	}
	p := &Pipeline{device: d, stages: []*wgsl.Entry{desc.Vertex}, render: &desc}
	var fs *shader.Shader
	if desc.Fragment != nil {
		if desc.Fragment.Stage != wgsl.Fragment {
			return nil, errors.New("invalid fragment entry point")
		}
		p.stages = append(p.stages, desc.Fragment)
		fs = desc.Fragment.Shader
		if desc.AlphaToCoverage && fs.Special("gl_SampleMask") != nil {
			return nil, errors.New("alpha-to-coverage cannot be used with sample_mask output")
		}
		if fs.Special("gl_FragDepth") != nil && !formats[desc.DepthStencil].Info().Depth {
			return nil, errors.New("frag_depth requires a depth attachment")
		}
		written := [MaxColorAttachments]bool{}
		for _, v := range fs.Globals {
			if v.Storage != shader.Output || v.Location >= len(desc.Colors) || desc.Colors[v.Location] == "" {
				continue
			}
			info := formats[desc.Colors[v.Location]].Info()
			kind := [...]shader.Basic{shader.Float, shader.Int, shader.Uint}[info.Class]
			if v.Type.Basic != kind || v.Type.Rows < info.Comps {
				return nil, fmt.Errorf("invalid fragment output at location %d", v.Location)
			}
			written[v.Location] = true
		}
		for i, name := range desc.Colors {
			if name != "" && !written[i] && desc.Blend[i].Write != [4]bool{} {
				return nil, errors.New("color target has no matching fragment output")
			}
		}
	} else {
		if len(desc.Colors) != 0 {
			return nil, errors.New("color targets require a fragment shader")
		}
		main := &shader.Func{Name: "main", Result: shader.NamedType("void"), Body: &shader.BlockStmt{}}
		fs = &shader.Shader{WGSL: true, Version: 300, Fragment: true, Main: main, Funcs: []*shader.Func{main}}
	}
	l, err := d.pipelineLayout(desc.Layout, p.stages)
	if err != nil {
		return nil, err
	}
	p.layout = l
	p.linked, err = shader.Link(desc.Vertex.Shader, fs, shader.LinkOptions{Limits: d.driver.Info().Limits.Shaders, WebGL2: true})
	if err != nil {
		return nil, err
	}
	if err = p.vertexLayout(desc.Buffers); err != nil {
		return nil, err
	}
	desc.Colors = slices.Clone(desc.Colors)
	desc.Blend = slices.Clone(desc.Blend)
	if drv, ok := d.driver.(gpu.PipelineDriver); ok {
		var layout [MaxAttributes]gpu.Attrib
		for _, a := range p.attrs {
			layout[a.location] = a.Attrib
		}
		mask := uint32(1<<desc.Samples) - 1
		p.program, err = drv.NewRenderProgram(p.linked, &gpu.PipelineState{Attribs: layout[:], FullCoverage: desc.SampleMask&mask == mask && !desc.AlphaToCoverage})
	} else {
		p.program, err = d.driver.NewProgram(p.linked)
	}
	if err != nil {
		return nil, err
	}
	return p, nil
}
