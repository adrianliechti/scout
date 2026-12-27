package webgpu

import (
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/adrianliechti/scout/gpu"
	"github.com/adrianliechti/scout/webgpu/wgsl"
)

type Sampler struct {
	device *Device
	state  gpu.SamplerState
}

func (d *Device) CreateSampler(s gpu.SamplerState) (*Sampler, error) {
	if d.closed {
		return nil, ErrDestroyed
	}
	if s.MinLod < 0 || s.MinLod > s.MaxLod || s.Anisotropy < 1 || s.Anisotropy > 1 && (s.Min != gpu.Linear || s.Mag != gpu.Linear || s.Mip != gpu.LinearMip) {
		return nil, errors.New("invalid sampler LOD range or anisotropy")
	}
	s.Anisotropy = min(s.Anisotropy, 16)
	return &Sampler{device: d, state: s}, nil
}

// BindingLayout uses the same resource kinds as WGSL reflection.
type BindingLayout struct {
	Multisampled                          bool
	Binding                               int
	Visibility                            wgsl.Stage
	Kind                                  string
	MinSize                               int
	Dynamic                               bool
	Dimension, SampleType, Format, Access string
}

type BindGroupLayout struct {
	device    *Device
	entries   map[int]BindingLayout
	dynamic   []int
	automatic bool
	writable  wgsl.Stage
}

type PipelineLayout struct {
	device *Device
	groups []*BindGroupLayout
}

func (d *Device) CreateBindGroupLayout(entries []BindingLayout) (*BindGroupLayout, error) {
	if d.closed {
		return nil, ErrDestroyed
	}
	l := &BindGroupLayout{device: d, entries: make(map[int]BindingLayout)}
	for _, b := range entries {
		if b.Binding < 0 || b.Binding >= 1000 || b.Visibility > 7 {
			return nil, errors.New("invalid binding number or shader visibility")
		}
		if _, ok := l.entries[b.Binding]; ok {
			return nil, errors.New("duplicate bind group layout entry")
		}
		switch b.Kind {
		case "uniform", "storage", "read-only-storage":
			maxSize := MaxStorageBinding
			if b.Kind == "uniform" {
				maxSize = MaxUniformBinding
			}
			if b.MinSize < 0 || b.MinSize > maxSize {
				return nil, errors.New("invalid minimum buffer binding size")
			}
			if b.Dynamic {
				l.dynamic = append(l.dynamic, b.Binding)
			}
		case "texture":
			if b.Dimension == "" {
				b.Dimension = "2d"
			}
			if b.SampleType == "" {
				b.SampleType = "float"
			}
			if b.Multisampled && (b.Dimension != "2d" || b.SampleType == "float") {
				return nil, errors.New("invalid multisampled texture binding")
			}
			switch b.SampleType {
			case "float", "unfilterable-float", "depth", "uint", "sint":
			default:
				return nil, errors.New("invalid texture sample type")
			}
			switch b.Dimension {
			case "1d", "2d", "3d", "2d-array", "cube", "cube-array":
			default:
				return nil, errors.New("invalid texture dimension")
			}
		case "storageTexture":
			if b.Dimension == "" {
				b.Dimension = "2d"
			}
			if b.Access == "" {
				b.Access = "write"
			}
			switch b.Dimension {
			case "1d", "2d", "2d-array", "3d":
			default:
				return nil, errors.New("invalid storage texture dimension")
			}
			if !d.storageFormat(b.Format) || b.Access != "read" && b.Access != "write" && b.Access != "read_write" ||
				b.Access == "read_write" && (b.Format != "r32uint" && b.Format != "r32sint" && b.Format != "r32float") ||
				b.Format == "bgra8unorm" && b.Access != "write" {
				return nil, errors.New("unsupported storage texture format or access mode")
			}
		case "sampler", "comparison", "non-filtering":
		default:
			return nil, fmt.Errorf("unknown binding type %q", b.Kind)
		}
		if b.Kind == "storage" || b.Kind == "storageTexture" && b.Access != "read" {
			if b.Visibility&wgsl.Vertex != 0 {
				return nil, errors.New("writable storage binding visible to vertex stage")
			}
			l.writable |= b.Visibility
		}
		l.entries[b.Binding] = b
	}
	slices.Sort(l.dynamic)
	return l, nil
}
func (d *Device) CreatePipelineLayout(groups []*BindGroupLayout) (*PipelineLayout, error) {
	if d.closed {
		return nil, ErrDestroyed
	}
	if len(groups) > MaxGroups {
		return nil, errors.New("too many bind groups")
	}
	dynUniform, dynStorage := 0, 0
	for _, g := range groups {
		if g == nil {
			continue
		}
		if g.device != d || g.automatic {
			return nil, errors.New("incompatible bind group layout")
		}
		for _, k := range g.dynamic {
			if g.entries[k].Kind == "uniform" {
				dynUniform++
			} else {
				dynStorage++
			}
		}
	}
	if dynUniform > 8 || dynStorage > 4 {
		return nil, errors.New("too many dynamic buffer bindings")
	}
	for _, s := range []wgsl.Stage{wgsl.Vertex, wgsl.Fragment, wgsl.Compute} {
		var uniforms, storage, tex, img, samplers int
		for _, g := range groups {
			if g == nil {
				continue
			}
			for _, b := range g.entries {
				if b.Visibility&s == 0 {
					continue
				}
				switch b.Kind {
				case "uniform":
					uniforms++
				case "storage", "read-only-storage":
					storage++
				case "texture":
					tex++
				case "storageTexture":
					img++
				default:
					samplers++
				}
			}
		}
		if uniforms > 12 || storage > 8 || tex > 16 || img > 4 || samplers > 16 {
			return nil, errors.New("too many bindings in shader stage")
		}
	}
	return &PipelineLayout{device: d, groups: slices.Clone(groups)}, nil
}

type Binding struct {
	Binding int
	BufferBinding
	View    *TextureView
	Sampler *Sampler
}

type BindGroup struct {
	device  *Device
	layout  *BindGroupLayout
	entries map[int]Binding
}

func (d *Device) CreateBindGroup(l *BindGroupLayout, entries []Binding) (*BindGroup, error) {
	if d.closed {
		return nil, ErrDestroyed
	}
	if l == nil || l.device != d || len(entries) != len(l.entries) {
		return nil, errors.New("invalid layout or binding count")
	}
	g := &BindGroup{device: d, layout: l, entries: make(map[int]Binding, len(entries))}
	for _, b := range entries {
		k := b.Binding
		layout, ok := l.entries[k]
		if _, dup := g.entries[k]; !ok || dup {
			return nil, errors.New("missing or duplicate binding")
		}
		switch layout.Kind {
		case "uniform", "storage", "read-only-storage":
			usage, limit := Storage, MaxStorageBinding
			if layout.Kind == "uniform" {
				usage, limit = Uniform, MaxUniformBinding
			}
			if err := b.BufferBinding.check(d, usage); err != nil {
				return nil, err
			}
			if b.Size < max(1, layout.MinSize) || b.Size > limit || b.Offset%BufferAlignment != 0 || usage == Storage && b.Size%4 != 0 {
				return nil, errors.New("invalid buffer binding offset or size")
			}
		case "texture", "storageTexture":
			v := b.View
			usage := TextureBinding
			if layout.Kind == "storageTexture" {
				usage = StorageBinding
			}
			if v == nil || v.Usage&usage == 0 || v.Dimension != layout.Dimension || (v.Texture.SampleCount > 1) != layout.Multisampled {
				return nil, errors.New("incompatible texture view")
			}
			if err := v.Texture.check(d, usage); err != nil {
				return nil, err
			}
			if usage == StorageBinding {
				if v.Format != layout.Format || v.MipLevelCount != 1 {
					return nil, errors.New("incompatible storage texture")
				}
			} else {
				f := formats[v.Format]
				if info := f.Info(); info.Stencil && info.Depth {
					return nil, errors.New("sampled views must select a single aspect")
				}
				t := d.sampleType(f)
				if t != layout.SampleType && !(layout.SampleType == "unfilterable-float" && (t == "float" || t == "depth")) {
					return nil, errors.New("incompatible texture sample type")
				}
			}
		default:
			if b.Sampler == nil || b.Sampler.device != d || b.Sampler.state.Compare != (layout.Kind == "comparison") {
				return nil, errors.New("incompatible sampler binding")
			}
			s := b.Sampler.state
			if layout.Kind == "non-filtering" && (s.Min == gpu.Linear || s.Mag == gpu.Linear || s.Mip == gpu.LinearMip) {
				return nil, errors.New("expected non-filtering sampler")
			}
		}
		g.entries[k] = b
	}
	return g, nil
}

// Groups from automatic layouts are exclusive to their pipeline. Explicit
// layouts are interchangeable if every descriptor in them is identical.
func (l *BindGroupLayout) compatible(r *BindGroupLayout) bool {
	return l == r || !l.automatic && !r.automatic && maps.Equal(l.entries, r.entries)
}

type boundGroup struct {
	group   *BindGroup
	entries map[int]Binding
}

func (d *Device) bindGroup(g *BindGroup, offsets []int) (boundGroup, error) {
	if g == nil && len(offsets) == 0 {
		return boundGroup{}, nil
	}
	if g == nil || g.device != d || len(offsets) != len(g.layout.dynamic) {
		return boundGroup{}, errors.New("invalid bind group or dynamic offset count")
	}
	result := boundGroup{g, g.entries}
	if len(offsets) == 0 {
		return result, nil
	}
	result.entries = maps.Clone(g.entries)
	for i, k := range g.layout.dynamic {
		b := g.entries[k]
		o := offsets[i]
		if o < 0 || o%BufferAlignment != 0 || o > b.Buffer.Size-b.Offset-b.Size {
			return boundGroup{}, errors.New("unaligned or out-of-bounds dynamic buffer offset")
		}
		b.Offset += o
		result.entries[k] = b
	}
	return result, nil
}

func resourceLayout(s wgsl.Stage, r *wgsl.Resource) BindingLayout {
	b := BindingLayout{Multisampled: r.Multisampled, Binding: r.Binding, Kind: r.Kind, Visibility: s, Dimension: r.Dimension, SampleType: r.SampleType, Format: r.Format, Access: r.Access}
	if r.Block != nil {
		b.MinSize = r.Block.Size
	}
	return b
}

func (b BindingLayout) matches(r BindingLayout) bool {
	kind := b.Kind == r.Kind || b.Kind == "non-filtering" && r.Kind == "sampler"
	return kind && b.Multisampled == r.Multisampled && b.Visibility&r.Visibility == r.Visibility &&
		(b.MinSize == 0 || b.MinSize >= r.MinSize) && b.Dimension == r.Dimension &&
		(b.Kind != "texture" || b.SampleType == r.SampleType || (b.SampleType == "unfilterable-float" || b.SampleType == "depth") && r.SampleType == "float") &&
		b.Format == r.Format && b.Access == r.Access
}

// Merge only the bindings reachable from the selected entry points.
func (d *Device) pipelineLayout(layout *PipelineLayout, stages []*wgsl.Entry) (*PipelineLayout, error) {
	if layout != nil && layout.device != d {
		return nil, errors.New("pipeline layout belongs to another device")
	}
	groups := make([]map[int]BindingLayout, 0, MaxGroups)
	for _, entry := range stages {
		if entry.Stage != wgsl.Compute && len(entry.Shader.Blocks) > 12 {
			return nil, errors.New("render stage exceeds buffer binding limit")
		}
		for _, r := range entry.Resources {
			need := resourceLayout(entry.Stage, r)
			if layout != nil {
				if r.Group >= len(layout.groups) || layout.groups[r.Group] == nil || !layout.groups[r.Group].entries[r.Binding].matches(need) {
					return nil, fmt.Errorf("incompatible layout at group %d binding %d", r.Group, r.Binding)
				}
				continue
			}
			// textureLoad and queries work on unfilterable float formats.
			// The same binding can also be sampled in another stage.
			if need.SampleType == "float" && !slices.ContainsFunc(entry.Textures, func(pair *wgsl.TexturePair) bool {
				return pair.Texture == r && pair.Sampler != nil
			}) {
				need.SampleType = "unfilterable-float"
			}
			for len(groups) <= r.Group {
				groups = append(groups, map[int]BindingLayout{})
			}
			group := groups[r.Group]
			if old, ok := group[r.Binding]; ok {
				need.Visibility |= old.Visibility
				need.MinSize = max(need.MinSize, old.MinSize)
				if need.SampleType == "float" && old.SampleType == "unfilterable-float" || old.SampleType == "float" && need.SampleType == "unfilterable-float" {
					need.SampleType, old.SampleType = "float", "float"
				}
				if need.SampleType != old.SampleType || !need.matches(old) {
					return nil, errors.New("incompatible shader bindings across stages")
				}
			}
			group[r.Binding] = need
		}
	}
	binding := func(r *wgsl.Resource) BindingLayout {
		if layout != nil {
			return layout.groups[r.Group].entries[r.Binding]
		}
		return groups[r.Group][r.Binding]
	}
	for _, entry := range stages {
		for _, pair := range entry.Textures {
			if pair.Sampler != nil && binding(pair.Sampler).Kind == "sampler" && binding(pair.Texture).SampleType != "float" {
				return nil, errors.New("a filtering sampler requires a filterable float texture")
			}
		}
	}
	if layout != nil {
		return layout, nil
	}
	var list []*BindGroupLayout
	for _, entries := range groups {
		g, err := d.CreateBindGroupLayout(slices.Collect(maps.Values(entries)))
		if err != nil {
			return nil, err
		}
		list = append(list, g)
	}
	l, err := d.CreatePipelineLayout(list)
	if err != nil {
		return nil, err
	}
	for _, g := range list {
		g.automatic = true
	}
	return l, nil
}
