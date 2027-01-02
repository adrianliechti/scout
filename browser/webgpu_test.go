package browser

import (
	"testing"

	"github.com/adrianliechti/scout/gpu"
	"github.com/adrianliechti/scout/gpu/soft"
)

// Keep the whole path from navigator to the actual driver in these tests.
// The default is the software driver, or Metal with -tags metal on Apple silicon.
func webGPUCheck(t *testing.T, p *Page, body, want string) {
	t.Helper()
	if got := await(t, p, `(async () => {
		const a = await navigator.gpu.requestAdapter();
		const d = await a.requestDevice({label: 'example', defaultQueue: {label: 'commands'}});
		const q = d.queue;
		const U = GPUBufferUsage, T = GPUTextureUsage;
		try {`+body+`} finally { d.destroy(); }
	})()`); got != want {
		t.Errorf("got %q, want %q\n%s", got, want, body)
	}
}

func TestWebGPUAdapter(t *testing.T) {
	p := fingerprintPage(t, Options{WebGPU: func() (gpu.Driver, error) { return soft.New(), nil }})
	webGPUCheck(t, p, `
		const forced = await navigator.gpu.requestAdapter({forceFallbackAdapter:true});
		const out = [a instanceof GPUAdapter, a.info instanceof GPUAdapterInfo, a.info.isFallbackAdapter,
			forced.info.isFallbackAdapter, a.limits.maxComputeWorkgroupSizeX >= 256,
			d.adapterInfo === a.info, d.label, q.label, q === d.queue, d instanceof EventTarget,
			a.features instanceof GPUSupportedFeatures, Array.from(a.features).length === a.features.size];
		d.label = "renamed"; out.push(d.label);
		for (const desc of [{requiredLimits:{maxBindGroups:99}}, {requiredFeatures:["unsupported"]}]) {
			try {await forced.requestDevice(desc)} catch(e) {out.push(e.name)}
		}
		const lost = d.lost;
		d.destroy(); d.destroy();
		const info = await lost;
		return [...out, lost === d.lost, info instanceof GPUDeviceLostInfo, info.reason];
	`, "true,true,true,true,true,true,example,commands,true,true,true,true,renamed,OperationError,TypeError,true,true,destroyed")
}

func TestWebGPUMapping(t *testing.T) {
	p := fingerprintPage(t, Options{})
	webGPUCheck(t, p, `
		const b = d.createBuffer({size:24, usage:U.COPY_SRC|U.COPY_DST, mappedAtCreation:true});
		const m = b.getMappedRange(0, 8), n = b.getMappedRange(16);
		const out = [b.mapState, m.byteLength, n.byteLength];
		new Uint32Array(m).set([42, 1]);
		new Uint32Array(n).set([8, 99]);
		for (const f of [()=>b.getMappedRange(0,4), ()=>b.getMappedRange(4,4), ()=>m.transfer(),
			()=>structuredClone(m, {transfer:[m]})]) {
			try { f(); out.push('unexpected') } catch(e) { out.push(e.name) }
		}
		b.unmap(); out.push(b.mapState, m.byteLength, n.byteLength);
		q.writeBuffer(b, 8, new Uint32Array([0,1,2,3,4]).subarray(1), 1, 2);
		const r = d.createBuffer({size:24, usage:U.MAP_READ | U.COPY_DST});
		const e = d.createCommandEncoder();
		e.copyBufferToBuffer(b, 0, r, 0, 24);
		q.submit([e.finish()]);
		const pending = r.mapAsync(GPUMapMode.READ);
		out.push(r.mapState);
		await pending;
		const range = r.getMappedRange();
		out.push(r.mapState, ...new Uint32Array(range));
		new Uint32Array(range)[2] = 77;
		r.unmap();
		const canceled = r.mapAsync(GPUMapMode.READ);
		r.unmap();
		try { await canceled } catch(err) { out.push(err.name) }
		await r.mapAsync(GPUMapMode.READ, 8, 8);
		const second = r.getMappedRange(8, 8);
		out.push(...new Uint32Array(second));
		r.destroy();
		return [...out, range.byteLength, second.byteLength, r.mapState];
	`, "mapped,8,8,OperationError,OperationError,TypeError,TypeError,unmapped,0,0,pending,mapped,42,1,2,3,8,99,AbortError,2,3,0,0,unmapped")
}

func TestWebGPUCompute(t *testing.T) {
	p := fingerprintPage(t, Options{})
	webGPUCheck(t, p, `
		const data = d.createBuffer({size:28,usage:U.STORAGE | U.COPY_SRC | U.COPY_DST});
		const dst = d.createBuffer({size:28,usage:U.COPY_DST | U.MAP_READ});
		q.writeBuffer(data, 0, new Uint32Array([3,5,7,11,13,17,19]));
		const module = d.createShaderModule({code:
			'override k: u32 = 1; @group(0) @binding(0) var<storage,read_write> numbers: array<u32>;' +
			'@compute @workgroup_size(4) fn run(@builtin(global_invocation_id) id: vec3u) {' +
			'  if (id.x < arrayLength(&numbers)) { numbers[id.x] = numbers[id.x] * k + id.x; } }'});
		const compiler = await module.getCompilationInfo();
		if (compiler.messages.length) return compiler.messages[0].message;
		const pipeline = await d.createComputePipelineAsync({layout:"auto",compute:{module,constants:{k:3}}});
		const bg = d.createBindGroup({layout:pipeline.getBindGroupLayout(0),entries:[{binding:0,resource:{buffer:data}}]});
		d.pushErrorScope("validation");
		const e = d.createCommandEncoder();
		const p = e.beginComputePass();
		p.setPipeline(pipeline); p.setBindGroup(0,bg); p.dispatchWorkgroups(2); p.end();
		e.copyBufferToBuffer(data, dst);
		const commands = e.finish();
		q.submit([commands]); await q.onSubmittedWorkDone();
		const error = await d.popErrorScope();
		if(error) return error.message;
		await dst.mapAsync(GPUMapMode.READ);
		const out = Array.from(new Uint32Array(dst.getMappedRange()));
		dst.unmap();
		d.pushErrorScope("validation");
		q.submit([commands]);
		return [...out, (await d.popErrorScope()) instanceof GPUValidationError];
	`, "9,16,23,36,43,56,63,true")
}

func TestWebGPUCanvas(t *testing.T) {
	p := fingerprintPage(t, Options{})
	webGPUCheck(t, p, `
		const vs = d.createShaderModule({code:
			'@vertex fn main(@builtin(vertex_index) i:u32)->@builtin(position) vec4f {' +
			' let xy = array(vec2f(-1,-1),vec2f(3,-1),vec2f(-1,3)); return vec4f(xy[i],0,1); }'});
		const fs = d.createShaderModule({code:
			'@fragment fn main(@builtin(position) p:vec4f)->@location(0) vec4f {' +
			' return select(vec4f(0,1,0,1),vec4f(1,0,0,1),p.y<1); }'});
		const format = navigator.gpu.getPreferredCanvasFormat();
		const pipeline = await d.createRenderPipelineAsync({layout:"auto",vertex:{module:vs},
			fragment:{module:fs,targets:[{format}]}});
		const out = [];
		for (const c of [document.createElement("canvas"), new OffscreenCanvas(2,2)]) {
			c.width=c.height=2;
			const g = c.getContext("webgpu");
			g.configure({device:d,format});
			const config = g.getConfiguration(), tex = g.getCurrentTexture();
			out.push(g === c.getContext("webgpu"), !c.getContext("2d"), config.device === d, config.format===format,
				tex === g.getCurrentTexture(), tex.width, tex.height);
			const e=d.createCommandEncoder();
			const pass=e.beginRenderPass({colorAttachments:[{view:tex.createView(),loadOp:"clear",storeOp:"store"}]});
			pass.setPipeline(pipeline); pass.draw(3); pass.end();
			q.submit([e.finish()]);
			const x = new OffscreenCanvas(2,2).getContext("2d");
			x.drawImage(c,0,0);
			out.push(...x.getImageData(1,0,1,2).data);
			await new Promise(resolve=>requestAnimationFrame(()=>requestAnimationFrame(resolve)));
			out.push(g.getCurrentTexture()!==tex);
			c.width=3;
			out.push(g.getCurrentTexture().width);
			g.unconfigure();
			out.push(g.getConfiguration()===null);
		}
		return out;
	`, "true,true,true,true,true,2,2,255,0,0,255,0,255,0,255,true,3,true,true,true,true,true,true,2,2,255,0,0,255,0,255,0,255,true,3,true")
}

func TestWebGPUTextureCopy(t *testing.T) {
	p := fingerprintPage(t, Options{})
	webGPUCheck(t, p, `
		const t = d.createTexture({size:[1,2],format:'bgra8unorm',usage:T.COPY_DST|T.COPY_SRC|T.RENDER_ATTACHMENT});
		const src = new ImageData(new Uint8ClampedArray([5,10,15,255, 20,25,30,255]),1,2);
		q.copyExternalImageToTexture({source:src,flipY:true},{texture:t},[1,2]);
		const r = d.createBuffer({size:260,usage:U.MAP_READ|U.COPY_DST});
		const e=d.createCommandEncoder();
		e.copyTextureToBuffer({texture:t},{buffer:r,bytesPerRow:256},[1,2]);
		q.submit([e.finish()]);
		await r.mapAsync(GPUMapMode.READ);
		const bytes = new Uint8Array(r.getMappedRange());
		return [...bytes.slice(0,5),...bytes.slice(255)];
	`, "30,25,20,255,0,0,15,10,5,255")
}

func TestWebGPUErrors(t *testing.T) {
	p := fingerprintPage(t, Options{})
	webGPUCheck(t, p, `
		const out = [];
		d.pushErrorScope('validation');
		d.pushErrorScope('out-of-memory');
		const module=d.createShaderModule({code:'// 🟠\n@compute @workgroup_size(1) fn test() { mistake(); }'});
		const report=await module.getCompilationInfo(), msg=report.messages[0];
		out.push(report instanceof GPUCompilationInfo, Object.isFrozen(report.messages), msg instanceof GPUCompilationMessage,
			msg.type,msg.lineNum,msg.offset===msg.linePos+5, await d.popErrorScope()===null,
			(await d.popErrorScope()) instanceof GPUValidationError);
		try { await d.popErrorScope() } catch(e){out.push(e.name)}
		try { await d.createComputePipelineAsync({layout:'auto',compute:{module}}) }
		catch(e) {out.push(e instanceof GPUPipelineError, e.reason)}
		const event = new Promise(resolve=>d.onuncapturederror=resolve);
		const bad = d.createBuffer({size:4,usage:U.MAP_READ|U.STORAGE});
		const ev = await event;
		return [...out, bad instanceof GPUBuffer, ev instanceof GPUUncapturedErrorEvent, ev.isTrusted,
			ev.target===d, ev.error instanceof GPUValidationError];
	`, "true,true,true,error,2,true,true,true,OperationError,true,validation,true,true,true,true,true")
}

func TestWebGPUWorker(t *testing.T) {
	p := fingerprintPage(t, Options{})
	got := await(t, p, `(async()=>{
	  const canvas=document.createElement("canvas");
	  canvas.width=canvas.height=3;
	  const off=canvas.transferControlToOffscreen();
	  const src='onmessage = async ({data: c}) => {try {'+
	      'const a=await navigator.gpu.requestAdapter(), d=await a.requestDevice();'+
	      'const g=c.getContext("webgpu"); g.configure({device:d,format:"rgba8unorm"});'+
	      'const e=d.createCommandEncoder();'+
	      'e.beginRenderPass({colorAttachments:[{view:g.getCurrentTexture().createView(),'+
	      'clearValue:[1,0,1,1],loadOp:"clear",storeOp:"store"}]}).end();'+
	      'd.queue.submit([e.finish()]); await d.queue.onSubmittedWorkDone();'+
	      'postMessage([c instanceof OffscreenCanvas, g.canvas===c,c.width,c.height]);'+
	      '}catch(e){postMessage(e.name+" "+e.message)}}';
	  const w=new Worker(URL.createObjectURL(new Blob([src],{type:'text/javascript'})));
	  const msg=new Promise(resolve=>{w.onmessage=e=>resolve(e.data);w.onerror=e=>resolve(e.message)});
	  w.postMessage(off,[off]);
	  const out=[off.width,off.height];
	  for(const test of [()=>off.getContext("webgpu"),()=>canvas.getContext("2d"),()=>w.postMessage(off,[off])]) {
	    try {test()} catch(e){out.push(e.name)}
	  }
	  out.push(await msg);
	  const x=new OffscreenCanvas(3,3).getContext("2d");
	  for(let i=0;i<300&&!x.getImageData(1,1,1,1).data[3];i++) { // (until the worker's frame is there)
	    await new Promise(requestAnimationFrame);
	    x.drawImage(canvas,0,0);
	  }
	  w.terminate();
	  return [...out,...x.getImageData(1,1,1,1).data];
	})()`)
	if want := "0,0,InvalidStateError,InvalidStateError,DataCloneError,true,true,3,3,255,0,255,255"; got != want {
		t.Errorf("worker draw = %q, want %q", got, want)
	}
}

func TestWebGPUPrimitiveIndex(t *testing.T) {
	p := fingerprintPage(t, Options{})
	webGPUCheck(t, p, `
	const code = 'enable primitive_index; ' +
	  'struct V { @builtin(position) pos:vec4f, @location(0) @interpolate(flat) id:u32 } ' +
	  '@vertex fn vs(@builtin(vertex_index) v:u32, @builtin(instance_index) i:u32) -> V {' +
	  '  let xy=array(vec2f(-2,0),vec2f(2,0),vec2f(-2,1),vec2f(-2,1),vec2f(2,0),vec2f(2,1));' +
	  '  if (v < 3u) { return V(vec4f(8,8,0,1),i); }' +
	  '  return V(vec4f(xy[v-3u]+vec2f(0,f32(i)-4.0),0,1),i); }' +
	  '@fragment fn fs(input: V, @builtin(primitive_index) n:u32) -> @location(0) u32 { return input.id*10u+n; }';
	d.pushErrorScope('validation');
	const invalid=d.createShaderModule({code});
	const error = await d.popErrorScope();
	const adapter=await navigator.gpu.requestAdapter();
	const requiredFeatures=['primitive-index','indirect-first-instance'];
	const device=await adapter.requestDevice({requiredFeatures});
	try {
	  const out=[a.features.has('primitive-index'),d.features.has('primitive-index'),
	    error instanceof GPUValidationError, (await invalid.getCompilationInfo()).messages.length,
	    requiredFeatures.every(f=>device.features.has(f))];
	  device.pushErrorScope('validation');
	  const module=device.createShaderModule({code});
	  const format='r32uint';
	  const pipeline=await device.createRenderPipelineAsync({
	    layout:'auto',vertex:{module},fragment:{module,targets:[{format}]}
	  });
	  const texture=device.createTexture({format,size:[4,4],usage:T.RENDER_ATTACHMENT|T.COPY_SRC});
	  const target=device.createBuffer({size:1024,usage:U.COPY_DST|U.MAP_READ});
	  const args=device.createBuffer({size:16,usage:U.INDIRECT|U.COPY_DST});
	  device.queue.writeBuffer(args,0,new Uint32Array([9,2,0,3]));
	  const e=device.createCommandEncoder();
	  const pass=e.beginRenderPass({colorAttachments:[{view:texture.createView(),loadOp:'clear',storeOp:'store'}]});
	  pass.setPipeline(pipeline);
	  pass.drawIndirect(args,0);
	  pass.end();
	  e.copyTextureToBuffer({texture},{buffer:target,bytesPerRow:256},[4,4]);
	  device.queue.submit([e.finish()]);
	  const err=await device.popErrorScope();
	  if (err) return err.message;
	  await target.mapAsync(GPUMapMode.READ);
	  const ids=new Uint32Array(target.getMappedRange());
	  for(let i=0;i<4;i++) out.push([...new Set(ids.slice(i*64,i*64+4))].sort().join('/'));
	  return out;
	} finally {device.destroy()}
	`, "true,false,true,1,true,42,41,32,31")
}

func TestWebGPUTimestamps(t *testing.T) {
	p := fingerprintPage(t, Options{})
	webGPUCheck(t, p, `
	d.pushErrorScope("validation");
	d.createQuerySet({type:"timestamp",count:5});
	const out = [a.features.has("timestamp-query"), !d.features.has("timestamp-query"),
	  await d.popErrorScope() instanceof GPUValidationError];
	const adapter=await navigator.gpu.requestAdapter();
	const dev=await adapter.requestDevice({requiredFeatures:["timestamp-query"]});
	try {
	  const querySet=dev.createQuerySet({type:"timestamp",count:5});
	  const occlusion=dev.createQuerySet({type:"occlusion",count:5});
	  const result=dev.createBuffer({size:40,usage:U.QUERY_RESOLVE|U.COPY_SRC});
	  const readback=dev.createBuffer({size:40,usage:U.MAP_READ|U.COPY_DST});
	  for (const timestampWrites of [{querySet}, {querySet:occlusion,endOfPassWriteIndex:1},
	      {querySet,beginningOfPassWriteIndex:1,endOfPassWriteIndex:1}, {querySet,endOfPassWriteIndex:5}]) {
	    dev.pushErrorScope("validation");
	    const bad=dev.createCommandEncoder();
	    bad.beginComputePass({timestampWrites}).end();
	    bad.finish();
	    out.push(await dev.popErrorScope() instanceof GPUValidationError);
	  }
	  const e=dev.createCommandEncoder();
	  e.beginComputePass({timestampWrites:{querySet,beginningOfPassWriteIndex:0}}).end();
	  const tex=dev.createTexture({format:'rgba8unorm',size:[400,400],usage:T.RENDER_ATTACHMENT});
	  e.beginRenderPass({
	    colorAttachments:[{view:tex.createView(),loadOp:'clear',clearValue:[0,0,1,1],storeOp:'store'}],
	    timestampWrites:{querySet,beginningOfPassWriteIndex:1,endOfPassWriteIndex:2}
	  }).end();
	  e.beginComputePass({timestampWrites:{querySet,endOfPassWriteIndex:3}}).end();
	  e.resolveQuerySet(querySet,0,5,result,0);
	  e.copyBufferToBuffer(result,0,readback,0,40);
	  dev.queue.submit([e.finish()]);
	  await readback.mapAsync(GPUMapMode.READ);
	  const ts=Array.from(new BigUint64Array(readback.getMappedRange()), Number);
	  out.push(ts[4]===0,ts.slice(0,4).every((v,i)=>v>0 && v%100000===0 && (i===0||ts[i-1]<=v)));
	  return out;
	} finally {dev.destroy()}
	`, "true,true,true,true,true,true,true,true,true")
}

func TestWebGPUBGRAStorage(t *testing.T) {
	p := fingerprintPage(t, Options{})
	webGPUCheck(t, p, `
	  d.pushErrorScope("validation");
	  d.createTexture({format:"bgra8unorm",usage:T.STORAGE_BINDING,size:[2,1]});
	  const out=[await d.popErrorScope() instanceof GPUValidationError];
	  const dev=await (await navigator.gpu.requestAdapter()).requestDevice({requiredFeatures:["bgra8unorm-storage"]});
	  try {
	    const canvas = new OffscreenCanvas(2,1);
	    const ctx=canvas.getContext("webgpu");
	    ctx.configure({device:dev,format:"bgra8unorm",usage:T.STORAGE_BINDING|T.COPY_SRC});
	    const shader=dev.createShaderModule({code:
	      '@group(0) @binding(0) var output:texture_storage_2d<bgra8unorm,write>;'+
	      '@compute @workgroup_size(2) fn main(@builtin(global_invocation_id) id:vec3u) {'+
	      ' textureStore(output,id.xy,vec4f(1.0,0.0,f32(id.x),1.0)); }'});
	    const pipeline=await dev.createComputePipelineAsync({layout:"auto",compute:{module:shader}});
	    dev.pushErrorScope("validation");
	    const tex=ctx.getCurrentTexture();
	    const group=dev.createBindGroup({layout:pipeline.getBindGroupLayout(0),entries:[{binding:0,resource:tex.createView()}]});
	    const read=dev.createBuffer({size:8,usage:U.COPY_DST|U.MAP_READ});
	    const e=dev.createCommandEncoder();
	    const pass=e.beginComputePass();
	    pass.setPipeline(pipeline);pass.setBindGroup(0,group);pass.dispatchWorkgroups(1);pass.end();
	    e.copyTextureToBuffer({texture:tex},{buffer:read},[2,1]);
	    dev.queue.submit([e.finish()]);
	    const err=await dev.popErrorScope();
	    if(err) return err.message;
	    const target=new OffscreenCanvas(2,1).getContext('2d');
	    target.drawImage(canvas,0,0);
	    out.push(...target.getImageData(0,0,2,1).data);
	    await read.mapAsync(GPUMapMode.READ);
	    out.push(...new Uint8Array(read.getMappedRange()));
	    return out;
	  } finally {dev.destroy()}
	`, "true,255,0,0,255,255,0,255,255,0,0,255,255,255,0,255,255")
}

// Exercise both front ends on the selected driver, including their
// opposite canvas origins and the BGRA presentation format.
func TestWebGPUWebGLInterop(t *testing.T) {
	opens := 0
	p := fingerprintPage(t, Options{WebGPU: func() (gpu.Driver, error) {
		opens++
		return openGPU(defaultGPU, false), nil
	}})
	webGPUCheck(t, p, `
        const source=document.createElement("canvas");
        source.width=1;source.height=2;
        const gl=source.getContext("webgl2",{antialias:false,preserveDrawingBuffer:true});
        gl.clearColor(1,0,0,1);
        gl.clear(gl.COLOR_BUFFER_BIT);
        gl.enable(gl.SCISSOR_TEST);
        gl.scissor(0,0,1,1);
        gl.clearColor(0,0,1,1);
        gl.clear(gl.COLOR_BUFFER_BIT);
        const canvas=new OffscreenCanvas(1,2);
        const ctx=canvas.getContext("webgpu");
        ctx.configure({device:d,format:"bgra8unorm",usage:T.RENDER_ATTACHMENT|T.COPY_DST});
        d.pushErrorScope("validation");
        q.copyExternalImageToTexture({source},{texture:ctx.getCurrentTexture()},[1,2]);
        const texture=gl.createTexture();
        gl.bindTexture(gl.TEXTURE_2D,texture);
        gl.texImage2D(gl.TEXTURE_2D,0,gl.RGBA,gl.RGBA,gl.UNSIGNED_BYTE,canvas);
        gl.bindFramebuffer(gl.FRAMEBUFFER,gl.createFramebuffer());
        gl.framebufferTexture2D(gl.FRAMEBUFFER,gl.COLOR_ATTACHMENT0,gl.TEXTURE_2D,texture,0);
        const pixels=new Uint8Array(8);
        gl.readPixels(0,0,1,2,gl.RGBA,gl.UNSIGNED_BYTE,pixels);
        return [gl.getError(),(await d.popErrorScope())?.message,...pixels];
    `, "0,,255,0,0,255,0,0,255,255")
	if opens != 2 {
		t.Errorf("WebGPU factory called %d times, want one adapter and one WebGL context", opens)
	}
}

// VideoFrame uploads snapshot the pixels, so closing the frame after the
// queue call must not affect a subsequent read of the destination.
func TestWebGPUVideoFrameCopy(t *testing.T) {
	p := fingerprintPage(t, Options{})
	eval(t, p, vfSetup)
	webGPUCheck(t, p, `
		const source=i420();
		const texture=d.createTexture({size:[4,2],format:"rgba8unorm",
			usage:T.COPY_DST|T.COPY_SRC|T.RENDER_ATTACHMENT});
		q.copyExternalImageToTexture({source},{texture},[4,2]);
		source.close();
		const buf=d.createBuffer({size:16,usage:U.MAP_READ|U.COPY_DST});
		const encoder=d.createCommandEncoder();
		encoder.copyTextureToBuffer({texture},{buffer:buf},[4,1]);
		q.submit([encoder.finish()]);
		await buf.mapAsync(GPUMapMode.READ);
		let error;
		try {q.copyExternalImageToTexture({source},{texture},[4,2])} catch(e) {error=e.name}
		return [error,...new Uint8Array(buf.getMappedRange())];
	`, "InvalidStateError,255,255,255,255,255,255,255,255,0,0,0,255,0,0,0,255")
}
