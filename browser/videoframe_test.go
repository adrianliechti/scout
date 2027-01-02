package browser

import "testing"

// vfSetup defines helpers: an I420 frame of 4×2 pixels whose left half
// is white and right half black, in limited range.
const vfSetup = `
window.i420 = (init = {}) => new VideoFrame(new Uint8Array([
  235, 235, 16, 16,  235, 235, 16, 16, // Y
  128, 128,                            // U
  128, 128,                            // V
]), Object.assign({ format: 'I420', codedWidth: 4, codedHeight: 2, timestamp: 1000 }, init));
window.run = (f) => { window.out = 'pending'; Promise.resolve().then(f).then(v => { window.out = String(v); }, e => { window.out = e.name + ': ' + e.message; }); };
'ok'`

func TestVideoFrameBuffer(t *testing.T) {
	p := newMediaPage(t)
	eval(t, p, vfSetup)
	for _, c := range []struct{ expr, want string }{
		{`(() => { const f = i420(); return [f.format, f.codedWidth, f.codedHeight, f.displayWidth, f.displayHeight, f.timestamp, f.duration, f.visibleRect.width, f.colorSpace.matrix, f.colorSpace.fullRange].join(); })()`,
			"I420,4,2,4,2,1000,,4,bt709,false"},
		{`i420().allocationSize()`, "12"},
		{`i420().allocationSize({ format: 'RGBA' })`, "32"},
		{`i420().allocationSize({ rect: { x: 2, y: 0, width: 2, height: 2 } })`, "6"},
		{`(() => { try { i420().allocationSize({ rect: { x: 1, y: 0, width: 2, height: 2 } }); } catch (e) { return e.name; } })()`, "TypeError"},
		{`(() => { try { i420({ codedWidth: 8 }); } catch (e) { return e.name; } })()`, "TypeError"},
		{`(() => { try { new VideoFrame(new Uint8Array(12), { format: 'I420', codedWidth: 4, codedHeight: 2 }); } catch (e) { return e.name; } })()`, "TypeError"},
		{`(() => { const f = i420({ visibleRect: { x: 2, y: 0, width: 2, height: 2 }, displayWidth: 4, displayHeight: 4 }); return [f.visibleRect.x, f.displayWidth, f.displayHeight, f.allocationSize()].join(); })()`, "2,4,4,6"},
		{`(() => { const f = i420({ rotation: 90 }); return [f.rotation, f.displayWidth, f.displayHeight].join(); })()`, "90,2,4"},
		{`(() => { try { i420({ rotation: 45 }); } catch (e) { return e.name; } })()`, "TypeError"},
		{`(() => { const f = i420(); const g = f.clone(); f.close(); return [f.format, f.codedWidth, f.visibleRect, f.timestamp, g.format, g.codedWidth].join(); })()`, ",0,,1000,I420,4"},
		{`(() => { const f = i420(); f.close(); try { f.clone(); } catch (e) { return e.name; } })()`, "InvalidStateError"},
		{`(() => { const f = new VideoFrame(i420(), { timestamp: 5, visibleRect: { x: 2, y: 0, width: 2, height: 2 } }); return [f.timestamp, f.displayWidth, f.displayHeight, f.visibleRect.x].join(); })()`, "5,2,2,2"},
		{`Object.prototype.toString.call(i420())`, "[object VideoFrame]"},
	} {
		if got := eval(t, p, c.expr); got != c.want {
			t.Errorf("%s = %q, want %q", c.expr, got, c.want)
		}
	}
	// copyTo: the planes as laid out, or converted to RGB.
	for _, c := range []struct{ expr, want string }{
		{`run(async () => { const b = new Uint8Array(12); const l = await i420().copyTo(b); return [Array.from(b).join(' '), JSON.stringify(l)].join('|'); })`,
			`235 235 16 16 235 235 16 16 128 128 128 128|[{"offset":0,"stride":4},{"offset":8,"stride":2},{"offset":10,"stride":2}]`},
		{`run(async () => { const b = new Uint8Array(32); await i420().copyTo(b, { format: 'RGBA' }); return Array.from(b.slice(0, 16)).join(' '); })`,
			"255 255 255 255 255 255 255 255 0 0 0 255 0 0 0 255"},
		{`run(async () => {
			const f = new VideoFrame(new Uint16Array([940,64,64,940, 512,512, 1023,0,512,256]),
				{format: 'I420AP10', codedWidth: 2, codedHeight: 2, timestamp: 0});
			const b = new Uint8Array(18);
			await f.copyTo(b, {format: 'RGBA', layout: [{offset: 0, stride: 9}]});
			return b.join(' ');
		})`, "255 255 255 255 0 0 0 0 0 0 0 0 127 255 255 255 63 0"},
		{`run(async () => { const b = new Uint8Array(8); await i420().copyTo(b, { rect: { x: 2, y: 0, width: 2, height: 2 }, layout: [{ offset: 0, stride: 2 }, { offset: 4, stride: 1 }, { offset: 6, stride: 2 }] }); return Array.from(b).join(' '); })`,
			"16 16 16 16 128 0 128 0"},
		{`run(async () => { await i420().copyTo(new Uint8Array(4)); })`, "TypeError: Failed to execute 'copyTo' on 'VideoFrame': The provided buffer has byteLength 4, less than the required 12."},
		{`run(async () => { await i420().copyTo(new Uint8Array(12), { format: 'NV12' }); })`, "NotSupportedError: Failed to execute 'copyTo' on 'VideoFrame': Conversion from I420 to NV12 is not supported."},
		{`run(async () => { const f = i420(); f.close(); await f.copyTo(new Uint8Array(12)); })`, "InvalidStateError: Failed to execute 'copyTo' on 'VideoFrame': Cannot copy closed frame."},
		{`run(async () => { const b = new Uint8Array(12); await i420({ layout: [{ offset: 0, stride: 4 }, { offset: 0, stride: 2 }, { offset: 10, stride: 2 }] }).copyTo(b); })`, "TypeError: Failed to construct 'VideoFrame': Invalid layout: planes 0 and 1 overlap."},
	} {
		eval(t, p, c.expr)
		waitFor(t, p, `out === 'pending' ? 'pending' : out`, c.want)
	}
}

func TestVideoFrameCanvas(t *testing.T) {
	p := newMediaPage(t)
	eval(t, p, vfSetup)
	for _, c := range []struct{ expr, want string }{
		// A frame draws as its visible rectangle at its display size.
		{`(() => { const cv = document.createElement('canvas'); cv.width = 4; cv.height = 2; const x = cv.getContext('2d'); x.drawImage(i420(), 0, 0); return Array.from(x.getImageData(0, 0, 4, 1).data).join(' '); })()`,
			"255 255 255 255 255 255 255 255 0 0 0 255 0 0 0 255"},
		{`(() => { const cv = document.createElement('canvas'); cv.width = 4; cv.height = 2; const x = cv.getContext('2d'); x.drawImage(i420({ visibleRect: { x: 2, y: 0, width: 2, height: 2 } }), 0, 0); return Array.from(x.getImageData(0, 0, 4, 1).data).join(' '); })()`,
			"0 0 0 255 0 0 0 255 0 0 0 0 0 0 0 0"},
		{`(() => { const cv = document.createElement('canvas'); cv.width = 2; cv.height = 4; const x = cv.getContext('2d'); x.drawImage(i420({ rotation: 90 }), 0, 0); return Array.from(x.getImageData(0, 0, 2, 4).data).filter((_, i) => i % 4 === 0).join(' '); })()`,
			"255 255 255 255 0 0 0 0"},
		{`(() => { const f = i420(); f.close(); const x = document.createElement('canvas').getContext('2d'); try { x.drawImage(f, 0, 0); } catch (e) { return e.name; } })()`, "InvalidStateError"},
		// A canvas makes a BGRA frame (BGRX when opaque).
		{`(() => { const cv = document.createElement('canvas'); cv.width = 2; cv.height = 1; const x = cv.getContext('2d'); x.fillStyle = 'rgb(255, 0, 0)'; x.fillRect(0, 0, 1, 1); const f = new VideoFrame(cv, { timestamp: 0 }); return [f.format, f.codedWidth, f.codedHeight, f.colorSpace.matrix].join(); })()`, "BGRA,2,1,rgb"},
		{`(() => { const cv = document.createElement('canvas'); const f = new VideoFrame(cv.getContext('2d', { alpha: false }).canvas, { timestamp: 0 }); return f.format; })()`, "BGRX"},
		{`(() => { const cv = document.createElement('canvas'); try { new VideoFrame(cv); } catch (e) { return e.name; } })()`, "TypeError"},
		{`(() => { try { new VideoFrame(document.createElement('video'), { timestamp: 0 }); } catch (e) { return e.name; } })()`, "InvalidStateError"},
		{`(() => { try { new VideoFrame({}, { timestamp: 0 }); } catch (e) { return e.name; } })()`, "TypeError"},
	} {
		if got := eval(t, p, c.expr); got != c.want {
			t.Errorf("%s = %q, want %q", c.expr, got, c.want)
		}
	}
	for _, c := range []struct{ expr, want string }{
		{`run(async () => { const cv = document.createElement('canvas'); cv.width = 2; cv.height = 1; const x = cv.getContext('2d'); x.fillStyle = 'rgb(255, 0, 0)'; x.fillRect(0, 0, 1, 1); const b = new Uint8Array(8); await new VideoFrame(cv, { timestamp: 0 }).copyTo(b); return Array.from(b).join(' '); })`,
			"0 0 255 255 0 0 0 0"},
		{`run(async () => { const b = await createImageBitmap(i420()); return [b.width, b.height].join(); })`, "4,2"},
	} {
		eval(t, p, c.expr)
		waitFor(t, p, `out === 'pending' ? 'pending' : out`, c.want)
	}
}

// WebGL takes frames, and every other image source, also in a worker and
// without a secure context, which that of an opaque origin's blob hasn't.
func TestVideoFrameWebGL(t *testing.T) {
	p := newMediaPage(t)
	eval(t, p, `window.out = 'pending';
window.w = new Worker(URL.createObjectURL(new Blob([`+"`"+`
onmessage = () => {
  const gl = new OffscreenCanvas(4, 4).getContext('webgl2'), r = [isSecureContext], px = new Uint8Array(4);
  gl.bindTexture(gl.TEXTURE_2D, gl.createTexture());
  const tex = gl.getParameter(gl.TEXTURE_BINDING_2D);
  const upload = (source) => {
    gl.texImage2D(gl.TEXTURE_2D, 0, gl.RGBA, gl.RGBA, gl.UNSIGNED_BYTE, source);
    gl.bindFramebuffer(gl.FRAMEBUFFER, gl.createFramebuffer());
    gl.framebufferTexture2D(gl.FRAMEBUFFER, gl.COLOR_ATTACHMENT0, gl.TEXTURE_2D, tex, 0);
    gl.readPixels(3, 1, 1, 1, gl.RGBA, gl.UNSIGNED_BYTE, px);
    r.push(gl.getError() + ':' + px.join(' '));
  };
  const frame = new VideoFrame(new Uint8Array([...Array(16).fill(235), ...Array(8).fill(128)]),
    { format: 'NV12', codedWidth: 4, codedHeight: 4, timestamp: 0 });
  upload(frame);
  upload(new ImageData(new Uint8ClampedArray(64).fill(255), 4, 4));
  const c = new OffscreenCanvas(4, 4);
  const ctx = c.getContext('2d');
  ctx.fillStyle = 'lime';
  ctx.fillRect(0, 0, 4, 4);
  upload(c);
  frame.close();
  try { upload(frame); } catch (e) { r.push(e.name); }
  postMessage(r.join());
}`+"`"+`])));
w.onmessage = e => { out = e.data; };
w.onerror = e => { out = 'error ' + e.message; };
w.postMessage(0); 0`)
	waitFor(t, p, `out`, "false,0:255 255 255 255,0:255 255 255 255,0:0 255 0 255,1281:0 255 0 255")
}
