// Regenerates the tables that give scout's JavaScript surface Chrome's
// shape: js/v8order.txt (member order of the ECMAScript builtins) and
// browser/chromesurface.txt (order, enumerability and function lengths of
// the Web IDL interfaces, namespaces and the window). See README.md.
//
//   CHROME_BIN=/path/to/chrome node tools/chromesurface/dump.mjs
//
// It loads a blank page from 127.0.0.1 (a secure context) in Chrome and in
// scout (built from this checkout, or SCOUT_BIN) and writes, for every
// object both have, Chrome's own keys that scout has too, in Chrome's
// order. Needs Node.js 22 or later.

import { spawn, execFileSync } from 'node:child_process';
import { createServer } from 'node:http';
import { mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join, dirname } from 'node:path';
import { fileURLToPath } from 'node:url';

const root = join(dirname(fileURLToPath(import.meta.url)), '..', '..');

// The ECMAScript globals (and Intl), whose order is V8's: the engine's
// builtins go to js/v8order.txt.
const esGlobals = new Set(('Object Function Array Number Boolean String Symbol Date Promise RegExp Error ' +
  'AggregateError EvalError RangeError ReferenceError SyntaxError TypeError URIError SuppressedError JSON Math ' +
  'Intl ArrayBuffer SharedArrayBuffer Atomics Uint8Array Int8Array Uint16Array Int16Array Uint32Array Int32Array ' +
  'BigUint64Array BigInt64Array Uint8ClampedArray Float32Array Float64Array Float16Array DataView Map BigInt Set ' +
  'Iterator WeakMap WeakSet Proxy Reflect FinalizationRegistry WeakRef DisposableStack AsyncDisposableStack ' +
  'globalThis Infinity NaN undefined eval isFinite isNaN parseFloat parseInt decodeURI decodeURIComponent ' +
  'encodeURI encodeURIComponent escape unescape').split(' '));

// Intrinsics that no global names; js/v8order.go resolves the same names.
const intrinsics = {
  '%TypedArray%': 'Object.getPrototypeOf(Int8Array)',
  '%TypedArray.prototype%': 'Object.getPrototypeOf(Int8Array.prototype)',
  '%GeneratorFunction%': 'Object.getPrototypeOf(function* () {}).constructor',
  '%GeneratorFunction.prototype%': 'Object.getPrototypeOf(function* () {})',
  '%GeneratorPrototype%': 'Object.getPrototypeOf(function* () {}).prototype',
  '%AsyncGeneratorFunction%': 'Object.getPrototypeOf(async function* () {}).constructor',
  '%AsyncGeneratorFunction.prototype%': 'Object.getPrototypeOf(async function* () {})',
  '%AsyncGeneratorPrototype%': 'Object.getPrototypeOf(async function* () {}).prototype',
  '%AsyncFunction%': 'Object.getPrototypeOf(async function () {}).constructor',
  '%AsyncFunction.prototype%': 'Object.getPrototypeOf(async function () {})',
  '%AsyncIteratorPrototype%': 'Object.getPrototypeOf(Object.getPrototypeOf(async function* () {}).prototype)',
  '%ArrayIteratorPrototype%': 'Object.getPrototypeOf([][Symbol.iterator]())',
  '%MapIteratorPrototype%': 'Object.getPrototypeOf(new Map()[Symbol.iterator]())',
  '%SetIteratorPrototype%': 'Object.getPrototypeOf(new Set()[Symbol.iterator]())',
  '%StringIteratorPrototype%': "Object.getPrototypeOf(''[Symbol.iterator]())",
  '%RegExpStringIteratorPrototype%': "Object.getPrototypeOf(/a/[Symbol.matchAll](''))",
  '%IteratorHelperPrototype%': 'Object.getPrototypeOf([].values().map((x) => x))',
  '%WrapForValidIteratorPrototype%': 'Object.getPrototypeOf(Iterator.from({ next() {} }))',
};

// collect runs in the page: the window's own keys, and for each interface
// object, namespace and intrinsic its own keys as tokens: "-" before a
// non-enumerable key, ":n" after a method (its length) or after a
// constructor's length (its value), "=key" after a method that is the
// same function as an earlier key or as Array.prototype.key; symbols are
// written @description.
const collect = `(() => {
  const intrinsics = ${JSON.stringify(intrinsics)};
  const kname = (k) => (typeof k === 'symbol' ? '@' + k.description : k);
  // same names a method that is the same function as an earlier key of o,
  // or as a method of Array.prototype.
  const same = (o, k, f) => {
    for (const j of Reflect.ownKeys(o)) {
      if (j === k) break;
      const d = Object.getOwnPropertyDescriptor(o, j);
      if (d && d.value === f) return kname(j);
    }
    if (o !== Array.prototype) for (const j of Reflect.ownKeys(Array.prototype)) if (j !== 'constructor' && Array.prototype[j] === f) return 'Array.prototype.' + kname(j);
    return '';
  };
  const tok = (o, k) => {
    const d = Object.getOwnPropertyDescriptor(o, k);
    let t = (d.enumerable ? '' : '-') + kname(k);
    if ('value' in d && typeof d.value === 'function') {
      t += ':' + d.value.length;
      const s = same(o, k, d.value);
      if (s) t += '=' + s;
    } else if (k === 'length' && typeof o === 'function') t += ':' + d.value;
    return t;
  };
  const list = (o) => Reflect.ownKeys(o).filter((k) => typeof k === 'symbol' || !/^[0-9]+$/.test(k)).map((k) => tok(o, k));
  const names = Object.getOwnPropertyNames(window).filter((k) => !/^[0-9]+$/.test(k));
  const out = { window: names.map((k) => tok(window, k)), objects: {} };
  // call is "!illegal" for an interface object that throws "Illegal
  // constructor" when called without new, "!new" for one with a
  // constructor, which asks for new.
  const call = (f) => {
    try { f(); } catch (e) {
      if (e instanceof TypeError && e.message === 'Illegal constructor') return ['!illegal'];
      if (e instanceof TypeError && e.message.includes("Please use the 'new' operator")) return ['!new'];
    }
    return [];
  };
  const iface = (path, f) => {
    out.objects[path] = call(f).concat(list(f));
    const p = Object.getOwnPropertyDescriptor(f, 'prototype');
    if (p && p.value && (typeof p.value === 'object' || typeof p.value === 'function') && p.value.constructor === f) out.objects[path + '.prototype'] = list(p.value);
  };
  for (const k of names) {
    const d = Object.getOwnPropertyDescriptor(window, k);
    const v = d.value;
    if (typeof v === 'function' && /^[A-Z]/.test(k)) iface(k, v);
    else if (v && typeof v === 'object' && (/^[A-Z]/.test(k) || k === 'console' || k === 'chrome')) {
      out.objects[k] = list(v);
      for (const j of Object.getOwnPropertyNames(v)) {
        const f = Object.getOwnPropertyDescriptor(v, j).value;
        if (typeof f === 'function' && /^[A-Z]/.test(j)) iface(k + '.' + j, f);
      }
    }
  }
  for (const k of ['document', 'location']) out.objects[k] = list(window[k]);
  for (const [k, e] of Object.entries(intrinsics)) { try { out.objects[k] = list((0, eval)(e)); } catch {} }
  return JSON.stringify(out);
})()`;

const page = '<!doctype html><html><head><title>surface</title></head><body></body></html>';
const server = createServer((req, res) => { res.setHeader('content-type', 'text/html'); res.end(page); });
await new Promise((r) => server.listen(0, '127.0.0.1', r));
const url = `http://127.0.0.1:${server.address().port}/`;

// launch starts a browser and resolves to its CDP endpoint.
function launch(cmd, args, pattern) {
  const p = spawn(cmd, args, { stdio: ['ignore', 'pipe', 'pipe'] });
  return new Promise((resolve, reject) => {
    let buf = '';
    const onData = (d) => {
      buf += d;
      const m = buf.match(pattern);
      if (m) resolve({ proc: p, endpoint: m[1] });
    };
    p.stdout.on('data', onData);
    p.stderr.on('data', onData);
    p.on('exit', (code) => reject(new Error(`${cmd} exited (${code}): ${buf}`)));
  });
}

// surface loads the page in the browser at the CDP endpoint and collects.
async function surface(httpBase) {
  const version = await (await fetch(httpBase + '/json/version')).json();
  const ws = new WebSocket(version.webSocketDebuggerUrl);
  await new Promise((r, j) => { ws.onopen = r; ws.onerror = j; });
  let id = 0;
  const pending = new Map();
  const events = [];
  ws.onmessage = (m) => {
    const msg = JSON.parse(m.data);
    if (msg.id && pending.has(msg.id)) { pending.get(msg.id)(msg); pending.delete(msg.id); } else events.push(msg);
  };
  const send = (method, params = {}, sessionId) => new Promise((r, j) => {
    const n = ++id;
    pending.set(n, (msg) => (msg.error ? j(new Error(method + ': ' + msg.error.message)) : r(msg.result)));
    ws.send(JSON.stringify({ id: n, method, params, sessionId }));
  });
  const { targetId } = await send('Target.createTarget', { url: 'about:blank' });
  const { sessionId } = await send('Target.attachToTarget', { targetId, flatten: true });
  await send('Page.enable', {}, sessionId);
  await send('Page.navigate', { url }, sessionId);
  for (let i = 0; i < 100; i++) {
    const r = await send('Runtime.evaluate', { expression: 'location.href + document.readyState', returnByValue: true }, sessionId);
    if (r.result.value === url + 'complete') break;
    await new Promise((r) => setTimeout(r, 50));
  }
  const r = await send('Runtime.evaluate', { expression: collect, returnByValue: true }, sessionId);
  if (r.exceptionDetails) throw new Error(JSON.stringify(r.exceptionDetails));
  ws.close();
  return JSON.parse(r.result.value);
}

const tmp = mkdtempSync(join(tmpdir(), 'chromesurface-'));
let chrome, scout;
try {
  const chromeBin = process.env.CHROME_BIN;
  if (!chromeBin) throw new Error('set CHROME_BIN to a Chrome or Chromium binary');
  chrome = await launch(chromeBin, ['--headless', '--no-sandbox', '--remote-debugging-port=0',
    `--user-data-dir=${join(tmp, 'profile')}`, '--no-first-run', 'about:blank'], /DevTools listening on ws:\/\/([^/]+)\//);
  const chromeVersion = execFileSync(chromeBin, ['--version']).toString().trim();
  let scoutBin = process.env.SCOUT_BIN;
  if (!scoutBin) {
    scoutBin = join(tmp, 'scout');
    execFileSync('go', ['build', '-o', scoutBin, './cmd/scout'], { cwd: root, stdio: 'inherit' });
  }
  const port = 20000 + Math.floor(Math.random() * 20000);
  scout = spawn(scoutBin, ['cdp', '-addr', `127.0.0.1:${port}`], { stdio: 'ignore' });
  for (let i = 0; ; i++) {
    try { await fetch(`http://127.0.0.1:${port}/json/version`); break; } catch (e) { if (i > 100) throw e; }
    await new Promise((r) => setTimeout(r, 50));
  }
  const c = await surface('http://' + chrome.endpoint);
  const p = await surface(`http://127.0.0.1:${port}`);

  const head = (what) => `# ${what}\n# Generated by tools/chromesurface/dump.mjs from ${chromeVersion}; do not edit.\n`;
  const line = (path, toks) => path + ' ' + toks.join(' ') + '\n';
  // The objects and keys scout has too: rerun when it gains some. A key
  // scout lacks stays when it is the same function as one scout has
  // (@@iterator of an indexed interface is Array.prototype.values): scout
  // defines it then.
  const both = Object.keys(c.objects).filter((k) => k in p.objects).sort();
  const name = (t) => t.replace(/^-/, '').replace(/=.*$/, '').replace(/:\d+$/, '');
  const isES = (k) => k.startsWith('%') || esGlobals.has(k.split('.')[0]);
  const keep = (has, es) => (t) => {
    if (has.has(name(t)) || t.startsWith('!')) return true;
    const same = t.split('=')[1];
    return !es && same !== undefined && (same.startsWith('Array.prototype.') || has.has(same));
  };
  for (const k of both) c.objects[k] = c.objects[k].filter(keep(new Set(p.objects[k].map(name)), isES(k)));
  c.window = c.window.filter(keep(new Set(p.window.map(name)), false));
  let es = head('Member order of the ECMAScript builtins in V8: object path, then its own keys.');
  es += line('globalThis', c.window.map(name).filter((k) => esGlobals.has(k)));
  for (const k of both) if (isES(k)) es += line(k, c.objects[k].map(name));
  writeFileSync(join(root, 'js', 'v8order.txt'), es);
  let web = head('Chrome\'s Web IDL surface: object path, then its own keys in order; "-" marks\n' +
    '# a non-enumerable key, ":n" a method\'s length (a constructor\'s, after "length"),\n' +
    '# "=key" a method that is the same function as key (or Array.prototype.key);\n' +
    '# an interface object called without new throws "Illegal constructor" (!illegal)\n' +
    '# or asks for new (!new).');
  web += line('window', c.window);
  for (const k of both) if (!isES(k)) web += line(k, c.objects[k]);
  writeFileSync(join(root, 'browser', 'chromesurface.txt'), web);
  console.log(`${both.length} objects (${both.filter(isES).length} ECMAScript) from ${chromeVersion}`);
} finally {
  const exited = (p) => p && p.exitCode === null && p.signalCode === null ? new Promise((r) => { p.on('exit', r); p.kill(); }) : null;
  await Promise.all([exited(chrome && chrome.proc), exited(scout)]);
  server.close();
  // Chrome's helper processes can still be writing the profile.
  try { rmSync(tmp, { recursive: true, force: true, maxRetries: 20, retryDelay: 250 }); } catch (e) { console.warn(`could not remove ${tmp}: ${e.message}`); }
}
