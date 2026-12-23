// arguments[i] that needs no arguments object, and what does need one.
const out = []; const t = (name, f) => { let r; for (let i = 0; i < 60; i++) { try { r = f() } catch (e) { r = String(e) } } out.push(name + ': ' + String(r)) };
function sum() { let s = 0; for (let i = 0; i < arguments.length; i++) s += arguments[i]; return s }
t('sum', () => [sum(), sum(1), sum(1, 2, 3), sum('a', 'b')]);
function beyond() { return [arguments[0], arguments[1], arguments[-1], arguments[1.5], arguments['0'], arguments['1'], arguments['length'], arguments[-0], arguments[1e10]] }
t('beyond', () => beyond('x'));
function mapped(a, b) { a = 'changed'; const r = [arguments[0], arguments[1], arguments[2], arguments.length]; b = 5; r.push(arguments[1], arguments['0']); for (let i = 0; i < 3; i++) r.push(arguments[i]); return r }
t('mapped', () => [mapped(1), mapped(1, 2), mapped(1, 2, 3), mapped()].join('|'));
function strict(a, b) { 'use strict'; a = 'changed'; return [arguments[0], arguments[1], a] }
t('strict', () => [strict(1), strict(1, 2)].join('|'));
function notSimple(a, b = 7) { a = 'changed'; return [arguments[0], arguments[1], a, b] }
t('notSimple', () => [notSimple(1), notSimple(1, 2)].join('|'));
function rest(a, ...r) { a = 'changed'; return [arguments[0], arguments[1], r.length] }
t('rest', () => rest(1, 2, 3));
function twice(a, a) { a = 'changed'; return [arguments[0], arguments[1]] }
t('twice', () => twice(1, 2));
function captured(a) { const f = () => { a = 'by closure' }; f(); return [arguments[0], a] }
t('captured', () => captured(1));
function arrow(a) { return (() => arguments[0] + arguments.length)() }
t('arrow', () => arrow(4));
function wrote(a) { arguments[0] = 'w'; return [a, arguments[0]] }
t('wrote', () => wrote(1));
function inc() { arguments[0]++; return arguments[0] }
t('inc', () => inc(1));
function compound() { arguments[0] += 2; return arguments[0] }
t('compound', () => compound(1));
function del() { delete arguments[0]; return [arguments[0], arguments.length] }
t('del', () => del(1));
function call() { return arguments[0](7) }
t('call', () => call(function (x) { return [x, this.length, this[1]] }, 'two'));
function calls() { return arguments[1].call(arguments[0], 7) }
t('calls', () => calls({ v: 3 }, function (x) { return [x, this.v] }));
function opt() { return [arguments?.[0], arguments[0]?.x, arguments[1]?.x] }
t('opt', () => opt({ x: 1 }));
function evals(a) { return eval('arguments[0]') + arguments[0] }
t('evals', () => evals(2));
function strictEval(a) { 'use strict'; a = 9; return eval('arguments[0]') + arguments[0] }
t('strictEval', () => strictEval(2));
function shadow(arguments) { return arguments[0] }
t('shadow', () => shadow('xyz'));
function local() { var arguments = 'loc'; return arguments[1] }
t('local', () => local(1, 2));
function maybe() { var arguments; return arguments[1] }
t('maybe', () => maybe(1, 2));
function inner() { function f() { return arguments[0] } return [f('i'), arguments[0]] }
t('inner', () => inner('o'));
function decl(a) { function a() {} return [typeof arguments[0], typeof a] }
t('decl', () => decl(1));
function variable(a) { var a = 6; return arguments[0] }
t('variable', () => [variable(1), variable()]);
function keyEffects(a) { return [arguments[(a = 5, 0)], arguments[a - 5]] }
t('keyEffects', () => keyEffects(1));
function order(a) { return arguments[0] + (a = 5) + arguments[0] }
t('order', () => order(1));
function symbols() { return [typeof arguments[Symbol.iterator], Object.prototype.toString === arguments['toString'], typeof arguments['callee']] }
t('symbols', () => symbols(1));
function strictCallee() { 'use strict'; return arguments['callee'] }
t('strictCallee', () => strictCallee(1));
function withs(o) { with (o) { return arguments[0] } }
t('withs', () => [withs({ arguments: ['w'] }), typeof withs({ })]);
function* gen() { yield arguments[0]; yield arguments[1] }
t('gen', () => [...gen(1, 2)]);
function key() { return arguments[{ toString() { return '1' } }] }
t('key', () => key(1, 'k'));
function bad() { return arguments[{ toString() { throw new Error('no key') } }] }
t('bad', () => bad(1));
function applied() { arr[0] = 'later'; return arguments[0] }
const arr = ['now'];
t('applied', () => { arr[0] = 'now'; return [applied.apply(null, arr), arr[0] = 'now', applied(...arr)] });
function many() { return arguments[arguments.length - 1] }
t('many', () => many(1, 2, 3, 4, 5));
class C { constructor() { this.v = arguments[1] } m() { return arguments[0] } static s(a) { a = 2; return arguments[0] } get g() { return arguments[0] } }
class D extends C { constructor() { super(arguments[1], arguments[0]) } }
t('class', () => [new C(1, 2).v, new C().m(3), C.s(1), new C().g, new D(1, 2).v]);
t('new', () => { function F() { this.a = arguments[0]; this.n = arguments.length } const f = new F('n', 1); return [f.a, f.n] });
t('bound', () => sum.bind(null, 1, 2)(3));
t('callback', () => [3, 4].map(function () { return arguments[0] * 10 + arguments[1] }));
function typeofs() { return [typeof arguments[0], typeof arguments[5], arguments[0] === undefined, !arguments[1]] }
t('typeofs', () => typeofs(1));
function recurse(n) { return n ? recurse(n - 1, arguments[1] + arguments[0]) : arguments[1] }
t('recurse', () => recurse(5, 0));
Object.prototype[3] = 'inherited';
function inherits() { return [arguments[3], arguments[1]] }
t('inherits', () => inherits(1));
delete Object.prototype[3];
out.join('\n');
