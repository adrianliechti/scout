// Mapped arguments objects, global variables and their caches, and
// Object.prototype.toString, next to what V8 says.
const out = [];
const log = (...a) => out.push(a.map((x) => typeof x === 'function' ? 'fn' : String(x)).join(' '));
function f(a, i) { a = 2; i = 0; log(arguments[0], arguments[i], arguments['0'], [...arguments], arguments.length); }
f(1, 5); f(1); f(); f(1, 2, 3);
function g(a) { arguments[0] = 7; log(a); arguments[1] = 8; log(arguments.length, arguments[1]); delete arguments[0]; log(arguments[0], a); a = 9; log(arguments[0]); arguments[0] = 4; log(a, arguments[0]); }
g(1); g(1, 2);
function h(a) { Object.defineProperty(arguments, 0, { value: 3, writable: false }); a = 5; log(arguments[0], a); arguments[0] = 6; log(arguments[0], a); }
h(1);
function k(a) { Object.freeze(arguments); a = 5; log(arguments[0], a); }
k(1);
function m(a, b) { const c = () => { a++; return b; }; c(); log(arguments[0], arguments[1], a); }
m(1, 2);
function s(a) { 'use strict'; a = 2; log(arguments[0], Object.keys(arguments), 'callee' in arguments); }
s(1);
function d(a, b = 1) { a = 2; log(arguments[0], arguments.length); }
d(1);
function dup(a, a) { a = 5; log(arguments[0], arguments[1]); }
dup(1, 2);
function props() { log(Object.getOwnPropertyNames(arguments), Object.getOwnPropertySymbols(arguments).length, arguments.callee === props, Object.prototype.toString.call(arguments));
  arguments.length = 1; arguments.x = 1; log([...arguments], arguments.x); arguments[Symbol.iterator] = 0; try { [...arguments]; } catch (e) { log(e.message); } delete arguments.callee; log(Object.getOwnPropertyNames(arguments)); }
props(1, 2); props(3);
function esc() { return arguments; }
const e1 = esc(1, 2), e2 = esc(3); e1.length = 0; log(e2.length, e1.length, e2[0]); log([].slice.call(e2), Array.from(e1), JSON.stringify(e2));

// globals: variables come, go, move and are hidden
const G = globalThis, run = (0, eval);
G.zz1 = 1; const read = () => zz1, write = (v) => { zz1 = v; };
log(read()); write(2); log(read(), G.zz1);
delete G.zz1; try { read(); } catch (e) { log(e.message); }
for (let i = 0; i < 40; i++) G['zzf' + i] = i;
G.zz1 = 3; log(read()); for (let i = 0; i < 40; i++) delete G['zzf' + i]; log(read());
Object.defineProperty(G, 'zz1', { get() { return 'got'; }, set(v) { log('set', v); }, configurable: true }); log(read()); write(4);
Object.defineProperty(G, 'zz1', { value: 5, writable: false, configurable: true }); log(read()); write(6); log(read());
(function () { 'use strict'; try { zz1 = 7; } catch (e) { log(e.message); } })();
delete G.zz1; G.zz2 = 1; const read2 = () => typeof zz2 + zz2; log(read2());
try { (() => zz3)(); } catch (e) { log(e.message); } log(typeof zz3); write(8); log(G.zz1); delete G.zz1;
for (const n of ['a', 'b', 'c']) { for (let i = 0; i < 300; i++) G['zzq' + n + i] = i; let t = 0; for (let i = 0; i < 300; i++) { t += run('zzq' + n + i); delete G['zzq' + n + i]; } log(t); }

const ts = (x) => Object.prototype.toString.call(x);
class T { get [Symbol.toStringTag]() { return this.t; } }
const t1 = new T(); t1.t = 'one'; log(ts(t1)); t1.t = 'two'; log(ts(t1)); t1.t = 5; log(ts(t1)); t1.t = 'ü'; log(ts(t1));
log([undefined, null, 1, 'a', true, Symbol(), 1n, [], {}, () => 1, new Error(), new Date(), /a/, new Map(), new Set(), Promise.resolve(), new Proxy([], {}), new Proxy(() => 1, {}), JSON, Math, new Uint8Array(), esc(), Object(1), Object('a'), Object(false), globalThis.Atomics].map(ts).join());
out.join('\n');
