// What scripts may do with images of another origin (localhost, for the
// page's 127.0.0.1): show them, not read them.
(async () => {
  const out = [], here = location.origin, there = here.replace('127.0.0.1', 'localhost');
  const load = (src, crossOrigin) => new Promise((done) => {
    const i = new Image();
    if (crossOrigin !== undefined) i.crossOrigin = crossOrigin;
    i.onload = () => done(i); i.onerror = () => done(null);
    i.src = src;
  });
  const err = (e) => `${e.name}: ${e.message}`;
  const run = (f) => { try { f(); return 'ok'; } catch (e) { return err(e); } };
  const later = (p) => p.then(() => 'ok', err);
  const say = (...a) => out.push(a.join(' '));
  const ctx2d = () => document.createElement('canvas').getContext('2d');
  const read = (x) => run(() => x.getImageData(0, 0, 1, 1));
  const q = encodeURIComponent, p = '/pixel';

  // which images taint a canvas
  const images = {
    'same origin': [p], 'other origin': [there + p], 'other, allowed, not asked': [there + p + '?cors=*'],
    'cors, all': [there + p + '?cors=*', ''], 'cors, us': [`${there}${p}?cors=${here}`, ''], 'cors, others': [`${there}${p}?cors=${there}`, ''], 'cors, none': [there + p, ''],
    'credentials, all': [there + p + '?cors=*', 'use-credentials'], 'credentials, us': [`${there}${p}?cors=${here}`, 'use-credentials'], 'credentials, us, true': [`${there}${p}?credentials&cors=${here}`, 'use-credentials'],
    'cors, same origin': [p, ''], 'to other': [`${p}?to=${q(there + p)}`], 'to other and back': [`${there}${p}?to=${q(here + p)}`],
    'cors, to other': [`${p}?to=${q(there + p + '?cors=*')}`, ''], 'cors, to other, us': [`${p}?to=${q(`${there}${p}?cors=${here}`)}`, ''],
    'cors, hop refuses': [`${there}${p}?to=${q(there + p + '?cors=*')}`, ''], 'cors, hop allows': [`${there}${p}?cors=*&to=${q(there + p + '?cors=*')}`, ''],
    'cors, back': [`${there}${p}?cors=*&to=${q(here + p)}`, ''], 'cors, back, all': [`${there}${p}?cors=*&to=${q(here + p + '?cors=*')}`, ''], 'cors, back, us': [`${there}${p}?cors=*&to=${q(`${here}${p}?cors=${here}`)}`, ''],
    'cors, back, null': [`${there}${p}?cors=*&to=${q(here + p + '?cors=null')}`, ''],
    'data': ['data:image/svg+xml,' + q('<svg xmlns="http://www.w3.org/2000/svg" width="2" height="2"/>')],
    'data, foreignObject': ['data:image/svg+xml,' + q('<svg xmlns="http://www.w3.org/2000/svg" width="9" height="9"><foreignObject width="9" height="9"><p xmlns="http://www.w3.org/1999/xhtml">x</p></foreignObject></svg>')],
    'blob': [URL.createObjectURL(await (await fetch(p)).blob())],
  };
  for (const [name, a] of Object.entries(images)) {
    const i = await load(...a);
    if (!i) { say(name + ':', 'error'); continue; }
    const x = ctx2d(); x.drawImage(i, 0, 0);
    say(name + ':', read(x));
  }

  const i = await load(there + p);
  // what refuses
  let x = ctx2d(); x.drawImage(i, 0, 0);
  const c = x.canvas;
  say('toDataURL', run(() => c.toDataURL()));
  say('toBlob', run(() => c.toBlob(() => {})), '|', run(() => c.toBlob()), '|', run(() => c.toBlob(1)));
  say('captureStream', run(() => c.captureStream()));
  say('no size', run(() => x.getImageData(0, 0, 0, 1)), '|', run(() => x.getImageData(NaN, 0, 1, 1)));
  say('VideoFrame', run(() => new VideoFrame(i, { timestamp: 0 })), '|', run(() => new VideoFrame(c, { timestamp: 0 })));
  // how a canvas becomes readable again
  x.clearRect(0, 0, 300, 150); say('cleared', read(x));
  x.reset(); say('reset', read(x));
  c.width = c.width; say('width', read(x));
  x.drawImage(i, 0, 0); c.setAttribute('height', '20'); say('height attribute', read(x));
  x.drawImage(i, 0, 0); c.width = 0; say('no width', run(() => c.toDataURL()));
  // what taints
  const from = (name, f) => { const y = ctx2d(); const r = run(() => f(y)); say(name, r, read(y)); };
  from('outside', (y) => y.drawImage(i, 500, 500));
  from('invisible', (y) => { y.globalAlpha = 0; y.drawImage(i, 0, 0); });
  from('no destination', (y) => y.drawImage(i, 0, 0, 0, 0));
  from('no source', (y) => y.drawImage(i, 5, 5, 1, 1, 0, 0, 1, 1));
  from('not a number', (y) => y.drawImage(i, NaN, 0));
  from('singular', (y) => { y.setTransform(0, 0, 0, 0, 0, 0); y.drawImage(i, 0, 0); });
  from('clipped', (y) => { y.rect(0, 0, 0, 0); y.clip(); y.drawImage(i, 0, 0); });
  const dirty = ctx2d(); dirty.drawImage(i, 0, 0);
  from('a tainted canvas', (y) => y.drawImage(dirty.canvas, 0, 0));
  const pattern = dirty.createPattern(i, 'repeat');
  from('pattern made', (y) => y.createPattern(i, 'repeat'));
  from('pattern set', (y) => { y.fillStyle = pattern; });
  from('pattern for lines', (y) => { y.save(); y.strokeStyle = pattern; y.restore(); });
  from('pattern of a canvas', (y) => { y.fillStyle = y.createPattern(dirty.canvas, 'repeat'); });
  // bitmaps
  for (const [name, src] of [['image', i], ['canvas', dirty.canvas]]) {
    const b = await createImageBitmap(src);
    from('bitmap of ' + name, (y) => y.drawImage(b, 0, 0));
    say('  posted', run(() => new MessageChannel().port1.postMessage(b)).replace("Failed to execute 'postMessage' on 'MessagePort': ", ''));
    say('  moved', run(() => structuredClone(b, { transfer: [b] })).replace("Failed to execute 'structuredClone' on 'Window': ", ''));
    const crop = await createImageBitmap(src, 500, 500, 1, 1);
    from('crop', (y) => y.drawImage(crop, 0, 0));
    const o = new OffscreenCanvas(3, 3), y = o.getContext('2d'); y.drawImage(b, 0, 0);
    say('offscreen', read(y), '|', await later(o.convertToBlob()));
    const moved = o.transferToImageBitmap();
    from('  its bitmap', (z) => z.drawImage(moved, 0, 0));
    say('  after', read(y)); y.reset(); say('  reset', read(y)); o.width = 3; say('  width', read(y));
    const shown = document.createElement('canvas'), r = shown.getContext('bitmaprenderer');
    r.transferFromImageBitmap(b); say('renderer', run(() => shown.toDataURL()));
    r.transferFromImageBitmap(null); say('  emptied', run(() => shown.toDataURL()));
  }
  say('clean bitmap', await createImageBitmap(ctx2d().canvas).then((b) => run(() => structuredClone(b))));
  // WebGL
  for (const id of ['webgl', 'webgl2']) {
    const g = document.createElement('canvas').getContext(id), b = await createImageBitmap(i);
    g.bindTexture(g.TEXTURE_2D, g.createTexture());
    for (const [name, src] of [['image', i], ['canvas', dirty.canvas], ['bitmap', b]]) {
      say(id, name, run(() => g.texImage2D(g.TEXTURE_2D, 0, g.RGBA, g.RGBA, g.UNSIGNED_BYTE, src)), g.getError());
      say(id, name, run(() => g.texSubImage2D(g.TEXTURE_2D, 0, 0, 0, g.RGBA, g.UNSIGNED_BYTE, src)), g.getError());
    }
    say(id, 'bad arguments', run(() => g.texImage2D(1, 0, 5, 6, 7, i)), g.getError());
    if (id === 'webgl') continue;
    g.bindTexture(g.TEXTURE_3D, g.createTexture());
    say('3D', run(() => g.texImage3D(g.TEXTURE_3D, 0, g.RGBA, 1, 1, 1, 0, g.RGBA, g.UNSIGNED_BYTE, i)), g.getError());
    g.bindBuffer(g.PIXEL_UNPACK_BUFFER, g.createBuffer());
    say('unpack buffer', run(() => g.texImage2D(g.TEXTURE_2D, 0, g.RGBA, g.RGBA, g.UNSIGNED_BYTE, i)), g.getError());
  }
  // a sandboxed frame has an origin of its own
  const frame = document.createElement('iframe'); frame.sandbox = 'allow-scripts';
  frame.srcdoc = `<script>const i = new Image(); i.onload = () => { const x = document.createElement('canvas').getContext('2d'); x.drawImage(i, 0, 0);
    try { x.getImageData(0, 0, 1, 1); parent.postMessage('ok', '*'); } catch (e) { parent.postMessage(e.name, '*'); } }; i.src = '${here + p}';</scr${''}ipt>`;
  say('sandboxed', await new Promise((done) => { onmessage = (e) => done(e.data); document.body.append(frame); }));
  return out.join('\n');
})()
