//go:build metal && !ios

package browser

import (
	"errors"
	"testing"

	"github.com/adrianliechti/scout/webgl"
	"github.com/adrianliechti/scout/webgl/metal"
)

// A picture alone would also pass if a tagged build silently fell back to
// software. Require the page to get a hardware context when one is available.
func TestMetalWebGL(t *testing.T) {
	d, err := metal.New()
	if errors.Is(err, metal.ErrUnavailable) {
		t.Skip(err)
	}
	if err != nil {
		t.Fatal(err)
	}
	name := d.Info().Name
	d.Close()
	p := fingerprintPage(t, Options{})
	expectEval(t, p, [][2]string{
		{`(() => {
            const gl = new OffscreenCanvas(2, 2).getContext('webgl2', {failIfMajorPerformanceCaveat: true});
            const ext = gl.getExtension('WEBGL_debug_renderer_info');
            gl.clearColor(1, 0, 1, 1);
            gl.clear(gl.COLOR_BUFFER_BIT);
            const pixel = new Uint8Array(4);
            gl.readPixels(1, 0, 1, 1, gl.RGBA, gl.UNSIGNED_BYTE, pixel);
            return [gl.getParameter(ext.UNMASKED_RENDERER_WEBGL), gl.getError(), ...pixel].join();
        })()`, name + ",0,255,0,255,255"},
		// Repeated draws can reuse texture state. Changes to the sampler,
		// mip range and image contents must all reach the very next draw.
		{`(() => {
            const g = new OffscreenCanvas(1, 1).getContext("webgl2", {antialias:false});
            const program = g.createProgram();
            function attach(type, src) {
                const s = g.createShader(type);
                g.shaderSource(s, "#version 300 es\nprecision highp float;\n" + src);
                g.compileShader(s);
                g.attachShader(program, s);
            }
            attach(g.VERTEX_SHADER, "void main(){gl_Position=vec4(0,0,0,1);gl_PointSize=1.;}");
            attach(g.FRAGMENT_SHADER, "uniform sampler2D s; out vec4 c; void main(){c=texture(s,vec2(.5));}");
            g.linkProgram(program);
            g.useProgram(program);
            const t = g.TEXTURE_2D, out = [];
            g.bindTexture(t, g.createTexture());
            function upload(w, red) {
                g.texImage2D(t, 0, g.RGBA, w, w, 0, g.RGBA, g.UNSIGNED_BYTE,
                    new Uint8Array(4*w*w).fill(red));
            }
            function draw() {
                g.drawArrays(g.POINTS, 0, 1);
                const pixel = new Uint8Array(4);
                g.readPixels(0, 0, 1, 1, g.RGBA, g.UNSIGNED_BYTE, pixel);
                out.push(pixel[0]);
            }
            upload(2, 42);
            g.texParameteri(t, g.TEXTURE_MAX_LEVEL, 0);
            draw(); draw();
            g.texParameteri(t, g.TEXTURE_MAX_LEVEL, 1);
            draw();
            const sampler = g.createSampler();
            g.samplerParameteri(sampler, g.TEXTURE_MIN_FILTER, g.NEAREST);
            g.bindSampler(0, sampler);
            draw();
            upload(2, 64);
            draw();
            g.bindSampler(0, null);
            draw();
            upload(1, 91);
            draw();
            return [...out, g.getError()].join();
        })()`, "42,42,0,42,64,0,91,0"},
	})

	p = fingerprintPage(t, Options{WebGL: func() (webgl.Driver, error) { return nil, nil }})
	expectEval(t, p, [][2]string{
		{`new OffscreenCanvas(1, 1).getContext('webgl', {failIfMajorPerformanceCaveat:true}) === null`, "true"},
		{`new OffscreenCanvas(1, 1).getContext('webgl') !== null`, "true"},
	})
}
