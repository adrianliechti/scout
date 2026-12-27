package browser

import (
	"errors"
	"strings"
	"testing"

	"github.com/adrianliechti/scout/webgl"
)

// TestNoGPU checks WebGL, WebGPU and bitmaprenderer against Chromium 158
// launched with --disable-gpu --disable-software-rasterizer: no WebGL
// context (webglcontextcreationerror with Chrome's message), no WebGPU
// adapter, the interfaces with all their members, and ImageBitmaps shown
// by an ImageBitmapRenderingContext.
func TestNoGPU(t *testing.T) {
	p := fingerprintPage(t, Options{UserAgent: chromeMacUA, WebGPU: func() (webgl.Driver, error) { return nil, errors.New("no GPU") }})
	expectEval(t, p, [][2]string{
		{`(() => { const out = [];
		   for (const id of ['webgl', 'experimental-webgl', 'webgl2']) for (const c of [document.createElement('canvas'), new OffscreenCanvas(1, 1)]) {
		     const ev = []; c.addEventListener('webglcontextcreationerror', (e) => ev.push([e.constructor.name, e.isTrusted, e.bubbles, e.cancelable, e.statusMessage.slice(0, 32)].join('/')));
		     let r; try { r = c.getContext(id); } catch (e) { r = e.name; }
		     out.push(id + ':' + r + ':' + ev.join() + ':' + (c.getContext('2d') !== null));
		   } return out.join(' '); })()`,
			"webgl:null:WebGLContextEvent/true/false/true/Could not create a WebGL context:true webgl:null:WebGLContextEvent/true/false/true/Could not create a WebGL context:true " +
				"experimental-webgl:null:WebGLContextEvent/true/false/true/Could not create a WebGL context:true experimental-webgl:TypeError::true " +
				"webgl2:null:WebGLContextEvent/true/false/true/Could not create a WebGL context:true webgl2:null:WebGLContextEvent/true/false/true/Could not create a WebGL context:true"},
		{`(() => { const c = document.createElement('canvas'); let m; c.addEventListener('webglcontextcreationerror', (e) => { m = e.statusMessage; }); c.getContext('webgl'); return m; })()`,
			"Could not create a WebGL context, VENDOR = 0xffff, DEVICE = 0xffff, Sandboxed = no, Optimus = no, AMD switchable = no, Reset notification strategy = 0x0000, ErrorMessage = BindToCurrentSequence failed: ."},
		{`(() => { const c = document.createElement('canvas'); c.getContext('2d'); let m; c.addEventListener('webglcontextcreationerror', (e) => { m = e.statusMessage; }); return c.getContext('webgl2') + ' ' + m; })()`,
			"null Canvas has an existing context of a different type"},
		{`(() => { const e = new WebGLContextEvent('webglcontextlost', { statusMessage: 'hi', cancelable: true }); return [e.type, e.statusMessage, e.cancelable, e.isTrusted, JSON.stringify(new WebGLContextEvent('x').statusMessage)].join(); })()`, `webglcontextlost,hi,true,false,""`},
		{`[typeof WebGLRenderingContext.prototype.getParameter, typeof WebGL2RenderingContext.prototype.texImage3D, WebGLRenderingContext.DEPTH_BUFFER_BIT, WebGL2RenderingContext.prototype.RGBA32F,
		   JSON.stringify(Object.getOwnPropertyDescriptor(WebGLRenderingContext.prototype, 'DEPTH_BUFFER_BIT')), Object.getPrototypeOf(WebGLBuffer) === WebGLObject].join()`,
			`function,function,256,34836,{"value":256,"writable":false,"enumerable":true,"configurable":false},true`},
		{`(() => { try { WebGLRenderingContext.prototype.getParameter.call({}, 1); } catch (e) { return e.message; } })()`, "Illegal invocation"},
		{`(() => { try { Object.getOwnPropertyDescriptor(WebGLRenderingContext.prototype, 'canvas').get.call({}); } catch (e) { return e.message; } })()`, "Illegal invocation"},
		{`(() => { try { new WebGLRenderingContext(); } catch (e) { return e.message; } })()`, "Failed to construct 'WebGLRenderingContext': Illegal constructor"},
		// WebGPU: a canvas context, no adapter, the interfaces
		{`(() => { const c = document.createElement('canvas'), g = c.getContext('webgpu'); const out = [Object.prototype.toString.call(g), g.canvas === c, g.getConfiguration(), c.getContext('2d'), c.getContext('webgl')];
		   try { g.getCurrentTexture(); } catch (e) { out.push(e.name + ': ' + e.message); }
		   try { g.configure({}); } catch (e) { out.push(e.message); } return out.join('|'); })()`,
			"[object GPUCanvasContext]|true||||InvalidStateError: Failed to execute 'getCurrentTexture' on 'GPUCanvasContext': context is not configured|Failed to execute 'configure' on 'GPUCanvasContext': Failed to read the 'device' property from 'GPUCanvasConfiguration': Required member is undefined."},
		{`[Object.prototype.toString.call(GPUBufferUsage), GPUBufferUsage.MAP_READ, GPUTextureUsage.RENDER_ATTACHMENT, typeof GPUDevice.prototype.createBuffer, Object.getPrototypeOf(GPUDevice) === EventTarget, GPUSupportedFeatures.prototype[Symbol.iterator] === GPUSupportedFeatures.prototype.values].join()`,
			"[object GPUBufferUsage],1,16,function,true,true"},
		{`(() => { const e = new GPUValidationError('m'), p = new GPUPipelineError('m', { reason: 'validation' }), u = new GPUUncapturedErrorEvent('uncapturederror', { error: new GPUInternalError('x') });
		   return [e.message, e instanceof GPUError, p.name, p.reason, p instanceof DOMException, u.error.message, u.cancelable].join(); })()`, "m,true,GPUPipelineError,validation,true,x,true"},
		{`(() => { try { new GPUPipelineError('m', { reason: 'x' }); } catch (e) { return e.message; } })()`, "Failed to construct 'GPUPipelineError': Failed to read the 'reason' property from 'GPUPipelineErrorInit': The provided value 'x' is not a valid enum value of type GPUPipelineErrorReason."},
	})
	for _, c := range [][2]string{
		{`Promise.all([navigator.gpu.requestAdapter(), navigator.gpu.requestAdapter({ powerPreference: 'high-performance' })]).then(String)`, ","},
		{`navigator.gpu.requestAdapter({ powerPreference: 'x' }).catch(e => e.message)`, "Failed to execute 'requestAdapter' on 'GPU': Failed to read the 'powerPreference' property from 'GPURequestAdapterOptions': The provided value 'x' is not a valid enum value of type GPUPowerPreference."},
		// bitmaprenderer: the canvas shows the bitmap at its own size
		{`(async () => { const b = document.createElement('canvas'), br = b.getContext('bitmaprenderer'), out = [Object.prototype.toString.call(br), br.canvas === b, b.getContext('bitmaprenderer') === br, b.getContext('2d')];
		   const bm = await createImageBitmap(new ImageData(new Uint8ClampedArray([255, 0, 0, 255, 0, 255, 0, 255, 0, 0, 255, 255, 0, 0, 0, 0]), 2, 2));
		   br.transferFromImageBitmap(bm); out.push(b.width + 'x' + b.height, bm.width + 'x' + bm.height);
		   try { br.transferFromImageBitmap(bm); } catch (e) { out.push(e.name + ': ' + e.message); }
		   const img = new Image(); img.src = b.toDataURL(); await img.decode(); out.push(img.naturalWidth + 'x' + img.naturalHeight);
		   const d = document.createElement('canvas'), dc = d.getContext('2d'); dc.drawImage(b, 0, 0); out.push(Array.from(dc.getImageData(0, 0, 3, 1).data).join(' '));
		   try { br.transferFromImageBitmap({}); } catch (e) { out.push(e.message); }
		   return out.join('|'); })()`,
			"[object ImageBitmapRenderingContext]|true|true||300x150|0x0|InvalidStateError: Failed to execute 'transferFromImageBitmap' on 'ImageBitmapRenderingContext': The input ImageBitmap has been detached|2x2|" +
				"255 0 0 255 0 255 0 255 0 0 0 0|Failed to execute 'transferFromImageBitmap' on 'ImageBitmapRenderingContext': parameter 1 is not of type 'ImageBitmap'."},
		{`(async () => { const o = new OffscreenCanvas(3, 3), r = o.getContext('bitmaprenderer'); const out = [r.canvas === o];
		   try { o.transferToImageBitmap(); } catch (e) { out.push(e.name + ': ' + e.message); }
		   r.transferFromImageBitmap(await createImageBitmap(new ImageData(2, 2))); out.push(o.width + 'x' + o.height);
		   const b = await createImageBitmap(await o.convertToBlob()); out.push(b.width + 'x' + b.height);
		   const t = o.transferToImageBitmap(); out.push(t.width + 'x' + t.height); return out.join('|'); })()`,
			"true|UnknownError: Failed to execute 'transferToImageBitmap' on 'OffscreenCanvas': ImageBitmap construction failed|3x3|2x2|2x2"},
	} {
		if g := await(t, p, c[0]); g != c[1] {
			t.Errorf("%s\n got %q\nwant %q", strings.TrimSpace(c[0]), g, c[1])
		}
	}
}
