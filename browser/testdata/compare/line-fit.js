// How much wider than a line, in 1/64 px, what it holds may be: a layout unit.
[
// whether a text stays on its lines in a box so much wider or narrower than it
(()=>{const out=[];const T=['Championship winners at Alexandra Palace.','Hello world','one <b>two</b> three','a<span style="display:inline-block;width:20.3px;height:5px"></span> b','the quick <i>brown</i>','<span style="display:inline-block;width:20.3px;height:5px"></span><span style="display:inline-block;width:20.3px;height:5px"></span>','مرحبا بكم','日本語 日本語','super\u00adcalifragilistic','aaa-bbb'];
for(const s of['','text-wrap:balance','text-indent:3.3px','float:1','direction:rtl','letter-spacing:.3px','word-break:break-all','padding:0 1.1px'])for(const t of T){const p=document.createElement('p');p.style.cssText=s;p.innerHTML=t;p.style.width='max-content';document.body.append(p);
if(s==='float:1'){const f=document.createElement('div');f.style.cssText='float:left;width:10.2px;height:9px';p.prepend(f);}
const w=p.getBoundingClientRect().width,h=p.offsetHeight,o=[];const pad=s.startsWith('padding')?2.1875:0;for(const d of[3,2,1,.5,0,-1,-1.5,-2,-3]){p.style.width=(w-pad+d/64)+'px';o.push(p.offsetHeight===h?1:0)}
out.push(s+' '+t.slice(0,20)+' '+w.toFixed(4)+' '+h+' '+o.join(''));p.remove()}
return out.join('\n')})(),
// how many characters stay on the first line, where lines and floats are
(()=>{const out=[],R=v=>+v.toFixed(4);const T=['Hello wonderful world','one <b>two</b> three','aaaaaaaaaaaaaaaaaaaaa','super\u00adcalifragilistic','日本語 日本語'];
const D=[3,2,1,.5,0,-1,-1.5,-2,-3];
for(const s of['overflow-wrap:anywhere','word-break:break-all','hyphens:manual','text-align:right','text-align:center','text-align:justify;text-align-last:justify','direction:rtl'])for(const t of T){const p=document.createElement('p');p.style.cssText=s;p.innerHTML=t;p.style.width='max-content';document.body.append(p);
 const r=document.createRange();const n=document.createTreeWalker(p,4).nextNode();const o=[];
 for(const k of [3,7]){p.style.width='max-content';r.setStart(n,0);r.setEnd(n,Math.min(k,n.length));const w=r.getBoundingClientRect().width;for(const d of D){p.style.width=(w+d/64)+'px';r.setEnd(n,n.length);let q=0,y0=null;for(let i=0;i<n.length;i++){r.setStart(n,i);r.setEnd(n,i+1);const b=r.getBoundingClientRect();if(y0===null)y0=b.y;if(b.y<=y0+2)q=i+1}o.push(q)}o.push('|')}
 p.style.width='max-content';const w=p.getBoundingClientRect().width;for(const d of D){p.style.width=(w+d/64)+'px';r.selectNodeContents(p);const b=r.getBoundingClientRect();o.push(R(b.left-p.getBoundingClientRect().left))}
 out.push(s+' '+t.slice(0,12)+' '+o.join(' '));p.remove()}
for(const t of T.slice(0,3))for(const side of['left','right']){const p=document.createElement('p');p.innerHTML=t+'<i style="float:'+side+';width:20.3px;height:10px"></i>';p.style.width='max-content';document.body.append(p);const w=p.getBoundingClientRect().width,o=[];
 for(const d of D){p.style.width=(w+d/64)+'px';const f=p.querySelector('i').getBoundingClientRect(),q=p.getBoundingClientRect();o.push(R(f.y-q.y)+':'+p.offsetHeight)}out.push('float '+side+' '+t.slice(0,8)+' '+o.join(' '));p.remove()}
return out.join('\n')})()
].join('\n')
