package browser

import "testing"

// The tests check that nothing changes the component values that
// cssParseComponents shares.
func init() { cssParsed.verify, cssParsedLong.verify = true, true }

func TestCSSParsedShared(t *testing.T) {
	var c cssParsedCache
	a, b := c.get("1px solid  red"), c.get("1px solid  red")
	if len(a) != 5 || &a[0] != &b[0] {
		t.Fatalf("not shared: %v %v", a, b)
	}
	if cap(a) != len(a) {
		t.Error("appending would write to the shared values")
	}
	for i := range 3 * cssParsedCount {
		c.get(cssNum(float64(i)) + "px")
	}
	if n := len(c.now) + len(c.old); n > 2*cssParsedCount {
		t.Errorf("%d kept", n)
	}
	if d := c.get("1px solid  red"); &a[0] == &d[0] {
		t.Error("kept longer than two generations")
	}
}

func TestCSSUnicodeComponents(t *testing.T) {
	for _, tt := range []struct {
		text string
		kind cssTT
		want string
	}{
		{`é\中\1F33F x`, tkIdent, "é中🌿x"},
		{`-🌿\31 0`, tkIdent, "-🌿10"},
		{`12.3μ\m`, tkDimension, "μm"},
		{`url(日本\ 語/\🌿.png )`, tkURL, "日本 語/🌿.png"},
		{"'é\\\r\n中\\🌿'", tkString, "é中🌿"},
		{"'\\\ntext'", tkString, "text"},
		{"a\x00b\xffz", tkIdent, "a�b�z"},
		{"abc\\", tkIdent, "abc�"},
		{"#\\", tkHash, "�"},
	} {
		got := cssParseOwned(tt.text)
		if len(got) != 1 || !got[0].isToken(tt.kind) || got[0].tok.value != tt.want {
			t.Errorf("%q: got %+v, want %d %q", tt.text, got, tt.kind, tt.want)
		}
	}
	if got := cssRoundNumbers(`"日本" 66.666667% / 0.12345678é`); got != `"日本" 66.6667% / 0.123457é` {
		t.Errorf("numbers after multi-byte text: %q", got)
	}
}

func TestSelectorEscapes(t *testing.T) {
	_, p := newTestPage(t)
	loadHTML(t, p, "<!doctype html><p class='a� sm:hover'>one</p><p>two</p>")
	got := eval(t, p, `['.a\\', '.sm\\:hover', 'p:nth-child(+n + 2)', 'p:nth-child(2n-1)']
		.map(s => document.querySelector(s).textContent).join(',')`)
	if got != "one,one,two,one" {
		t.Errorf("matched %s", got)
	}
}

func TestCSSGroupedRuleOrder(t *testing.T) {
	_, p := newTestPage(t)
	loadHTML(t, p, `<!doctype html><style>
	@layer app { @media screen {
		.café { --json: { x: 1; y: 2 }; color: red;
			&:is(.first, .last) { top: 2px }
			@media all { left: 7px; & span { width: 20px } }
			color: blue
		}
		.b { margin: 1px }
	} }
	.c { display: none }
	</style><div class="café first" id="x"></div>`)
	got := eval(t, p, `(() => {
		const sheet = document.styleSheets[0], group = sheet.cssRules[0].cssRules[0]
		const rule = group.cssRules[0]
		group.insertRule(".new { height: 3px }", 1)
		const s = getComputedStyle(x)
		return [rule.cssRules.length, group.cssRules[1].selectorText,
				group.cssRules[2].selectorText, sheet.cssRules[1].selectorText,
				s.color, s.top, s.left, rule.style.getPropertyValue("--json").includes("y")].join("|")
	})()`)
	if got != "3|.new|.b|.c|rgb(0, 0, 255)|2px|7px|true" {
		t.Errorf("nested declarations: %s", got)
	}
}

func TestCSSGroupBoundaries(t *testing.T) {
	// Skipping an invalid group and discarding an unfinished selector
	// both have to stop at the right closing brace.
	rules := cssParseSheetText(&cssSheet{}, `
		@layer bad, also-bad { .ignore { --a: "}"; x: f(}); } }
		@media screen {
			@supports (display: grid) {
				.a:nth-child(2 of .item) { left: 3px }
				.unfinished
			}
			.b { color: red }
			@layer name
		}
		.after { display: block }`)
	if len(rules) != 2 || rules[0].kind != cssRuleMedia || rules[1].cssText() != ".after { display: block; }" {
		t.Fatalf("lost sheet boundary after a group, got %d top-level rules", len(rules))
	}
	group := rules[0].children
	if len(group) != 3 || group[0].kind != cssRuleSupports || group[1].cssText() != ".b { color: red; }" || group[2].kind != cssRuleLayerStatement {
		t.Fatalf("lost group boundary: %s", rules[0].cssText())
	}
	if sub := group[0].children; len(sub) != 1 || sub[0].cssText() != ".a:nth-child(2 of .item) { left: 3px; }" {
		t.Fatalf("nested rule: %s", group[0].cssText())
	}
}

func TestCSSLonghandStorage(t *testing.T) {
	b := cssParseInlineStyle("margin: var(--gap)", false)
	ls := b.longhands()
	if len(ls) != 4 || &ls[0] != &b.decls[0] || b.expandedIndex != nil {
		t.Fatal("the cascade copied a short list of longhands")
	}
	if names := b.varNames(); len(names) != 1 || names[0] != "--gap" {
		t.Fatalf("custom property names: %v", names)
	}
	same := cssParseInlineStyle("margin: var(--gap)", false)
	if diff, ok := cssBlockDiff(b, same); !ok || len(diff) != 0 {
		t.Errorf("identical pending substitutions differ: %v", diff)
	}
	// Replacing a small block with a shorthand kept whole must leave
	// the original declarations intact, including the declaration whose
	// priority wins over that of the shorthand.
	b.setCSSText("border-top-color: red !important; border: var(--stroke); left: 2px")
	if x, ok := b.lookup("border-top-color"); !ok || !x.important || x.value != "red" {
		t.Fatalf("lost important declaration: %+v", x)
	}
	if x, ok := b.lookup("border-left-color"); !ok || x.pending == nil || x.pending.text != "var(--stroke)" {
		t.Fatalf("lost pending substitution: %+v", x)
	}
	if b.find("border") < 0 || b.find("border-left-color") >= 0 || b.index("left") != len(b.longhands())-1 {
		t.Fatalf("lost original declarations or their order: %s", b.cssText())
	}
	if names := b.varNames(); len(names) != 1 || names[0] != "--stroke" {
		t.Fatalf("stale custom property names: %v", names)
	}
	b.setCSSText("top: 7px")
	if x, ok := b.lookup("top"); !ok || x.value != "7px" || b.index("left") >= 0 || len(b.varNames()) != 0 {
		t.Fatalf("stale declarations: %s", b.cssText())
	}
}

func TestCSSComputedValuesForLayout(t *testing.T) {
	v := cssVals{m: map[string]string{"display": "block", "--a": "test", "content": ""}}
	v.forLayout(nil)
	for _, prop := range cssComputedList {
		if prop != "display" && prop != "content" {
			v.store(prop, prop)
		}
	}
	v.forLayout(nil)
	for _, prop := range append([]string{"--a"}, cssComputedList...) {
		want := prop
		switch prop {
		case "--a":
			want = "test"
		case "display":
			want = "block"
		case "content":
			want = ""
		}
		if val, ok := v.lookup(prop); !ok || val != want {
			t.Errorf("%q: %q, %t; want %q", prop, val, ok, want)
		}
	}
	// Switching back to the initial value must work for an entry in
	// the compact table and one that overflowed into the map.
	for _, prop := range cssComputedList {
		v.store(prop, cssInitial(prop))
		if val, ok := v.lookup(prop); !ok || val != cssInitial(prop) {
			t.Fatalf("%s: did not get the initial value", prop)
		}
		v.store(prop, "")
		if val, ok := v.lookup(prop); !ok || val != "" {
			t.Fatalf("%s: lost empty value", prop)
		}
	}
}

func TestCSSEarlyValues(t *testing.T) {
	v := new(cssVals)
	props := []string{"display", "position", "float", "zoom", "content", "appearance"}
	for i, prop := range props {
		v.store(prop, cssInitial(prop))
		v.store(prop, props[len(props)-1-i])
	}
	if v.m != nil {
		t.Fatal("allocated a map for the first few longhands")
	}
	v.store("color", "red")
	v.store("--custom", "")
	check := func() {
		t.Helper()
		for i, prop := range props {
			if got, ok := v.lookup(prop); !ok || got != props[len(props)-1-i] {
				t.Errorf("lost %s (%q)", prop, got)
			}
		}
		for prop, want := range map[string]string{"color": "red", "--custom": ""} {
			if got, ok := v.lookup(prop); !ok || got != want {
				t.Errorf("lost %s (%q)", prop, got)
			}
		}
	}
	check()
	v.forLayout(nil)
	check()
}

func TestCSSOwnedComponents(t *testing.T) {
	values := cssParseOwned("rgb(12 23 34 / var(--alpha))")
	for range 8 {
		other := cssParseOwned("rgb(45 56 67 / var(--other))")
		other[0].children[0].tok.value = "changed"
	}
	if got := cssSerializeValues(values); got != "rgb(12 23 34 / var(--alpha))" {
		t.Fatal(got)
	}
}

func TestCSSLayoutDeclarations(t *testing.T) {
	_, p := newTestPage(t)
	loadHTML(t, p, `<!doctype html><style>
		#parent { color: red; direction: rtl; --x: 11px }
		#child { padding-inline: var(--x) 8px; margin-block-start: 7px;
			overflow-y: hidden; -webkit-writing-mode: vertical-rl }
	</style><div id=parent><p id=child></p><input id=box type=checkbox></div>`)
	check := func() {
		t.Helper()
		if err := p.Do(func(c *Context) {
			c.layoutTree()
			for _, id := range []string{"parent", "child", "box"} {
				es := c.cssStyleOf(c.elementByID(c.doc, id), "")
				l := es.computedVals().props
				if l == nil {
					t.Errorf("%s has no layout values", id)
					continue
				}
				for _, name := range cssComputedList {
					info := cssProps[name]
					if l.mayDeclare(info) {
						continue
					}
					if d, _, _, ok := c.cssDeclFor(es, name); ok {
						t.Errorf("missed %s from %s on %s", name, d.name, id)
					} else if info.directInitial {
						if v := c.cssCompute(es, name); v != info.initial {
							t.Errorf("%s on %s: computed %q instead of %q", name, id, v, info.initial)
						}
					}
				}
			}
		}); err != nil {
			t.Fatal(err)
		}
	}
	check()
	eval(t, p, `child.style.cssText = "all: initial; margin-left: 18px; color: inherit"`)
	check()
	eval(t, p, `child.removeAttribute("style"); document.styleSheets[0].cssRules[1].style.cssText = "padding-left: 4px; overflow-y: hidden"`)
	check()
}

func TestCSSMatchedLists(t *testing.T) {
	st := &cssState{}
	buf := []cssMatched{{order: 5, block: &cssDeclBlock{}}, {order: 7, block: &cssDeclBlock{}}}
	list := st.keepMatches(buf)
	if cap(list) != len(list) || &list[0] == &buf[0] || &list[0] != &st.keepMatches(buf)[0] {
		t.Fatal("identical matches did not share an independent list")
	}
	// Equal rule order is not sufficient, e.g. two branches of a
	// selector list that carry different specificities.
	buf[0].spec++
	other := st.keepMatches(buf)
	if other[0].spec != 1 || list[0].spec != 0 {
		t.Fatal("shared a rule list with different specificity")
	}
	buf[1].block = &cssDeclBlock{}
	if st.keepMatches(buf)[1].block == other[1].block {
		t.Fatal("shared a rule list with a different declaration block")
	}
}

func TestCSSPendingFallbackSpacing(t *testing.T) {
	_, p := newTestPage(t)
	loadHTML(t, p, `<div id="box" style="width:var(--x, );left:inherit(--x , )"></div>`)
	expect(t, p, `
		const s=document.querySelector("#box").style;
		const read=()=>[s.width,s.left].join("|");
		read()
	`, "var(--x, )|inherit(--x , )")
	expect(t, p, `s.width="calc(var(--y , ) + 1px)"; s.left="inherit(--x,)"; read()`, "calc(var(--y , ) + 1px)|inherit(--x,)")
}

func TestCSSShapeMissingCoordinates(t *testing.T) {
	for _, input := range []string{"path(evenodd)", "path(nonzero)", "path(evenodd,)", "path('')", "path('not-a-path')", "polygon(evenodd)", "polygon(nonzero)"} {
		t.Run(input, func(t *testing.T) {
			if cssBlockSet(&cssDeclBlock{}, "clip-path", cssParseComponents(input), false, true) {
				t.Errorf("accepted %s", input)
			}
		})
	}
}

func TestCSSPathCommands(t *testing.T) {
	for path, want := range map[string]string{
		"M0 0 10 0 20 20z":                     "M 0 0 L 10 0 L 20 20 Z",
		"m0,0L.5.9z":                           "m 0 0 L 0.5 0.9 Z",
		"M12 2a10 10 0 100 20 10 10 0 000-20Z": "M 12 2 a 10 10 0 1 0 0 20 a 10 10 0 0 0 0 -20 Z",
		"M1-1L3 2z":                            "M 1 -1 L 3 2 Z",
		"m1.2.3L3.4.56":                        "m 1.2 0.3 L 3.4 0.56",
		"M0 0ZL1 1":                            "M 0 0 Z L 1 1",
		"M1 2 3":                               "",
		"L0 0":                                 "",
		"M1e44 2":                              "",
	} {
		if got, ok := cssPathData(path, false); ok != (want != "") || ok && got != want {
			t.Errorf("cssPathData(%q) = %q,%t, want %q", path, got, ok, want)
		}
	}
}

func TestCSSBasicShapeValues(t *testing.T) {
	_, p := newTestPage(t)
	loadHTML(t, p, `<div id=shape style="font-size:20px"></div>`)
	expect(t, p, `const box=document.getElementById("shape"),s=box.style;
		s.shapeOutside="margin-box circle(at 50px)";
		s.clipPath="border-box ellipse(2em 50% at top right)";
		[s.shapeOutside,s.clipPath,getComputedStyle(box).shapeOutside,getComputedStyle(box).clipPath].join("|")`,
		"circle(at 50px center)|ellipse(2em 50% at right top)|circle(at 50px 50%)|ellipse(40px 50% at 100% 0%)")
	expect(t, p, `s.shapeOutside="polygon(evenodd round 1em, 1px 2px, 3em 4em, 6pt 6%)";
		getComputedStyle(box).shapeOutside`, "polygon(evenodd round 20px, 1px 2px, 60px 80px, 8px 6%)")
	expect(t, p, `s.clipPath="shape(from top left, arc by 1em 2em of 50% large cw rotate 0deg, close)";
		getComputedStyle(box).clipPath`, "shape(from 0% 0%, arc by 20px 40px of 50% cw large, close)")
	for _, in := range []string{
		"circle(at 50% left)", "ellipse(at top 3px)", "circle(at right 5% top)",
		"polygon(round -1px, 1px 1px)", "polygon(round 2%, 1px 1px)",
		"shape(from 0 0)", "shape(from 0 0,)", "shape(from 0 0, curve by 2px 3px)",
		"shape(from 0 0, curve by 2px 3px with 1px 2px /)",
		"shape(from 0 0, arc to top left of 20% large small)",
		"shape(from 0 0, arc by 20px 20px of 10% cw ccw)",
	} {
		for _, prop := range []string{"clip-path", "shape-outside"} {
			if cssBlockSet(&cssDeclBlock{}, prop, cssParseComponents(in), false, true) {
				t.Errorf("%s accepted %q", prop, in)
			}
		}
	}
}
