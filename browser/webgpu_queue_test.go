package browser

import (
	"fmt"
	"testing"
	"time"

	"github.com/adrianliechti/scout/gpu"
	"github.com/adrianliechti/scout/gpu/soft"
)

type fencedGPU struct {
	*soft.Driver
	fences chan *gpu.Fence
}

func (f *fencedGPU) Fence() *gpu.Fence {
	signal := &gpu.Fence{Done: make(chan struct{})}
	f.fences <- signal
	return signal
}

func TestWebGPUQueueCompletion(t *testing.T) {
	fences := make(chan *gpu.Fence, 3)
	p := fingerprintPage(t, Options{WebGPU: func() (gpu.Driver, error) { return &fencedGPU{soft.New(), fences}, nil }})
	eval(t, p, `globalThis.done=[];
 navigator.gpu.requestAdapter().then(a=>a.requestDevice()).then(d=>{
   const b=d.createBuffer({size:4,usage:GPUBufferUsage.MAP_READ});
   b.mapAsync(GPUMapMode.READ).then(()=>done.push(b.mapState));
   d.queue.onSubmittedWorkDone().then(()=>done.push("one"));
   d.queue.onSubmittedWorkDone().then(()=>done.push("two"));
   done.push("submitted");
 })`)
	next := func() *gpu.Fence {
		select {
		case f := <-fences:
			return f
		case <-time.After(3 * time.Second):
			t.Fatal("queue blocked the page")
			return nil
		}
	}
	a, b, c := next(), next(), next()
	close(c.Done)
	close(b.Done)
	if v := eval(t, p, `done.join(",")`); v != "submitted" {
		t.Errorf("out-of-order completion: %s", v)
	}
	close(a.Done)
	if got := await(t, p, `new Promise(resolve=>{function check(){if (done.length===4) resolve(done.join(","));else setTimeout(check,1)} check()})`); got != "submitted,mapped,one,two" {
		t.Errorf("completion = %s", got)
	}
}

func TestWebGPUCanvasLifetime(t *testing.T) {
	p := fingerprintPage(t, Options{})
	webGPUCheck(t, p, `
  const c = document.createElement("canvas");
  c.width=c.height=2;
  const g=c.getContext("webgpu");
  g.configure({format:"rgba8unorm",device:d});
  const snap=new OffscreenCanvas(2,2).getContext("2d");
  const pixel=()=>{snap.drawImage(c,0,0);return Array.from(snap.getImageData(0,0,1,1).data).join(":")};
  function draw(color){
    const t=g.getCurrentTexture(), enc=d.createCommandEncoder();
    enc.beginRenderPass({colorAttachments:[{view:t.createView(),loadOp:"clear",clearValue:color,storeOp:"store"}]}).end();
    q.submit([enc.finish()]);
    return t;
  }
  const first=draw([1,0,0,0]);
  await new Promise(r=>requestAnimationFrame(()=>requestAnimationFrame(r)));
  d.pushErrorScope("validation"); first.createView();
  const invalid=await d.popErrorScope();
  const out=[invalid instanceof GPUValidationError,pixel()];
  draw([0,1,0,0]).destroy();
  out.push(pixel());
  await new Promise(r=>requestAnimationFrame(()=>requestAnimationFrame(r)));
  draw([0,0,1,0]); d.destroy();
  return [...out,pixel()];
 `, "true,255:0:0:255,0:255:0:255,0:0:255:255")
}

// The GPU must check counts, index alignment and addressable vertices
// after a producer has run, including when several draws share a pass.
func TestWebGPUIndexedIndirect(t *testing.T) {
	p := fingerprintPage(t, Options{})
	for _, first := range []bool{false, true} {
		body := fmt.Sprintf(`
  const a=await navigator.gpu.requestAdapter(),d=await a.requestDevice({requiredFeatures:%s}),q=d.queue;
  const c=new OffscreenCanvas(1,1),g=c.getContext("webgpu");
  g.configure({format:"rgba8unorm",device:d});
  const read=new OffscreenCanvas(1,1).getContext("2d");
  const mod=d.createShaderModule({code:[
   "struct V { @builtin(position) p:vec4f, @location(0) color:vec4f }",
   "@vertex fn vs(@location(0) pos:vec2f,@location(1) col:vec4f,@builtin(instance_index) i:u32)->V {",
   " return V(vec4f(pos,0,1),vec4f(col.rg,f32(i),1));}",
   "@fragment fn fs(v:V)->@location(0) vec4f{return v.color;}",
   "@group(0) @binding(0) var<storage,read_write> args:array<u32>;",
   "@compute @workgroup_size(1) fn fill(){args[1]=3u;}"
  ].join("\n")});
  const pipe=d.createRenderPipeline({layout:"auto",vertex:{module:mod,entryPoint:"vs",buffers:[
   {arrayStride:8,attributes:[{shaderLocation:0,offset:0,format:"float32x2"}]},
   {arrayStride:4,stepMode:"instance",attributes:[{shaderLocation:1,offset:0,format:"unorm8x4"}]}]},
   fragment:{module:mod,entryPoint:"fs",targets:[{format:"rgba8unorm"}]}});
  const compute=d.createComputePipeline({layout:"auto",compute:{module:mod,entryPoint:"fill"}});
  const buf=(data,usage)=>{const b=d.createBuffer({usage:usage|U.COPY_DST,size:data.byteLength}); q.writeBuffer(b,0,data);return b};
  const pos=buf(new Float32Array([-1,-1,3,-1,-1,3]),U.VERTEX);
  const colors=buf(new Uint8Array([255,0,0,255,0,255,0,255]),U.VERTEX);
  const result=[];
  for (const fmt of ['uint16','uint32']) {
   const I=fmt==='uint16'?Uint16Array:Uint32Array;
   const ind=buf(new I([5,5,5,5,9,1,2,3,4,5]),U.INDEX);
   for (const [count,n,start,base,instance] of [
     [3,1,1,-1,0],[3,1,1,-1,1],[3,1,1,-1,2],[3,1,1,0,0],[3,1,0,-1,0],
     [3,1,2,-1,0],[3,1,1,-2,0],[0xffffffff,1,1,-1,0],[3,0xffffffff,1,-1,0],
   ]) {
     const params=buf(new Uint32Array([17,0,n,start,base,instance,3,1,1,99,0]),U.INDIRECT|U.STORAGE);
     const enc=d.createCommandEncoder();
     if(count===3){
      const cp=enc.beginComputePass();cp.setPipeline(compute);
      cp.setBindGroup(0,d.createBindGroup({layout:compute.getBindGroupLayout(0),entries:[{binding:0,resource:{buffer:params}}]}));
      cp.dispatchWorkgroups(1);cp.end();
     }else q.writeBuffer(params,4,new Uint32Array([count]));
     const p=enc.beginRenderPass({colorAttachments:[{view:g.getCurrentTexture().createView(),loadOp:"clear",storeOp:"store"}]});
     p.setPipeline(pipe);p.setVertexBuffer(0,pos);p.setVertexBuffer(1,colors);
     p.setIndexBuffer(ind,fmt,4*I.BYTES_PER_ELEMENT,4*I.BYTES_PER_ELEMENT);
     p.drawIndexedIndirect(params,4);p.drawIndexedIndirect(params,24);
     p.end();q.submit([enc.finish()]);
     read.drawImage(c,0,0);
     result.push(Array.from(read.getImageData(0,0,1,1).data.slice(0,3)).join(":"));
   }
  }
  d.destroy();return result;
  `, map[bool]string{false: "[]", true: `["indirect-first-instance"]`}[first])
		second := "0:0:0"
		if first {
			second = "0:255:255"
		}
		row := "255:0:0," + second + ",0:0:0,0:0:0,0:0:0,0:0:0,0:0:0,0:0:0,0:0:0"
		webGPUCheck(t, p, "{"+body+"}", row+","+row)
	}
}
