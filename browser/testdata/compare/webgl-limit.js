(async () => {
const lines = [];
const log = (...a) => lines.push(a.map(String).join(' '));
const all = [], events = {};
const wait = (n) => new Promise((done) => { events[n] = done; });
const make = (n) => {
  const c = document.createElement('canvas');
  c.width = c.height = 4;
  const x = c.getContext(n % 2 ? 'webgl' : 'webgl2');
  c.addEventListener('webglcontextlost', (e) => { log('lost', n, x.isContextLost(), e.statusMessage); e.preventDefault(); if (events[n]) events[n](); });
  c.addEventListener('webglcontextrestored', () => log('restored', n, x.isContextLost()));
  all.push(x);
};
const state = () => log(all.map((x) => x.isContextLost() ? 'x' : '-').join(''));
for (let i = 0; i < 16; i++) make(i);
all[0].clear(all[0].COLOR_BUFFER_BIT);
all[0].flush();
state();
let lost = wait(1);
make(16);
state();
log(all[1].getError(), all[0].getError());
await lost;
lost = Promise.all([wait(2), wait(3)]);
make(17);
make(18);
state();
await lost;
lost = wait(5);
all[5].getExtension('WEBGL_lose_context').loseContext();
state();
await lost;
await new Promise((done) => setTimeout(done, 300));
state();
return lines.join('\n');
})()
