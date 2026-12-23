package browser

import "testing"

func TestWebGLFloatUniforms(t *testing.T) {
	p := fingerprintPage(t, Options{})
	expectEval(t, p, [][2]string{
		{`(() => {
			const g = new OffscreenCanvas(1, 1).getContext("webgl2");
			const p = g.createProgram();
			function attach(type, src) {
				const s = g.createShader(type);
				g.shaderSource(s, "#version 300 es\nprecision highp float;\n" + src);
				g.compileShader(s);
				g.attachShader(p, s);
			}
			attach(g.VERTEX_SHADER, "uniform vec3 pos; uniform vec2 shift; uniform float scale; void main(){gl_Position=vec4(pos*scale+vec3(shift,0.),1.);}");
			attach(g.FRAGMENT_SHADER, "uniform vec4 color; out vec4 c; void main(){c=color;}");
			g.linkProgram(p);
			g.useProgram(p);
			const loc = name => g.getUniformLocation(p, name);
			const pos = loc("pos"), scale = loc("scale");
			function check(label, actual, expected) {
				if (String(actual) !== String(expected)) throw Error(label + ": got " + actual + ", want " + expected);
			}
			const inputs = [scale, loc("shift"), pos, loc("color")];
			for (let n = 1; n <= 4; n++) {
				const u = inputs[n - 1], name = "uniform" + n + "f";
				const values = [1, 2, 3, 4].slice(0, n);
				g[name](u, ...values);
				check(name, g.getUniform(p, u), values);
				const floats = new Float32Array(values.map(x => x + .5));
				g[name + "v"](u, floats);
				check(name + "v", g.getUniform(p, u), floats);
			}
			const a = new Float32Array([0, 1, 2, 3, 4]);
			g.uniform3fv(pos, a.subarray(1, 4));
			a[1] = 5;
			check("copied subarray", g.getUniform(p, pos), [1, 2, 3]);
			g.uniform3fv(pos, a, 2, 3);
			check("source offset", g.getUniform(p, pos), [2, 3, 4]);
			g.uniform3fv(pos, [4, 5, 6]);
			check("ordinary array", g.getUniform(p, pos), [4, 5, 6]);
			let calls = 0;
			g.uniform3f(pos, 1, { valueOf(){ calls++; g.uniform1f(scale, 8); return 2; } }, 3);
			g.uniform1f(null, 42);
			check("conversions", calls, 1);
			check("outer call", g.getUniform(p, pos), [1, 2, 3]);
			check("nested call", g.getUniform(p, scale), 8);
			check("valid calls", g.getError(), g.NO_ERROR);
			g.uniform3fv(pos, new Float32Array(0));
			check("empty array", g.getError(), g.INVALID_VALUE);
			g.uniform1f(pos, 1);
			check("wrong type", g.getError(), g.INVALID_OPERATION);
			// Arrays, from an element on: what is beyond the end is ignored.
			const ap = g.createProgram(), as = g.createShader(g.VERTEX_SHADER);
			g.shaderSource(as, "#version 300 es\nuniform vec2 v[3]; uniform mat2 m[2]; void main(){gl_Position=vec4(v[0]+v[1]+v[2],m[0][0]+m[1][1]);}");
			g.compileShader(as); g.attachShader(ap, as);
			const fs = g.createShader(g.FRAGMENT_SHADER);
			g.shaderSource(fs, "#version 300 es\nprecision highp float; out vec4 c; void main(){c=vec4(1.);}");
			g.compileShader(fs); g.attachShader(ap, fs); g.linkProgram(ap); g.useProgram(ap);
			const at = name => g.getUniformLocation(ap, name), all = (name, n) => Array.from({length: n}, (_, i) => [...g.getUniform(ap, at(name + "[" + i + "]"))].join()).join("|");
			g.uniform2fv(at("v"), new Float32Array([1, 2, 3, 4, 5, 6]));
			check("array", all("v", 3), "1,2|3,4|5,6");
			g.uniform2fv(at("v[1]"), new Float32Array([7, 8, 9, 10, 11, 12]));
			check("array from 1", all("v", 3), "1,2|7,8|9,10");
			g.uniformMatrix2fv(at("m"), false, new Float32Array([1, 2, 3, 4, 5, 6, 7, 8]));
			check("matrices", all("m", 2), "1,2,3,4|5,6,7,8");
			g.uniformMatrix2fv(at("m[1]"), true, new Float32Array([1, 2, 3, 4]));
			check("transposed", all("m", 2), "1,2,3,4|1,3,2,4");
			check("arrays", g.getError(), g.NO_ERROR);
			g.uniform2fv(at("v"), new Float32Array(3));
			check("half an element", g.getError(), g.INVALID_VALUE);
			g.useProgram(p);
			g.linkProgram(p);
			g.uniform3fv(pos, new Float32Array(3));
			check("stale location", g.getError(), g.INVALID_OPERATION);
			return "ok";
		})()`, "ok"},
	})
}
