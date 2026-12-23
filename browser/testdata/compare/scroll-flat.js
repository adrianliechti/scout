[...document.querySelectorAll('[data-k]')].map(e=>e.dataset.k+': '+[e.scrollWidth,e.scrollHeight,e.clientWidth,e.clientHeight].join(' ')).join('\n')
