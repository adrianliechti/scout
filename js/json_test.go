package js

import (
	"encoding/json"
	"math/rand"
	"strings"
	"testing"
)

// randomJSON makes a text, with keys that repeat in objects and from one to
// the next.
func randomJSON(rnd *rand.Rand, depth int) any {
	strs := []string{"", "a", "b", "key", "long key of an object", "1", "23", "4294967295", "x\"y", "back\\slash", "tab\t", "ünïcode", "😀", "\x01", "constructor", "toString", "length"}
	str := func() string {
		if rnd.Intn(3) == 0 {
			return strings.Repeat(strs[rnd.Intn(len(strs))], rnd.Intn(4)) + strs[rnd.Intn(len(strs))]
		}
		return strs[rnd.Intn(len(strs))]
	}
	n := rnd.Intn(8)
	if depth <= 0 && n > 5 {
		n = 0
	}
	switch n {
	case 0:
		return str()
	case 1:
		return float64(rnd.Intn(2000) - 1000)
	case 2:
		return rnd.NormFloat64() * []float64{1, 1e-9, 1e25, 0.001}[rnd.Intn(4)]
	case 3:
		return rnd.Intn(2) == 0
	case 4:
		return nil
	case 5:
		return str()
	case 6:
		a := make([]any, rnd.Intn(6))
		for i := range a {
			a[i] = randomJSON(rnd, depth-1)
		}
		return a
	}
	m := map[string]any{}
	for range rnd.Intn(6) {
		m[str()] = randomJSON(rnd, depth-1)
	}
	if rnd.Intn(20) == 0 {
		for i := range 40 {
			m[strings.Repeat("k", i)] = i
		}
	}
	return m
}

// What Go writes and JSON.parse reads, JSON.stringify writes and Go reads
// again.
func TestJSONRoundTrip(t *testing.T) {
	r := New()
	f, err := r.RunScript("f.js", "(function(t) { return JSON.stringify(JSON.parse(t)) })")
	if err != nil {
		t.Fatal(err)
	}
	rnd := rand.New(rand.NewSource(1))
	for i := range 4000 {
		v := randomJSON(rnd, 5)
		b, _ := json.Marshal(v)
		text := string(b)
		if i%2 == 0 {
			b, _ = json.MarshalIndent(v, " ", "\t")
			text = string(b)
		}
		got, err := r.Call(f, Undefined, StringValue(text))
		if err != nil {
			t.Fatalf("%v of %s", err, text)
		}
		var back any
		if err := json.Unmarshal([]byte(got.String()), &back); err != nil {
			t.Fatalf("%v of %s", err, got)
		}
		again, _ := json.Marshal(back)
		if want, _ := json.Marshal(v); string(again) != string(want) {
			t.Fatalf("%s became %s", want, again)
		}
	}
}

func TestJSONEdges(t *testing.T) {
	r := New()
	for _, c := range []struct{ src, want string }{
		// the last of the same keys counts, in the place of the first
		{`JSON.stringify(JSON.parse('{"a":1,"b":2,"a":3}'))`, `{"a":3,"b":2}`},
		{`JSON.stringify(JSON.parse('[{"a":1,"b":2},{"a":1,"a":2,"b":4},{"a":1,"c":5,"b":6}]'))`, `[{"a":1,"b":2},{"a":2,"b":4},{"a":1,"c":5,"b":6}]`},
		{`JSON.stringify(JSON.parse('{"b":1,"2":2,"1":3}'))`, `{"1":3,"2":2,"b":1}`},
		{`JSON.stringify(JSON.parse('{"__proto__":1}')) + Object.keys(JSON.parse('{"__proto__":[]}'))`, `{"__proto__":1}__proto__`},
		{`1 / JSON.parse('-0') + ' ' + JSON.parse('-0.0e1') + ' ' + JSON.parse('0.1') + ' ' + JSON.parse('123456789012345678')`, `-Infinity 0 0.1 123456789012345680`},
		{`JSON.parse('[1.7976931348623157e308,5e-324,0.30000000000000004,9007199254740993]').join()`, `1.7976931348623157e+308,5e-324,0.30000000000000004,9007199254740992`},
		{`JSON.stringify(['\ud800', '\udc00\ud800', '\ud83d\ude00', 'é"\u0001'])`, `["\ud800","\udc00\ud800","😀","é\"\u0001"]`},
		{`JSON.stringify({a: undefined, b: () => 1, [Symbol()]: 1, c: [undefined, , 1]})`, `{"c":[null,null,1]}`},
		// what changes the object meanwhile
		{`var o = {a: {toJSON() { delete o.b; o.c = 5; o.d = 6; return 1 }}, b: 2, c: 3}; JSON.stringify(o)`, `{"a":1,"c":5}`},
		{`var o = {a: 1, get b() { delete this.c; return 2 }, c: 3}; JSON.stringify(o)`, `{"a":1,"b":2}`},
		{`var a = [{toJSON() { a.length = 1; return 1 }}, 2, 3]; JSON.stringify(a)`, `[1,null,null]`},
		{`Object.prototype.toJSON = function() { return 'x' }; var s = JSON.stringify([{a: 1}, {a: 2}]); delete Object.prototype.toJSON; s + JSON.stringify([{a: 1}, {a: 2}])`, `"x"[{"a":1},{"a":2}]`},
		{`JSON.stringify({a: [1, {b: 2}], c: {}}, null, 1)`, "{\n \"a\": [\n  1,\n  {\n   \"b\": 2\n  }\n ],\n \"c\": {}\n}"},
		{`try { JSON.parse('{"a":1} x') } catch (e) { e.message }`, `Unexpected non-whitespace character after JSON at position 8 (line 1 column 9)`},
		{`try { JSON.parse('{"a":1,}') } catch (e) { e.message }`, `Expected double-quoted property name in JSON at position 7 (line 1 column 8)`},
		{`try { JSON.parse('["é", x]') } catch (e) { e.message }`, `Unexpected token 'x', "["é", x]" is not valid JSON`},
		{`try { JSON.parse('"a\nb"') } catch (e) { e.message }`, `Bad control character in string literal in JSON at position 2 (line 1 column 3)`},
	} {
		v, err := r.RunScript("t.js", c.src)
		if err != nil {
			t.Errorf("%s: %v", c.src, err)
		} else if v.String() != c.want {
			t.Errorf("%s = %s, want %s", c.src, v, c.want)
		}
	}
}

func TestJSONReviverSource(t *testing.T) {
	re := New().Realm()
	got := mustRun(t, re, `
		const seen = [], contexts = new Set();
		const input = ' {"1": 2, "0": 0, "text": "雪\\u0041", "1": 9007199254740993, "arr": [1e3, -0, {"a":4}], "x": true} ';
		const obj = JSON.parse(input, function(k,v,c) {
			if (contexts.has(c) || Object.getPrototypeOf(c) !== Object.prototype) throw Error("context");
			contexts.add(c);
			if (k === "0" && v === 1000) {
				this[1] = +0;
				this[2] = {a: 4};
			}
			seen.push(k+":"+(Object.hasOwn(c,"source") ? c.source : "-"));
			return v;
		});
		seen.join("|")
	`)
	if want := `0:0|1:9007199254740993|text:"雪\u0041"|0:1e3|1:-|a:-|2:-|arr:-|x:true|:-`; got.String() != want {
		t.Fatalf("reviver saw %s, want %s", got, want)
	}
}

func TestJSONReviverCycle(t *testing.T) {
	got := mustRun(t, New().Realm(), `
		try {
			JSON.parse('[1,2]', function (key,v) {
				if (key === "0") this[1] = this;
				return v;
			});
		} catch (e) { e.name; }
	`)
	if got.String() != "RangeError" {
		t.Fatalf("expected RangeError for cycle, got %v", got)
	}
}
