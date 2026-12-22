(async()=>{const out=[];const P=['font-kerning','font-feature-settings','font-variation-settings','font-optical-sizing','font-variant-ligatures','font-variant-caps','font-size-adjust','font-language-override','font-palette','font-variant-emoji','font-synthesis','font-variant','font'];
for(const e of document.querySelectorAll('p,button,input,select')){const c=getComputedStyle(e);out.push((e.className||e.tagName)+' '+P.map(p=>c.getPropertyValue(p)).join(' | '))}
await document.fonts.ready;
out.push(document.fonts.size,[...document.fonts].map(f=>[f.family,f.style,f.weight,f.stretch,f.unicodeRange,f.variant,f.featureSettings,f.display,f.status].join(' ')).join('; '));
const f=[...document.fonts][0]||new FontFace("A1","url(/nofont.woff2)");out.push(await f.load().then(()=>'ok',e=>e.name+': '+e.message),document.fonts.status,document.fonts.check('16px A1'),document.fonts.check('italic 16px A2'),document.fonts.check('16px Nope'));
const z=new FontFace('Z','url(/x.woff2)');document.fonts.add(z);out.push(document.fonts.size,[...document.fonts].map(f=>f.family).join());
try{document.fonts.delete([...document.fonts][0]);out.push(document.fonts.size)}catch(e){out.push(e.name)}
document.querySelector('style').textContent='';out.push(document.fonts.size);
return out.join('\n')})()
