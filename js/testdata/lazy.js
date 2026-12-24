// Functions that are compiled when they are called (lazy_code.go): what they
// use of the functions around them, and what keeps them from being left.
var out=[]; const log=(...a)=>out.push(a.map(x=>{try{return typeof x==="function"?"fn "+x.name:JSON.stringify(x)??String(x)}catch{return String(x)}}).join(" "));
// a sloppy eval that comes after functions which use the name it adds
function late(){ var inner=()=>{ return typeof added }; eval("var added=1"); return inner() }
log(late());
// in the parameters of an arrow function
{ const f=(a=eval("var p=5;1"),b=()=>{ return typeof p })=>{ return [a,b()] }; log(f()) }
// with
{ const o={w:7}; with(o){ var fw=function(){ return w } } log(fw()); o.w=8; log(fw()) }
// strict eval beside
(function(){ "use strict"; let z=3; const other=()=>{ return z++ }; other(); log(eval("z"),other(),z) })();
// default parameters with functions, patterns, rest, own name, arguments mapped
function dp(a,{b=()=>{ return a+arguments.length },c}={},...r){ a++; return [a,b(),c,r.length,dp.length,dp.name] }
log(dp(1),dp(1,{c:2},3,4));
function mapped(a,b){ arguments[0]=9; b=8; return [a,arguments[1],(()=>{ return a+arguments[0] })()] }
log(mapped(1,2));
// closures in loops, tdz, const
const fs=[]; for(let i=0;i<3;i++) fs.push(()=>{ return i++ }); log(fs.map(f=>f()),fs.map(f=>f()));
try{ (()=>{ const u=()=>{ return later }; u(); let later=1 })() }catch(e){ log(e.name,e.message) }
try{ (()=>{ const k=1; const u=()=>{ k=2 }; u() })() }catch(e){ log(e.name,e.message) }
// classes: super() in an arrow, new.target, private methods and static, accessors, fields with functions
class B{ constructor(){ this.b=1; this.nt=new.target.name } get g(){ return this.b } static s(){ return this.name } }
class D extends B{ f=()=>{ return super.g+this.#q() }; #q(){ return D.#st } static #st=40; constructor(){ const s=()=>{ super(); return new.target.name }; const n=s(); this.n=n } static s(){ return super.s()+"!" } has(o){ return #q in o } }
const d=new D; log(d,d.f(),D.s(),d.has(d),d.has({}));
// tagged templates: one object for each place
const tag=s=>s; const tt=()=>{ return tag`x` }; log(tt()===tt());
// recursion, generators in generators, async arrows, labels
const fib=function me(n){ return n<2?n:me(n-1)+me(n-2) }; log(fib(15),fib.name);
const gg=function*(){ const i=function*(){ yield* [1,2]; return 3 }; const r=yield* i(); yield r }; log([...gg()]);
const aa=async(x,{y}={y:2})=>{ for await(const v of [x,y]) x+=await v; return x }; log(aa(1) instanceof Promise);
log(String(dp).length,String(aa).length,Object.getOwnPropertyDescriptor(B.prototype,"g").get.toString().length);
// errors in functions that are left for later
for(const src of ["function f(){ /*"+"-".repeat(300)+"*/ let a; let a }","function f(){ /*"+"-".repeat(300)+"*/ this.#x }","function f(){ /*"+"-".repeat(300)+"*/ break }","class A{ m(){ /*"+"-".repeat(300)+"*/ this.#y } }\n;","class A{ #y; m(){ /*"+"-".repeat(300)+"*/ this.#y } }","function f(){ /*"+"-".repeat(300)+"*/ 'use strict'; with(a){} }","()=>{ /*"+"-".repeat(300)+"*/ super.x }"])
  try{ (0,eval)(src+";"+"/*"+"-".repeat(1200)+"*/"); log("ok") }catch(e){ log(e.name,e.message) }

// names and places in stack traces, of functions that are parsed on their own
const at=f=>{ try{ f(); return "none" }catch(e){ return e.stack.split("\n").filter(l=>/test\.js|Array/.test(l)).slice(1,5).map(l=>l.trim().replace(/\(?[^ (]*:(\d+):(\d+)\)?/,"@$1:$2")).join(" | ") } };
const ns={}; ns.a={}; ns.a.b=function(){
	return (() => {
		const inner=function(){ return [1].map(x=>{
			return x.foo.bar }) };
		return inner() })() };
log(at(ns.a.b));
ns.list=[function(){ null.x },()=>{ null.x }]; ns.o={ m(){ null.x }, p:function(){ null.x }, q:()=>{ null.x }, ["c"+1]:function(){ null.x }, get g(){ null.x } };
log(at(ns.list[0]),at(ns.list[1]),at(ns.o.m),at(ns.o.p),at(ns.o.q),at(ns.o.c1),at(()=>ns.o.g));
ns.wrap=function(){ var self=this; self.k=function(){ var h=()=>{ self.deep=function(){ null.x }; self.deep() }; h() }; self.k() }; log(at(()=>new ns.wrap));
class Q{ static make(){ return class{ run(){ return (()=>{ null.x })() } } } } log(at(()=>new(Q.make())().run()));
// what is known of a function before it is called
log([function(a,b){},(a,b=1,c)=>{},function(...r){},async function n(a){},function*({x},[y]){},{ set v(q){} }].map(f=>{ if(typeof f!=="function") f=Object.getOwnPropertyDescriptor(f,"v").set; return [f.name,f.length,Object.getOwnPropertyNames(f).join(),String(f)] }));
// functions of several closures, called in different orders
function counter(n){ return { up(){ return ++n }, down(){ return --n }, both(){ return [this.up(),this.down()] }, nest(){ return ()=>()=>()=>n+=10 } } }
{ const a=counter(1),b=counter(5); log(a.up(),b.down(),b.both(),a.nest()()()(),a.up(),b.nest()()()(),b.down()) }
// many captured variables
{ let v0=0,v1=1,v2=2,v3=3,v4=4,v5=5,v6=6,v7=7,v8=8,v9=9,w0=10,w1=11,w2=12,w3=13,w4=14,w5=15,w6=16,w7=17,w8=18,w9=19; const f=()=>{ const g=()=>{ v9++; w9--; return v0+v1+v2+v3+v4+v5+v6+v7+v8+v9+w0+w1+w2+w3+w4+w5+w6+w7+w8+w9 }; return g()+w9+v9 }; log(f(),f()) }
// a name that is assigned but never declared, and typeof of one that is missing
function globals(){ undeclaredHere=5; const r=[undeclaredHere,typeof missing,delete globalThis.undeclaredHere,typeof undeclaredHere]; try{ missing }catch(e){ r.push(e.message) } return r } log(globals());
// sloppy evals in more functions than parsing starts anew for
function e1(){ const f=()=>typeof q1; eval("var q1=1"); return f() } function e2(){ const f=()=>typeof q2; eval("var q2=1"); return f() } function e3(){ const f=()=>typeof q3; eval("var q3=1"); return f() }
function e4(){ const f=()=>typeof q4; eval("var q4=1"); return f() } function e5(){ const f=()=>typeof q5; eval("var q5=1"); return f() } function e6(){ const f=()=>typeof q6; eval("var q6=1"); return f() } log(e1(),e2(),e3(),e4(),e5(),e6());
// eval?.() is no direct eval
function oe(){ var q=1; const f=()=>typeof q; eval?.("var viaEval=3"); return [f(),viaEval,typeof q,eval?.("typeof q"),eval("typeof q")] } log(oe());
// functions declared in blocks, labels, switch, catch, for loops with closures in the head
function blocks(p){ const r=[typeof inBlock]; { function inBlock(){ return p } } r.push(inBlock()); a: for(const x of [1,2]){ for(;;){ const f=()=>{ return x }; r.push(f()); continue a } } switch(p){ case 3: let s=()=>p; r.push(s()) } try{ throw 4 }catch(e){ const f=()=>e; r.push(f()) } for(let i=0,f=()=>i;i<2;i++) r.push(f()); return r } log(blocks(3));
out.join("\n");
