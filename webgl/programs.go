package webgl

import (
	"math"
	"strconv"
	"strings"

	"github.com/adrianliechti/scout/webgl/gl"
	"github.com/adrianliechti/scout/webgl/glsl"
)

// ShaderObject is a WebGLShader.
type ShaderObject struct {
	Object
	kind       uint32
	source     string
	translated string       // the source it was compiled from
	compiled   *glsl.Shader // nil: not, or it failed
	log        string
	uses       int // programs it is attached to
}

// ProgramObject is a WebGLProgram.
type ProgramObject struct {
	Object
	vertex, fragment *ShaderObject
	attribs          map[string]int
	feedback         []string
	separate         bool
	log              string
	validated        bool
	tried            bool

	// of the last link that worked
	linked   *glsl.Program
	ok       bool // the last link worked
	drv      Program
	links    int
	values   []uint32
	bindings []uint32 // of the blocks
	dirty    bool     // samplers changed: see units
	conflict bool     // two kinds of samplers read one unit
	byName   map[string]int
	outputs  [maxDrawBuffers]glsl.Basic
	current  int // the contexts it is current in
}

// UniformLocation is a WebGLUniformLocation.
type UniformLocation struct {
	p       *ProgramObject
	link    int
	index   int // of the active uniform
	element int
	JS      any
}

func (c *Context) CreateShader(kind uint32) *ShaderObject {
	if c.lost {
		return nil
	}
	if kind != gl.VERTEX_SHADER && kind != gl.FRAGMENT_SHADER {
		c.badEnum("createShader", "shader type")
		return nil
	}
	return &ShaderObject{Object: Object{ctx: c}, kind: kind}
}

func (c *Context) CreateProgram() *ProgramObject { return &ProgramObject{Object: Object{ctx: c}} }

func (c *Context) IsShader(s *ShaderObject) bool {
	return !c.lost && s != nil && s.ctx == c && (!s.deleted || s.uses > 0)
}

func (c *Context) IsProgram(p *ProgramObject) bool {
	return !c.lost && p != nil && p.ctx == c && (!p.deleted || c.program == p)
}

// DeleteShader and DeleteProgram delete what is in use later.
func (c *Context) DeleteShader(s *ShaderObject) {
	if c.deletable("deleteShader", s, s == nil) {
		s.deleted = true
	}
}

func (c *Context) DeleteProgram(p *ProgramObject) {
	if c.deletable("deleteProgram", p, p == nil) {
		p.deleted = true
		if c.program != p {
			p.free()
		}
	}
}

func (p *ProgramObject) free() {
	for _, s := range []**ShaderObject{&p.vertex, &p.fragment} {
		if *s != nil {
			(*s).uses--
			*s = nil
		}
	}
	if p.drv != nil {
		p.drv.Free()
		p.drv = nil
	}
}

// alive is own for programs and shaders, which live on after their
// deletion while something uses them.
func (c *Context) alive(fn string, o *Object, isNil, used bool) bool {
	switch {
	case isNil:
		c.fail(gl.INVALID_VALUE, fn, "no object")
	case o.ctx != c:
		c.fail(gl.INVALID_OPERATION, fn, "object does not belong to this context")
	case o.deleted && !used:
		c.fail(gl.INVALID_VALUE, fn, "attempt to use a deleted object")
	default:
		return !c.lost
	}
	return false
}

func (c *Context) shader(fn string, s *ShaderObject) bool {
	if s == nil {
		return !c.lost && c.alive(fn, nil, true, false)
	}
	return !c.lost && c.alive(fn, &s.Object, false, s.uses > 0)
}

func (c *Context) prog(fn string, p *ProgramObject) bool {
	if p == nil {
		return !c.lost && c.alive(fn, nil, true, false)
	}
	return !c.lost && c.alive(fn, &p.Object, false, c.program == p)
}

func (c *Context) ShaderSource(s *ShaderObject, src string) {
	if c.shader("shaderSource", s) {
		s.source = src
	}
}

func (c *Context) CompileShader(s *ShaderObject) {
	if !c.shader("compileShader", s) {
		return
	}
	ext := map[string]bool{}
	for _, e := range extensions {
		if e.shader != "" && !c.V2 && c.exts[e.name] {
			ext[e.shader] = true
		}
	}
	lim := c.limits
	if !c.V2 && !c.exts["WEBGL_draw_buffers"] {
		lim.DrawBuffers = 1
	}
	s.translated = s.source
	sh, err := glsl.Compile(s.source, glsl.Options{Fragment: s.kind == gl.FRAGMENT_SHADER, WebGL2: c.V2, Extensions: ext, Limits: lim})
	s.compiled, s.log = sh, ""
	if err != nil {
		s.compiled, s.log = nil, err.Error()
	}
}

func (c *Context) GetShaderSource(s *ShaderObject) any {
	if c.shader("getShaderSource", s) {
		return s.source
	}
	return nil
}

// GetTranslatedShaderSource is WEBGL_debug_shaders'.
func (c *Context) GetTranslatedShaderSource(s *ShaderObject) string {
	if c.shader("getTranslatedShaderSource", s) && s.compiled != nil {
		return s.translated
	}
	return ""
}

func (c *Context) GetShaderInfoLog(s *ShaderObject) any {
	if c.shader("getShaderInfoLog", s) {
		return s.log
	}
	return nil
}

func (c *Context) GetShaderParameter(s *ShaderObject, p uint32) any {
	const fn = "getShaderParameter"
	if !c.shader(fn, s) {
		if c.lost && p == gl.COMPLETION_STATUS_KHR {
			return true
		}
		return nil
	}
	switch p {
	case gl.DELETE_STATUS:
		return s.deleted
	case gl.COMPILE_STATUS:
		return s.compiled != nil
	case gl.SHADER_TYPE:
		return int64(s.kind)
	case gl.COMPLETION_STATUS_KHR:
		if c.exts["KHR_parallel_shader_compile"] {
			return true
		}
	}
	c.badEnum(fn, "parameter name")
	return nil
}

func (c *Context) AttachShader(p *ProgramObject, s *ShaderObject) {
	const fn = "attachShader"
	if !c.prog(fn, p) || !c.shader(fn, s) {
		return
	}
	to := &p.vertex
	if s.kind == gl.FRAGMENT_SHADER {
		to = &p.fragment
	}
	if *to != nil {
		c.fail(gl.INVALID_OPERATION, fn, "shader attachment already has shader")
		return
	}
	*to = s
	s.uses++
}

func (c *Context) DetachShader(p *ProgramObject, s *ShaderObject) {
	const fn = "detachShader"
	if !c.prog(fn, p) || !c.shader(fn, s) {
		return
	}
	for _, to := range []**ShaderObject{&p.vertex, &p.fragment} {
		if *to == s {
			*to = nil
			s.uses--
			return
		}
	}
	c.fail(gl.INVALID_OPERATION, fn, "shader not attached")
}

func (c *Context) GetAttachedShaders(p *ProgramObject) (l []*ShaderObject, ok bool) {
	if !c.prog("getAttachedShaders", p) {
		return nil, false
	}
	for _, s := range []*ShaderObject{p.vertex, p.fragment} {
		if s != nil {
			l = append(l, s)
		}
	}
	return l, true
}

// badName checks the names of attributes and uniforms.
func (c *Context) badName(fn, name string) bool {
	most := 256
	if c.V2 {
		most = 1024
	}
	if len(name) > most {
		c.fail(gl.INVALID_VALUE, fn, "name too long")
		return true
	}
	for i := range len(name) {
		if b := name[i]; b >= 127 || b < 32 && (b < 9 || b > 13) || b == '"' || b == '$' || b == '\'' || b == '@' || b == '\\' || b == '`' {
			c.fail(gl.INVALID_VALUE, fn, "string not ASCII")
			return true
		}
	}
	return false
}

func reserved(name string) bool {
	return strings.HasPrefix(name, "gl_") || strings.HasPrefix(name, "webgl_") || strings.HasPrefix(name, "_webgl_")
}

func (c *Context) BindAttribLocation(p *ProgramObject, i uint32, name string) {
	const fn = "bindAttribLocation"
	if !c.prog(fn, p) || c.badName(fn, name) {
		return
	}
	switch {
	case reserved(name):
		c.fail(gl.INVALID_OPERATION, fn, "reserved prefix")
	case i >= uint32(c.limits.VertexAttribs):
		c.fail(gl.INVALID_VALUE, fn, "index out of range")
	default:
		if p.attribs == nil {
			p.attribs = map[string]int{}
		}
		p.attribs[name] = int(i)
	}
}

func (c *Context) TransformFeedbackVaryings(p *ProgramObject, names []string, mode uint32) {
	const fn = "transformFeedbackVaryings"
	if !c.prog(fn, p) {
		return
	}
	switch {
	case mode != gl.INTERLEAVED_ATTRIBS && mode != gl.SEPARATE_ATTRIBS:
		c.badEnum(fn, "buffer mode")
	case mode == gl.SEPARATE_ATTRIBS && len(names) > 4:
		c.fail(gl.INVALID_VALUE, fn, "too many varyings")
	default:
		p.feedback, p.separate = names, mode == gl.SEPARATE_ATTRIBS
	}
}

func (c *Context) LinkProgram(p *ProgramObject) {
	const fn = "linkProgram"
	if !c.prog(fn, p) {
		return
	}
	if c.feedback.active && c.feedback.program == p {
		c.fail(gl.INVALID_OPERATION, fn, "program being used by one or more active transform feedback objects")
		return
	}
	p.ok, p.log, p.tried = false, "", true
	p.links++
	switch {
	case p.vertex == nil || p.vertex.compiled == nil:
		p.log = "No compiled vertex shader when at least one graphics shader is attached."
		if p.vertex != nil {
			p.log = "Attached vertex shader is not compiled."
		} else if p.fragment == nil {
			p.log = "No compiled shaders."
		}
		return
	case p.fragment == nil || p.fragment.compiled == nil:
		p.log = "No compiled fragment shader when at least one graphics shader is attached."
		if p.fragment != nil {
			p.log = "Attached fragment shader is not compiled."
		}
		return
	}
	l, err := glsl.Link(p.vertex.compiled, p.fragment.compiled, glsl.LinkOptions{Limits: c.limits, Attribs: p.attribs, Feedback: p.feedback, Separate: p.separate, WebGL2: c.V2})
	if err != nil {
		p.log = err.Error()
		return
	}
	d, err := c.drv.NewProgram(l)
	if err != nil {
		p.log = err.Error()
		return
	}
	if p.drv != nil {
		p.drv.Free()
	}
	p.linked, p.drv, p.ok = l, d, true
	p.values = make([]uint32, l.Words)
	p.bindings = make([]uint32, len(l.Blocks))
	p.dirty = true
	p.byName = map[string]int{}
	for i, u := range l.Uniforms {
		if u.Block < 0 {
			p.byName[strings.TrimSuffix(u.Name, "[0]")] = i
		}
	}
	p.outputs = [maxDrawBuffers]glsl.Basic{}
	for _, v := range l.Fragment.Globals {
		if v.Storage != glsl.Output || !v.Written {
			continue
		}
		t, n := v.Type, 1
		if t.Basic == glsl.Array {
			t, n = t.Elem, t.Len
		}
		for i := range n {
			if at := max(v.Location, 0) + i; at < maxDrawBuffers {
				p.outputs[at] = t.Basic
			}
		}
	}
	for _, n := range []string{"gl_FragColor", "gl_FragData"} {
		switch v := l.Fragment.Special(n); {
		case v == nil:
		case c.V2: // (the first only, there)
			if v.Written {
				p.outputs[0] = glsl.Float
			}
		default:
			for i := range p.outputs {
				p.outputs[i] = glsl.Float
			}
		}
	}
}

func (c *Context) ValidateProgram(p *ProgramObject) {
	if c.prog("validateProgram", p) {
		p.validated = p.ok
	}
}

func (c *Context) UseProgram(p *ProgramObject) {
	const fn = "useProgram"
	if c.lost || p != nil && !c.prog(fn, p) {
		return
	}
	if c.feedback.active && !c.feedback.paused {
		c.fail(gl.INVALID_OPERATION, fn, "transform feedback is active and not paused")
		return
	}
	if p != nil && !p.ok {
		c.fail(gl.INVALID_OPERATION, fn, "program not valid")
		return
	}
	old := c.program
	c.program = p
	if old != nil && old != p && old.deleted {
		old.free()
	}
}

func (c *Context) GetProgramInfoLog(p *ProgramObject) any {
	if c.prog("getProgramInfoLog", p) {
		return p.log
	}
	return nil
}

func (c *Context) GetProgramParameter(p *ProgramObject, k uint32) any {
	const fn = "getProgramParameter"
	if !c.prog(fn, p) {
		if c.lost && k == gl.COMPLETION_STATUS_KHR {
			return true
		}
		return nil
	}
	l := p.linked
	if !p.ok {
		l = &glsl.Program{}
	}
	switch k {
	case gl.DELETE_STATUS:
		return p.deleted
	case gl.LINK_STATUS:
		return p.ok
	case gl.VALIDATE_STATUS:
		return p.validated
	case gl.ATTACHED_SHADERS:
		n, _ := c.GetAttachedShaders(p)
		return int64(len(n))
	case gl.ACTIVE_ATTRIBUTES:
		return int64(len(l.Attribs))
	case gl.ACTIVE_UNIFORMS:
		return int64(len(l.Uniforms))
	case gl.COMPLETION_STATUS_KHR:
		if c.exts["KHR_parallel_shader_compile"] {
			return true
		}
	case gl.TRANSFORM_FEEDBACK_BUFFER_MODE:
		if c.V2 {
			if p.separate {
				return int64(gl.SEPARATE_ATTRIBS)
			}
			return int64(gl.INTERLEAVED_ATTRIBS)
		}
	case gl.TRANSFORM_FEEDBACK_VARYINGS:
		if c.V2 {
			return int64(len(l.Feedback))
		}
	case gl.ACTIVE_UNIFORM_BLOCKS:
		if c.V2 {
			return int64(len(l.Blocks))
		}
	}
	c.badEnum(fn, "parameter name")
	return nil
}

// ActiveInfo is a WebGLActiveInfo.
type ActiveInfo struct {
	Name string
	Type uint32
	Size int
}

var typeNumbers = map[string]uint32{
	"float": gl.FLOAT, "vec2": gl.FLOAT_VEC2, "vec3": gl.FLOAT_VEC3, "vec4": gl.FLOAT_VEC4, "int": gl.INT, "ivec2": gl.INT_VEC2, "ivec3": gl.INT_VEC3, "ivec4": gl.INT_VEC4,
	"uint": gl.UNSIGNED_INT, "uvec2": gl.UNSIGNED_INT_VEC2, "uvec3": gl.UNSIGNED_INT_VEC3, "uvec4": gl.UNSIGNED_INT_VEC4,
	"bool": gl.BOOL, "bvec2": gl.BOOL_VEC2, "bvec3": gl.BOOL_VEC3, "bvec4": gl.BOOL_VEC4, "mat2": gl.FLOAT_MAT2, "mat3": gl.FLOAT_MAT3, "mat4": gl.FLOAT_MAT4,
	"mat2x3": gl.FLOAT_MAT2x3, "mat2x4": gl.FLOAT_MAT2x4, "mat3x2": gl.FLOAT_MAT3x2, "mat3x4": gl.FLOAT_MAT3x4, "mat4x2": gl.FLOAT_MAT4x2, "mat4x3": gl.FLOAT_MAT4x3,
	"sampler2D": gl.SAMPLER_2D, "samplerCube": gl.SAMPLER_CUBE, "sampler3D": gl.SAMPLER_3D, "sampler2DArray": gl.SAMPLER_2D_ARRAY,
	"sampler2DShadow": gl.SAMPLER_2D_SHADOW, "samplerCubeShadow": gl.SAMPLER_CUBE_SHADOW, "sampler2DArrayShadow": gl.SAMPLER_2D_ARRAY_SHADOW,
	"isampler2D": gl.INT_SAMPLER_2D, "isampler3D": gl.INT_SAMPLER_3D, "isamplerCube": gl.INT_SAMPLER_CUBE, "isampler2DArray": gl.INT_SAMPLER_2D_ARRAY,
	"usampler2D": gl.UNSIGNED_INT_SAMPLER_2D, "usampler3D": gl.UNSIGNED_INT_SAMPLER_3D, "usamplerCube": gl.UNSIGNED_INT_SAMPLER_CUBE, "usampler2DArray": gl.UNSIGNED_INT_SAMPLER_2D_ARRAY,
}

func info(a *glsl.Active) *ActiveInfo {
	return &ActiveInfo{a.Name, typeNumbers[a.Type.String()], a.Size}
}

func (c *Context) GetActive(fn string, p *ProgramObject, i uint32, uniforms bool) *ActiveInfo {
	if !c.prog(fn, p) {
		return nil
	}
	var l []glsl.Active
	if p.ok {
		if l = p.linked.Attribs; uniforms {
			l = p.linked.Uniforms
		}
	}
	if i >= uint32(len(l)) {
		c.fail(gl.INVALID_VALUE, fn, "index out of range")
		return nil
	}
	return info(&l[i])
}

func (c *Context) GetTransformFeedbackVarying(p *ProgramObject, i uint32) *ActiveInfo {
	const fn = "getTransformFeedbackVarying"
	if !c.linkedProg(fn, p) {
		return nil
	}
	if i >= uint32(len(p.linked.Feedback)) {
		c.fail(gl.INVALID_VALUE, fn, "index out of range")
		return nil
	}
	f := &p.linked.Feedback[i]
	return &ActiveInfo{f.Name, typeNumbers[f.Type.String()], f.Size}
}

func (c *Context) linkedProg(fn string, p *ProgramObject) bool {
	if !c.prog(fn, p) {
		return false
	}
	if !p.ok {
		c.fail(gl.INVALID_OPERATION, fn, "program not linked")
		return false
	}
	return true
}

func (c *Context) GetAttribLocation(p *ProgramObject, name string) int64 {
	const fn = "getAttribLocation"
	if !c.prog(fn, p) || c.badName(fn, name) {
		return -1
	}
	if reserved(name) {
		return -1
	}
	if !c.linkedProg(fn, p) {
		return -1
	}
	for i := range p.linked.Attribs {
		if a := &p.linked.Attribs[i]; a.Name == name {
			return int64(a.Location)
		}
	}
	return -1
}

func (c *Context) GetFragDataLocation(p *ProgramObject, name string) int64 {
	const fn = "getFragDataLocation"
	if !c.linkedProg(fn, p) || c.badName(fn, name) {
		return -1
	}
	name, i := subscript(name)
	for _, v := range p.linked.Fragment.Globals {
		if v.Storage == glsl.Output && v.Name == name {
			if i > 0 && (v.Type.Basic != glsl.Array || i >= v.Type.Len) {
				return -1
			}
			return int64(max(v.Location, 0) + max(i, 0))
		}
	}
	return -1
}

// subscript splits name[i]; i is -1 without one, and -2 if it isn't a
// number.
func subscript(name string) (string, int) {
	if !strings.HasSuffix(name, "]") {
		return name, -1
	}
	at := strings.LastIndexByte(name, '[')
	if at < 0 {
		return name, -1
	}
	n, err := strconv.ParseUint(name[at+1:len(name)-1], 10, 31)
	if err != nil {
		return name, -2
	}
	return name[:at], int(n)
}

func (c *Context) GetUniformLocation(p *ProgramObject, name string) *UniformLocation {
	const fn = "getUniformLocation"
	if !c.prog(fn, p) || c.badName(fn, name) || !c.linkedProg(fn, p) || reserved(name) {
		return nil
	}
	base, n := subscript(name)
	i, ok := p.byName[base]
	if !ok || n == -2 {
		return nil
	}
	if u := &p.linked.Uniforms[i]; n >= u.Size || n >= 0 && !u.Array {
		return nil
	}
	return &UniformLocation{p: p, link: p.links, index: i, element: max(n, 0)}
}

// uniform finds what a location stands for, for the current program.
func (c *Context) uniform(fn string, l *UniformLocation) *glsl.Active {
	if c.lost || l == nil {
		return nil
	}
	if c.program == nil || l.p != c.program || l.link != l.p.links {
		c.fail(gl.INVALID_OPERATION, fn, "location not for current program")
		return nil
	}
	return &l.p.linked.Uniforms[l.index]
}

// Uniform sets a uniform of n components, or an array of them, from values
// of a kind: FLOAT, INT or UNSIGNED_INT. array tells the function took one.
func (c *Context) Uniform(l *UniformLocation, kind uint32, n int, v []uint32, array bool) {
	const fn = "uniform"
	u := c.uniform(fn, l)
	if u == nil {
		return
	}
	if array && (len(v) == 0 || len(v)%n != 0) {
		c.fail(gl.INVALID_VALUE, fn, "invalid size")
		return
	}
	t := u.Type
	ok := t.Cols == 1 && t.Rows == n
	switch t.Basic {
	case glsl.Float:
		ok = ok && kind == gl.FLOAT
	case glsl.Int:
		ok = ok && kind == gl.INT
	case glsl.Uint:
		ok = ok && kind == gl.UNSIGNED_INT
	case glsl.Sampler:
		ok = n == 1 && kind == gl.INT
	}
	if !ok {
		c.fail(gl.INVALID_OPERATION, fn, "the uniform's type does not match the function")
		return
	}
	if len(v) > n && !u.Array {
		c.fail(gl.INVALID_OPERATION, fn, "count > 1 for a uniform that isn't an array")
		return
	}
	p := l.p
	if t.Basic == glsl.Sampler {
		for _, x := range v {
			if x >= uint32(len(c.units)) {
				c.fail(gl.INVALID_VALUE, fn, "sampler value out of range")
				return
			}
		}
		p.dirty = true
	}
	to := p.values[u.Word+l.element*n : u.Word+u.Size*n]
	v = v[:min(len(v), len(to))]
	if t.Basic == glsl.Bool {
		for i, x := range v {
			if kind == gl.FLOAT {
				x &^= 1 << 31
			}
			to[i] = 0
			if x != 0 {
				to[i] = 1
			}
		}
		return
	}
	copy(to, v)
}

// SetFloats is Uniform and UniformMatrix for the usual case: floats, vectors
// or matrices of them, in columns, for a uniform of that type. It reports
// whether it is that. If not, nothing has changed.
func (c *Context) SetFloats(l *UniformLocation, cols, rows int, v []uint32) bool {
	if c.lost || l == nil || c.program == nil || l.p != c.program || l.link != l.p.links {
		return false
	}
	u := &l.p.linked.Uniforms[l.index]
	n := cols * rows
	if t := u.Type; t.Basic != glsl.Float || t.Cols != cols || t.Rows != rows {
		return false
	}
	if len(v) != n && (!u.Array || len(v) == 0 || len(v)%n != 0) {
		return false
	}
	copy(l.p.values[u.Word+l.element*n:u.Word+u.Size*n], v)
	return true
}

// UniformMatrix sets a uniform matrix, or an array of them.
func (c *Context) UniformMatrix(l *UniformLocation, cols, rows int, transpose bool, v []uint32) {
	const fn = "uniformMatrix"
	u := c.uniform(fn, l)
	if u == nil {
		return
	}
	n := cols * rows
	switch {
	case transpose && !c.V2:
		c.fail(gl.INVALID_VALUE, fn, "transpose not FALSE")
	case len(v) == 0 || len(v)%n != 0:
		c.fail(gl.INVALID_VALUE, fn, "invalid size")
	case u.Type.Basic != glsl.Float || u.Type.Cols != cols || u.Type.Rows != rows:
		c.fail(gl.INVALID_OPERATION, fn, "the uniform's type does not match the function")
	case len(v) > n && !u.Array:
		c.fail(gl.INVALID_OPERATION, fn, "count > 1 for a uniform that isn't an array")
	default:
		to := l.p.values[u.Word+l.element*n : u.Word+u.Size*n]
		v = v[:min(len(v), len(to))]
		if !transpose {
			copy(to, v)
			return
		}
		for m := 0; m < len(v); m += n {
			for i := range cols {
				for j := range rows {
					to[m+i*rows+j] = v[m+j*cols+i]
				}
			}
		}
	}
}

func (c *Context) GetUniform(p *ProgramObject, l *UniformLocation) any {
	const fn = "getUniform"
	if !c.linkedProg(fn, p) {
		return nil
	}
	if l == nil {
		return nil
	}
	if l.p != p || l.link != p.links {
		c.fail(gl.INVALID_OPERATION, fn, "no uniformlocation or not valid for this program")
		return nil
	}
	u := &p.linked.Uniforms[l.index]
	n := u.Type.Size()
	v := p.values[u.Word+l.element*n:][:n]
	switch u.Type.Basic {
	case glsl.Float:
		if n == 1 {
			return float64(math.Float32frombits(v[0]))
		}
		f := make([]float32, n)
		for i := range f {
			f[i] = math.Float32frombits(v[i])
		}
		return f
	case glsl.Bool:
		if n == 1 {
			return v[0] != 0
		}
		b := make([]bool, n)
		for i := range b {
			b[i] = v[i] != 0
		}
		return b
	case glsl.Uint:
		if n == 1 {
			return int64(v[0])
		}
		return append([]uint32(nil), v...)
	}
	if n == 1 {
		return int64(int32(v[0]))
	}
	s := make([]int32, n)
	for i := range s {
		s[i] = int32(v[i])
	}
	return s
}

// ---- uniform blocks

func (c *Context) GetUniformIndices(p *ProgramObject, names []string) ([]uint32, bool) {
	const fn = "getUniformIndices"
	if !c.prog(fn, p) {
		return nil, false
	}
	out := make([]uint32, len(names))
	for i, n := range names {
		out[i] = gl.INVALID_INDEX
		if !p.ok {
			continue
		}
		for k := range p.linked.Uniforms {
			if u := &p.linked.Uniforms[k]; u.Name == n || u.Array && u.Name == n+"[0]" {
				out[i] = uint32(k)
			}
		}
	}
	return out, true
}

func (c *Context) GetActiveUniforms(p *ProgramObject, list []uint32, k uint32) any {
	const fn = "getActiveUniforms"
	if !c.prog(fn, p) {
		return nil
	}
	n := 0
	if p.ok {
		n = len(p.linked.Uniforms)
	}
	for _, i := range list {
		if i >= uint32(n) {
			c.fail(gl.INVALID_VALUE, fn, "uniform index out of range")
			return nil
		}
	}
	nums := make([]int64, len(list))
	major := make([]bool, len(list))
	for j, i := range list {
		u := &p.linked.Uniforms[i]
		in := u.Block >= 0
		v := int64(-1)
		switch k {
		case gl.UNIFORM_TYPE:
			v = int64(typeNumbers[u.Type.String()])
		case gl.UNIFORM_SIZE:
			v = int64(u.Size)
		case gl.UNIFORM_BLOCK_INDEX:
			v = int64(u.Block)
		case gl.UNIFORM_OFFSET:
			if in {
				v = int64(u.Offset)
			}
		case gl.UNIFORM_ARRAY_STRIDE:
			if in {
				v = int64(u.ArrayStride)
			}
		case gl.UNIFORM_MATRIX_STRIDE:
			if in {
				v = int64(u.MatrixStride)
			}
		case gl.UNIFORM_IS_ROW_MAJOR:
			major[j] = u.RowMajor
		default:
			c.badEnum(fn, "parameter name")
			return nil
		}
		nums[j] = v
	}
	if k == gl.UNIFORM_IS_ROW_MAJOR {
		return major
	}
	return nums
}

func (c *Context) GetUniformBlockIndex(p *ProgramObject, name string) int64 {
	const fn = "getUniformBlockIndex"
	if !c.prog(fn, p) || c.badName(fn, name) {
		return 0
	}
	if p.ok {
		for i := range p.linked.Blocks {
			if b := p.linked.Blocks[i].Name; b == name || b == name+"[0]" {
				return int64(i)
			}
		}
	}
	return gl.INVALID_INDEX
}

func (c *Context) block(fn string, p *ProgramObject, i uint32) *glsl.ActiveBlock {
	if !c.linkedProg(fn, p) {
		return nil
	}
	if i >= uint32(len(p.linked.Blocks)) {
		c.fail(gl.INVALID_VALUE, fn, "invalid uniform block index")
		return nil
	}
	return &p.linked.Blocks[i]
}

func (c *Context) GetActiveUniformBlockParameter(p *ProgramObject, i, k uint32) any {
	const fn = "getActiveUniformBlockParameter"
	b := c.block(fn, p, i)
	if b == nil {
		return nil
	}
	switch k {
	case gl.UNIFORM_BLOCK_BINDING:
		return int64(p.bindings[i])
	case gl.UNIFORM_BLOCK_DATA_SIZE:
		return int64(b.Size)
	case gl.UNIFORM_BLOCK_ACTIVE_UNIFORMS:
		return int64(len(b.Uniforms))
	case gl.UNIFORM_BLOCK_ACTIVE_UNIFORM_INDICES:
		l := make([]uint32, len(b.Uniforms))
		for i, u := range b.Uniforms {
			l[i] = uint32(u)
		}
		return l
	case gl.UNIFORM_BLOCK_REFERENCED_BY_VERTEX_SHADER:
		return b.Vertex
	case gl.UNIFORM_BLOCK_REFERENCED_BY_FRAGMENT_SHADER:
		return b.Fragment
	}
	c.badEnum(fn, "parameter name")
	return nil
}

func (c *Context) GetActiveUniformBlockName(p *ProgramObject, i uint32) any {
	if b := c.block("getActiveUniformBlockName", p, i); b != nil {
		return b.Name
	}
	return nil
}

func (c *Context) UniformBlockBinding(p *ProgramObject, i, binding uint32) {
	const fn = "uniformBlockBinding"
	if c.block(fn, p, i) == nil {
		return
	}
	if binding >= uint32(len(c.uniformBufs)) {
		c.fail(gl.INVALID_VALUE, fn, "binding out of range")
		return
	}
	p.bindings[i] = binding
}

// Precision is a WebGLShaderPrecisionFormat.
type Precision struct{ Min, Max, Bits int }

func (c *Context) GetShaderPrecisionFormat(shader, kind uint32) *Precision {
	const fn = "getShaderPrecisionFormat"
	if c.lost {
		return nil
	}
	if shader != gl.VERTEX_SHADER && shader != gl.FRAGMENT_SHADER {
		c.badEnum(fn, "shader type")
		return nil
	}
	switch kind {
	case gl.LOW_FLOAT, gl.MEDIUM_FLOAT, gl.HIGH_FLOAT:
		return &Precision{127, 127, 23}
	case gl.LOW_INT, gl.MEDIUM_INT, gl.HIGH_INT:
		return &Precision{31, 30, 0}
	}
	c.badEnum(fn, "precision type")
	return nil
}
