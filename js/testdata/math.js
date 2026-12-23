// Math's functions whose last digit is up to the implementation (internal/fdlibm):
// special values, thresholds of the algorithms and random numbers, eight results a line.
// Record it with Node 22 on x86-64: its build for ARM64 fuses some products, and has other digits.
const out=[];let a=123456789,b=362436069,c=521288629,d=88675123;
const bits=()=>{const t=a^(a<<11);a=b;b=c;c=d;return d=d^(d>>>19)^t^(t>>>8)};
const rnd=()=>((bits()>>>0)*2097152+(bits()>>>11))/9007199254740992,R=(lo,hi)=>lo+(hi-lo)*rnd();
const f64=new Float64Array(1),u32=new Uint32Array(f64.buffer);
const any=()=>{u32[0]=bits();u32[1]=bits();return f64[0]};            // any number at all
const wide=()=>{const x=any();u32[1]=u32[1]&0x800fffff|1023+R(-40,40)<<20;return x===x?f64[0]:1}; // up to 2**40
const near=(x,k)=>{f64[0]=x;u32[0]+=k;return f64[0]};                 // some numbers further
const show=(x)=>Object.is(x,-0)?'-0':String(x);
const T=(name,rs)=>{for(let i=0;i<rs.length;i+=8)out.push(name+' '+i+': '+rs.slice(i,i+8).map(show).join(' '))};
const special=[0,1,.5,2,3,10,1/3,.3,.4375,.6744,.6875,.78125,.975,1.1875,2.4375,22,100,1e-5,1e5,1e21,1e300,5e-324,1e-310,2.2250738585072014e-308,Number.MAX_VALUE,Infinity,NaN,
  2**-54,2**-29,2**-28,2**-27,2**28,2**29,2**53,2**66,2**1023,Math.PI,Math.PI/2,Math.PI/4,3*Math.PI/4,100*Math.PI,1e6*Math.PI,5.319372648326541e255,
  Math.E,Math.LN2,Math.LN2/2,1.5*Math.LN2,56*Math.LN2,Math.SQRT2,Math.SQRT1_2,708.4,709.7827128933841,745.1332191019412,745.1332191019411,710.4758600739439,710.475860073944];
const own={acos:[-1,1],asin:[-1,1],atanh:[-1,1],atan:[-4,4],sin:[-30,30],cos:[-30,30],tan:[-30,30],sinh:[-24,24],cosh:[-24,24],tanh:[-3,3],asinh:[-4,4],acosh:[1,4],
  exp:[-50,50],expm1:[-50,50],log:[0,4],log2:[0,4],log10:[0,4],log1p:[-1,4],cbrt:[-10,10]};
for(const name in own){
  const f=Math[name],r=[];
  for(const x of special)r.push(f(x),f(-x),f(near(x,3)));
  for(let i=0;i<120;i++)r.push(f(R(...own[name])));
  for(let i=0;i<60;i++)r.push(f(wide()),f(R(-750,750)));
  for(let i=0;i<40;i++)r.push(f(any()),f(1+R(-1,1)*2**-(i%30)),f(i-20));
  T(name,r);
}
const pairs=[],some=[0,-0,1,-1,.5,-.5,2,-2,3,-3,1/3,1024,-1075,2**31+1,-(2**53),2**65,1+2**-30,1-2**-30,5e-324,-1e-310,Number.MAX_VALUE,Infinity,-Infinity,NaN];
for(const x of some)for(const y of some)pairs.push([x,y]);
for(let i=-40;i<40;i++)pairs.push([10,i],[i,i%7],[2,i*27],[1.1,i*100]);
for(let i=0;i<100;i++)pairs.push([R(0,100),R(-20,20)],[R(0,2),R(-1100,1100)],[wide(),wide()],[wide(),1+i%5],[R(0,1),[2.4,1/2.4,1/3,1.5,.5][i%5]],[1+R(-1,1)*2**-20,wide()*2**R(0,30)]);
T('atan2',pairs.map(([x,y])=>Math.atan2(x,y)));
T('hypot',pairs.map(([x,y])=>Math.hypot(x,y)));
T('hypot3',pairs.filter((_,i)=>i%6==0).map(([x,y])=>Math.hypot(x,y,1)));
T('pow',pairs.map(([x,y])=>Math.pow(x,y)));
T('**',pairs.filter(([x,y])=>!Object.is(x**y,Math.pow(x,y))));
T('constants',[10**-5,10**-30,10**-308,1.1**10,2**.5,2**-1074,2**-1075,(-8)**(1/3),(-2)**3,1**Infinity,(-1)**-Infinity,NaN**0]);
out.join('\n');
