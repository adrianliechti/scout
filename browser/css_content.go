package browser

import "strings"

// cssNormalizeContent parses the value of content: strings, images, counters,
// attributes and quotes, and after a slash the alternative text.
func cssNormalizeContent(vals []cssValue) (string, bool) {
	vals = cssTrimWS(vals)
	if len(vals) == 1 && (vals[0].isIdent("normal") || vals[0].isIdent("none")) {
		return strings.ToLower(vals[0].tok.value), true
	}
	var parts []string
	alt := false
	n := 0 // items on this side of the slash
	for i := range vals {
		v := &vals[i]
		text, ok := "", true
		switch {
		case v.isWS():
			continue
		case v.isDelim("/"):
			if alt || n == 0 {
				return "", false
			}
			alt, n = true, 0
			parts = append(parts, "/")
			continue
		case v.isToken(tkString):
			text = cssSerializeValues(vals[i : i+1])
		case v.fn && (strings.EqualFold(v.tok.value, "counter") || strings.EqualFold(v.tok.value, "counters")):
			text, ok = cssNormalizeCounterFn(v)
		case v.fn && strings.EqualFold(v.tok.value, "attr"):
			_, ok = cssParseAttrFn(cssTrimWS(v.children))
			text = cssSerializeValues(vals[i : i+1])
		case alt:
			return "", false
		case v.isIdent("open-quote"), v.isIdent("close-quote"), v.isIdent("no-open-quote"), v.isIdent("no-close-quote"):
			text = strings.ToLower(v.tok.value)
		case v.isToken(tkURL), v.fn && cssIsImageFunction(v.tok.value):
			text = cssSerializeValues(vals[i : i+1])
		default:
			return "", false
		}
		if !ok {
			return "", false
		}
		parts = append(parts, text)
		n++
	}
	return strings.Join(parts, " "), n > 0
}

// cssNormalizeCounterFn parses counter(name, style?) and
// counters(name, string, style?).
func cssNormalizeCounterFn(v *cssValue) (string, bool) {
	args := cssSplitCommas(cssTrimWS(v.children))
	want := 1
	if strings.EqualFold(v.tok.value, "counters") {
		want = 2
	}
	if len(args) != want && len(args) != want+1 {
		return "", false
	}
	var out []string
	for i, a := range args {
		a = cssTrimWS(a)
		if len(a) != 1 || !a[0].isToken(tkIdent) && (i != 1 || want != 2 || !a[0].isToken(tkString)) &&
			(i != want || !a[0].fn || !strings.EqualFold(a[0].tok.value, "symbols")) {
			return "", false
		}
		if i == 1 && want == 2 && !a[0].isToken(tkString) || i == 0 && a[0].isIdent("none") {
			return "", false
		}
		if i == want && a[0].isIdent("decimal") {
			continue // (the default)
		}
		out = append(out, cssSerializeValues(a))
	}
	return strings.ToLower(v.tok.value) + "(" + strings.Join(out, ", ") + ")", true
}
