package js

import "testing"

func TestImmutableTransfer(t *testing.T) {
	r := New()
	re := r.Realm()
	data := []byte{1, 2, 3, 4}
	src := re.NewArrayBuffer(data)
	if err := re.Global().DefineValue(r.Atom("src"), src.Value(), Writable); err != nil {
		t.Fatal(err)
	}
	dst := mustRun(t, re, `
		const old = new Uint8Array(src);
		const buf = src.transferToImmutable(8);
		const bytes = new Uint8Array(buf);
		if (old.length || !buf.immutable || buf.resizable) throw Error("transfer");
		buf`).Object()
	if !src.IsDetached() || dst.Detach() == nil {
		t.Fatal("wrong detachability")
	}
	data[0] = 123
	for _, o := range []*Object{dst, mustRun(t, re, "bytes").Object(), mustRun(t, re, "new DataView(buf)").Object()} {
		b, ok := o.Bytes()
		if !ok || len(b) != 8 || b[0] != 1 || b[4] != 0 {
			t.Fatalf("unexpected data: %v", b)
		}
		b[0] = 32
	}
	if _, ok := mustRun(t, re, "new Float32Array(buf)").Object().Float32Bits(); ok {
		t.Fatal("writable float alias")
	}
	if v := mustRun(t, re, "bytes[0]").Float(); v != 1 {
		t.Fatal(v)
	}
}

func TestImmutableWrites(t *testing.T) {
	got := runJS(t, `
		const b = new ArrayBuffer(8).transferToImmutable(), a=new Uint8Array(b), view=new DataView(b);
		let calls=0, caught=0;
		const v = { valueOf(){ calls++; return 2; } };
		function store(a,x) { 'use strict'; a[0]=x; }
		const m = new Uint8Array(8);
		for(let i=0;i<1000;i++) store(m,i);
		for (const fn of [
			()=>store(a,v), ()=>view.setInt32(v, v), ()=>a.set([],v), ()=>a.fill(v), ()=>a.copyWithin(v,0),
			()=>Atomics.add(a,v,1), ()=>a.setFromHex("03"), ()=>a.setFromBase64("Aw=="), ()=>b.transfer()
		]) {
			try { fn(); } catch(e) { if (e instanceof TypeError) caught++; else throw e; }
		}
		const desc=Object.getOwnPropertyDescriptor(a,0);
		[calls,caught,desc.writable,desc.configurable,Reflect.set(a,0,v),Reflect.defineProperty(a,0,{value:0}),
			Reflect.defineProperty(a,0,{value:1}),a[0],a.subarray(0).buffer===b,a.slice().buffer.immutable].join()`)
	if got != "0,9,false,false,false,true,false,0,true,false" {
		t.Fatal(got)
	}
}

func TestImmutableResizeAndSpecies(t *testing.T) {
	got := runJS(t, `
		const log=[];
		const b=new ArrayBuffer(4,{maxByteLength:8});
		try { b.sliceToImmutable(3,{valueOf(){b.resize(0); return 4;}}); }
		catch(e){ log.push(e.name); }
		const a=new Uint8Array(new ArrayBuffer(1).transferToImmutable());
		function C() { log.push("new"); return a; }
		try { Uint8Array.from.call(C,{length:1,get 0(){log.push("read"); return 1;}}); }
		catch(e){ log.push(e.name); }
		const src=new Uint8Array([8]);
		src.constructor={ [Symbol.species]:C };
		try { src.map(v=>{log.push("map"); return v}) } catch(e) { log.push(e.name); }
		log.join()`)
	if got != "RangeError,new,TypeError,new,TypeError" {
		t.Fatal(got)
	}
}
