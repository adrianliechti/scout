package browser

import "testing"

// TestWebGLDrawAgain makes the same random calls in two contexts: one takes
// the functions' usual cases (glFastFunction), the other has an argument too
// many for them. Draws in a row repeat each other unless something between
// them changed the state, by itself or from an argument's conversion.
func TestWebGLDrawAgain(t *testing.T) {
	p := fingerprintPage(t, Options{})
	expectEval(t, p, [][2]string{{`(() => {
		let seed = 1;
		const random = n => (seed = (seed * 48271) % 2147483647) % n;
		function scene(version, extra) {
			const g = new OffscreenCanvas(16, 16).getContext(version, {antialias: false, preserveDrawingBuffer: true, stencil: true});
			const program = body => {
				const p = g.createProgram();
				const attach = (type, src) => { const s = g.createShader(type); g.shaderSource(s, src); g.compileShader(s); g.attachShader(p, s) };
				attach(g.VERTEX_SHADER, "attribute vec2 pos; uniform vec3 move; uniform float size; uniform mat4 m; varying vec2 uv; void main(){uv=pos*.5+.5;gl_Position=m*vec4(pos*size+move.xy,move.z,1.);}");
				attach(g.FRAGMENT_SHADER, "precision highp float; uniform vec4 color; uniform sampler2D tex; varying vec2 uv; void main(){" + body + "}");
				g.bindAttribLocation(p, 0, "pos"); g.linkProgram(p); g.useProgram(p);
				const u = {}; for (const n of ["move", "size", "m", "color", "tex"]) u[n] = g.getUniformLocation(p, n);
				g.uniformMatrix4fv(u.m, false, new Float32Array([1,0,0,0, 0,1,0,0, 0,0,1,0, 0,0,0,1]));
				g.uniform1f(u.size, .5); g.uniform4f(u.color, 1, .5, .25, 1);
				return {p, u};
			};
			const programs = [program("gl_FragColor=color*texture2D(tex,uv);"), program("gl_FragColor=vec4(color.rgb*uv.x,color.a);")];
			const buffers = [[-1,-1, 1,-1, 1,1, -1,1], [-1,-1, 1,-1, 0,1, 0,0]].map(v => { const b = g.createBuffer(); g.bindBuffer(g.ARRAY_BUFFER, b); g.bufferData(g.ARRAY_BUFFER, new Float32Array(v), g.DYNAMIC_DRAW); return b });
			const point = i => { g.bindBuffer(g.ARRAY_BUFFER, buffers[i]); g.vertexAttribPointer(0, 2, g.FLOAT, false, 0, 0) };
			g.enableVertexAttribArray(0); point(0);
			g.bindBuffer(g.ELEMENT_ARRAY_BUFFER, g.createBuffer()); g.bufferData(g.ELEMENT_ARRAY_BUFFER, new Uint16Array([0,1,2,0,2,3]), g.STATIC_DRAW);
			const textures = [200, 90].map(c => { const t = g.createTexture(); g.bindTexture(g.TEXTURE_2D, t); g.texImage2D(g.TEXTURE_2D, 0, g.RGBA, 1, 1, 0, g.RGBA, g.UNSIGNED_BYTE, new Uint8Array([c, 255 - c, 128, 255])); g.texParameteri(g.TEXTURE_2D, g.TEXTURE_MIN_FILTER, g.NEAREST); return t });
			const target = g.createTexture(); g.bindTexture(g.TEXTURE_2D, target); g.texImage2D(g.TEXTURE_2D, 0, g.RGBA, 16, 16, 0, g.RGBA, g.UNSIGNED_BYTE, null);
			const fb = g.createFramebuffer(); g.bindFramebuffer(g.FRAMEBUFFER, fb); g.framebufferTexture2D(g.FRAMEBUFFER, g.COLOR_ATTACHMENT0, g.TEXTURE_2D, target, 0); g.bindFramebuffer(g.FRAMEBUFFER, null);
			g.bindTexture(g.TEXTURE_2D, textures[0]);
			let now = programs[0]; g.useProgram(now.p);
			const f = x => x / 8 - 1;
			const state = [
				a => g.enable([g.BLEND, g.DEPTH_TEST, g.SCISSOR_TEST, g.CULL_FACE, g.STENCIL_TEST][a % 5]), a => g.disable([g.BLEND, g.DEPTH_TEST, g.SCISSOR_TEST, g.CULL_FACE, g.STENCIL_TEST][a % 5]),
				a => g.blendFunc(g.ONE, a & 1 ? g.ONE : g.ONE_MINUS_SRC_ALPHA), a => g.colorMask(a & 1, a & 2, a & 4, true), a => g.scissor(a % 7, a % 5, 9, 8), a => g.viewport(a % 5, a % 3, 12, 13),
				a => g.depthFunc(a & 1 ? g.LEQUAL : g.ALWAYS), a => g.bindTexture(g.TEXTURE_2D, textures[a & 1]), a => { now = programs[a & 1]; g.useProgram(now.p) }, a => point(a & 1),
				a => { g.bindBuffer(g.ARRAY_BUFFER, buffers[a & 1]); g.bufferSubData(g.ARRAY_BUFFER, 0, new Float32Array([f(a % 16), -1])) },
				a => g.texSubImage2D(g.TEXTURE_2D, 0, 0, 0, 1, 1, g.RGBA, g.UNSIGNED_BYTE, new Uint8Array([a % 256, 7, a % 91, 255])), a => g.bindFramebuffer(g.FRAMEBUFFER, a & 1 ? fb : null),
				a => { if (a % 3 == 0) g.clear(g.COLOR_BUFFER_BIT | g.DEPTH_BUFFER_BIT) }, a => g.stencilFunc(g.EQUAL, a & 1, 255), a => g.stencilOp(g.KEEP, g.KEEP, a & 1 ? g.INCR : g.KEEP), a => g.uniform1i(now.u.tex, a % 2),
				a => g.disableVertexAttribArray(1), a => g.uniform2f(now.u.move, 1, 2), a => g.uniform1f(null, 1), a => g.uniform1f(programs[a & 1].u.size, .7),
				a => { if (a % 4 == 0) g.linkProgram(now.p) }, a => { if (a % 4 == 0) for (const n in now.u) now.u[n] = g.getUniformLocation(now.p, n) },
				a => g.bindTexture(g.TEXTURE_2D, a % 4 ? textures[1] : target), a => g.canvas.width = 16 + a % 2,
			];
			const draw = a => a % 3 ? g.drawElements(g.TRIANGLES, a % 3 * 3, g.UNSIGNED_SHORT, a % 7 ? 0 : 6, ...extra) : g.drawArrays(a & 1 ? g.TRIANGLE_FAN : g.TRIANGLES, a % 5 ? 0 : 1, 3, ...extra);
			const calls = [
				a => g.uniform1f(now.u.size, a % 16 / 16, ...extra), a => g.uniform3f(now.u.move, f(a % 16), f(a % 13), 0, ...extra), a => g.uniform3fv(now.u.move, new Float32Array([f(a % 11), f(a % 9), .1]), ...extra),
				a => g.uniform4fv(now.u.color, new Float32Array([a % 8 / 8, a % 5 / 5, a % 3 / 3, a % 2 / 2 + .5]), ...extra), a => g.uniform1fv(now.u.size, new Float32Array([a % 7 / 7]), ...extra), a => g.uniform4f(now.u.color, .5, a % 4 / 4, 1, 1, ...extra),
				a => g.uniformMatrix4fv(now.u.m, false, new Float32Array([1,0,0,0, a % 3 / 3,1,0,0, 0,0,1,0, 0,0,0,1]), ...extra), a => g.uniform3fv(now.u.move, [0, 0, 0], ...extra), a => g.uniform3fv(now.u.move, new Float32Array(2), ...extra),
			];
			// The state changes while another function gets its arguments.
			const nested = (a, b) => ({ valueOf() { a % 2 ? draw(b) : state[a % state.length](b); return a % 3 ? 3 : 0 } });
			return {
				step(kind, a, b) {
					switch (kind) {
					case 0: state[a % state.length](b); break;
					case 1: g.uniform1i(now.u.tex, nested(a, b)); break;
					case 2: g.drawElements(g.TRIANGLES, nested(a, b), g.UNSIGNED_SHORT, 0); break;
					default: if (kind < 9) calls[a % calls.length](b); else { draw(b % 4); draw(b % 4) }
					}
				},
				look() {
					const px = new Uint8Array(4 * 16 * 16); g.readPixels(0, 0, 16, 16, g.RGBA, g.UNSIGNED_BYTE, px);
					let h = 0, lit = 0; for (const v of px) { h = (h * 31 + v) | 0; lit += v > 0 } return [g.getError(), h, lit];
				},
			};
		}
		let lit = 0, looks = 0;
		for (const version of ["webgl", "webgl2"]) for (let round = 0; round < 30; round++) {
			const fast = scene(version, []), slow = scene(version, [undefined]), log = [];
			for (let i = 0; i < 150; i++) {
				const step = [random(18), random(1000), random(1000)];
				log.push(step.join("/"));
				fast.step(...step); slow.step(...step);
				if (random(6) == 0) {
					const a = fast.look(), b = slow.look();
					if (String(a) != String(b)) return version + " round " + round + " after " + log.slice(-12).join(" ") + ": " + a + ", not " + b;
					looks++; lit += a[2] > 0;
				}
			}
		}
		return lit > looks / 4 ? "ok" : "only " + lit + " pictures of " + looks;
	})()`, "ok"}})
}
