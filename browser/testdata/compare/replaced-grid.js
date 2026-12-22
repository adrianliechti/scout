(async()=>{const z=document.getElementById('z'),out=[];
const svg=(a)=>'data:image/svg+xml,'+encodeURIComponent('<svg xmlns="http://www.w3.org/2000/svg" '+a+'/>');
const E={g:`<img src="${svg('width="20" height="10"')}">`,
  r:`<img src="${svg('viewBox="0 0 20 10"')}">`,
  f:'<iframe></iframe>'};
const S=['','align-self:center','height:30px','min-width:0','flex:1','flex:none','flex-shrink:0;max-width:50px','max-width:100%','max-width:100%;height:auto','min-height:30px','max-height:30px','width:50%','width:100%;height:auto','width:auto;height:100%','margin:auto','margin:5px','padding:5px;border:1px solid','flex-basis:0','flex-grow:1;min-width:0','width:40px;max-height:15px','height:50%;width:auto','justify-self:stretch','align-self:stretch','place-self:stretch','justify-self:stretch;display:block','justify-self:center;display:block','aspect-ratio:1','aspect-ratio:1;width:40px','aspect-ratio:1;height:40px','aspect-ratio:1;place-self:stretch','object-fit:cover;width:100%;height:100%'];
const P=['display:grid;height:60px','display:grid','display:grid;grid-template-columns:50px 1fr;height:60px','display:grid;grid-template-columns:auto 1fr;justify-items:start','display:grid;height:60px;align-items:center','display:grid;grid-template-rows:40px;grid-auto-columns:max-content','display:inline-grid;height:60px;width:auto',''];
const all=[];
for(const [k,h] of Object.entries(E))for(const p of P)for(const s of S){const d=document.createElement('div');d.className='c';d.style.cssText=p;d.innerHTML=h;d.firstChild.style.cssText=s+';border-width:'+(s.includes('border')?'1px':'0');z.append(d);all.push([k,p,s,d])}
for(const i of document.images)await i.decode();
for(const [k,p,s,d] of all){const e=d.firstChild,r=e.getBoundingClientRect(),q=d.getBoundingClientRect();out.push([k,p,s,'|',+(r.x-q.x).toFixed(1),+(r.y-q.y).toFixed(1),+r.width.toFixed(1),+r.height.toFixed(1),+q.width.toFixed(1),+q.height.toFixed(1)].join(' '))}
return out.join('\n')})()
