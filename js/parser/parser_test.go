package parser

import "testing"

func TestLexerBasics(t *testing.T) {
	l := NewLexer("a = 0x1F + 1_000 + .5e1 + 'h\\u0041' + 10n", "")
	var toks []Token
	for {
		tk := l.Next()
		if tk.Type == EOF {
			break
		}
		toks = append(toks, tk)
	}
	if len(toks) != 11 {
		t.Fatalf("got %d tokens", len(toks))
	}
	if toks[2].Num != 31 || toks[4].Num != 1000 || toks[6].Num != 5 {
		t.Fatalf("bad numbers: %v %v %v", toks[2].Num, toks[4].Num, toks[6].Num)
	}
	if toks[8].Value != "hA" {
		t.Fatalf("bad string %q", toks[8].Value)
	}
	if toks[10].Type != BigInt || toks[10].Value != "10" {
		t.Fatalf("bad bigint %v", toks[10])
	}
}

func TestWTF8RoundTrip(t *testing.T) {
	u := []uint16{'a', 0xd800, 'b', 0xd83d, 0xde00, 0xdc00}
	s := EncodeWTF8(u)
	back := DecodeWTF8(s)
	if len(back) != len(u) {
		t.Fatalf("len %d != %d", len(back), len(u))
	}
	for i := range u {
		if u[i] != back[i] {
			t.Fatalf("mismatch at %d", i)
		}
	}
}

func TestNumberToString(t *testing.T) {
	cases := map[float64]string{
		1: "1", 1.5: "1.5", 1e21: "1e+21", 1e-7: "1e-7", 123e-20: "1.23e-18",
		0.000001: "0.000001", 19686109595169230000: "19686109595169230000",
		-0.5: "-0.5", 1000000000000000128: "1000000000000000100",
		1.5e-309: "1.5e-309", 5e-324: "5e-324", 1.7976931348623157e308: "1.7976931348623157e+308", 1.25e21: "1.25e+21", 9.5e-7: "9.5e-7",
	}
	for f, want := range cases {
		if got := NumberToString(f); got != want {
			t.Errorf("NumberToString(%v) = %q, want %q", f, got, want)
		}
	}
}

func mustParse(t *testing.T, src string, module bool) *Program {
	t.Helper()
	p, err := Parse(src, Options{Module: module})
	if err != nil {
		t.Fatalf("parse %q: %v", src, err)
	}
	return p
}

func TestParseValid(t *testing.T) {
	valid := []string{
		"var a = 1, b; let c = [1,,2,...d]; const {x, y: [z = 1] = [], ...r} = o;",
		"a = b ? c : d => d * 2; (a, b) => { return a + b }; async x => await x; async (a, ...b) => b;",
		"x = {a, b: 1, [c]: 2, get d() { return 1 }, set d(v) {}, *g() { yield 1 }, async m() {}, async *ag() {}, __proto__: null};",
		"class A extends B { #p = 1; static s = 2; static { this.t = 3 } constructor() { super(); } m() { return this.#p } get g() {} static #q() {} }",
		"for (let i = 0; i < 10; i++) {} for (const k in o) {} for (var v of a) {} for ([a, b] of c) {}",
		"a?.b?.[c]?.(d); a ?? b; a ||= b; a &&= c; a ??= d; x **= 2;",
		"label: for (;;) { continue label; break label; }",
		"try { throw 1 } catch { } finally { } try {} catch ({message}) {}",
		"switch (x) { case 1: break; default: }",
		"`a${b}c${`d${e}`}`; tag`x${y}`; String.raw`\\unicode`;",
		"/re[/]g/.test(s); a = b / c / d; x = y /= 2;",
		"function* g() { const x = yield; yield* other(); }",
		"async function f() { for await (const x of y) {} await using r = q; }",
		"var let = 1; let = 2; var yield = 3; var await = 4; var async = 5; async = 6;",
		"if (a) function f() {} else function g() {}",
		"a\n++b",
		"x = function () { 'use strict'; return this }",
		"new new A()(); new A.b.c; function f() { new.target }",
		"o = {if: 1, class: 2, new: 3}; o.if; o.class",
		"({a} = b); [a, ...b] = c; ({a: x.y, b: z[0]} = w);",
		"do x; while (0) y",
		"x = class { static async *[Symbol.iterator]() {} }",
		"a = b\n/hi/g.exec(c)",
		"using\nx = 1",
	}
	for _, src := range valid {
		mustParse(t, src, false)
	}
	mustParse(t, "import a, {b as c} from 'x'; import * as ns from 'y'; export default function () {} export {c as d}; export * from 'z'; export const q = 1; await 1;", true)
}

func TestParseInvalid(t *testing.T) {
	invalid := []string{
		"do", "do;", "do{}", "if", "if\n", "if 1", "if \x00", "if ;", "if 'abc'",
		"if `abc`", "if /abc/", "if abc", "if abc\\u0064",
		"0.a", "0_0", "00_0", "01_0", "08_0", "09_0",
		"'use strict'; var yield;", "'use strict'; with (a) {}",
		"function f(a, a) { 'use strict' }", "(a, a) => 1",
		"a ?? b || c", "-1 ** 2", "class A { constructor() {} constructor() {} }",
		"let let = 1", "({a = 1})", "for (let x = 1 of y) {}",
		"break;", "continue;", "x: x: ;",
		"function f(a = 1) { 'use strict' }",
		"new a?.b()", "a?.b`c`", "class A { #a; #a }",
		"(function({yield}) { 'use strict'; return 1; })",
	}
	for _, src := range invalid {
		if _, err := Parse(src, Options{}); err == nil {
			// ({a = 1}) is only detected by the compiler
			if src == "({a = 1})" {
				continue
			}
			t.Errorf("expected syntax error for %q", src)
		}
	}
}

// These forms start as valid expressions. Only the enclosing assignment
// or arrow tells the parser which rules to apply.
func TestCoverGrammar(t *testing.T) {
	for _, src := range []string{
		`0, [...xs,] = []`,
		`0, {...x,} = {}`,
		`([{...x,}]) => 1`,
		`async (...args,) => 1`,
		`async (x = await) => 1`,
		`async (x = {await}) => 1`,
		`async (x = (...await) => 1) => 1`,
		`async (x = await => 1) => 1`,
		`async () => { (x = await/r/g) => 1 }`,
		`function* g() { (x = yield) => 1 }`,
		`function* g() { (x = yield y, z = function*(){yield 0}) => 1 }`,
		`class C { #x; f(){ return #x in () => 1 } }`,
		`a && async () => 1`,
		`a ** () => 1`,
		`new () => 1`,
		`!() => 1`,
		`async function f(){return await x ** 2}`,
	} {
		if _, err := Parse(src, Options{}); err == nil {
			t.Errorf("accepted %q", src)
		}
	}
	for _, src := range []string{
		`0, [...xs,], {...o,}, async(...args,)`,
		`[...xs] = []; ({...x} = {})`,
		`async (x, y,) => 1`,
		`async (x = {await:1}, y = o.await) => x`,
		`async (x = () => await, y = function(await){}) => x`,
		`async (x = async () => await f()) => x`,
		`function* g() {yield; (x = function*(){yield 0}) => x}`,
		`async function f(){await 0; (x = () => 0) => x; return (await x) ** 2}`,
		`class C { #x; f(){ return #x in (() => 1) } }`,
		`a && (async () => 1)`,
	} {
		if _, err := Parse(src, Options{}); err != nil {
			t.Errorf("%s: %v", src, err)
		}
	}
}

func TestDeclarationContexts(t *testing.T) {
	for _, tc := range []struct {
		src  string
		opts Options
		ok   bool
	}{
		{`for (var k \u0069n obj) { }`, Options{}, false},
		{`for (k i\u006e obj) { }`, Options{}, false},
		{`for (let k o\u0066 list) { }`, Options{}, false},
		{`try {} catch (let) {}`, Options{}, true},
		{`try {} catch ({x: let}) {}`, Options{}, true},
		{`"use strict"; try {} catch (let) {}`, Options{}, false},
		{`try {} catch ([let]) {}`, Options{Module: true}, false},
		{`const {x: let} = obj`, Options{}, false},
		{`"use strict"; using x = null`, Options{}, false},
		{`{ using x = null }`, Options{}, true},
		{`using x = null`, Options{Module: true}, true},
		{`using x = null`, Options{AllowReturn: true}, true},
		{"import './x.js'\nwith { type: 'json' };", Options{Module: true}, true},
		{"export * from './x.js'\nwith {};", Options{Module: true}, true},
		{"class A { get\n*f(){} static set\n*g(){} }", Options{}, true},
		{"class A { get\nx(){} set\nx(y){} }", Options{}, true},
		{`class A { static { (function await(await){}); (function* await(){}); } }`, Options{}, true},
		{`class A { static { (function await(){}); } }`, Options{Module: true}, false},
		{`class A { static { await: 0; } }`, Options{}, false},
		{`class A { static { (x = await) => 0; } }`, Options{}, false},
	} {
		if _, err := Parse(tc.src, tc.opts); (err == nil) != tc.ok {
			t.Errorf("%s with %+v: want valid=%t, got %v", tc.src, tc.opts, tc.ok, err)
		}
	}
}
