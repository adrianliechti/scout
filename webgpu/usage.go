package webgpu

import "github.com/adrianliechti/scout/webgpu/wgsl"

// A render pass (including every state-setting command and bundle) is
// one usage scope. Each compute dispatch has its own scope. Read-only
// usages may be combined, but a writable storage resource can only be
// used as writable storage in the same scope.
type usageScope struct {
	writes  bool
	buffers map[*Buffer]bool
	views   map[*TextureView]bool
}

func (v *TextureView) overlaps(w *TextureView) bool {
	return v.Texture == w.Texture &&
		(v.Aspect == w.Aspect || v.Aspect == "all" || w.Aspect == "all") &&
		v.BaseMipLevel < w.BaseMipLevel+w.MipLevelCount && w.BaseMipLevel < v.BaseMipLevel+v.MipLevelCount &&
		v.BaseArrayLayer < w.BaseArrayLayer+w.ArrayLayerCount && w.BaseArrayLayer < v.BaseArrayLayer+v.ArrayLayerCount
}

func (p *Pass) useBuffer(b *Buffer, usage int, storage bool) bool {
	if !p.e.buffer(b, usage) {
		return false
	}
	if p.scope.buffers == nil {
		p.scope.buffers = make(map[*Buffer]bool)
	}
	if old, ok := p.scope.buffers[b]; ok && old != storage {
		p.e.fail("buffer used as both writable storage and input")
		return false
	}
	p.scope.writes = p.scope.writes || storage
	p.scope.buffers[b] = storage
	return true
}

func (p *Pass) useView(v *TextureView, storage bool) bool {
	if !p.e.texture(v.Texture, 0, storage) {
		return false
	}
	if p.scope.views == nil {
		p.scope.views = make(map[*TextureView]bool)
	}
	if old, ok := p.scope.views[v]; ok && old == storage {
		return true
	}
	for w, write := range p.scope.views {
		if write != storage && v.overlaps(w) {
			p.e.fail("texture used as both writable storage and input")
			return false
		}
	}
	if !p.sample(v) {
		return false
	}
	p.scope.writes = p.scope.writes || storage
	p.scope.views[v] = storage
	return true
}

func (p *Pass) useGroup(g boundGroup) bool {
	for i, b := range g.entries {
		entry := g.group.layout.entries[i]
		if b.Buffer != nil && !p.useBuffer(b.Buffer, 0, entry.Kind == "storage") {
			return false
		}
		if b.View != nil && !p.useView(b.View, entry.Kind == "storageTexture" && entry.Access != "read") {
			return false
		}
	}
	return true
}

// Writable storage bindings that share a resource must be disjoint
// within a single shader stage. Use offsets after applying dynamic offsets.
func (p *Pass) disjoint(l *PipelineLayout, stage wgsl.Stage) bool {
	var buffers [8]BufferBinding
	var views [4]*TextureView
	nb, nv := 0, 0
	for i, g := range l.groups {
		if g == nil || g.writable&stage == 0 {
			continue
		}
		for key, e := range g.entries {
			if e.Visibility&stage == 0 {
				continue
			}
			switch e.Kind {
			case "storage":
				b := p.groups[i].entries[key].BufferBinding
				for _, other := range buffers[:nb] {
					if b.Buffer == other.Buffer && b.Offset < other.Offset+other.Size && other.Offset < b.Offset+b.Size {
						p.e.fail("overlapping writable buffer bindings")
						return false
					}
				}
				buffers[nb] = b
				nb++
			case "storageTexture":
				if e.Access == "read" {
					continue
				}
				v := p.groups[i].entries[key].View
				for _, other := range views[:nv] {
					if v.overlaps(other) {
						p.e.fail("overlapping writable texture bindings")
						return false
					}
				}
				views[nv] = v
				nv++
			}
		}
	}
	return true
}
