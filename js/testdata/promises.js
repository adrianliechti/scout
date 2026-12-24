// What promises do that their short ways could get wrong. Prints when all is
// settled.
var log = [];
var add = (...a) => { log.push(a.map(String).join(' ')); };
class Sub extends Promise {}
for (let round = 0; round < 40; round++) {
  if (round < 39) log = [];
  // what an executor sees
  new Promise(function (a) { add('arguments', arguments.length, typeof arguments[1], a.length, a.name === '', Object.keys(a).length); });
  new Promise(function (...a) { add('rest', a.length, a[0] !== a[1]); });
  new Promise((a, b) => { add('both', typeof a, typeof b, a !== b, 'prototype' in a, Object.getOwnPropertyNames(b).join()); });
  new Promise(function (a) { add('eval', eval('arguments.length')); });
  new Promise(function (a, b = 5) { add('default', typeof b); });
  new Promise(function (a) { 'use strict'; add('this', this); });
  new Promise(function (a) { add('sloppy this', this === globalThis); });
  // what it does with that
  new Promise(a => { a(1); a(2); throw 3; }).then(v => add('first counts', v), e => add('wrong', e));
  new Promise(a => { throw 3; }).catch(e => add('threw', e));
  new Promise((a, b) => { b(1); a(2); }).then(v => add('wrong', v), e => add('rejected', e));
  new Promise((a, b) => { a(new Promise(() => {})); b(2); }).catch(e => add('wrong', e));
  { let f; const p = new Promise(a => { f = a; }); f(p); p.catch(e => add('self', e.name)); }
  { let f; new Promise(a => { f = a; }).then(v => add('later', v)); f.x = 1; f.name2 = 2; add(f.x, f(7), f.length); delete f.length; add('length' in f); }
  { let f, g; new Promise(a => { f = a; }); new Promise(a => { g = a; }); delete f.name; add('own slots', 'name' in f && f.hasOwnProperty('name'), g.hasOwnProperty('name')); }
  new Sub(a => a(1)).then(v => add('subclass', v));
  add(new Sub(a => a(1)) instanceof Sub, new Sub(a => 1).then() instanceof Sub);
  new Promise(async a => { a(1); throw 2; }).then(v => add('async executor', v));
  new Promise((function (x, a) { a(x); }).bind(null, 4)).then(v => add('bound executor', v));
  try { Promise(a => 1); } catch (e) { add(e.name); }
  try { new Promise(1); } catch (e) { add(e.name); }
  { const { promise, resolve, reject } = Promise.withResolvers(); reject(1); resolve(2); promise.catch(e => add('withResolvers', e)); }
  // handlers
  Promise.resolve(1).then(5, 6).then(v => add('no handlers', v));
  Promise.reject(1).then(() => add('wrong')).catch(v => add('passed on', v));
  Promise.resolve(1).then(function () { add('handler', arguments.length, arguments[0], this === globalThis); });
  Promise.resolve(1).then(function () { 'use strict'; const a = arguments; return Promise.resolve().then(() => a[0]); }).then(v => add('kept arguments', v));
  Promise.resolve(1).then(v => { throw v + 1; }).catch(e => add('handler threw', e));
  Promise.resolve(1).then(async v => { await null; return v + 1; }).then(v => add('async handler', v));
  Promise.resolve(1).then(async v => { throw v + 1; }).catch(v => add('async handler threw', v));
  Promise.resolve([1]).then(Array.isArray).then(v => add('builtin handler', v));
  Promise.resolve(1).then(class {}).catch(e => add('class handler', e.name));
  Promise.resolve(1).then(function* () {}).then(g => add('generator handler', typeof g.next));
  Promise.resolve(1).then(((a, b) => a + b).bind(null, 2)).then(v => add('bound handler', v));
  Promise.resolve(1).then(new Proxy(x => x + 1, {})).then(v => add('proxy handler', v));
  // async functions without await
  { const f = async function (x) { return arguments.length + x; }; f(1).then(v => add('async', v)); }
  (async () => { throw 5; })().catch(e => add('async threw', e));
  (async () => { try { throw 5; } catch (e) { return e; } finally { add('async finally'); } })().then(v => add('async caught', v));
  (async (x = (() => { throw 6; })()) => 1)().catch(e => add('async parameter', e));
  (async () => Promise.reject(7))().catch(e => add('async rejected', e));
  ({ async m() { return this.v; }, v: 8 }).m().then(v => add('async method', v));
  { const deep = async n => n ? deep(n - 1) : 9; deep(50).then(v => add('async deep', v)); }
  // with
  (async function () { let s = 0; for (let i = 0; i < 5; i++) { const f = () => i; s += await i; s += f(); } return s + arguments.length; })(1, 2).then(v => add('awaits', v));
  (async (a, b, c, d) => { const e = a + 1, f = b + 1, g = c + 1, h = d + 1; await 0; return [a, b, c, d, e, f, g, h].join(); })(1, 2, 3, 4).then(v => add('many variables', v));
  // combinators
  { const v = [1, Promise.resolve(2), new Sub(a => a(3)), { then(f, g) { f(4); f(5); g(6); } }];
    Promise.all(v).then(v => add('all', v)); Promise.allSettled(v).then(v => add('allSettled', JSON.stringify(v))); Promise.race(v).then(v => add('race', v)); Promise.any(v).then(v => add('any', v)); }
  { const e = [Promise.reject(1), Promise.reject(2), new Sub((a, b) => b(3))];
    Promise.all(e).catch(v => add('all rejects', v)); Promise.allSettled(e).then(v => add('allSettled', JSON.stringify(v))); Promise.race(e).catch(v => add('race rejects', v)); Promise.any(e).catch(v => add('any rejects', v.name, v.errors)); }
  Promise.all([]).then(v => add('none', v.length)); Promise.any([]).catch(v => add('any of none', v.errors.length));
  Sub.all([1, Promise.resolve(2)]).then(v => add('Sub.all', v));
  Promise.all((function* () { try { yield 1; yield 2; } finally { add('closed or done'); } })()).then(v => add('all of a generator', v));
  Promise.all({ [Symbol.iterator]() { throw 1; } }).catch(e => add('no iterator', e));
  { const p = Promise.resolve(1); p.then = function (...a) { add('own then', a.length); return Promise.prototype.then.apply(this, a); }; Promise.all([p]).then(v => add('all with own then', v)); (async () => p)().then(v => add('followed own then', v)); }
}
