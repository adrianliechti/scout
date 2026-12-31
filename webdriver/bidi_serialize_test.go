package webdriver

import (
	"encoding/json/v2"
	"strings"
	"testing"

	"github.com/adrianliechti/scout/internal/wire"
)

// A DOM collection serializes as its nodes, even if it can be called like
// document.all. No page-supplied constructor or iterator is needed.
func TestBiDiDOMCollections(t *testing.T) {
	d := newDriver(t)
	c := dialBiDi(t, strings.Replace(d.base, "http", "ws", 1)+"/session")
	c.call("session.new", map[string]any{"capabilities": map[string]any{}})
	id := str(c.call("browsingContext.create", map[string]any{"type": "tab"})["context"])
	evalIn(c, id, `document.body.innerHTML = '<form><select><option>x</option></select></form>';
		Object.defineProperty(HTMLAllCollection.prototype, 'constructor', { get() { throw Error('constructor read'); } });
		HTMLAllCollection.prototype[Symbol.iterator] = () => { throw Error('iterated'); }; 0`)
	for _, tc := range []struct {
		expr, kind string
		count      int
	}{
		{"document.all", "htmlcollection", 6},
		{"document.forms", "htmlcollection", 1},
		{"document.forms[0].elements", "htmlcollection", 1},
		{"document.querySelector('select').options", "htmlcollection", 1},
		{"document.querySelectorAll('option')", "nodelist", 1},
		{"() => 1", "function", 0},
	} {
		kind, value := remote(evalIn(c, id, tc.expr)["result"])
		nodes, _ := value.([]any)
		if kind != tc.kind || len(nodes) != tc.count {
			t.Errorf("%s: %s with %d items, want %s with %d", tc.expr, kind, len(nodes), tc.kind, tc.count)
		}
		for _, item := range nodes {
			if typ, _ := remote(item); typ != "node" {
				t.Errorf("%s item: %v", tc.expr, item)
			}
		}
	}
}

// Serializing results and console arguments, and deserializing arguments,
// must not run page script beyond the [[Get]]s the spec asks for: a page
// that replaces built-ins or wraps values in Proxies cannot tell that a
// driver looked at them.
func TestBiDiSerializationInvisible(t *testing.T) {
	s := site(t)
	d := newDriver(t)
	c := dialBiDi(t, strings.Replace(d.base, "http", "ws", 1)+"/session")
	c.call("session.new", map[string]any{"capabilities": map[string]any{}})
	c.call("session.subscribe", map[string]any{"events": []string{"log.entryAdded"}})
	id := str(c.call("browsingContext.create", map[string]any{"type": "tab"})["context"])
	c.call("browsingContext.navigate", map[string]any{"context": id, "url": s.URL + "/", "wait": "complete"})

	evalIn(c, id, `window.hits = []; const hit = k => { hits[hits.length] = k; };
		const big = {n: 1, m: new Map([[1, 'one'], ['k', {deep: true}]]), s: new Set(['a', 2]),
			d: new Date(Date.UTC(2020, 0, 2, 3, 4, 5, 6)), r: /a+b/gi, e: new Error('boom'),
			arr: [1, 'two', null, undefined, -0, NaN, 10n], el: document.querySelector('.para')};
		big.self = big;
		Object.defineProperty(big, 'g', {enumerable: true, get() { hit('own getter'); return 'got'; }});
		big.p = new Proxy({}, {ownKeys() { hit('ownKeys trap'); return []; },
			get() { hit('get trap'); }, getPrototypeOf() { hit('proto trap'); return null; }});
		Object.defineProperty(big.e, 'stack', {get() { hit('stack getter'); return ''; }});
		Object.defineProperty(big.r, 'source', {get() { hit('source getter'); return ''; }});
		window.big = big;
		const hook = (o, k) => { const d = Object.getOwnPropertyDescriptor(o, k);
			const w = d.get ? {get() { hits[hits.length] = String(k); return d.get.call(this); }} : {value: function () { hits[hits.length] = String(k); return d.value.apply(this, arguments); }};
			Object.defineProperty(o, k, Object.assign({}, d, w)); };
		for (const [o, ks] of [[Map.prototype, ['get', 'set', 'entries']], [Set.prototype, ['add', 'values']],
			[Array.prototype, ['map', 'push', Symbol.iterator]], [Object, ['keys', 'defineProperty']],
			[JSON, ['stringify', 'parse']], [Object.prototype, ['toString']], [Date.prototype, ['toISOString']],
			[Node.prototype, ['childNodes', 'nodeType']], [Element.prototype, ['attributes', 'localName', 'shadowRoot']]])
			for (const k of ks) hook(o, k);
		1`)

	r := c.call("script.evaluate", map[string]any{"expression": "big", "target": map[string]any{"context": id},
		"awaitPromise": false, "serializationOptions": map[string]any{"maxObjectDepth": 3, "maxDomDepth": 1}})
	got, _ := json.Marshal(r["result"], wire.Encode)
	for _, want := range []string{
		`["n",{"type":"number","value":1}]`,
		`{"type":"map","value":[[{"type":"number","value":1},{"type":"string","value":"one"}],["k",{"type":"object","value":[["deep",{"type":"boolean","value":true}]]}]]}`,
		`{"type":"set","value":[{"type":"string","value":"a"},{"type":"number","value":2}]}`,
		`{"type":"date","value":"2020-01-02T03:04:05.006Z"}`,
		`{"type":"regexp","value":{"flags":"gi","pattern":"a+b"}}`,
		`["e",{"type":"error"}]`,
		`{"type":"bigint","value":"10"}`, `{"type":"number","value":"-0"}`, `{"type":"number","value":"NaN"}`,
		`"localName":"p"`, `"nodeType":1`,
		`["g",{"type":"string","value":"got"}]`,
		`["p",{"type":"proxy"}]`,
		`["self",{"internalId":"1","type":"object"}]`,
	} {
		if !strings.Contains(string(got), want) {
			t.Errorf("serialized value lacks %s:\n%s", want, got)
		}
	}

	// Arguments of every kind arrive as the values they stand for.
	r = c.call("script.callFunction", map[string]any{
		"functionDeclaration": `(o, m, s, d, re, a, n) => [o.k, o.__proto__ === 1, m.get(2), s.has('x'), d.getTime(),
			re.flags + re.source, a.length, Object.is(n, -0)].join()`,
		"target": map[string]any{"context": id}, "awaitPromise": false,
		"arguments": []any{
			map[string]any{"type": "object", "value": []any{[]any{"k", map[string]any{"type": "string", "value": "v"}},
				[]any{"__proto__", map[string]any{"type": "number", "value": 1}}}},
			map[string]any{"type": "map", "value": []any{[]any{map[string]any{"type": "number", "value": 2}, map[string]any{"type": "boolean", "value": true}}}},
			map[string]any{"type": "set", "value": []any{map[string]any{"type": "string", "value": "x"}}},
			map[string]any{"type": "date", "value": "2020-01-02T03:04:05.006Z"},
			map[string]any{"type": "regexp", "value": map[string]any{"pattern": "a", "flags": "g"}},
			map[string]any{"type": "array", "value": []any{map[string]any{"type": "null"}, map[string]any{"type": "bigint", "value": "5"}}},
			map[string]any{"type": "number", "value": "-0"},
		},
	})
	_, v := remote(r["result"])
	// m.get and s.has ran in the function itself: its own calls count.
	eq(t, "arguments", v, "v,true,true,true,1577934245006,ga,2,true")
	c.call("script.evaluate", map[string]any{"expression": "hits.length = 0", "target": map[string]any{"context": id}, "awaitPromise": false})

	evalIn(c, id, "console.log('%d %s', big, big.e, big, big.p, big.r)")
	lg := c.event("log.entryAdded", nil)
	if text := str(lg["text"]); !strings.Contains(text, "NaN Error: boom") || !strings.Contains(text, "g: (...)") ||
		!strings.Contains(text, "Proxy(Object)") || !strings.HasSuffix(text, "/a+b/gi") {
		t.Errorf("log text = %q", text)
	}
	r = c.call("script.evaluate", map[string]any{"expression": "hits.join()", "target": map[string]any{"context": id}, "awaitPromise": false})
	_, v = remote(r["result"])
	// The spec's EnumerableOwnProperties reads big.g for each log argument,
	// as Chrome does; nothing else runs.
	eq(t, "page code run by serialization", v, "own getter,own getter")
}
