(()=>{const z=document.getElementById('z'),out=[];const E={m:'<meter></meter>',
  b:'<button>ab cd ef</button>',
  a:'<textarea></textarea>',
  c:'<input type=checkbox>',
  i:'<input type=submit value=ab>'};
const S=['','font-size:32px','height:auto','height:auto;width:auto','display:block;height:auto','appearance:none','appearance:none;width:auto;display:block;height:auto','width:50%','display:block;overflow-y:clip','overflow-x:hidden','position:absolute;width:auto;height:auto','float:left;width:auto','justify-self:stretch;display:block','justify-self:start;display:block','align-self:stretch;height:auto','align-self:start','border:3px solid;padding:2px 5px;display:block','border:3px solid;padding:2px 5px;display:block;box-sizing:content-box','margin:3px 10px;display:block;width:auto','margin-left:auto;display:block','aspect-ratio:2;display:block','min-width:90%;display:block','max-width:10px;display:block','writing-mode:vertical-rl','writing-mode:vertical-rl;display:block'];
const P=['','display:flex;height:60px','display:grid;height:60px','display:grid;grid-template-columns:auto 1fr;gap:4px','width:12px','direction:rtl','display:inline-block;width:auto','display:table-cell'];
for(const [k,h] of Object.entries(E))for(const p of P)for(const s of S){const d=document.createElement('div');d.className='c';d.style.cssText=p;d.innerHTML=h+(p.includes('gap')?'<i>x</i>':'');const e=d.firstChild;e.style.cssText=s;z.append(d);const r=e.getBoundingClientRect(),q=d.getBoundingClientRect();out.push([k,p,s,'|',+(r.x-q.x).toFixed(1),+(r.y-q.y).toFixed(1),+r.width.toFixed(1),+r.height.toFixed(1),+q.width.toFixed(1),+q.height.toFixed(1)].join(' '));d.remove()}
return out.join('\n')})()
