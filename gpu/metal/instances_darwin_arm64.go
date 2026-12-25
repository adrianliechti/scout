package metal

import (
	"slices"

	"github.com/adrianliechti/scout/gpu"
)

// A common WebGL 1 loop draws the same mesh once per object, changing
// only uniforms. Submit consecutive such draws as one Metal instanced draw.
// Both shaders read a separate row of words per instance. The shader-visible
// gl_InstanceID and the index used for attributes with a divisor stay zero.
type drawGroup struct {
	n        int
	call     gpu.Draw
	target   gpu.Target
	colors   [8]gpu.Surface
	blend    [8]gpu.BlendState
	attrs    [16]gpu.Attrib
	blocks   [24]gpu.BufferRange
	textures [32]gpu.TextureUse
	words    []uint32
}

// Snapshot the caller's scratch slices. Objects themselves cannot change
// before drainDraws: mutations and explicit releases drain first.
func (g *drawGroup) start(c *gpu.Draw) {
	g.call = *c
	g.target = *c.Target
	g.target.Colors = append(g.colors[:0], c.Target.Colors...)
	g.call.Target = &g.target
	g.call.Blend = append(g.blend[:0], c.Blend...)
	g.call.Attribs = append(g.attrs[:0], c.Attribs...)
	g.call.Blocks = append(g.blocks[:0], c.Blocks...)
	g.call.Textures = append(g.textures[:0], c.Textures...)
	g.call.Uniforms = nil
	g.words = append(g.words[:0], c.Uniforms...)
	g.n = 1
}

func (g *drawGroup) same(c *gpu.Draw) bool {
	a := &g.call
	if c.Serial != 0 && c.Serial == a.Serial {
		return true
	}
	t, u := &g.target, c.Target
	if a.Program != c.Program {
		return false
	}
	for _, loc := range c.Program.(*program).locations {
		if a.Attribs[loc] != c.Attribs[loc] {
			return false
		}
	}
	return a.Mode == c.Mode && a.First == c.First && a.Count == c.Count &&
		a.Index == c.Index && a.IndexType == c.IndexType && a.Restart == c.Restart && a.FirstProvoking == c.FirstProvoking && a.MaskOut == c.MaskOut &&
		a.Viewport == c.Viewport && a.Scissor == c.Scissor && a.DepthRange == c.DepthRange &&
		a.Cull == c.Cull && a.FrontCW == c.FrontCW && a.LineWidth == c.LineWidth && a.PolygonOffset == c.PolygonOffset &&
		a.DepthTest == c.DepthTest && a.DepthFunc == c.DepthFunc && a.DepthWrite == c.DepthWrite &&
		a.Stencil == c.Stencil && a.Front == c.Front && a.Back == c.Back && a.BlendColor == c.BlendColor &&
		a.AlphaToCoverage == c.AlphaToCoverage && a.SampleCoverage == c.SampleCoverage &&
		a.CoverageValue == c.CoverageValue && a.CoverageInvert == c.CoverageInvert &&
		t.W == u.W && t.H == u.H && t.Depth == u.Depth && t.Stencil == u.Stencil &&
		slices.Equal(t.Colors, u.Colors) && slices.Equal(a.Blend, c.Blend) &&
		slices.Equal(a.Textures, c.Textures) && slices.Equal(a.Blocks, c.Blocks)
}

func (d *driver) Draw(c *gpu.Draw) {
	if c.Count <= 0 || c.Instances <= 0 || c.Discard && c.Feedback == nil {
		return
	}
	// Queries have one result per WebGL draw. Transform feedback and
	// expanded lines already assign their own meaning to instance IDs.
	if c.Instances != 1 || c.Feedback != nil || c.Samples != nil || c.Mode < gpu.Triangles || len(c.Uniforms) == 0 {
		d.drainDraws()
		d.encode(c, 0, nil, 0)
		return
	}
	g := &d.group
	// Bound both transient storage and time spent on a single GPU draw.
	if g.n > 0 && g.n*len(c.Uniforms) == len(g.words) &&
		len(g.words)+len(c.Uniforms) <= 1<<18 && (g.n+1)*c.Count <= 1<<22 && g.same(c) {
		g.words = append(g.words, c.Uniforms...)
		g.n++
		g.call.Serial = c.Serial
		return
	}
	d.drainDraws()
	g.start(c)
}

func (d *driver) drainDraws() {
	g := &d.group
	if g.n == 0 {
		return
	}
	var stride uint32
	if g.n > 1 {
		stride = uint32(len(g.words) / g.n)
	}
	g.call.Instances, g.call.Uniforms = g.n, g.words
	g.n = 0
	d.encode(&g.call, stride, nil, 0)
	clear(g.call.Attribs)
	clear(g.call.Blocks)
	clear(g.call.Textures)
	clear(g.target.Colors)
	g.target = gpu.Target{}
	g.call = gpu.Draw{}
}
