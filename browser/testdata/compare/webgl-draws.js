(async () => {
const lines = [];
const log = (...a) => lines.push(a.map(String).join(' '));
// constant attributes
log(await (async () => {
  const gl = document.createElement('canvas').getContext('webgl', {preserveDrawingBuffer: true}); 
  const sh = (t, s) => { const x = gl.createShader(t); gl.shaderSource(x, s); gl.compileShader(x); return x; };
  const p = gl.createProgram(); gl.attachShader(p, sh(gl.VERTEX_SHADER, 'attribute vec4 a; attribute vec2 p; void main(){ gl_Position = vec4(p.x + a.x + a.y + a.z + a.w, p.y, 0.0, 1.0); }'));
  gl.attachShader(p, sh(gl.FRAGMENT_SHADER, 'precision mediump float; void main(){ gl_FragColor = vec4(1.0, 0.0, 0.0, 1.0); }'));
  gl.bindAttribLocation(p, 0, 'p'); gl.bindAttribLocation(p, 1, 'a'); gl.linkProgram(p); gl.useProgram(p);
  gl.enableVertexAttribArray(0); const b = gl.createBuffer(); gl.bindBuffer(gl.ARRAY_BUFFER, b); gl.bufferData(gl.ARRAY_BUFFER, new Float32Array([-1,-1,1,-1,-1,1,1,1]), gl.STATIC_DRAW);
  gl.vertexAttribPointer(0, 2, gl.FLOAT, false, 0, 0);
  log('a'); gl.clear(gl.COLOR_BUFFER_BIT | gl.DEPTH_BUFFER_BIT); gl.vertexAttrib1fv(1, [0.5]); gl.drawArrays(gl.TRIANGLE_STRIP, 0, 4); log('b');
  const o = new Uint8Array(4); gl.readPixels(5, 5, 1, 1, gl.RGBA, gl.UNSIGNED_BYTE, o); log('c'); 
  return [...o];
})());
// the rules of transform feedback
log(await (async () => {
  const gl = document.createElement('canvas').getContext('webgl2'); 
  const sh = (t, s) => { const x = gl.createShader(t); gl.shaderSource(x, s); gl.compileShader(x); return x; };
  const p = gl.createProgram(); gl.attachShader(p, sh(gl.VERTEX_SHADER, '#version 300 es\nout vec4 v; void main(){ gl_Position = v = vec4(1.0); }'));
  gl.attachShader(p, sh(gl.FRAGMENT_SHADER, '#version 300 es\nprecision mediump float; out vec4 c; void main(){ c = vec4(1.0); }'));
  gl.transformFeedbackVaryings(p, ['v'], gl.INTERLEAVED_ATTRIBS); gl.linkProgram(p); 
  const e = (n) => log(n, gl.getError());
  gl.resumeTransformFeedback(); e('resume without'); gl.endTransformFeedback(); e('end without'); gl.beginTransformFeedback(gl.POINTS); e('begin no program');
  gl.useProgram(p); gl.beginTransformFeedback(gl.POINTS); e('begin no buffer'); gl.resumeTransformFeedback(); e('resume inactive');
  const b = gl.createBuffer(); gl.bindBufferBase(gl.TRANSFORM_FEEDBACK_BUFFER, 0, b); gl.bufferData(gl.TRANSFORM_FEEDBACK_BUFFER, 160, gl.STREAM_READ);  gl.beginTransformFeedback(gl.TRIANGLE_STRIP); e('begin strip'); gl.beginTransformFeedback(gl.POINTS); e('begin'); gl.bufferData(gl.TRANSFORM_FEEDBACK_BUFFER, 160, gl.STREAM_READ); e('data while active'); gl.bufferSubData(gl.TRANSFORM_FEEDBACK_BUFFER, 0, new Uint8Array(4)); e('sub data while active'); gl.getBufferSubData(gl.TRANSFORM_FEEDBACK_BUFFER, 0, new Uint8Array(4)); e('read while active'); gl.bindBufferBase(gl.TRANSFORM_FEEDBACK_BUFFER, 0, null); e('base while active'); gl.bindBuffer(gl.TRANSFORM_FEEDBACK_BUFFER, null); e('unbind while active'); gl.bindBuffer(gl.TRANSFORM_FEEDBACK_BUFFER, b);
  gl.beginTransformFeedback(gl.POINTS); e('begin twice'); gl.resumeTransformFeedback(); e('resume not paused');
  gl.useProgram(null); e('use while active'); gl.linkProgram(p); e('link while active'); gl.bindTransformFeedback(gl.TRANSFORM_FEEDBACK, null); e('bind while active'); gl.drawArrays(gl.TRIANGLES, 0, 3); e('wrong mode'); gl.drawArrays(gl.POINTS, 0, 11); e('too many'); gl.drawArrays(gl.POINTS, 0, 10); e('fits'); gl.drawArrays(gl.POINTS, 0, 1); e('one more');
  gl.pauseTransformFeedback(); e('pause'); gl.pauseTransformFeedback(); e('pause twice'); gl.useProgram(null); e('use paused'); gl.resumeTransformFeedback(); e('resume other'); gl.useProgram(p); gl.resumeTransformFeedback(); e('resume'); gl.endTransformFeedback(); e('end');
  const o = new Float32Array(8); gl.getBufferSubData(gl.TRANSFORM_FEEDBACK_BUFFER, 0, o); e('read'); return [...o];
})());
// derivatives and centroids
log(await (async () => {
  const cv = document.createElement('canvas'); cv.width = cv.height = 8; 
  const out = [];
  for (const aa of [false, true]) {
    const cv = document.createElement('canvas'); cv.width = cv.height = 8; const gl = cv.getContext('webgl2', { antialias: aa });
    const run = (e) => { const p = gl.createProgram(); for (const [t, s] of [[gl.VERTEX_SHADER, '#version 300 es\nin vec4 p; out vec2 v; centroid out vec2 k; void main() { gl_Position = p; v = p.xy * 4. + 4.; k = v; }'], [gl.FRAGMENT_SHADER, '#version 300 es\nprecision highp float; in vec2 v; centroid in vec2 k; out vec4 o; void main() { vec2 q = floor(v); o = vec4(' + e + ', 0, 0, 1); }']]) { const x = gl.createShader(t); gl.shaderSource(x, s); gl.compileShader(x); gl.attachShader(p, x); }
      gl.bindAttribLocation(p, 0, 'p'); gl.linkProgram(p); gl.useProgram(p); gl.bindBuffer(gl.ARRAY_BUFFER, gl.createBuffer()); gl.bufferData(gl.ARRAY_BUFFER, new Float32Array([-1, -1, 3, -1, -1, 3]), gl.STATIC_DRAW); gl.enableVertexAttribArray(0); gl.vertexAttribPointer(0, 2, gl.FLOAT, false, 0, 0); gl.drawArrays(gl.TRIANGLES, 0, 3);
      const b = new Uint8Array(256); gl.readPixels(0, 0, 8, 8, gl.RGBA, gl.UNSIGNED_BYTE, b); const r = []; for (let y = 0; y < 4; y++) r.push([0, 1, 2, 3, 4].map((x) => b[(y * 8 + x) * 4]).join(' ')); return r.join(' | '); };
    for (const e of ['dFdx(q.x * q.x + q.x * q.y * 3.) / 255.', 'dFdy(q.y * q.y + q.x * q.y * 3.) / 255.', 'fwidth(q.x * q.y) / 255.', 'dFdx(k.x * k.x) / 255.', 'dFdy(sin(v.x) + v.y * v.y * 5.) / 255.']) log(aa, e, run(e));
  }
  return 1;
})());
return lines.join('\n');
})()
