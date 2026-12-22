(()=>{const show=()=>[...document.querySelectorAll('h2,h3,li,span,q,b,td,i')].map(e=>{const r=document.createRange();r.selectNodeContents(e);return e.tagName+' '+e.getBoundingClientRect().width.toFixed(0)+' '+r.getBoundingClientRect().left.toFixed(0)}).join(' ');const o=[];
const t=(p,v)=>{const e=document.createElement('p');e.style.setProperty(p,v);document.body.append(e);o.push(p+' '+v+' => '+e.style.getPropertyValue(p)+' | '+getComputedStyle(e).getPropertyValue(p));e.remove()};
t('width','1234567px');t('width','123456px');t('width','0.0000012px');t('z-index','1234567');t('opacity','0.1234567');t('left','-33554433px');t('margin-left','99999999px');
for(const v of ['a','a 1','a 1 b','a b 2 c','1','a 1.5','none','none a','a none','a a','reversed(a)','reversed(a) 5','a calc(1 + 1)','inherit a','A','a 1 2','sibling-index()','a sibling-index()'])for(const p of ['counter-reset','counter-increment','counter-set'])t(p,v);
for(const p of ['counter-reset','counter-increment','counter-set'])o.push(p+[...document.querySelectorAll('ol,li,ul')].slice(-12).map(e=>getComputedStyle(e)[p]).join('|'));
o.push(show());const D=document,q=x=>D.querySelector(x);
q('h3').remove();o.push('removed '+show());const h=D.createElement('h2');h.textContent='n';q('.c').prepend(h);o.push('added '+show());q('.c').style.counterReset='s 9998';o.push('reset '+show());q('.none').style.display='block';o.push('shown '+show());
q('ol.n li').style.display='none';o.push('hidden '+show());q('ol').start=5;q('ol[start]').start=100;o.push('start '+show());q('q').outerHTML='x';o.push('q '+show());q('.w').className='';o.push('w '+show());q('.st').className='';o.push('st '+show());
return o.join('\n')})()
