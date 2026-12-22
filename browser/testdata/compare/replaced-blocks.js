(async()=>{const z=document.getElementById('z'),out=[];
const svg=(a)=>'data:image/svg+xml,'+encodeURIComponent('<svg xmlns="http://www.w3.org/2000/svg" '+a+'/>');
const E={g:`<img src="${svg('width="20" height="10"')}">`,
  q:'<svg viewBox="0 0 20 10"></svg>',
  f:'<iframe></iframe>'};
const S=['','display:block','float:right','position:absolute','position:absolute;left:10px;right:10px','min-width:40px;min-height:30px','max-width:10px;max-height:30px;display:block','justify-self:stretch;display:block','margin:auto;display:block','align-self:center','height:30px','min-width:0','flex:1','flex:none','flex-shrink:0;max-width:50px','max-width:100%','max-width:100%;height:auto','min-height:30px','max-height:30px','width:50%','width:100%;height:auto','width:auto;height:100%','margin:auto','margin:5px','padding:5px;border:1px solid','flex-basis:0','flex-grow:1;min-width:0','width:40px;max-height:15px','height:50%;width:auto'];
const P=['writing-mode:vertical-rl;height:200px;width:auto','writing-mode:vertical-rl;height:200px;width:auto;display:flex','display:inline-block;width:auto','display:grid;width:0','writing-mode:vertical-lr;height:80px;width:100px;display:grid','display:table-cell;width:auto','direction:rtl;text-align:center'];
const all=[];
for(const [k,h] of Object.entries(E))for(const p of P)for(const s of S){const d=document.createElement('div');d.className='c';d.style.cssText=p;d.innerHTML=h;d.firstChild.style.cssText=s+';border-width:'+(s.includes('border')?'1px':'0');z.append(d);all.push([k,p,s,d])}
for(const i of document.images)await i.decode();
for(const [k,p,s,d] of all){const e=d.firstChild,r=e.getBoundingClientRect(),q=d.getBoundingClientRect();out.push([k,p,s,'|',+(r.x-q.x).toFixed(1),+(r.y-q.y).toFixed(1),+r.width.toFixed(1),+r.height.toFixed(1),+q.width.toFixed(1),+q.height.toFixed(1)].join(' '))}
return out.join('\n')})()
