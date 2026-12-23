(() => {
const out = [];
// (what else there is depends on the GPU)
const names = ['ANGLE_instanced_arrays', 'EXT_blend_minmax', 'EXT_color_buffer_float', 'EXT_color_buffer_half_float', 'EXT_disjoint_timer_query',
  'EXT_float_blend', 'EXT_frag_depth', 'EXT_sRGB', 'EXT_shader_texture_lod', 'EXT_texture_filter_anisotropic', 'EXT_texture_norm16',
  'OES_draw_buffers_indexed', 'OES_element_index_uint', 'OES_fbo_render_mipmap', 'OES_standard_derivatives', 'OES_texture_float', 'OES_texture_float_linear',
  'OES_texture_half_float', 'OES_texture_half_float_linear', 'OES_vertex_array_object', 'WEBGL_blend_func_extended', 'WEBGL_color_buffer_float',
  'WEBGL_debug_renderer_info', 'WEBGL_debug_shaders', 'WEBGL_depth_texture', 'WEBGL_draw_buffers', 'WEBGL_lose_context', 'WEBGL_multi_draw'];
for (const [id, C] of [['webgl', WebGLRenderingContext], ['webgl2', WebGL2RenderingContext]]) {
  const gl = document.createElement('canvas').getContext(id);
  const P = C.prototype;
  const l = [];
  for (const k of Object.getOwnPropertyNames(P)) {
    const d = Object.getOwnPropertyDescriptor(P, k);
    if (typeof d.value !== 'function' || k === 'constructor') continue;
    let e = ''; try { gl[k](); } catch (x) { e = x.message.replace(`Failed to execute '${k}' on '${C.name}': `, ''); }
    l.push(k + '/' + d.value.length + (e && !new RegExp('^' + d.value.length + ' arguments? required, but only 0 present.$').test(e) ? '{' + e + '}' : ''));
  }
  out.push(id, ...l);
  out.push(JSON.stringify(gl.getContextAttributes()));
  const has = gl.getSupportedExtensions();
  for (const n of names) {
    const x = has.includes(n) && gl.getExtension(n);
    if (!x) { out.push(`  ${n}|`); continue; }
    const X = Object.getPrototypeOf(x);
    const m = [];
    for (const k of Object.getOwnPropertyNames(X)) { const v = X[k]; if (k === 'constructor') { m.push('HAS_CONSTRUCTOR'); continue; } m.push(typeof v === 'function' ? k + '()' + v.length : k + ':' + v); }
    out.push(`  ${n}|${Object.prototype.toString.call(x).slice(8, -1)}|${m.join(' ')}|${Object.getPrototypeOf(X) === Object.prototype}`);
  }
}
return out.join('\n');
})()
