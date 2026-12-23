(async () => {
const lines = [];
const log = (...a) => lines.push(a.map(String).join(' '));
const make = (src) => new Worker(URL.createObjectURL(new Blob([src])));
const ask = (w, data) => new Promise((done) => { w.onmessage = (e) => done(e.data); w.postMessage(data); });
const echo = 'onmessage = (e) => postMessage("got " + e.data)';
await new Promise((done) => {
  const w = make('postMessage("hello")');
  w.onmessage = async (e) => {
    log(e.data);
    w.terminate();
    log('goes on');
    const v = make(echo);
    log(await ask(v, 1));
    v.terminate();
    log(await ask(make(echo), 2));
    done();
  };
});
return lines.join('\n');
})()
