// arguments.length without an arguments object, and with one.
const out = [];
const say = (...v) => out.push(v.map(String).join(' '));
function plain(a, b) { return arguments.length; }
function strict(a) { 'use strict'; a = 5; return arguments.length + a; }
function dflt(a = arguments.length, b = arguments.length * 2) { return a + ':' + b; }
function rest(...r) { return arguments.length - r.length; }
function both(a) { return arguments.length + ':' + (arguments[0] === a) + ':' + typeof arguments; }
function assigned() { arguments.length = 7; return arguments.length; }
function counted() { arguments.length++; ++arguments.length; arguments.length += 10; return arguments.length; }
function removed() { const r = delete arguments.length; return r + ':' + arguments.length; }
function destructured() { [arguments.length] = [9]; return arguments.length; }
function destructured2() { ({ x: arguments.length } = { x: 11 }); return arguments.length; }
function looped() { for (arguments.length of [3, 4]); return arguments.length; }
function loopedIn() { for (arguments.length in { k: 1 }); return arguments.length; }
function called() { try { arguments.length(); } catch (e) { return e.constructor.name + arguments.length; } }
function tagged() { try { arguments.length`x`; } catch (e) { return e.constructor.name + arguments.length; } }
function optional() { return arguments?.length + ':' + arguments.length?.toFixed(1); }
function chained() { return arguments.length.toFixed(2); }
function arrow() { return (() => arguments.length)() + (() => () => arguments.length)()(1, 2, 3); }
function arrowMore() { const f = () => { arguments.length = 40; }; f(); return arguments.length; }
function evaled() { eval('arguments.length = 21'); return arguments.length; }
function evalRead() { return eval('arguments.length') + arguments.length; }
function shadowed() { { let arguments_ = { length: 5 }; } var arguments; return arguments.length; }
function reassigned() { arguments = [1, 2, 3, 4]; return arguments.length; }
function param(arguments) { return arguments.length; }
function inner() { function g() { return arguments.length; } return g(1, 2, 3) + arguments.length; }
function fnNamed() { function arguments() {} return arguments.length; }
function withIt(o) { with (o) { return arguments.length; } }
function mapped(a) { a = 9; return arguments[0] + ':' + arguments.length; }
function* gen(a) { yield arguments.length; yield plain(1, 2, 3); yield arguments.length; }
async function asy() { await 0; return arguments.length; }
function typeofs() { return typeof arguments.length + -arguments.length + !arguments.length; }
function ctor() { this.n = arguments.length; }
class C { constructor() { this.n = arguments.length; } get g() { return arguments.length; } set s(v) { this.n = arguments.length; } static m() { return arguments.length; } }
class D extends C { constructor(...a) { super(...a, 1); this.d = arguments.length; } }
const obj = { m() { return arguments.length; }, get g() { return arguments.length; } };
for (let i = 0; i < 30; i++) {
  const r = [plain(), plain(1), plain(1, 2, 3), strict(1, 2), dflt(), dflt(1), dflt(undefined, 3), rest(1, 2), both(1, 2), assigned(1), counted(1, 2),
    removed(1), destructured(1), destructured2(), looped(1), loopedIn(1), called(1, 2), tagged(1), optional(1, 2), chained(1), arrow(1, 2), arrowMore(1),
    evaled(1), evalRead(1, 2), shadowed(1, 2, 3), reassigned(), param('abcd'), inner(1), fnNamed(), withIt({}), withIt({ arguments: 'xy' }), mapped(1, 2),
    [...gen(1, 2)], typeofs(1), typeofs(), new ctor(1, 2).n, new C(1).n, new C().g, C.m(1, 2), new D(1, 2).n, new D(1).d, obj.m(1), obj.g,
    plain.apply(null, [1, 2, 3, 4]), plain.call(null, 1), plain.bind(null, 1, 2)(3), Reflect.construct(ctor, [1, 2, 3]).n, [5].map(plain), plain(...'spread')];
  if (i === 0 || i === 29) say(...r);
}
asy(1, 2, 3).then((n) => say('async', n));
globalThis.result = () => out.join('\n');
out.join('\n');
