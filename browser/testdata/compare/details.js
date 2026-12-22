(async()=>{const out=[],f=()=>out.push([...'abcde'].map(k=>{const e=document.getElementById(k);return k+e.offsetTop+','+e.offsetHeight+','+JSON.stringify(e.innerText)}).join(' | '));f();
for(const k of 'abcd'){const e=document.getElementById(k);e.open=!e.open;f();await new Promise(requestAnimationFrame);f();e.open=!e.open;f()}
document.getElementById('b').append('new');f();document.getElementById('b').firstElementChild.click();f();
return out.join('\n')})()
