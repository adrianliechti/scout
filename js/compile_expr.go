package js

import (
	"math/big"
	"slices"
	"strconv"
	"strings"

	"github.com/adrianliechti/scout/js/parser"
	"github.com/adrianliechti/scout/js/regexp"
)

// method definition flags (OpDefineMethod B operand)
const (
	mdMethod     = 0
	mdGetter     = 1
	mdSetter     = 2
	mdKindMask   = 3
	mdEnumerable = 4
	mdPrivate    = 8
	mdIDL        = 32 // a class member of the embedder's code: enumerable, if its key is a string, as in WebIDL
	mdField      = 16 // OpDefineElem-like data field with name inference
)

func isAnonFn(e parser.Expr) bool {
	switch n := e.(type) {
	case *parser.FuncLit:
		return n.F.Name == nil
	case *parser.ClassLit:
		return n.C.Name == nil
	}
	return false
}

func (fs *funcState) emitExpr(e parser.Expr, sc *scope) {
	fs.emitExprNamed(e, sc, "")
}

// emitExprDiscard evaluates e for side effects only.
func (fs *funcState) emitExprDiscard(e parser.Expr, sc *scope) {
	switch n := e.(type) {
	case *parser.AssignExpr:
		fs.emitAssign(n, sc, false)
		return
	case *parser.UpdateExpr:
		fs.emitUpdate(n, sc, false)
		return
	case *parser.SeqExpr:
		for _, x := range n.List {
			fs.emitExprDiscard(x, sc)
		}
		return
	case *parser.BinaryExpr:
		if n.Op == parser.And || n.Op == parser.Or {
			end := fs.newLabel()
			fs.emitJumpIf(n.L, sc, n.Op == parser.Or, end)
			fs.emitExprDiscard(n.R, sc)
			fs.bind(end)
			return
		}
	case *parser.CondExpr:
		elseL, end := fs.newLabel(), fs.newLabel()
		fs.emitJumpIf(n.Test, sc, false, elseL)
		fs.emitExprDiscard(n.Cons, sc)
		fs.jump(OpJmp, end, 0)
		fs.bind(elseL)
		fs.emitExprDiscard(n.Alt, sc)
		fs.bind(end)
		return
	case *parser.UnaryExpr:
		if n.Op == parser.Not || n.Op == parser.Void {
			fs.emitExprDiscard(n.X, sc)
			return
		}
	case *parser.NumberLit, *parser.StringLit, *parser.BoolLit, *parser.NullLit:
		return
	}
	fs.emitExpr(e, sc)
	fs.op(OpPop)
}

// emitJumpIf jumps to l if e is truthy (when) or falsy (!when) and goes on
// after it otherwise, without making e's value where only its truth counts.
func (fs *funcState) emitJumpIf(e parser.Expr, sc *scope, when bool, l *label) {
	truth, known := false, false
	switch n := e.(type) {
	case *parser.UnaryExpr:
		if n.Op == parser.Not {
			fs.emitJumpIf(n.X, sc, !when, l)
			return
		}
	case *parser.BinaryExpr:
		if n.Op != parser.And && n.Op != parser.Or {
			break
		}
		if short := n.Op == parser.Or; short == when {
			// the left side alone can decide to jump
			fs.emitJumpIf(n.L, sc, when, l)
			fs.emitJumpIf(n.R, sc, when, l)
		} else {
			skip := fs.newLabel()
			fs.emitJumpIf(n.L, sc, short, skip)
			fs.emitJumpIf(n.R, sc, when, l)
			fs.bind(skip)
		}
		return
	case *parser.BoolLit:
		truth, known = n.Value, true
	case *parser.NumberLit:
		truth, known = n.Value != 0, true
	}
	switch {
	case !known:
		fs.emitExpr(e, sc)
		if when {
			fs.jump(OpJmpTrue, l, 0)
		} else {
			fs.jump(OpJmpFalse, l, 0)
		}
	case truth == when:
		fs.jump(OpJmp, l, 0)
	}
}

func (fs *funcState) emitThis(sc *scope) {
	res := fs.resolve("this", sc)
	if res.v == nil {
		fs.op(OpThisRaw)
		return
	}
	fs.emitGetVar(res.v)
}

func (fs *funcState) emitPseudo(name string, sc *scope) {
	res := fs.resolve(name, sc)
	if res.v == nil {
		switch name {
		case "new.target":
			fs.op(OpNewTargetRaw)
		case "<home>":
			fs.op(OpHomeRaw)
		case "<func>":
			fs.op(OpCalleeRaw)
		default:
			fs.op(OpUndef)
		}
		return
	}
	fs.emitGetVar(res.v)
}

func (fs *funcState) emitExprNamed(e parser.Expr, sc *scope, name string) {
	switch n := e.(type) {
	case *parser.NumberLit:
		fs.emitNumber(n.Value)
	case *parser.StringLit:
		fs.emitString(n.Value)
	case *parser.BigIntLit:
		b, _ := new(big.Int).SetString(n.Digits, 10)
		fs.emit(OpConst, fs.addConst(bigVal(b)), 0)
	case *parser.BoolLit:
		if n.Value {
			fs.op(OpTrue)
		} else {
			fs.op(OpFalse)
		}
	case *parser.NullLit:
		fs.op(OpNull)
	case *parser.Identifier:
		if n.Name == "undefined" {
			res := fs.resolve(n.Name, sc)
			if res.v == nil && len(res.dyn) == 0 {
				fs.op(OpUndef)
				return
			}
		}
		fs.setPos(n)
		fs.emitGetName(n.Name, sc, false)
	case *parser.ThisExpr:
		fs.emitThis(sc)
	case *parser.NewTargetExpr:
		fs.emitPseudo("new.target", sc)
	case *parser.TemplateLit:
		fs.emitTemplate(n, sc)
	case *parser.TaggedTemplate:
		fs.emitTaggedTemplate(n, sc)
	case *parser.RegExpLit:
		fs.setPos(n)
		index := fs.stringIdx(n.Pattern)
		pat := fs.consts[index]
		if re, _ := cachedRegExp(pat.str(), n.Flags); re == nil {
			// early error (§13.2.7.2), with the messages V8's scanner and
			// parser give literals
			msg := "Invalid regular expression flags"
			if _, ferr := regexp.ParseFlags(n.Flags); ferr == nil {
				_, err := regexp.Compile(pat.str().U16(), n.Flags)
				msg = regexpErrorMessage(pat.str(), n.Flags, err)
			}
			fs.c.syntaxErrorAt(n.Pos(), msg)
		}
		fs.emit(OpRegExp, index, fs.stringIdx(n.Flags))
	case *parser.ArrayLit:
		fs.emitArrayLit(n, sc)
	case *parser.ObjectLit:
		fs.emitObjectLit(n, sc)
	case *parser.FuncLit:
		fs.emitFunction(n.F, name)
	case *parser.ClassLit:
		fs.emitClass(n.C, sc, name)
	case *parser.UnaryExpr:
		fs.emitUnary(n, sc)
	case *parser.UpdateExpr:
		fs.emitUpdate(n, sc, true)
	case *parser.BinaryExpr:
		fs.emitBinary(n, sc)
	case *parser.AssignExpr:
		fs.emitAssign(n, sc, true)
	case *parser.CondExpr:
		elseL := fs.newLabel()
		end := fs.newLabel()
		fs.emitJumpIf(n.Test, sc, false, elseL)
		fs.emitExpr(n.Cons, sc)
		fs.jump(OpJmp, end, 0)
		fs.bind(elseL)
		fs.emitExpr(n.Alt, sc)
		fs.bind(end)
	case *parser.CallExpr:
		fs.emitCall(n, sc)
	case *parser.NewExpr:
		fs.emitNew(n, sc)
	case *parser.MemberExpr:
		fs.emitMember(n, sc, false)
	case *parser.OptionalChain:
		fs.emitOptChain(n, sc, 0)
	case *parser.SeqExpr:
		for i, x := range n.List {
			if i < len(n.List)-1 {
				fs.emitExprDiscard(x, sc)
			} else {
				fs.emitExpr(x, sc)
			}
		}
	case *parser.YieldExpr:
		fs.emitYield(n, sc)
	case *parser.AwaitExpr:
		fs.emitExpr(n.X, sc)
		fs.setPos(n)
		fs.op(OpAwait)
	case *parser.ImportMeta:
		fs.op(OpImportMeta)
	case *parser.ImportCall:
		fs.emitExpr(n.X, sc)
		if n.Options != nil {
			fs.emitExpr(n.Options, sc)
		} else {
			fs.op(OpUndef)
		}
		fs.setPos(n)
		fs.op(OpImportCall)
	case *parser.SpreadElement:
		fs.c.syntaxErrorAt(n.Pos(), "unexpected spread")
	case *parser.SuperExpr:
		fs.c.syntaxErrorAt(n.Pos(), "'super' keyword unexpected here")
	case *parser.ObjectPattern, *parser.ArrayPattern, *parser.AssignPattern, *parser.RestElement:
		fs.c.syntaxErrorAt(e.Pos(), "invalid destructuring expression")
	default:
		fs.c.syntaxErrorAt(e.Pos(), "unsupported expression")
	}
}

func (fs *funcState) emitTemplate(n *parser.TemplateLit, sc *scope) {
	fs.emitString(n.Quasis[0].Cooked)
	for i, x := range n.Exprs {
		fs.emitExpr(x, sc)
		fs.op(OpToString)
		fs.op(OpAdd)
		if q := n.Quasis[i+1].Cooked; q != "" {
			fs.emitString(q)
			fs.op(OpAdd)
		}
	}
}

// templateSite is the constant for a tagged template call site.
type templateSite struct {
	cooked []Value
	raw    []Value
}

func (fs *funcState) emitTaggedTemplate(n *parser.TaggedTemplate, sc *scope) {
	fs.emitCalleeRef(n.Tag, sc)
	site := &templateSite{}
	fs.c.templates = true
	for _, q := range n.Quasi.Quasis {
		if q.CookedOK {
			site.cooked = append(site.cooked, StringValue(q.Cooked))
		} else {
			site.cooked = append(site.cooked, Undefined)
		}
		site.raw = append(site.raw, StringValue(q.Raw))
	}
	fs.consts = append(fs.consts, ptrVal(site))
	fs.emit(OpTemplateObject, int32(len(fs.consts)-1), 0)
	for _, x := range n.Quasi.Exprs {
		fs.emitExpr(x, sc)
	}
	fs.setPos(n)
	fs.emit(OpCall, int32(len(n.Quasi.Exprs)+1), 0)
}

func (fs *funcState) emitArrayLit(n *parser.ArrayLit, sc *scope) {
	simple := true
	for _, el := range n.Elems {
		if el == nil {
			simple = false
			break
		}
		if _, ok := el.(*parser.SpreadElement); ok {
			simple = false
			break
		}
	}
	if simple {
		for _, el := range n.Elems {
			fs.emitExpr(el, sc)
		}
		fs.emit(OpArray, int32(len(n.Elems)), 0)
		return
	}
	fs.emit(OpArray, 0, 0)
	for _, el := range n.Elems {
		switch x := el.(type) {
		case nil:
			fs.op(OpArrayHole)
		case *parser.SpreadElement:
			fs.emitExpr(x.X, sc)
			fs.setPos(x)
			fs.emit(OpArraySpread, 0, fs.calleeAtom(x.X))
		default:
			fs.emitExpr(x, sc)
			fs.op(OpArrayPush)
		}
	}
}

func (fs *funcState) emitObjectLit(n *parser.ObjectLit, sc *scope) {
	// A leading run of plain `key: value` / shorthand properties with
	// distinct non-index keys is created by one OpObjectLit: the values are
	// pushed, then the object is allocated with its final shape (cached per
	// instruction) and its slots filled, without per-property transitions.
	var keys []Atom
	for _, p := range n.Props {
		if p.Computed || p.Kind != parser.PropInit && p.Kind != parser.PropShorthand || len(keys) >= shapeMaxNamed-1 {
			break
		}
		k := Atom(fs.atomKey(p.Key))
		if k.isIndex() || slices.Contains(keys, k) {
			break
		}
		keys = append(keys, k)
	}
	props := n.Props
	if len(keys) > 0 {
		for _, p := range props[:len(keys)] {
			fs.setPos(p)
			if p.Kind == parser.PropShorthand {
				fs.emitGetName(p.Key, sc, false)
			} else {
				fs.emitExprNamed(p.Value, sc, p.Key)
			}
		}
		fs.litKeys = append(fs.litKeys, keys)
		fs.emit3(OpObjectLit, int32(len(keys)), int32(len(fs.litKeys)-1), fs.newCache())
		props = props[len(keys):]
	} else {
		fs.op(OpObject)
	}
	for _, p := range props {
		fs.setPos(p)
		switch p.Kind {
		case parser.PropInit:
			if p.Computed {
				fs.emitExpr(p.KeyExpr, sc)
				fs.op(OpToPropKey)
				fs.emitExpr(p.Value, sc)
				if isAnonFn(p.Value) {
					fs.emit(OpSetFuncName, 0, 0)
				}
				fs.op(OpDefineElem)
			} else {
				fs.emitExprNamed(p.Value, sc, p.Key)
				fs.emit(OpDefineField, fs.atomKey(p.Key), fs.newCache())
			}
		case parser.PropShorthand:
			fs.emitGetName(p.Key, sc, false)
			fs.emit(OpDefineField, fs.atomKey(p.Key), fs.newCache())
		case parser.PropProto:
			fs.emitExpr(p.Value, sc)
			fs.op(OpSetProto)
		case parser.PropSpread:
			fs.emitExpr(p.Value, sc)
			fs.emit(OpCopyDataProps, 0, 0)
		case parser.PropMethod, parser.PropGet, parser.PropSet:
			flags := int32(mdMethod | mdEnumerable)
			prefix := ""
			if p.Kind == parser.PropGet {
				flags = mdGetter | mdEnumerable
				prefix = "get "
			} else if p.Kind == parser.PropSet {
				flags = mdSetter | mdEnumerable
				prefix = "set "
			}
			f := p.Value.(*parser.FuncLit).F
			if p.Computed {
				fs.emitExpr(p.KeyExpr, sc)
				fs.op(OpToPropKey)
				fs.emitFunction(f, "")
				fs.emit(OpDefineMethodE, 0, flags)
			} else {
				fs.emitFunction(f, prefix+p.Key)
				fs.emit(OpDefineMethod, fs.atomKey(p.Key), flags)
			}
		}
	}
}

// atomKey interns a property key string (WTF-8).
func (fs *funcState) atomKey(s string) int32 {
	if idx, ok := isArrayIndexString(s); ok && idx < uint32(atomIndexBit) {
		return int32(indexAtom(idx))
	}
	return fs.atom(s)
}

func (fs *funcState) emitUnary(n *parser.UnaryExpr, sc *scope) {
	switch n.Op {
	case parser.Typeof:
		if id, ok := n.X.(*parser.Identifier); ok {
			fs.emitGetName(id.Name, sc, true)
		} else {
			fs.emitExpr(n.X, sc)
		}
		fs.op(OpTypeof)
		return
	case parser.Delete:
		fs.emitDelete(n.X, sc)
		return
	case parser.Void:
		fs.emitExprDiscard(n.X, sc)
		fs.op(OpUndef)
		return
	}
	fs.emitExpr(n.X, sc)
	fs.setPos(n)
	switch n.Op {
	case parser.Not:
		fs.op(OpNot)
	case parser.Minus:
		fs.op(OpNeg)
	case parser.Plus:
		fs.op(OpPlus)
	case parser.BitNot:
		fs.op(OpBitNot)
	}
}

func (fs *funcState) emitDelete(x parser.Expr, sc *scope) {
	switch t := x.(type) {
	case *parser.Identifier:
		res := fs.resolve(t.Name, sc)
		var end *label
		if len(res.dyn) > 0 {
			end = fs.newLabel()
			for _, d := range res.dyn {
				fs.emitGetVarRaw(d)
				i := fs.emit(OpWithDelete, fs.atom(t.Name), 0)
				fs.adjust(-1)
				fs.labelRef(i, end, 1)
			}
		}
		if res.v != nil {
			fs.op(OpFalse)
		} else {
			fs.emit(OpDeleteVar, fs.atom(t.Name), 0)
		}
		if end != nil {
			end.depth = fs.depth
			fs.bind(end)
		}
	case *parser.MemberExpr:
		if _, ok := t.Obj.(*parser.SuperExpr); ok {
			// Evaluate the reference, but never coerce its key.
			fs.emitThis(sc)
			fs.op(OpPop)
			if t.Computed {
				fs.emitExpr(t.Prop, sc)
				fs.op(OpPop)
			}
			fs.emit(OpThrowError, errReference, fs.stringIdx("unsupported reference to 'super'"))
			fs.op(OpTrue)
			return
		}
		fs.emitExpr(t.Obj, sc)
		if t.Optional {
			fs.jumpIfNullish()
		}
		fs.setPos(t)
		if t.Computed {
			fs.emitExpr(t.Prop, sc)
			fs.op(OpDeleteElem)
		} else {
			fs.emit(OpDeleteField, fs.atomKey(t.Name), 0)
		}
	case *parser.OptionalChain:
		fs.emitOptChain(t, sc, 2)
	default:
		fs.emitExprDiscard(x, sc)
		fs.op(OpTrue)
	}
}

func binOp(t parser.Tok) Op {
	switch t {
	case parser.Plus:
		return OpAdd
	case parser.Minus:
		return OpSub
	case parser.Star:
		return OpMul
	case parser.Slash:
		return OpDiv
	case parser.Percent:
		return OpMod
	case parser.StarStar:
		return OpPow
	case parser.Shl:
		return OpShl
	case parser.Sar:
		return OpSar
	case parser.Shr:
		return OpShr
	case parser.BitAnd:
		return OpBitAnd
	case parser.BitOr:
		return OpBitOr
	case parser.BitXor:
		return OpBitXor
	case parser.Eq:
		return OpEq
	case parser.Ne:
		return OpNe
	case parser.StrictEq:
		return OpStrictEq
	case parser.StrictNe:
		return OpStrictNe
	case parser.Lt:
		return OpLt
	case parser.Le:
		return OpLe
	case parser.Gt:
		return OpGt
	case parser.Ge:
		return OpGe
	case parser.Instanceof:
		return OpInstanceof
	case parser.In:
		return OpIn
	}
	return OpNop
}

func compoundOp(t parser.Tok) Op {
	switch t {
	case parser.AddAssign:
		return OpAdd
	case parser.SubAssign:
		return OpSub
	case parser.MulAssign:
		return OpMul
	case parser.DivAssign:
		return OpDiv
	case parser.ModAssign:
		return OpMod
	case parser.PowAssign:
		return OpPow
	case parser.ShlAssign:
		return OpShl
	case parser.SarAssign:
		return OpSar
	case parser.ShrAssign:
		return OpShr
	case parser.AndAssign:
		return OpBitAnd
	case parser.OrAssign:
		return OpBitOr
	case parser.XorAssign:
		return OpBitXor
	}
	return OpNop
}

func (fs *funcState) emitBinary(n *parser.BinaryExpr, sc *scope) {
	switch n.Op {
	case parser.And, parser.Or, parser.Nullish:
		fs.emitExpr(n.L, sc)
		end := fs.newLabel()
		switch n.Op {
		case parser.And:
			fs.jump(OpJmpFalseKeep, end, 0)
		case parser.Or:
			fs.jump(OpJmpTrueKeep, end, 0)
		default:
			fs.jump(OpJmpNotNullishKeep, end, 0)
		}
		fs.emitExpr(n.R, sc)
		fs.bind(end)
		return
	}
	if pi, ok := n.L.(*parser.PrivateIdent); ok {
		fs.emitGetName("#"+pi.Name, sc, false)
		fs.emitExpr(n.R, sc)
		fs.setPos(n)
		fs.op(OpHasPrivate)
		return
	}
	fs.emitExpr(n.L, sc)
	fs.emitExpr(n.R, sc)
	fs.setPos(n)
	op, cache := binOp(n.Op), int32(0)
	if op == OpInstanceof {
		cache = fs.newCache()
	}
	fs.emit(op, 0, cache)
}

// emitMember emits obj.prop. When keep is true the object is kept below
// the value (for method calls).
func (fs *funcState) emitMember(n *parser.MemberExpr, sc *scope, keep bool) {
	if _, ok := n.Obj.(*parser.SuperExpr); ok {
		fs.emitThis(sc)
		fs.emitPseudo("<home>", sc)
		if !n.Computed {
			fs.setPos(n)
			fs.emit(OpSuperBase, fs.atomKey(n.Name), 0)
			if fs.emit3(OpGetField, fs.atomKey(n.Name), fs.newCache(), 1); !keep {
				fs.op(OpSwap)
				fs.op(OpPop)
			}
			return
		}
		fs.emitExpr(n.Prop, sc)
		fs.setPos(n)
		fs.op(OpSuperRef)
		if keep {
			fs.op(OpGetSuper2)
		} else {
			fs.op(OpGetSuper)
		}
		return
	}
	if !keep && fs.c.argReads[n] {
		if !n.Computed {
			fs.op(OpArgCount)
			return
		}
		fs.emitExpr(n.Prop, sc)
		fs.setPos(n)
		mapped := int32(0)
		if fs.mapsArguments() {
			mapped = 1
		}
		fs.emit(OpGetArg, mapped, 0)
		return
	}
	fs.emitExpr(n.Obj, sc)
	if n.Optional {
		fs.jumpIfNullish()
	}
	if n.Private {
		fs.emitGetName("#"+n.Name, sc, false)
		fs.setPos(n)
		if keep {
			fs.emit(OpGetPrivate2, 0, fs.newCache())
		} else {
			fs.emit(OpGetPrivate, 0, fs.newCache())
		}
		return
	}
	if n.Computed {
		fs.emitExpr(n.Prop, sc)
		fs.setPos(n)
		if keep {
			fs.op(OpGetElem2)
		} else {
			fs.op(OpGetElem)
		}
		return
	}
	fs.setPos(n)
	if keep {
		fs.emit(OpGetField2, fs.atomKey(n.Name), fs.newCache())
	} else {
		fs.emit(OpGetField, fs.atomKey(n.Name), fs.newCache())
	}
}

// emitCalleeRef pushes (this, function) for a call target.
func (fs *funcState) emitCalleeRef(callee parser.Expr, sc *scope) {
	switch c := callee.(type) {
	case *parser.MemberExpr:
		fs.emitMember(c, sc, true)
	case *parser.Identifier:
		fs.setPos(c)
		fs.emitGetNameRef(c.Name, sc)
	case *parser.OptionalChain:
		fs.emitOptChain(c, sc, 1)
	default:
		fs.op(OpUndef)
		fs.emitExpr(callee, sc)
	}
}

func hasSpread(args []parser.Expr) bool {
	for _, a := range args {
		if _, ok := a.(*parser.SpreadElement); ok {
			return true
		}
	}
	return false
}

// emitSpreadCall emits a call whose arguments are spread, with what comes in
// front of these on the stack.
func (fs *funcState) emitSpreadCall(n parser.Node, args []parser.Expr, mode int32, sc *scope) {
	if last := len(args) - 1; !hasSpread(args[:last]) {
		for _, a := range args[:last] {
			fs.emitExpr(a, sc)
		}
		x := args[last].(*parser.SpreadElement).X
		fs.emitExpr(x, sc)
		fs.setPos(n)
		fs.emit3(OpCallSpread, int32(last), fs.calleeAtom(x), mode)
		return
	}
	fs.emitArgsArray(args, sc)
	fs.setPos(n)
	fs.emit(OpApply, mode, 0)
}

// emitArgsArray builds an array from call arguments (with spread).
func (fs *funcState) emitArgsArray(args []parser.Expr, sc *scope) {
	fs.emit(OpArray, 0, 0)
	for _, a := range args {
		if s, ok := a.(*parser.SpreadElement); ok {
			fs.emitExpr(s.X, sc)
			fs.emit(OpArraySpread, 1, fs.calleeAtom(s.X))
		} else {
			fs.emitExpr(a, sc)
			fs.op(OpArrayPush)
		}
	}
}

func (fs *funcState) emitCall(n *parser.CallExpr, sc *scope) {
	if _, ok := n.Callee.(*parser.SuperExpr); ok {
		fs.emitSuperCall(n, sc)
		return
	}
	isEval := false
	if id, ok := n.Callee.(*parser.Identifier); ok {
		if name, ok := strings.CutPrefix(id.Name, "$"); ok && fs.c.src.native {
			fs.emitHelper(name, n, sc)
			return
		}
		isEval = id.Name == "eval" && !n.Optional // (eval?.() is an indirect one)
	}
	fs.emitCalleeRef(n.Callee, sc)
	if n == fs.forward {
		fs.code.readsArgs = true
		fs.emitExpr(n.Args[0], sc)
		fs.setPos(n)
		fs.emit(OpApply, applyForward, fs.calleeAtom(n.Callee))
		return
	}
	if n.Optional {
		fs.jumpIfNullish()
	}
	var evalIdx int32 = -1
	if isEval {
		evalIdx = fs.makeEvalScope(sc)
	}
	if hasSpread(n.Args) {
		if isEval {
			fs.emitArgsArray(n.Args, sc)
			fs.setPos(n)
			fs.emit(OpApply, 3, evalIdx)
			return
		}
		fs.emitSpreadCall(n, n.Args, spreadCall, sc)
		return
	}
	for _, a := range n.Args {
		fs.emitExpr(a, sc)
	}
	fs.setPos(n)
	if isEval {
		fs.emit(OpEval, int32(len(n.Args)), evalIdx)
	} else {
		pc := fs.emit(OpCall, int32(len(n.Args)), fs.calleeAtom(n.Callee))
		if m, ok := n.Callee.(*parser.MemberExpr); ok && !m.Computed && m.Name == "exec" && len(n.Args) == 1 {
			fs.insts[pc].c = execTestOnly
		}
	}
}

// calleeAtom returns a reference to the text of an expression for error
// messages ("x is not a function", "x is not iterable"): atom+1 for an
// identifier, -(constant index+1) for a string constant holding the text
// of a member chain, call or literal (as V8's CallPrinter renders it), 0
// when there is nothing better than the value itself.
func (fs *funcState) calleeAtom(e parser.Expr) int32 {
	if n, ok := e.(*parser.Identifier); ok {
		return fs.atom(n.Name) + 1
	}
	text, ok := exprText(e, 0)
	if !ok || len(text) > 200 {
		return 0
	}
	return -(fs.stringIdx(text) + 1)
}

// exprText renders an expression like V8's CallPrinter: identifiers,
// this, literals and member chains verbatim, calls as f(...), other
// subexpressions as (intermediate value). ok is false when the whole
// expression has no useful rendering.
func exprText(e parser.Expr, depth int) (string, bool) {
	if depth > 16 {
		return "(intermediate value)", false
	}
	switch n := e.(type) {
	case *parser.Identifier:
		return n.Name, true
	case *parser.ThisExpr:
		return "this", true
	case *parser.SuperExpr:
		return "(intermediate value)", true
	case *parser.NumberLit:
		return strconv.FormatFloat(n.Value, 'g', -1, 64), true
	case *parser.StringLit:
		return strconv.Quote(n.Value), true
	case *parser.BoolLit:
		return strconv.FormatBool(n.Value), true
	case *parser.NullLit:
		return "null", true
	case *parser.MemberExpr:
		obj, _ := exprText(n.Obj, depth+1)
		switch {
		case n.Private:
			return obj + ".#" + n.Name, true
		case !n.Computed:
			return obj + "." + n.Name, true
		}
		if s, ok := n.Prop.(*parser.StringLit); ok {
			return obj + "." + s.Value, true
		}
		key, _ := exprText(n.Prop, depth+1)
		return obj + "[" + key + "]", true
	case *parser.CallExpr:
		f, _ := exprText(n.Callee, depth+1)
		return f + "(...)", true
	case *parser.OptionalChain:
		return exprText(n.X, depth)
	}
	return "(intermediate value)", false
}

func (fs *funcState) emitNew(n *parser.NewExpr, sc *scope) {
	fs.emitExpr(n.Callee, sc)
	if hasSpread(n.Args) {
		fs.op(OpDup)
		fs.emitSpreadCall(n, n.Args, spreadNew, sc) // (V8 reports the position of the new token)
		return
	}
	for _, a := range n.Args {
		fs.emitExpr(a, sc)
	}
	fs.setPos(n)
	fs.emit(OpNew, int32(len(n.Args)), fs.calleeAtom(n.Callee))
}

func (fs *funcState) emitSuperCall(n *parser.CallExpr, sc *scope) {
	// GetSuperConstructor precedes ArgumentListEvaluation. The check
	// for a constructible parent belongs to the call, after its arguments.
	fs.emitPseudo("<func>", sc)
	fs.op(OpSuperCtor)
	fs.emitPseudo("new.target", sc)
	fs.setPos(n)
	if hasSpread(n.Args) {
		fs.emitSpreadCall(n, n.Args, spreadSuper, sc)
	} else {
		for _, a := range n.Args {
			fs.emitExpr(a, sc)
		}
		fs.emit(OpSuperCall, int32(len(n.Args)), 0)
	}
	fs.emitSuperBind(sc)
}

// emitSuperBind binds the result of super() to this and runs field
// initializers; the this value stays on the stack.
func (fs *funcState) emitSuperBind(sc *scope) {
	res := fs.resolve("this", sc)
	if res.v == nil {
		return
	}
	fs.op(OpDup)
	fs.emitGetVarRaw(res.v)
	fs.op(OpThrowIfInit)
	fs.emitInitVar(res.v)
	if fs.classHasFields() {
		fs.emitGetVarRaw(res.v)
		fs.emitPseudo("<func>", sc)
		fs.emitFieldInitCall()
	}
}

// A chain like f?.()() has pending receivers for both calls. Discard
// everything above the chain's entry depth, preserving any enclosing call.
func (fs *funcState) jumpIfNullish() {
	fs.jump(OpJmpNullish, fs.chainL, int32(fs.depth-fs.chainL.depth-1))
}

// emitOptChain emits an optional chain. mode 0: value; 1: (this, func) for
// a call; 2: delete (true on short circuit).
func (fs *funcState) emitOptChain(n *parser.OptionalChain, sc *scope, mode int) {
	saved := fs.chainL
	fs.chainL = fs.newLabel()
	fs.chainL.depth = fs.depth
	switch mode {
	case 1:
		fs.emitCalleeRef(n.X, sc)
	case 2:
		fs.emitDelete(n.X, sc)
	default:
		fs.emitExpr(n.X, sc)
	}
	end := fs.newLabel()
	fs.jump(OpJmp, end, 0)
	fs.bind(fs.chainL)
	switch mode {
	case 1:
		fs.op(OpUndef)
		fs.op(OpUndef)
	case 2:
		fs.op(OpTrue)
	default:
		fs.op(OpUndef)
	}
	fs.bind(end)
	fs.chainL = saved
}

// ---------------------------------------------------------------------------
// assignment

func (fs *funcState) emitAssign(n *parser.AssignExpr, sc *scope, needValue bool) {
	fs.setPos(n)
	switch n.Op {
	case parser.Assign:
		fs.emitSimpleAssign(n.Target, n.Value, n.At, sc, needValue)
		return
	case parser.LAndAssign, parser.LOrAssign, parser.NullishAssign:
		fs.emitLogicalAssign(n, sc, needValue)
		return
	}
	op := compoundOp(n.Op)
	switch t := n.Target.(type) {
	case *parser.Identifier:
		res := fs.emitNameTarget(t.Name, sc, nameUpdate)
		fs.emitExpr(n.Value, sc)
		fs.setPos(n)
		fs.op(op)
		fs.emitTargetPut(t.Name, res, needValue)
	case *parser.MemberExpr:
		fs.emitMemberRef(t, sc, false)
		fs.emitRefDup(t)
		fs.emitRefGet(t)
		fs.emitExpr(n.Value, sc)
		fs.setPos(n)
		fs.op(op)
		fs.emitRefPut(t, needValue)
		return
	case *parser.CallExpr:
		fs.emitExpr(t, sc)
		fs.op(OpPop)
		fs.emit(OpThrowError, errReference, fs.stringIdx("invalid assignment target"))
		if needValue {
			fs.op(OpUndef)
		}
		return
	default:
		fs.c.syntaxErrorAt(n.Pos(), "invalid assignment target")
	}
	if !needValue {
		return
	}
}

// A reference holds an object, an object and key, or this, super base and key.

// emitMemberRef emits a member reference. A computed key is converted when
// the reference is first used: by the store of an assignment (set), after
// its value, or at once for a reference that is read and stored to.
func (fs *funcState) emitMemberRef(t *parser.MemberExpr, sc *scope, set bool) {
	if _, ok := t.Obj.(*parser.SuperExpr); ok {
		fs.emitThis(sc)
		fs.emitPseudo("<home>", sc)
		if t.Computed {
			fs.emitExpr(t.Prop, sc)
		} else {
			fs.emitString(t.Name)
		}
		// GetSuperBase follows the key expression but precedes both
		// key conversion and the RHS. Retain it through the store.
		fs.op(OpSuperRef)
		if t.Computed && !set {
			fs.op(OpToPropKeyRef)
		}
		return
	}
	fs.emitExpr(t.Obj, sc)
	if t.Private {
		fs.emitGetName("#"+t.Name, sc, false)
		return
	}
	if t.Computed {
		fs.emitExpr(t.Prop, sc)
		if !set {
			fs.op(OpToPropKeyRef)
		}
	}
}

func refSize(t *parser.MemberExpr) int {
	if _, ok := t.Obj.(*parser.SuperExpr); ok {
		return 3
	}
	if t.Private || t.Computed {
		return 2
	}
	return 1
}

func (fs *funcState) emitRefDup(t *parser.MemberExpr) {
	switch refSize(t) {
	case 1:
		fs.op(OpDup)
	case 2:
		fs.op(OpDup2)
	case 3:
		fs.dup3()
	}
}

// dup3 duplicates the top three stack values using temporaries.
func (fs *funcState) dup3() {
	a, b, c := fs.newReg(), fs.newReg(), fs.newReg()
	fs.emit(OpPutLoc, int32(c), 0)
	fs.emit(OpPutLoc, int32(b), 0)
	fs.emit(OpPutLoc, int32(a), 0)
	for i := 0; i < 2; i++ {
		fs.emit(OpGetLoc, int32(a), 0)
		fs.emit(OpGetLoc, int32(b), 0)
		fs.emit(OpGetLoc, int32(c), 0)
	}
}

func (fs *funcState) emitRefGet(t *parser.MemberExpr) {
	if _, ok := t.Obj.(*parser.SuperExpr); ok {
		fs.op(OpGetSuper)
		return
	}
	switch {
	case t.Private:
		fs.emit(OpGetPrivate, 0, fs.newCache())
	case t.Computed:
		fs.op(OpGetElem)
	default:
		fs.emit(OpGetField, fs.atomKey(t.Name), fs.newCache())
	}
}

// emitRefPut stores the value on top into the reference below it.
func (fs *funcState) emitRefPut(t *parser.MemberExpr, needValue bool) {
	if _, ok := t.Obj.(*parser.SuperExpr); ok {
		if needValue {
			tmp := fs.newReg()
			fs.emit(OpSetLoc, int32(tmp), 0)
			fs.op(OpPutSuper)
			fs.emit(OpGetLoc, int32(tmp), 0)
		} else {
			fs.op(OpPutSuper)
		}
		return
	}
	switch {
	case t.Private:
		if needValue {
			fs.op(OpInsert3)
		}
		fs.emit(OpPutPrivate, 0, fs.newCache())
	case t.Computed:
		if needValue {
			fs.op(OpInsert3)
		}
		fs.op(OpPutElem)
	default:
		if needValue {
			fs.op(OpInsert2)
		}
		fs.emit(OpPutField, fs.atomKey(t.Name), fs.newCache())
	}
}

func (fs *funcState) emitSimpleAssign(target, value parser.Expr, at int, sc *scope, needValue bool) {
	switch t := target.(type) {
	case *parser.Identifier:
		res := fs.emitNameTarget(t.Name, sc, nameAssign)
		fs.emitExprNamed(value, sc, t.AssignmentName())
		fs.emitTargetPut(t.Name, res, needValue)
	case *parser.MemberExpr:
		fs.emitMemberRef(t, sc, true)
		fs.emitExpr(value, sc)
		fs.curPos = at // V8 places stores at the =
		fs.emitRefPut(t, needValue)
	case *parser.ObjectPattern, *parser.ArrayPattern:
		if !needValue && fs.emitSwap(target, value, sc, false) {
			return
		}
		fs.emitExpr(value, sc)
		if needValue {
			fs.op(OpDup)
		}
		fs.emitAssignTarget(target, sc)
	case *parser.CallExpr:
		fs.emitExpr(t, sc)
		fs.op(OpPop)
		fs.emit(OpThrowError, errReference, fs.stringIdx("invalid assignment target"))
		if needValue {
			fs.op(OpUndef)
		}
	default:
		fs.c.syntaxErrorAt(target.Pos(), "invalid assignment target")
	}
}

func (fs *funcState) emitLogicalAssign(n *parser.AssignExpr, sc *scope, needValue bool) {
	var jop Op
	switch n.Op {
	case parser.LAndAssign:
		jop = OpJmpFalseKeep
	case parser.LOrAssign:
		jop = OpJmpTrueKeep
	default:
		jop = OpJmpNotNullishKeep
	}
	switch t := n.Target.(type) {
	case *parser.Identifier:
		res := fs.emitNameTarget(t.Name, sc, nameUpdate)
		skip := fs.newLabel()
		fs.jump(jop, skip, 0)
		fs.emitExprNamed(n.Value, sc, t.AssignmentName())
		fs.emitTargetPut(t.Name, res, true)
		if len(res.dyn) == 0 {
			fs.bind(skip)
		} else {
			end := fs.newLabel()
			fs.jump(OpJmp, end, 0)
			fs.bind(skip)
			fs.op(OpSwap)
			fs.op(OpPop)
			fs.bind(end)
		}
	case *parser.MemberExpr:
		size := refSize(t)
		fs.emitMemberRef(t, sc, false)
		fs.emitRefDup(t)
		fs.emitRefGet(t)
		skip := fs.newLabel()
		end := fs.newLabel()
		fs.jump(jop, skip, 0)
		fs.emitExpr(n.Value, sc)
		fs.emitRefPut(t, true)
		fs.jump(OpJmp, end, 0)
		fs.bind(skip)
		// stack: ref... value -> value
		tmp := fs.newReg()
		fs.emit(OpPutLoc, int32(tmp), 0)
		for i := 0; i < size; i++ {
			fs.op(OpPop)
		}
		fs.emit(OpGetLoc, int32(tmp), 0)
		fs.bind(end)
	default:
		fs.c.syntaxErrorAt(n.Pos(), "invalid assignment target")
	}
	if !needValue {
		fs.op(OpPop)
	}
}

func (fs *funcState) emitUpdate(n *parser.UpdateExpr, sc *scope, needValue bool) {
	op := OpInc
	if n.Op == parser.Dec {
		op = OpDec
	}
	fs.setPos(n)
	switch t := n.X.(type) {
	case *parser.Identifier:
		res := fs.emitNameTarget(t.Name, sc, nameUpdate)
		if !n.Prefix && needValue {
			fs.op(OpToNumeric)
			fs.keepNameValue(res)
		}
		fs.op(op)
		fs.emitTargetPut(t.Name, res, n.Prefix && needValue)
	case *parser.MemberExpr:
		fs.emitMemberRef(t, sc, false)
		fs.emitRefDup(t)
		fs.emitRefGet(t)
		if n.Prefix || !needValue {
			fs.op(op)
			fs.emitRefPut(t, needValue)
		} else {
			fs.op(OpToNumeric)
			tmp := fs.newReg()
			fs.emit(OpSetLoc, int32(tmp), 0)
			fs.op(op)
			fs.emitRefPut(t, false)
			fs.emit(OpGetLoc, int32(tmp), 0)
		}
	case *parser.CallExpr:
		fs.emitExpr(t, sc)
		fs.op(OpPop)
		fs.emit(OpThrowError, errReference, fs.stringIdx("invalid assignment target"))
		if needValue {
			fs.op(OpUndef)
		}
	default:
		fs.c.syntaxErrorAt(n.Pos(), "invalid update target")
	}
}

// ---------------------------------------------------------------------------
// destructuring

// emitBindingInit binds the value on the stack to a binding pattern
// (declarations: let/const/var/params). The value is consumed.
func (fs *funcState) emitBindingInit(target parser.Expr, sc *scope, isLexical bool) {
	fs.emitPattern(target, sc, true)
}

// emitAssignTarget assigns the value on the stack to an assignment target
// (identifier, member or pattern). The value is consumed.
func (fs *funcState) emitAssignTarget(target parser.Expr, sc *scope) {
	fs.emitPattern(target, sc, false)
}

func (fs *funcState) emitPattern(target parser.Expr, sc *scope, decl bool) {
	switch t := target.(type) {
	case *parser.Identifier:
		if decl {
			fs.emitInitName(t.Name, sc)
		} else {
			fs.emitPutName(t.Name, sc)
		}
	case *parser.MemberExpr:
		// value is on the stack; evaluate the reference then swap
		tmp := fs.newReg()
		fs.emit(OpPutLoc, int32(tmp), 0)
		fs.emitMemberRef(t, sc, true)
		fs.emit(OpGetLoc, int32(tmp), 0)
		fs.emitRefPut(t, false)
	case *parser.AssignPattern:
		name := ""
		if id, ok := t.Target.(*parser.Identifier); ok {
			name = id.Name
		}
		fs.emitDefault(t.Default, sc, name)
		fs.emitPattern(t.Target, sc, decl)
	case *parser.ObjectPattern:
		fs.emitObjectPattern(t, sc, decl)
	case *parser.ArrayPattern:
		fs.emitArrayPattern(t, sc, decl)
	case *parser.RestElement:
		fs.emitPattern(t.Target, sc, decl)
	case *parser.CallExpr:
		// Annex B: for (f() in o) is a runtime ReferenceError (sloppy)
		fs.op(OpPop)
		fs.emitExpr(t, sc)
		fs.op(OpPop)
		fs.emit(OpThrowError, errReference, fs.stringIdx("invalid assignment target"))
	default:
		fs.c.syntaxErrorAt(target.Pos(), "invalid destructuring target")
	}
}

// emitPatternValue prepares the target reference before reading a property
// or advancing an iterator. A nested pattern instead starts after the value
// has been read and its default evaluated.
func (fs *funcState) emitPatternValue(el parser.Expr, sc *scope, decl bool, load func()) {
	target := el
	var def parser.Expr
	switch t := el.(type) {
	case *parser.AssignPattern:
		target, def = t.Target, t.Default
	case *parser.RestElement:
		target = t.Target
	}
	switch t := target.(type) {
	case *parser.MemberExpr:
		fs.emitMemberRef(t, sc, true)
		load()
		if def != nil {
			fs.emitDefault(def, sc, "")
		}
		fs.emitRefPut(t, false)
	case *parser.Identifier:
		use := nameAssign
		if decl {
			use = nameStore
		}
		res := fs.emitNameTarget(t.Name, sc, use)
		load()
		if def != nil {
			fs.emitDefault(def, sc, t.AssignmentName())
		}
		if decl && len(res.dyn) == 0 {
			fs.emitInitBinding(t.Name, res.v)
		} else {
			fs.emitTargetPut(t.Name, res, false)
		}
	default:
		load()
		if def != nil {
			fs.emitDefault(def, sc, "")
		}
		fs.emitPattern(target, sc, decl)
	}
}

func (fs *funcState) emitObjectPattern(t *parser.ObjectPattern, sc *scope, decl bool) {
	fs.op(OpRequireObjectCoercible)
	src := fs.newReg()
	fs.emit(OpPutLoc, int32(src), 0)
	var keyRegs []int
	key := -1
	for _, p := range t.Props {
		if !p.Computed {
			fs.emitPatternValue(p.Value, sc, decl, func() {
				fs.emit(OpGetLoc, int32(src), 0)
				fs.emit(OpGetField, fs.atomKey(p.Key), fs.newCache())
			})
			continue
		}
		// The source key precedes the target and is converted only once.
		fs.emitExpr(p.KeyExpr, sc)
		fs.op(OpToPropKey)
		if key < 0 || t.Rest != nil {
			key = fs.newReg()
		}
		if t.Rest != nil {
			keyRegs = append(keyRegs, key)
		}
		fs.emit(OpPutLoc, int32(key), 0)
		fs.emitPatternValue(p.Value, sc, decl, func() {
			fs.emit(OpGetLoc, int32(src), 0)
			fs.emit(OpGetLoc, int32(key), 0)
			fs.op(OpGetElem)
		})
	}
	if t.Rest != nil {
		fs.emitPatternValue(t.Rest, sc, decl, func() {
			fs.op(OpObject)
			fs.emit(OpGetLoc, int32(src), 0)
			ki := 0
			for _, p := range t.Props {
				if p.Computed {
					fs.emit(OpGetLoc, int32(keyRegs[ki]), 0)
					ki++
				} else {
					fs.emitString(p.Key)
				}
			}
			fs.emit(OpCopyDataProps, int32(len(t.Props)), 0)
		})
	}
}

// unpackMax is how many variables of an array pattern OpUnpack has values for.
const unpackMax = 8

// unpacks says that nothing can tell when an array pattern takes the elements
// of an array: it only has variables of functions and blocks, and defaults that
// are constant.
func (fs *funcState) unpacks(t *parser.ArrayPattern, sc *scope) bool {
	if len(t.Elems) == 0 || len(t.Elems) > unpackMax {
		return false
	}
	for _, e := range t.Elems {
		if e != nil && fs.unpacksTo(e, sc) == nil {
			return false
		}
	}
	return t.Rest == nil || fs.unpacksTo(t.Rest, sc) != nil
}

// unpacksTo returns the variable that an element of such a pattern is for.
func (fs *funcState) unpacksTo(e parser.Expr, sc *scope) *variable {
	switch p := e.(type) {
	case *parser.RestElement:
		e = p.Target
	case *parser.AssignPattern:
		if isLiteral(p.Default) {
			e = p.Target
		}
	}
	id, ok := e.(*parser.Identifier)
	if !ok {
		return nil
	}
	res := fs.resolve(id.Name, sc)
	if len(res.dyn) > 0 {
		return nil
	}
	return res.v
}

// plainRef says that an expression is a short one that has no functions, whose
// code can be there twice.
func plainRef(e parser.Expr) bool {
	switch x := e.(type) {
	case nil, *parser.Identifier, *parser.ThisExpr, *parser.NumberLit, *parser.StringLit:
		return true
	case *parser.MemberExpr:
		return plainRef(x.Obj) && plainRef(x.Prop)
	case *parser.BinaryExpr:
		return plainRef(x.L) && plainRef(x.R)
	case *parser.UnaryExpr:
		return plainRef(x.X)
	case *parser.UpdateExpr:
		return plainRef(x.X)
	}
	return false
}

// emitSwap is for an array pattern whose value is an array literal, as in
// [a, b] = [b, a]. It reports whether it could do without the array, which only
// the pattern would see.
func (fs *funcState) emitSwap(target, value parser.Expr, sc *scope, decl bool) bool {
	t, ok := target.(*parser.ArrayPattern)
	lit, ok2 := value.(*parser.ArrayLit)
	if !ok || !ok2 || t.Rest != nil || len(lit.Elems) == 0 || len(lit.Elems) > unpackMax || len(t.Elems) > unpackMax {
		return false
	}
	// any says that nobody can tell in which order the values are assigned
	any, seen := true, map[*variable]bool{nil: true}
	for _, e := range t.Elems {
		if p, ok := e.(*parser.AssignPattern); ok {
			if e = p.Target; !isLiteral(p.Default) {
				return false
			}
		}
		switch x := e.(type) {
		case nil:
		case *parser.Identifier:
			res := fs.resolve(x.Name, sc)
			v := res.v
			if len(res.dyn) > 0 || seen[v] || !decl && (v.isConst || v.kind == vkFuncName || v.tdz && !v.ready) {
				any = false
			}
			seen[v] = true
		case *parser.MemberExpr:
			if any = false; decl || !plainRef(x) {
				return false
			}
		default:
			return false
		}
	}
	for _, e := range lit.Elems {
		if _, spread := e.(*parser.SpreadElement); spread || e == nil {
			return false
		}
	}
	d, m := fs.depth, len(lit.Elems)
	for _, e := range lit.Elems {
		fs.emitExpr(e, sc)
	}
	slow, end := fs.newLabel(), fs.newLabel()
	fs.labelRef(fs.emit(OpUnpackable, int32(m), 0), slow, 1)
	if any {
		for range m - len(t.Elems) {
			fs.op(OpPop)
		}
		for i, e := range slices.Backward(t.Elems) {
			switch {
			case e == nil && i < m:
				fs.op(OpPop)
			case e != nil:
				if i >= m {
					fs.op(OpUndef)
				}
				fs.emitPattern(e, sc, decl)
			}
		}
	} else {
		from := make([]int32, m)
		for i := range slices.Backward(from) {
			from[i] = int32(fs.newReg())
			fs.emit(OpPutLoc, from[i], 0)
		}
		fs.emitElems(t.Elems, sc, decl, func(i int) {
			if i < m {
				fs.emit(OpGetLoc, from[i], 0)
			} else {
				fs.op(OpUndef)
			}
		})
	}
	fs.jump(OpJmp, end, 0)
	fs.bindDepth(slow, d+1)
	fs.emitIterPattern(t, sc, decl)
	fs.bind(end)
	return true
}

func isLiteral(e parser.Expr) bool {
	switch e.(type) {
	case *parser.NumberLit, *parser.StringLit, *parser.BoolLit, *parser.NullLit:
		return true
	}
	return false
}

// emitUnpacked assigns the elements of a plain array to the variables of a
// pattern (see unpacks). For anything else the code after it goes on, with that
// on the stack, and ends at the label.
func (fs *funcState) emitUnpacked(t *parser.ArrayPattern, sc *scope, decl bool) *label {
	slow, end := fs.newLabel(), fs.newLabel()
	d, rest := fs.depth, int32(0)
	if t.Rest != nil {
		rest = 1
	}
	fs.labelRef(fs.emit3(OpUnpack, int32(len(t.Elems)), 0, rest), slow, 1)
	for _, e := range t.Elems {
		if e == nil {
			fs.op(OpPop)
			continue
		}
		fs.emitPattern(e, sc, decl)
	}
	if t.Rest != nil {
		fs.emitPattern(t.Rest, sc, decl)
	}
	fs.jump(OpJmp, end, 0)
	fs.bindDepth(slow, d)
	return end
}

func (fs *funcState) emitArrayPattern(t *parser.ArrayPattern, sc *scope, decl bool) {
	if !fs.unpacks(t, sc) {
		fs.emitIterPattern(t, sc, decl)
		return
	}
	end := fs.emitUnpacked(t, sc, decl)
	fs.emitIterPattern(t, sc, decl)
	fs.bind(end)
}

// emitElems assigns to the elements of an array pattern what next puts on the
// stack for them.
func (fs *funcState) emitElems(elems []parser.Expr, sc *scope, decl bool, next func(i int)) {
	for i, el := range elems {
		if el == nil {
			next(i)
			fs.op(OpPop)
			continue
		}
		fs.emitPatternValue(el, sc, decl, func() { next(i) })
	}
}

// emitIterPattern is an array pattern for any iterable.
func (fs *funcState) emitIterPattern(t *parser.ArrayPattern, sc *scope, decl bool) {
	desc := int32(0)
	if fs.patSrc != nil {
		desc = fs.calleeAtom(fs.patSrc)
		fs.patSrc = nil // (not for the patterns nested in this one)
	}
	fs.emit(OpGetIter, 0, desc)
	iter := fs.newReg()
	fs.emit(OpPutLoc, int32(iter), 0)
	catchL := fs.newLabel()
	ti := fs.emit(OpTry, 0, 0)
	fs.labelRef(ti, catchL, 0)
	if fs.isGen {
		// A return while a target or default is suspended at yield must
		// pop the handler and close this iterator before unwinding further.
		fs.pushCtrl(&ctrlEntry{kind: ctrlIter, iterLoc: iter})
		fs.pushCtrl(&ctrlEntry{kind: ctrlTry})
	}
	fs.emitElems(t.Elems, sc, decl, func(int) { fs.emit(OpIterStep, int32(iter), 0) })
	if t.Rest != nil {
		fs.emitPatternValue(t.Rest, sc, decl, func() { fs.emit(OpIterRest, int32(iter), 0) })
	}
	if fs.isGen {
		fs.popCtrl()
		fs.popCtrl()
	}
	fs.op(OpEndTry)
	fs.emit(OpIterClose, int32(iter), 0)
	end := fs.newLabel()
	fs.jump(OpJmp, end, 0)
	d := fs.depth
	fs.bindDepth(catchL, d+1)
	fs.emit(OpIterCloseQ, int32(iter), 0)
	fs.op(OpThrow)
	fs.bindDepth(end, d)
}

// emitDefault replaces an undefined value on the stack with def.
func (fs *funcState) emitDefault(def parser.Expr, sc *scope, name string) {
	fs.op(OpDup)
	fs.op(OpUndef)
	fs.op(OpStrictEq)
	skip := fs.newLabel()
	fs.jump(OpJmpFalse, skip, 0)
	fs.op(OpPop)
	fs.emitExprNamed(def, sc, name)
	fs.bind(skip)
}

// ---------------------------------------------------------------------------
// generators

func (fs *funcState) emitYield(n *parser.YieldExpr, sc *scope) {
	if n.Delegate {
		fs.emitYieldStar(n, sc)
		return
	}
	if n.X != nil {
		fs.emitExpr(n.X, sc)
	} else {
		fs.op(OpUndef)
	}
	fs.setPos(n)
	if fs.isAsync {
		fs.op(OpAwait)
	}
	fs.op(OpYield)
	fs.emitResume()
}

// emitResume emits the resumption check after a yield.
func (fs *funcState) emitResume() {
	retPath := fs.newLabel()
	i := fs.op(OpResume)
	fs.labelRef(i, retPath, 0)
	over := fs.newLabel()
	d := fs.depth
	fs.jump(OpJmp, over, 0)
	fs.bindDepth(retPath, d)
	fs.emitReturn()
	fs.bindDepth(over, d)
}

func (fs *funcState) emitYieldStar(n *parser.YieldExpr, sc *scope) {
	fs.emitExpr(n.X, sc)
	async := int32(0)
	if fs.isAsync {
		async = 1
	}
	fs.setPos(n)
	fs.emit(OpGetIter, async, fs.calleeAtom(n.X))
	iter := fs.newReg()
	fs.emit(OpPutLoc, int32(iter), 0)
	fs.op(OpUndef)
	loop := fs.newLabel()
	done := fs.newLabel()
	ret := fs.newLabel()
	d := fs.depth
	fs.bind(loop)
	// Only a missing return method requires another Await of the
	// received value. A delegated return result is already resolved.
	noMethod := ret
	if async != 0 {
		noMethod = fs.newLabel()
	}
	i := fs.emit3(OpYieldStar, int32(iter), 0, async)
	fs.labelRef(i, noMethod, 1)
	if async != 0 {
		fs.op(OpAwait)
	}
	j := fs.emit3(OpYieldStarResult, 0, 0, async)
	fs.labelRef(j, done, 0)
	fs.labelRef(j, ret, 1)
	fs.emit(OpYieldRaw, async, 0)
	fs.jump(OpJmp, loop, 0)
	if async != 0 {
		fs.bindDepth(noMethod, d)
		fs.op(OpAwait)
	}
	fs.bindDepth(ret, d)
	fs.emitReturn()
	fs.bindDepth(done, d)
}

// ---------------------------------------------------------------------------
// classes

func (fs *funcState) emitClass(cd *parser.ClassDef, sc *scope, nameHint string) {
	// Heritage and computed names run in this function, but every
	// expression in a class definition is strict code.
	outerStrict := fs.strict
	fs.strict = true
	defer func() { fs.strict = outerStrict }()
	csc := fs.c.scopeOf(cd)
	fs.setPos(cd)
	fs.enterScopeVars(csc, false)
	className := nameHint
	if cd.Name != nil {
		className = cd.Name.Name
	}
	// private names
	for _, v := range csc.order {
		if len(v.name) > 1 && v.name[0] == '#' && v.kind == vkHidden {
			fs.emit(OpPrivateSym, fs.atom(v.name), 0)
			fs.emitInitVar(v)
		}
	}
	flags := int32(0)
	if cd.Super != nil {
		fs.emitExpr(cd.Super, csc)
		flags = 1
	}
	ctor := cd.Constructor
	if ctor == nil {
		ctor = fs.c.defaultConstructor(cd)
	}
	if fs.c.ctorClass == nil {
		fs.c.ctorClass = map[*parser.Func]*parser.ClassDef{}
	}
	fs.c.ctorClass[ctor] = cd
	fc := fs.compileFunction(ctor, className)
	fc.name = className
	fc.inferred = cd.InferredName
	if cd.Constructor == nil {
		fc.more().srcText = fs.c.src.src[cd.Start:cd.End]
	}
	fc.start, fc.end = int32(cd.Start), int32(cd.End)
	inst, stat := fs.c.classInitFuncs(cd)
	fc.hasFields = inst != nil
	fs.code.funcs = append(fs.code.funcs, fc)
	fs.setPos(cd)
	fs.emit(OpClass, int32(len(fs.code.funcs)-1), flags)
	protoReg := fs.newReg()
	ctorReg := fs.newReg()
	fs.emit(OpPutLoc, int32(protoReg), 0)
	fs.emit(OpPutLoc, int32(ctorReg), 0)
	// methods and computed field keys
	fieldKey := 0
	for _, m := range cd.Members {
		target := protoReg
		if m.Static {
			target = ctorReg
		}
		fs.setPos(m)
		switch m.Kind {
		case parser.ClassMethod, parser.ClassGetter, parser.ClassSetter:
			kind := int32(mdMethod)
			prefix := ""
			if m.Kind == parser.ClassGetter {
				kind = mdGetter
				prefix = "get "
			} else if m.Kind == parser.ClassSetter {
				kind = mdSetter
				prefix = "set "
			}
			if fs.c.src.builtin {
				kind |= mdIDL
			}
			if m.Private {
				// private methods: created once per class evaluation and
				// attached to the private name
				fs.emit(OpGetLoc, int32(target), 0)
				fs.emitFunction(m.Func, prefix+"#"+m.Key)
				fs.op(OpSetHome)
				fs.emitGetName("#"+m.Key, csc, false)
				fs.emit(OpSetPrivateMethod, 0, kind)
				continue
			}
			fs.emit(OpGetLoc, int32(target), 0)
			if m.Computed {
				fs.emitExpr(m.KeyExpr, csc)
				fs.op(OpToPropKey)
				fs.emitFunction(m.Func, "")
				fs.emit(OpDefineMethodE, 0, kind)
			} else {
				fs.emitFunction(m.Func, prefix+m.Key)
				fs.emit(OpDefineMethod, fs.atomKey(m.Key), kind)
			}
			fs.op(OpPop)
		case parser.ClassField, parser.ClassAccessor:
			if m.Computed {
				fs.emitExpr(m.KeyExpr, csc)
				fs.op(OpToPropKey)
				v := csc.get(fieldKeyName(fieldKey))
				fs.emitInitVar(v)
			}
		}
		if m.Computed && (m.Kind == parser.ClassField || m.Kind == parser.ClassAccessor) {
			fieldKey++
		}
	}
	// static private methods are installed on the constructor
	doneStatic := map[string]bool{}
	for _, m := range cd.Members {
		if m.Static && m.Private && (m.Kind == parser.ClassMethod || m.Kind == parser.ClassGetter || m.Kind == parser.ClassSetter) && !doneStatic[m.Key] {
			doneStatic[m.Key] = true
			fs.emit(OpGetLoc, int32(ctorReg), 0)
			fs.emitGetName("#"+m.Key, csc, false)
			fs.emit(OpDefPrivate, 1, fs.newCache())
			fs.op(OpPop)
		}
	}
	// instance field initializer
	if inst != nil {
		fs.emit(OpGetLoc, int32(ctorReg), 0)
		fs.emit(OpGetLoc, int32(protoReg), 0)
		fs.emitFunction(inst, "<instance_fields_init>")
		fs.op(OpSetHome)
		fs.op(OpSetFieldInit)
		fs.op(OpPop)
	}
	// class name binding
	if cd.Name != nil {
		fs.emit(OpGetLoc, int32(ctorReg), 0)
		fs.emitInitVar(csc.get(cd.Name.Name))
	}
	// static initialization
	if stat != nil {
		fs.emit(OpGetLoc, int32(ctorReg), 0)
		fs.emit(OpGetLoc, int32(ctorReg), 0)
		fs.emitFunction(stat, "<static_init>")
		fs.op(OpSetHome)
		fs.emit(OpCall, 0, 0)
		fs.op(OpPop)
	}
	fs.emit(OpGetLoc, int32(ctorReg), 0)
}

func fieldKeyName(i int) string { return "<fieldkey" + itoa(i) + ">" }

// emitFieldInit generates the body of a synthetic field initializer.
func (fs *funcState) emitFieldInit(f *parser.Func, sc *scope) {
	cd := f.Class
	inst, _ := fs.c.classInitFuncs(cd)
	isStatic := f != inst
	csc := fs.c.scopeOf(cd)
	_ = csc
	// private methods and accessors (instance)
	if !isStatic {
		done := map[string]bool{}
		for _, m := range cd.Members {
			if m.Static || !m.Private {
				continue
			}
			switch m.Kind {
			case parser.ClassMethod, parser.ClassGetter, parser.ClassSetter:
				if done[m.Key] {
					continue
				}
				done[m.Key] = true
				fs.emitThis(sc)
				fs.emitGetName("#"+m.Key, sc, false)
				fs.emit(OpDefPrivate, 1, fs.newCache()) // install brand methods/accessors
				fs.op(OpPop)
			}
		}
	}
	fieldKey := 0
	for _, m := range cd.Members {
		isField := m.Kind == parser.ClassField || m.Kind == parser.ClassAccessor
		if m.Computed && isField {
			fieldKey++
		}
		if m.Static != isStatic {
			continue
		}
		fs.setPos(m)
		switch m.Kind {
		case parser.ClassField, parser.ClassAccessor:
			fs.emitThis(sc)
			if m.Private {
				fs.emitGetName("#"+m.Key, sc, false)
			} else if m.Computed {
				fs.emitGetName(fieldKeyName(fieldKey-1), sc, false)
			}
			if m.Value != nil {
				name := m.Key
				if m.Private {
					name = "#" + m.Key
				}
				if m.Computed {
					fs.emitExpr(m.Value, sc)
					if isAnonFn(m.Value) {
						fs.emit(OpSetFuncName, 0, 0)
					}
				} else {
					fs.emitExprNamed(m.Value, sc, name)
				}
			} else {
				fs.op(OpUndef)
			}
			if m.Private {
				fs.emit(OpDefPrivate, 0, fs.newCache())
			} else if m.Computed {
				fs.op(OpDefineElem)
			} else {
				fs.emit(OpDefineField, fs.atomKey(m.Key), fs.newCache())
			}
			fs.op(OpPop)
		case parser.ClassStaticBlock:
			fs.emitThis(sc)
			fs.emitPseudo("<home>", sc)
			fs.emitFunction(m.Func, "")
			fs.op(OpSetHome)
			fs.emit(OpCall, 0, 0)
			fs.op(OpPop)
		}
	}
}

func itoa(i int) string { return uitoa(uint64(i)) }
