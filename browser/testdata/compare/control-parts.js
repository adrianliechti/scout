[...document.querySelectorAll('input,progress,meter')].map(e=>{const r=e.getBoundingClientRect();return e.className+' '+[r.x,r.y,r.width,r.height].join(' ')}).join('\n')
