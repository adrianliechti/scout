package browser

// CSS math functions (CSS Values 4 §10): calc(), min(), max(), clamp(),
// the stepped value functions round(), mod() and rem(), the trigonometric
// and exponential functions, abs() and sign().
//
// An expression is parsed into a calculation tree, typed (§10.8: lengths,
// angles, times... with percentages resolved to one of them), then
// simplified (§10.10). What can be resolved when the value is parsed (numbers
// and absolute units) is folded the way Chrome folds it; relative units are
// resolved when the value is computed, and percentages, when they can't be,
// are left for layout, which evaluates the tree with their basis.

import (
	"math"
	"strconv"
	"strings"
)

type calcOp uint8

const (
	calcLeaf    calcOp = iota // a numeric value
	calcSum                   // kids added
	calcProduct               // kids multiplied
	calcNegate                // -kid
	calcInvert                // 1/kid
	calcFunc                  // a math function of kids: min(), max(), round()...
)

// calcNode is a node of a calculation tree. Nodes are not modified once
// built: simplification makes new ones.
type calcNode struct {
	op   calcOp
	fn   string // calcFunc: the function's name, lowercase
	mode string // round(): the rounding strategy ("" is nearest)
	val  float64
	unit string // calcLeaf: "" for a number, "%", or a lowercase unit
	kids []*calcNode
	typ  calcType
}

// Base types (CSS Typed OM §5.1) and the index of the percent entry.
const (
	calcLength = iota
	calcAngle
	calcTime
	calcFrequency
	calcResolution
	calcFlex
	calcPercent
	calcBases
)

var calcBaseNames = [...]string{"length", "angle", "time", "frequency", "resolution", "flex", "percentage"}

// calcType is a CSS type: an exponent per base type, and the base type the
// percentages were resolved to (its index + 1, 0 if none).
type calcType struct {
	exp  [calcBases]int8
	hint int8
}

func (t calcType) applyHint(h int8) calcType {
	t.exp[h-1] += t.exp[calcPercent]
	t.exp[calcPercent] = 0
	t.hint = h
	return t
}

// calcAddTypes adds two types (CSS Typed OM, "add two types").
func calcAddTypes(a, b calcType) (calcType, bool) {
	switch {
	case a.hint != 0 && b.hint != 0 && a.hint != b.hint:
		return calcType{}, false
	case a.hint != 0 && b.hint == 0:
		b = b.applyHint(a.hint)
	case b.hint != 0 && a.hint == 0:
		a = a.applyHint(b.hint)
	}
	if a.exp == b.exp {
		return a, true
	}
	if a.hint == 0 && (a.exp[calcPercent] != 0 || b.exp[calcPercent] != 0) && (a.hasNonPercent() || b.hasNonPercent()) {
		for h := int8(1); h <= calcPercent; h++ {
			pa, pb := a.applyHint(h), b.applyHint(h)
			if pa.exp == pb.exp {
				return pa, true
			}
		}
	}
	return calcType{}, false
}

func (t calcType) hasNonPercent() bool {
	for i := 0; i < calcPercent; i++ {
		if t.exp[i] != 0 {
			return true
		}
	}
	return false
}

// calcMulTypes multiplies two types.
func calcMulTypes(a, b calcType) (calcType, bool) {
	switch {
	case a.hint != 0 && b.hint != 0 && a.hint != b.hint:
		return calcType{}, false
	case a.hint != 0 && b.hint == 0:
		b = b.applyHint(a.hint)
	case b.hint != 0 && a.hint == 0:
		a = a.applyHint(b.hint)
	}
	for i := range a.exp {
		a.exp[i] += b.exp[i]
	}
	return a, true
}

func (t calcType) inverse() calcType {
	for i := range t.exp {
		t.exp[i] = -t.exp[i]
	}
	return t
}

func (t calcType) isNumber() bool { return t.exp == [calcBases]int8{} && t.hint == 0 }

// is reports whether t is the base type b (percentages allowed when they
// resolve to it), or only a percentage.
func (t calcType) is(b int) bool {
	for i, e := range t.exp {
		if i == b && e != 1 || i != b && e != 0 {
			return false
		}
	}
	return true
}

// kind names a type the way cssCalc.kind() does: "number", "length",
// "percentage", "length-percentage"... or "invalid".
func (t calcType) kind() string {
	if t.isNumber() {
		return "number"
	}
	for b := 0; b < calcBases; b++ {
		if !t.is(b) {
			continue
		}
		switch {
		case b == calcPercent:
			return "percentage"
		case t.hint == 0:
			return calcBaseNames[b]
		case int(t.hint) == b+1:
			return calcBaseNames[b] + "-percentage"
		}
	}
	return "invalid"
}

// calcUnit describes a unit: its base type, and for units that convert to
// a canonical one when parsed, that unit and the factor.
type calcUnit struct {
	base  int
	canon string
	f     float64
}

var calcUnits = map[string]calcUnit{
	"%":  {calcPercent, "", 0},
	"px": {calcLength, "px", 1}, "cm": {calcLength, "px", 96 / 2.54}, "mm": {calcLength, "px", 96 / 25.4},
	"q": {calcLength, "px", 96 / 101.6}, "in": {calcLength, "px", 96}, "pt": {calcLength, "px", 96.0 / 72},
	"pc":  {calcLength, "px", 16},
	"deg": {calcAngle, "deg", 1}, "rad": {calcAngle, "deg", 180 / math.Pi}, "grad": {calcAngle, "deg", 0.9},
	"turn": {calcAngle, "deg", 360},
	"s":    {calcTime, "s", 1}, "ms": {calcTime, "s", 0.001},
	"hz": {calcFrequency, "hz", 1}, "khz": {calcFrequency, "hz", 1000},
	"dppx": {calcResolution, "dppx", 1}, "x": {calcResolution, "dppx", 1}, "dpi": {calcResolution, "dppx", 1.0 / 96},
	"dpcm": {calcResolution, "dppx", 2.54 / 96},
	"fr":   {calcFlex, "fr", 1},
}

// calcUnitOf looks a unit up; relative lengths (em, vw, ...) have no
// canonical unit when parsed.
func calcUnitOf(u string) (calcUnit, bool) {
	if x, ok := calcUnits[u]; ok {
		return x, true
	}
	if cssLengthUnits[u] {
		return calcUnit{base: calcLength}, true
	}
	return calcUnit{}, false
}

func calcLeafNode(v float64, unit string) *calcNode {
	n := &calcNode{op: calcLeaf, val: v, unit: unit}
	if unit != "" {
		x, _ := calcUnitOf(unit)
		n.typ.exp[x.base] = 1
	}
	return n
}

// ---------------------------------------------------------------------------
// Parsing

type calcStatus uint8

const (
	calcOK calcStatus = iota
	calcInvalid
	calcOpaque // var(), env() and the like: kept as written
)

const calcMaxDepth = 32

// calcParseFn parses the math function name(args).
func calcParseFn(name string, args []cssValue, depth int) (*calcNode, calcStatus) {
	if depth > calcMaxDepth {
		return nil, calcInvalid
	}
	args = cssTrimWS(args)
	switch name {
	case "calc", "-webkit-calc":
		return calcParseSum(args, depth+1)
	}
	parts := cssSplitCommas(args)
	if len(args) == 0 {
		return nil, calcInvalid
	}
	fn := &calcNode{op: calcFunc, fn: name}
	sum := func(vals []cssValue) (*calcNode, calcStatus) { return calcParseSum(cssTrimWS(vals), depth+1) }
	switch name {
	case "round":
		if p := cssTrimWS(parts[0]); len(p) == 1 && p[0].isToken(tkIdent) {
			switch m := strings.ToLower(p[0].tok.value); m {
			case "nearest", "up", "down", "to-zero":
				if m != "nearest" {
					fn.mode = m
				}
				parts = parts[1:]
			}
		}
		if len(parts) < 1 || len(parts) > 2 {
			return nil, calcInvalid
		}
	case "clamp":
		if len(parts) != 3 {
			return nil, calcInvalid
		}
		// clamp(none, V, MAX) is min(V, MAX); clamp(MIN, V, none), max(MIN, V)
		isNone := func(p []cssValue) bool {
			p = cssTrimWS(p)
			return len(p) == 1 && p[0].isIdent("none")
		}
		lo, hi := isNone(parts[0]), isNone(parts[2])
		switch {
		case lo && hi:
			return sum(parts[1])
		case lo:
			fn.fn, parts = "min", parts[1:]
		case hi:
			fn.fn, parts = "max", parts[:2]
		}
	case "min", "max", "hypot":
	case "progress":
		if len(parts) != 3 {
			return nil, calcInvalid
		}
	case "random", cssRandomFn:
		// random(fixed <number>, min, max, step?)
		fn.fn = "random"
		p := cssTrimWS(parts[0])
		if len(parts) < 3 || len(parts) > 4 || len(p) == 0 || !p[0].isIdent("fixed") {
			return nil, calcInvalid
		}
		p = cssTrimWS(p[1:])
		if len(p) != 1 || !p[0].isToken(tkNumber) || p[0].tok.num < 0 || p[0].tok.num > 1 {
			return nil, calcInvalid
		}
		fn.mode, parts = strconv.FormatFloat(p[0].tok.num, 'g', -1, 64), parts[1:]
	case "mod", "rem", "atan2", "pow":
		if len(parts) != 2 {
			return nil, calcInvalid
		}
	case "log":
		if len(parts) > 2 {
			return nil, calcInvalid
		}
	case "sin", "cos", "tan", "asin", "acos", "atan", "sqrt", "exp", "abs", "sign":
		if len(parts) != 1 {
			return nil, calcInvalid
		}
	default:
		if cssMathFunctions[name] {
			return nil, calcOpaque // calc-size() and the like
		}
		return nil, calcInvalid
	}
	for _, p := range parts {
		k, st := sum(p)
		if st != calcOK {
			return nil, st
		}
		fn.kids = append(fn.kids, k)
	}
	if !fn.typeFunc() {
		return nil, calcInvalid
	}
	return fn, calcOK
}

// typeFunc sets the type of a math function node from its arguments.
func (n *calcNode) typeFunc() bool {
	k := n.kids
	same := func() (calcType, bool) {
		t := k[0].typ
		for _, x := range k[1:] {
			var ok bool
			if t, ok = calcAddTypes(t, x.typ); !ok {
				return t, false
			}
		}
		return t, true
	}
	numbers := func() bool {
		for _, x := range k {
			if !x.typ.isNumber() {
				return false
			}
		}
		return true
	}
	switch n.fn {
	case "progress":
		for _, x := range k[1:] {
			if x.typ.exp != k[0].typ.exp {
				return false
			}
		}
		n.typ = calcType{}
	case "min", "max", "clamp", "hypot", "mod", "rem", "round", "random":
		t, ok := same()
		if !ok || n.fn == "round" && len(k) == 1 && !t.isNumber() {
			return false
		}
		n.typ = t
	case "abs":
		n.typ = k[0].typ
	case "sign":
		n.typ = calcType{}
	case "sin", "cos", "tan":
		if !k[0].typ.isNumber() && !(k[0].typ.is(calcAngle) && k[0].typ.hint == 0) {
			return false
		}
		n.typ = calcType{}
	case "asin", "acos", "atan":
		if !numbers() {
			return false
		}
		n.typ = calcType{exp: [calcBases]int8{calcAngle: 1}}
	case "atan2":
		if _, ok := same(); !ok {
			return false
		}
		n.typ = calcType{exp: [calcBases]int8{calcAngle: 1}}
	case "pow", "sqrt", "log", "exp":
		if !numbers() {
			return false
		}
		n.typ = calcType{}
	default:
		return false
	}
	return true
}

// calcParseSum parses `a + b - c` (the operators surrounded by whitespace).
func calcParseSum(vals []cssValue, depth int) (*calcNode, calcStatus) {
	if depth > calcMaxDepth {
		return nil, calcInvalid
	}
	var kids []*calcNode
	start, neg := 0, false
	add := func(end int) calcStatus {
		p, st := calcParseProduct(cssTrimWS(vals[start:end]), depth)
		if st != calcOK {
			return st
		}
		if neg {
			p = &calcNode{op: calcNegate, kids: []*calcNode{p}, typ: p.typ}
		}
		kids = append(kids, p)
		return calcOK
	}
	for i := range vals {
		v := &vals[i]
		if (v.isDelim("+") || v.isDelim("-")) && i > 0 && vals[i-1].isWS() && i+1 < len(vals) && vals[i+1].isWS() {
			if st := add(i); st != calcOK {
				return nil, st
			}
			start, neg = i+1, v.isDelim("-")
		}
	}
	if st := add(len(vals)); st != calcOK {
		return nil, st
	}
	if len(kids) == 1 {
		return kids[0], calcOK
	}
	n := &calcNode{op: calcSum, kids: kids, typ: kids[0].typ}
	for _, k := range kids[1:] {
		var ok bool
		if n.typ, ok = calcAddTypes(n.typ, k.typ); !ok {
			return nil, calcInvalid
		}
	}
	return n, calcOK
}

// calcParseProduct parses `a * b / c`.
func calcParseProduct(vals []cssValue, depth int) (*calcNode, calcStatus) {
	var kids []*calcNode
	var t calcType
	invert := false
	expect := true
	for i := range vals {
		v := &vals[i]
		if v.isWS() {
			continue
		}
		if !expect {
			if v.isDelim("*") || v.isDelim("/") {
				invert, expect = v.isDelim("/"), true
				continue
			}
			return nil, calcInvalid
		}
		k, st := calcParseValue(v, depth)
		if st != calcOK {
			return nil, st
		}
		kt := k.typ
		if invert {
			k = &calcNode{op: calcInvert, kids: []*calcNode{k}, typ: k.typ.inverse()}
			kt = k.typ
		}
		if len(kids) == 0 {
			t = kt
		} else {
			var ok bool
			if t, ok = calcMulTypes(t, kt); !ok {
				return nil, calcInvalid
			}
		}
		kids = append(kids, k)
		expect = false
	}
	if expect || len(kids) == 0 {
		return nil, calcInvalid
	}
	if len(kids) == 1 {
		return kids[0], calcOK
	}
	return &calcNode{op: calcProduct, kids: kids, typ: t}, calcOK
}

// calcParseValue parses a number, dimension, percentage, keyword,
// parenthesized sum or math function.
func calcParseValue(v *cssValue, depth int) (*calcNode, calcStatus) {
	switch {
	case v.isToken(tkNumber):
		return calcLeafNode(v.tok.num, ""), calcOK
	case v.isToken(tkPercentage):
		return calcLeafNode(v.tok.num, "%"), calcOK
	case v.isToken(tkDimension):
		u := strings.ToLower(v.tok.value)
		if _, ok := calcUnitOf(u); !ok {
			return nil, calcInvalid
		}
		return calcLeafNode(v.tok.num, u), calcOK
	case v.isToken(tkIdent):
		switch strings.ToLower(v.tok.value) {
		case "e":
			return calcLeafNode(math.E, ""), calcOK
		case "pi":
			return calcLeafNode(math.Pi, ""), calcOK
		case "infinity":
			return calcLeafNode(math.Inf(1), ""), calcOK
		case "-infinity":
			return calcLeafNode(math.Inf(-1), ""), calcOK
		case "nan":
			return calcLeafNode(math.NaN(), ""), calcOK
		}
	case v.block == '(':
		return calcParseSum(cssTrimWS(v.children), depth+1)
	case v.fn:
		name := strings.ToLower(v.tok.value)
		switch {
		case cssMathFunctions[name]:
			return calcParseFn(name, v.children, depth+1)
		case name == "var" || name == "env" || name == "attr":
			return nil, calcOpaque
		}
	}
	return nil, calcInvalid
}

// ---------------------------------------------------------------------------
// Simplification

// calcEnv says what simplification may resolve. The zero value is for a
// value being parsed: numbers and absolute units only.
type calcEnv struct {
	// unit resolves a relative length (em, vw...) to px; nil keeps them.
	unit func(v float64, u string) (float64, bool)
	// pct, when >= 0, is the basis percentages resolve against (as
	// lengths); otherwise they are kept.
	pct float64
	// computed: min(), max() and clamp() of percentages alone are
	// evaluated, as for computed values.
	computed bool
}

var calcParseEnv = calcEnv{pct: -1}

// simplify returns n simplified (CSS Values 4 §10.10).
func (e *calcEnv) simplify(n *calcNode) *calcNode {
	switch n.op {
	case calcLeaf:
		return e.leaf(n)
	case calcNegate:
		k := e.simplify(n.kids[0])
		switch k.op {
		case calcLeaf:
			return &calcNode{op: calcLeaf, val: -k.val, unit: k.unit, typ: k.typ}
		case calcNegate:
			return k.kids[0]
		}
		return &calcNode{op: calcNegate, kids: []*calcNode{k}, typ: n.typ}
	case calcInvert:
		k := e.simplify(n.kids[0])
		switch {
		case k.op == calcLeaf && k.unit == "":
			return calcLeafNode(1/k.val, "")
		case k.op == calcInvert:
			return k.kids[0]
		}
		return &calcNode{op: calcInvert, kids: []*calcNode{k}, typ: n.typ}
	case calcSum:
		return e.sum(n)
	case calcProduct:
		return e.product(n)
	}
	return e.fn(n)
}

func (e *calcEnv) leaf(n *calcNode) *calcNode {
	switch u := n.unit; {
	case u == "":
	case u == "%":
		if e.pct >= 0 {
			return calcLeafNode(n.val*e.pct/100, "px")
		}
	default:
		x, _ := calcUnitOf(u)
		switch {
		case x.canon != "" && x.canon != u:
			return calcLeafNode(n.val*x.f, x.canon)
		case x.canon == "" && e.unit != nil:
			if px, ok := e.unit(n.val, u); ok {
				return calcLeafNode(px, "px")
			}
		}
	}
	return n
}

func (e *calcEnv) sum(n *calcNode) *calcNode {
	var kids []*calcNode
	var push func(k *calcNode)
	push = func(k *calcNode) {
		if k.op == calcSum {
			for _, x := range k.kids {
				push(x)
			}
			return
		}
		if k.op == calcLeaf {
			for i, x := range kids {
				if x.op == calcLeaf && x.unit == k.unit {
					kids[i] = &calcNode{op: calcLeaf, val: x.val + k.val, unit: k.unit, typ: x.typ}
					return
				}
			}
		}
		kids = append(kids, k)
	}
	for _, k := range n.kids {
		push(e.simplify(k))
	}
	if len(kids) == 1 {
		return kids[0]
	}
	return &calcNode{op: calcSum, kids: kids, typ: n.typ}
}

func (e *calcEnv) product(n *calcNode) *calcNode {
	var kids []*calcNode
	var push func(k *calcNode)
	push = func(k *calcNode) {
		if k.op == calcProduct {
			for _, x := range k.kids {
				push(x)
			}
			return
		}
		kids = append(kids, k)
	}
	for _, k := range n.kids {
		if k.op == calcInvert {
			// a number divides: 100% / 3 is 100% divided by 3, as Chrome
			// computes it, not 100% times 1/3 (33.33333333333333%)
			if in := e.simplify(k.kids[0]); in.op == calcLeaf && in.unit == "" {
				push(&calcNode{op: calcInvert, kids: []*calcNode{in}, typ: k.typ})
				continue
			}
		}
		push(e.simplify(k))
	}
	num, hasNum := 1.0, false
	others := kids[:0:0]
	for _, k := range kids {
		switch {
		case k.op == calcLeaf && k.unit == "":
			num *= k.val
			hasNum = true
		case calcIsNumberInverse(k):
			num /= k.kids[0].val
			hasNum = true
		default:
			others = append(others, k)
		}
	}
	switch {
	case len(others) == 0:
		return calcLeafNode(num, "")
	case len(others) == 1 && others[0].op == calcLeaf:
		k := others[0]
		return &calcNode{op: calcLeaf, val: calcOrderedProduct(kids, nil), unit: k.unit, typ: k.typ}
	case len(others) == 1 && others[0].op == calcSum && allLeaves(others[0].kids):
		s := others[0]
		out := &calcNode{op: calcSum, typ: s.typ}
		for _, k := range s.kids {
			out.kids = append(out.kids, &calcNode{op: calcLeaf, val: calcOrderedProduct(kids, map[*calcNode]*calcNode{s: k}), unit: k.unit, typ: k.typ})
		}
		return out
	}
	// leaves of canonical units (and their inverses) multiply out
	canon := true
	for _, k := range others {
		l := k
		if k.op == calcInvert {
			l = k.kids[0]
		}
		if l.op != calcLeaf || !calcCanonical(l.unit) && !(e.computed && l.unit == "%") {
			canon = false
			break
		}
	}
	if canon {
		val := calcOrderedProduct(kids, nil)
		if n.typ.isNumber() {
			return calcLeafNode(val, "")
		}
		for b := 0; b <= calcPercent; b++ {
			if n.typ.is(b) && n.typ.hint == 0 {
				return calcLeafNode(val, calcCanonUnits[b])
			}
		}
	}
	if hasNum {
		others = append([]*calcNode{calcLeafNode(num, "")}, others...)
	}
	return &calcNode{op: calcProduct, kids: others, typ: n.typ}
}

// calcIsNumberInverse reports whether k divides by a number.
func calcIsNumberInverse(k *calcNode) bool {
	return k.op == calcInvert && k.kids[0].op == calcLeaf && k.kids[0].unit == ""
}

// calcOrderedProduct evaluates a product of leaves and inverted leaves in
// the order written, multiplying and dividing as Chrome does (in place of
// a kid, the leaf sub gives).
func calcOrderedProduct(kids []*calcNode, sub map[*calcNode]*calcNode) float64 {
	v := 1.0
	for _, k := range kids {
		if s := sub[k]; s != nil {
			k = s
		}
		if k.op == calcInvert {
			v /= k.kids[0].val
		} else {
			v *= k.val
		}
	}
	return v
}

var calcCanonUnits = [...]string{calcLength: "px", calcAngle: "deg", calcTime: "s", calcFrequency: "hz", calcResolution: "dppx", calcFlex: "fr", calcPercent: "%"}

func calcCanonical(u string) bool {
	switch u {
	case "px", "deg", "s", "hz", "dppx", "fr":
		return true
	}
	return false
}

func allLeaves(kids []*calcNode) bool {
	for _, k := range kids {
		if k.op != calcLeaf {
			return false
		}
	}
	return true
}

func (e *calcEnv) fn(n *calcNode) *calcNode {
	kids := make([]*calcNode, len(n.kids))
	for i, k := range n.kids {
		kids[i] = e.simplify(k)
	}
	if (n.fn == "min" || n.fn == "max") && len(kids) == 1 {
		return kids[0]
	}
	// arguments of one canonical unit are evaluated
	unit := ""
	ok := true
	for i, k := range kids {
		switch {
		case k.op != calcLeaf:
			ok = false
		case i > 0 && k.unit != unit:
			ok = false
		case k.unit == "%":
			ok = e.computed && (n.fn == "min" || n.fn == "max" || n.fn == "clamp" || n.fn == "random")
		case k.unit != "" && !calcCanonical(k.unit):
			ok = false
		}
		if !ok {
			break
		}
		unit = k.unit
	}
	if ok {
		args := make([]float64, len(kids))
		for i, k := range kids {
			args[i] = k.val
		}
		v := calcApply(n.fn, n.mode, args, unit == "deg")
		switch n.fn {
		case "sign", "sin", "cos", "tan", "pow", "sqrt", "log", "exp", "progress":
			unit = ""
		case "asin", "acos", "atan", "atan2":
			unit = "deg"
		}
		return calcLeafNode(v, unit)
	}
	return &calcNode{op: calcFunc, fn: n.fn, mode: n.mode, kids: kids, typ: n.typ}
}

// calcApply evaluates a math function of values in canonical units (deg:
// the angle arguments are in degrees).
func calcApply(fn, mode string, a []float64, deg bool) float64 {
	rad := func(x float64) float64 {
		if deg {
			return x * math.Pi / 180
		}
		return x
	}
	toDeg := func(x float64) float64 { return x * 180 / math.Pi }
	switch fn {
	case "min", "max":
		r := a[0]
		for _, x := range a[1:] {
			switch {
			case math.IsNaN(x) || math.IsNaN(r):
				r = math.NaN()
			case fn == "min":
				r = math.Min(r, x)
			default:
				r = math.Max(r, x)
			}
		}
		return r
	case "clamp":
		if math.IsNaN(a[0]) || math.IsNaN(a[1]) || math.IsNaN(a[2]) {
			return math.NaN()
		}
		return math.Max(a[0], math.Min(a[1], a[2]))
	case "round":
		b := 1.0
		if len(a) > 1 {
			b = a[1]
		}
		return calcRound(mode, a[0], b)
	case "progress":
		if a[1] == a[2] {
			if a[0] > a[1] {
				return 1
			}
			return 0
		}
		return math.Max(0, math.Min(1, (a[0]-a[1])/(a[2]-a[1])))
	case "random":
		r, _ := strconv.ParseFloat(mode, 64)
		lo, hi := a[0], math.Max(a[0], a[1])
		if len(a) > 2 && a[2] > 0 {
			n := math.Floor((hi-lo)/a[2] + 1e-9)
			return lo + a[2]*math.Min(n, math.Floor(r*(n+1)))
		}
		return lo + r*(hi-lo)
	case "mod", "rem":
		x, y := a[0], a[1]
		if y == 0 || math.IsInf(x, 0) {
			return math.NaN()
		}
		if math.IsInf(y, 0) {
			if fn == "mod" && x != 0 && math.Signbit(x) != math.Signbit(y) {
				return math.NaN()
			}
			return x
		}
		r := math.Mod(x, y) // the sign of x: rem()
		if fn == "mod" && r != 0 && math.Signbit(r) != math.Signbit(y) {
			r += y
		}
		return r
	case "abs":
		return math.Abs(a[0])
	case "sign":
		switch x := a[0]; {
		case x > 0:
			return 1
		case x < 0:
			return -1
		}
		return a[0] // ±0, NaN
	case "hypot":
		s := 0.0
		for _, x := range a {
			s += x * x
		}
		return math.Sqrt(s)
	case "sin":
		return math.Sin(rad(a[0]))
	case "cos":
		return math.Cos(rad(a[0]))
	case "tan":
		if deg {
			// tan(90deg) is infinite, not 1.6e16
			switch m := math.Mod(a[0], 360); m {
			case 90, -270:
				return math.Inf(1)
			case -90, 270:
				return math.Inf(-1)
			}
		}
		return math.Tan(rad(a[0]))
	case "asin":
		return toDeg(math.Asin(a[0]))
	case "acos":
		return toDeg(math.Acos(a[0]))
	case "atan":
		return toDeg(math.Atan(a[0]))
	case "atan2":
		return toDeg(math.Atan2(a[0], a[1]))
	case "pow":
		return math.Pow(a[0], a[1])
	case "sqrt":
		return math.Sqrt(a[0])
	case "exp":
		return math.Exp(a[0])
	case "log":
		if len(a) > 1 {
			return math.Log(a[0]) / math.Log(a[1])
		}
		return math.Log(a[0])
	}
	return math.NaN()
}

// calcRound rounds a to a multiple of b (CSS Values 4 §10.6).
func calcRound(mode string, a, b float64) float64 {
	if b == 0 || math.IsNaN(a) || math.IsNaN(b) || math.IsInf(a, 0) && math.IsInf(b, 0) {
		return math.NaN()
	}
	if math.IsInf(a, 0) {
		return a
	}
	if math.IsInf(b, 0) {
		switch {
		case mode == "up" && a > 0:
			return math.Inf(1)
		case mode == "down" && a < 0:
			return math.Inf(-1)
		}
		return math.Copysign(0, a)
	}
	b = math.Abs(b)
	q := a / b
	switch mode {
	case "up":
		q = math.Ceil(q)
	case "down":
		q = math.Floor(q)
	case "to-zero":
		q = math.Trunc(q)
	default:
		q = math.Floor(q + 0.5) // ties toward +infinity
	}
	return q * b
}

// ---------------------------------------------------------------------------
// Evaluation

// eval evaluates a calculation: res gives the value of the leaves with
// relative units and percentages, in their canonical unit (px for
// lengths), or fails.
func (n *calcNode) eval(res func(v float64, u string) (float64, bool)) (float64, bool) {
	switch n.op {
	case calcLeaf:
		if n.unit == "" {
			return n.val, true
		}
		if x, _ := calcUnitOf(n.unit); x.canon != "" {
			return n.val * x.f, true
		}
		return res(n.val, n.unit)
	case calcNegate, calcInvert:
		v, ok := n.kids[0].eval(res)
		if n.op == calcNegate {
			return -v, ok
		}
		return 1 / v, ok
	case calcSum, calcProduct:
		r := 0.0
		if n.op == calcProduct {
			r = 1
		}
		for _, k := range n.kids {
			v, ok := k.eval(res)
			if !ok {
				return 0, false
			}
			if n.op == calcSum {
				r += v
			} else {
				r *= v
			}
		}
		return r, true
	}
	var buf [4]float64
	args := buf[:0]
	for _, k := range n.kids {
		v, ok := k.eval(res)
		if !ok {
			return 0, false
		}
		args = append(args, v)
	}
	return calcApply(n.fn, n.mode, args, len(n.kids) > 0 && n.kids[0].typ.is(calcAngle)), true
}

// linear returns the terms of a calculation that is a sum of values.
func (n *calcNode) linear() (map[string]float64, bool) {
	switch {
	case n.op == calcLeaf:
		return map[string]float64{n.unit: n.val}, true
	case n.op == calcSum && allLeaves(n.kids):
		t := make(map[string]float64, len(n.kids))
		for _, k := range n.kids {
			t[k.unit] += k.val
		}
		return t, true
	}
	return nil, false
}

// ---------------------------------------------------------------------------
// Serialization (CSS Values 4 §10.12, as Chrome does it)

// String serializes a calculation as a specified or computed value: a
// math function as itself, anything else in calc().
func (n *calcNode) String() string {
	if n.op == calcFunc {
		return n.str(false)
	}
	return "calc(" + n.str(false) + ")"
}

// str serializes n inside an expression; sums and products nested in an
// operator are parenthesized.
func (n *calcNode) str(nested bool) string {
	switch n.op {
	case calcLeaf:
		return calcValueString(n.val, n.unit)
	case calcNegate:
		return "(-1 * " + n.kids[0].str(true) + ")"
	case calcInvert:
		return "(1 / " + n.kids[0].str(true) + ")"
	case calcFunc:
		var b strings.Builder
		b.WriteString(n.fn)
		b.WriteByte('(')
		if n.mode != "" {
			if n.fn == "random" {
				b.WriteString("fixed ")
			}
			b.WriteString(n.mode)
			b.WriteString(", ")
		}
		for i, k := range n.kids {
			if i > 0 {
				b.WriteString(", ")
			}
			b.WriteString(k.str(false))
		}
		b.WriteByte(')')
		return b.String()
	}
	kids := calcSorted(n.kids)
	var b strings.Builder
	if nested {
		b.WriteByte('(')
	}
	for i, k := range kids {
		switch {
		case i == 0:
			b.WriteString(k.str(true))
		case n.op == calcProduct && k.op == calcInvert:
			b.WriteString(" / ")
			b.WriteString(k.kids[0].str(true))
		case n.op == calcProduct:
			b.WriteString(" * ")
			b.WriteString(k.str(true))
		case k.op == calcNegate:
			b.WriteString(" - ")
			b.WriteString(k.kids[0].str(true))
		case k.op == calcLeaf && (k.val < 0 || math.IsInf(k.val, -1)):
			b.WriteString(" - ")
			b.WriteString(calcValueString(-k.val, k.unit))
		default:
			b.WriteString(" + ")
			b.WriteString(k.str(true))
		}
	}
	if nested {
		b.WriteByte(')')
	}
	return b.String()
}

// calcSorted orders the operands of a sum or product: numbers, then
// percentages, then dimensions by unit, then everything else as written.
func calcSorted(kids []*calcNode) []*calcNode {
	rank := func(k *calcNode) string {
		switch {
		case k.op != calcLeaf:
			return "3"
		case k.unit == "":
			return "0"
		case k.unit == "%":
			return "1"
		}
		return "2" + k.unit
	}
	out := append([]*calcNode(nil), kids...)
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && rank(out[j]) < rank(out[j-1]); j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}

// calcValueString serializes a numeric value: every digit (cssCalcNumber),
// and the keywords for infinite and NaN values (`infinity * 1px`).
func calcValueString(v float64, unit string) string {
	if math.IsInf(v, 0) || math.IsNaN(v) {
		s := "NaN"
		switch {
		case math.IsInf(v, 1):
			s = "infinity"
		case math.IsInf(v, -1):
			s = "-infinity"
		}
		if unit == "" {
			return s
		}
		return s + " * 1" + unit
	}
	return cssCalcNumber(v) + unit
}

// cssCalcNumber formats a number of a math function as scout stores it: %g
// with every digit (the shortest text that reads back as the same double),
// which writes an exponent below 1e-4 and from 1e6, where Chrome's six
// digits do (cssCalcNumberRounded). Scripts read it rounded
// (cssRoundNumbers).
func cssCalcNumber(f float64) string {
	if f == 0 {
		return "0"
	}
	return strconv.FormatFloat(f, 'g', -1, 64)
}

// cssCalcNumberRounded formats a number the way Chrome serializes math
// functions: %g with six significant digits.
func cssCalcNumberRounded(f float64) string {
	if f == 0 {
		return "0"
	}
	return strconv.FormatFloat(f, 'g', 6, 64)
}
