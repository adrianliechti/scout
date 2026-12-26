package js

import (
	"slices"
	"sync"

	"github.com/adrianliechti/scout/js/parser"
)

type varKind uint8

const (
	vkVar varKind = iota
	vkLet
	vkConst
	vkClass
	vkFunc      // function declaration
	vkParam     // formal parameter
	vkCatch     // catch parameter
	vkFuncName  // named function expression self binding
	vkClassName // class inner name binding
	vkImport    // module import binding
	vkHidden    // internal: this, new.target, <home>, <func>, private names, with objects...
	vkArguments // the arguments object binding
	vkUsing
)

// isLexical reports whether let, const and the like make such variables, so
// that no var may have the name.
func (k varKind) isLexical() bool {
	switch k {
	case vkLet, vkConst, vkUsing, vkClass, vkClassName:
		return true
	}
	return false
}

type scopeKind uint8

const (
	scFunc scopeKind = iota // function / program variable scope
	scBlock
	scCatch
	scWith
	scClass
	scEvalOuter // synthetic outer variables of direct eval and first-call compilation
)

// variable is a binding in a scope.
type variable struct {
	name string
	sc   *scope
	// outer is the parameter (or arguments) that gives a variable of the
	// body's own scope its first value.
	outer *variable
	idx   int // register index (or cell index when isCell)
	// closure index for variables that live in the function's closure
	// (eval outer variables, module imports); -1 otherwise.
	cloIdx   int
	kind     varKind
	captured bool
	used     bool
	isCell   bool
	tdz      bool
	// ready: its declaration has been compiled, so what is compiled after
	// it in the same function (but not in the cases of a switch, which can
	// be jumped to) runs once the variable has its value.
	ready bool
	// isConst: assignment throws TypeError (vkFuncName in sloppy mode is
	// silently ignored instead).
	isConst bool
	// for eval-outer variables: the variable belongs to the caller's
	// variable environment (eval var declarations may reuse it).
	inVarScope bool
	// allocated reports whether storage has been assigned.
	allocated      bool
	plainBlockFunc bool // admits a second ordinary block function in sloppy code
}

// scope is a lexical environment known at compile time.
type scope struct {
	kind scopeKind
	// implicit is set in the scope of a function that has this, new.target
	// and so on, and args if it has an arguments object: they are declared
	// when something refers to them (get)
	implicit, args bool
	parent         *scope
	fn             *funcState
	order          []*variable
	first          [1]*variable         // initial storage for order, often the only binding
	vars           map[string]*variable // the variables by name if they are many
	// withVar holds the with-object (scWith).
	withVar *variable
	// varObj is the eval variable object of a function scope whose function
	// contains a sloppy direct eval.
	varObj *variable
	// funcDecls are function declarations hoisted to this scope.
	funcDecls []*parser.FuncDecl
	// for eval-outer scopes
	evalWith   bool // entry is a with scope
	evalVarObj bool // entry is a var object scope
	// isSwitch: lexical scope of a switch statement (TDZ checks required)
	isSwitch bool
	// entered: codegen bookkeeping
	cellsInit bool
	// using declarations
	hasUsing   bool
	awaitUsing bool
	dispose    *disposeScope
}

func newScope(kind scopeKind, parent *scope, fn *funcState) *scope {
	if p := fn.c.pool; p != nil {
		s := p.scopes.next()
		*s = scope{kind: kind, parent: parent, fn: fn, order: s.order[:0]}
		return s
	}
	return &scope{kind: kind, parent: parent, fn: fn}
}

// newVariable returns a variable of s, which isn't declared yet.
func (s *scope) newVariable(name string, kind varKind) *variable {
	var v *variable
	if p := s.fn.c.pool; p != nil {
		v = p.vars.next()
	} else {
		v = new(variable)
	}
	*v = variable{name: name, kind: kind, sc: s, cloIdx: -1}
	return v
}

// outerVariable is a binding whose closure slot was assigned earlier,
// either by the enclosing compiler or at the call of eval.
func (s *scope) outerVariable(idx int, name string, kind varKind, tdz, isConst bool) *variable {
	v := s.newVariable(name, kind)
	v.idx = idx
	v.tdz, v.isConst = tdz, isConst
	v.allocated, v.isCell, v.captured, v.used = true, true, true, true
	return v
}

func (s *scope) declare(name string, kind varKind) *variable {
	if v := s.get(name); v != nil {
		// redeclaration (var/function/param duplicates) keeps the first
		// binding but upgrades function declarations
		if kind == vkFunc && (v.kind == vkVar || v.kind == vkFunc) {
			v.kind = vkFunc
		}
		return v
	}
	v := s.newVariable(name, kind)
	switch kind {
	case vkLet, vkConst, vkClass, vkUsing:
		v.tdz = true
	case vkClassName:
		v.tdz = true
		v.isConst = true
	}
	if kind == vkConst || kind == vkUsing || kind == vkImport {
		v.isConst = true
	}
	s.add(v)
	return v
}

const linearScopeLimit = 8

func (s *scope) add(v *variable) {
	if s.order == nil {
		s.order = s.first[:0]
	}
	s.order = append(s.order, v)
	if s.vars != nil {
		s.vars[v.name] = v
	} else if len(s.order) > linearScopeLimit {
		s.vars = make(map[string]*variable, 16)
		for _, v := range s.order {
			s.vars[v.name] = v
		}
	}
}

// find returns the variable name of the scope, or nil.
func (s *scope) find(name string) *variable {
	if s.vars != nil {
		return s.vars[name]
	}
	for _, v := range s.order {
		if v.name == name {
			return v
		}
	}
	return nil
}

// get is find for a reference: it declares an implicit binding.
func (s *scope) get(name string) *variable {
	v := s.find(name)
	if v == nil && s.implicit {
		switch name {
		case "this", "new.target", "<home>", "<func>":
			return s.declareImplicit(name, vkHidden)
		case "arguments":
			if s.args {
				return s.declareImplicit(name, vkArguments)
			}
		}
	}
	return v
}

func (s *scope) declareImplicit(name string, kind varKind) *variable {
	v := s.newVariable(name, kind)
	s.add(v)
	return v
}

// declareAll declares the implicit bindings: an eval may refer to them.
func (s *scope) declareAll() {
	for _, name := range [...]string{"this", "new.target", "<home>", "<func>", "arguments"} {
		s.get(name)
	}
}

// ---------------------------------------------------------------------------
// resolver (analysis pre-pass)

type evalSite struct {
	sc *scope
	fn *funcState
}

type ref struct {
	name string
	sc   *scope
}

// privateRef is a reference to a private name: its source position, and
// the class scopes whose names are not visible (references in the
// heritage).
type privateRef struct {
	ref
	pos  int
	skip []*scope
}

// refChunk is a part of a program's references: large scripts have
// hundreds of thousands.
type refChunk [1024]ref

var refChunks = sync.Pool{New: func() any { return new(refChunk) }}

type resolver struct {
	c         *compiler
	refs      []*refChunk // the last one filled up to nrefs
	nrefs     int
	private   []privateRef
	argReads  []argRead
	evalSites []evalSite
	heritage  []*scope // class scopes whose heritage is being walked

	// (see lazy_code.go) free is set to collect the names that nothing here
	// has; dropped are the functions seen whose bodies are dropped, and
	// templates is whether there is a tagged template.
	free      *droppedInfo
	freeSeen  map[string]bool
	dropped   []*parser.Func
	templates bool
}

// mapsArguments reports whether the arguments object of the function shares
// its elements with the parameters.
func (fs *funcState) mapsArguments() bool { return !fs.strict && fs.f.SimpleParams }

// paramsInRegisters reports whether each parameter of the function whose
// scope s is, and whose parameters are simple, has the register of its
// argument: no closure captured it, and no other has its name.
func (s *scope) paramsInRegisters() bool {
	names := map[string]bool{}
	for _, p := range s.fn.f.Params {
		id, ok := p.(*parser.Identifier)
		if !ok || names[id.Name] {
			return false
		}
		names[id.Name] = true
		if v := s.get(id.Name); v == nil || v.kind != vkParam || v.captured {
			return false
		}
	}
	return true
}

// setScope notes the scope created for an AST node, for the code that is
// generated after the analysis (which a dropped function has none of).
func (rs *resolver) setScope(n any, sc *scope) {
	if rs.free == nil {
		rs.c.scopes[n] = sc
	}
}

func (rs *resolver) setState(f *parser.Func, fs *funcState) {
	if rs.free == nil {
		rs.c.funcStates[f] = fs
	}
}

// scopeOf returns the scope created for an AST node.
func (c *compiler) scopeOf(n any) *scope { return c.scopes[n] }

// addPrivateRef records a reference to a private name (AllPrivateIdentifiersValid).
func (rs *resolver) addPrivateRef(name string, sc *scope, pos int) {
	rs.private = append(rs.private, privateRef{ref{"#" + name, sc}, pos, slices.Clone(rs.heritage)})
}

func (rs *resolver) addRef(name string, sc *scope) {
	if len(rs.refs) == 0 || rs.nrefs == len(refChunk{}) {
		rs.refs, rs.nrefs = append(rs.refs, refChunks.Get().(*refChunk)), 0
	}
	rs.refs[len(rs.refs)-1][rs.nrefs] = ref{name, sc}
	rs.nrefs++
}

// An argRead is where arguments.length or arguments[i] is read.
type argRead struct {
	n  *parser.MemberExpr
	sc *scope
}

// isArgRead reports whether n is arguments.length or arguments[i].
func isArgRead(n *parser.MemberExpr) bool {
	id, ok := n.Obj.(*parser.Identifier)
	return ok && id.Name == "arguments" && (n.Computed || n.Name == "length" && !n.Private) && !n.Optional
}

// forwardsArgs recognizes a wrapper that forwards its own arguments. Only
// a final statement can use this shortcut: a replacement apply must see a
// single arguments object, even if called in a loop. With no parameters,
// none of its elements can be changed through an alias.
func (s *scope) forwardsArgs(n *parser.CallExpr) bool {
	m, ok := n.Callee.(*parser.MemberExpr)
	if !ok || m.Name != "apply" || m.Computed || m.Private || m.Optional || n.Optional || len(n.Args) != 2 {
		return false
	}
	id, ok := n.Args[1].(*parser.Identifier)
	if !ok || id.Name != "arguments" || hasSpread(n.Args) {
		return false
	}
	f := s.fn.f
	if s != s.fn.scope || f == nil || len(f.Params) != 0 || f.IsGenerator || f.IsAsync || len(f.Body) == 0 {
		return false
	}
	v := s.get("arguments")
	if v == nil || v.kind != vkArguments {
		return false
	}
	switch last := f.Body[len(f.Body)-1].(type) {
	case *parser.ReturnStmt:
		return last.X == n
	case *parser.ExprStmt:
		return last.X == n
	}
	return false
}

// walkRef is walkExpr for a member that isn't, or not only, read.
func (rs *resolver) walkRef(e parser.Expr, sc *scope) {
	if n, ok := e.(*parser.MemberExpr); ok && isArgRead(n) {
		rs.walkExpr(n.Obj, sc)
		if n.Computed {
			rs.walkExpr(n.Prop, sc)
		}
		return
	}
	rs.walkExpr(e, sc)
}

// resolveArgReads finds the reads of arguments.length and arguments[i] that
// need no arguments object: in functions where nothing else could refer to
// it.
func (rs *resolver) resolveArgReads() {
	own := rs.argReads[:0]
	for _, r := range rs.argReads {
		s := r.sc
		for s != nil && s.withVar == nil && s.varObj == nil && s.get("arguments") == nil {
			s = s.parent
		}
		if s != nil && s.withVar == nil && s.varObj == nil && s.fn == r.sc.fn && s.get("arguments").kind == vkArguments &&
			s.fn.forward == nil && !s.fn.f.IsAsync && !s.fn.f.IsGenerator { // (whose frames move)
			own = append(own, r)
		} else {
			rs.resolveRef("arguments", r.sc)
		}
	}
	for _, r := range own {
		s := r.sc
		for s.get("arguments") == nil {
			s = s.parent
		}
		if s.get("arguments").used {
			continue
		}
		if r.n.Computed && s.fn.mapsArguments() && !s.paramsInRegisters() {
			rs.resolveRef("arguments", r.sc)
			continue
		}
		if rs.c.argReads == nil {
			rs.c.argReads = map[*parser.MemberExpr]bool{}
		}
		rs.c.argReads[r.n] = true
	}
	rs.argReads = nil
}

// collectVarNames walks statements (not entering functions) and reports
// var-declared names. annexB is called for the function declarations in
// blocks that Annex B.3.2 hoists: those for which replacing the declaration
// with `var F` would not produce an early error (no enclosing lexical
// declaration of F, including the top level of stmts).
func collectVarNames(stmts []parser.Stmt, fn func(id *parser.Identifier), annexB func(fd *parser.FuncDecl)) {
	w := varWalker{fn: fn, annexB: annexB}
	if annexB != nil {
		w.varFrames = &varFrames{top: stmts}
		w.push(varFrame{})
	}
	for _, s := range stmts {
		w.walk(s, true)
	}
}

type varWalker struct {
	fn     func(id *parser.Identifier)
	annexB func(fd *parser.FuncDecl)
	*varFrames
}

// Keep the stack separate from the callbacks so extending it doesn't
// make the callbacks and their captures escape.
type varFrames struct {
	top   []parser.Stmt
	depth int
	local [4]varFrame
	extra []varFrame
}

// A varFrame has the lexical names of a block, or of what else has some: a
// loop's head, a catch parameter. They are collected when they are needed, for
// a function declared in a block, which is rare.
type varFrame struct {
	node       parser.Node
	lex, funcs map[string]bool // funcs are those of a block
	collected  bool
}

// Most functions have only a few enclosing blocks. Keep those on
// the stack and grow a separate slice for unusually deep nesting.
func (w *varFrames) push(f varFrame) {
	if w == nil {
		return
	}
	if w.depth < len(w.local) {
		w.local[w.depth] = f
	} else {
		w.extra = append(w.extra, f)
	}
	w.depth++
}

func (w *varFrames) pop() {
	if w == nil {
		return
	}
	w.depth--
	if w.depth >= len(w.local) {
		w.extra = w.extra[:len(w.extra)-1]
	}
}

func (w *varFrames) frame(i int) *varFrame {
	if i < len(w.local) {
		return &w.local[i]
	}
	return &w.extra[i-len(w.local)]
}

func (f *varFrame) collect(top []parser.Stmt) {
	f.collected = true
	f.lex, f.funcs = map[string]bool{}, map[string]bool{}
	switch n := f.node.(type) {
	case *parser.VarDecl: // of a loop
		f.addLex(n)
	case *parser.BlockStmt:
		for _, s := range n.Body {
			f.addLex(s)
		}
	case *parser.SwitchStmt:
		for _, cs := range n.Cases {
			for _, s := range cs.Body {
				f.addLex(s)
			}
		}
	case *parser.TryStmt:
		f.addPattern(n.Param)
	default:
		for _, s := range top {
			f.addLex(s)
		}
		clear(f.funcs) // (functions are var-scoped there)
	}
}

func (f *varFrame) addPattern(e parser.Expr) {
	parser.WalkPatternNames(e, func(id *parser.Identifier) { f.lex[id.Name] = true })
}

// unlabelledStatement follows a chain of labels to its declaration or statement.
func unlabelledStatement(s parser.Stmt) parser.Stmt {
	for {
		ls, ok := s.(*parser.LabeledStmt)
		if !ok {
			return s
		}
		s = ls.Body
	}
}

func (f *varFrame) addLex(s parser.Stmt) {
	s = unlabelledStatement(s)
	if ex, ok := s.(*parser.ExportDecl); ok {
		if _, ok := ex.Decl.(*parser.FuncDecl); ok {
			return
		}
		s = ex.Decl
	}
	switch n := s.(type) {
	case *parser.VarDecl:
		if n.Kind != parser.DeclVar {
			for _, d := range n.List {
				f.addPattern(d.Target)
			}
		}
	case *parser.ClassDecl:
		if n.C.Name != nil {
			f.lex[n.C.Name.Name] = true
		}
	case *parser.FuncDecl:
		f.funcs[n.F.Name.Name] = true
	}
}

// conflicts reports whether name is declared around the block that declares a
// function of that name, or lexically in it.
func (w *varFrames) conflicts(name string) bool {
	for i := range w.depth {
		f := w.frame(i)
		if !f.collected {
			f.collect(w.top)
		}
		if f.lex[name] || i < w.depth-1 && f.funcs[name] {
			return true
		}
	}
	return false
}

// loop walks a for statement.
func (w *varWalker) loop(init parser.Node, body parser.Stmt) {
	if d, ok := init.(*parser.VarDecl); ok {
		if d.Kind != parser.DeclVar {
			w.push(varFrame{node: d})
			w.walk(body, false)
			w.pop()
			return
		}
		w.declared(d)
	}
	w.walk(body, false)
}

func (w *varWalker) declared(d *parser.VarDecl) {
	if d.Kind == parser.DeclVar {
		for _, dc := range d.List {
			parser.WalkPatternNames(dc.Target, w.fn)
		}
	}
}

func (w *varWalker) walk(s parser.Stmt, top bool) {
	switch n := s.(type) {
	case *parser.VarDecl:
		w.declared(n)
	case *parser.IfStmt:
		w.walk(n.Cons, false)
		if n.Alt != nil {
			w.walk(n.Alt, false)
		}
	case *parser.ForStmt:
		w.loop(n.Init, n.Body)
	case *parser.ForInStmt:
		w.loop(n.Left, n.Body)
	case *parser.ForOfStmt:
		w.loop(n.Left, n.Body)
	case *parser.WhileStmt:
		w.walk(n.Body, false)
	case *parser.DoWhileStmt:
		w.walk(n.Body, false)
	case *parser.BlockStmt:
		w.push(varFrame{node: n})
		for _, st := range n.Body {
			w.walk(st, false)
		}
		w.pop()
	case *parser.TryStmt:
		w.walk(n.Block, false)
		if n.Handler != nil {
			// B.3.4 exempts only a simple catch parameter
			_, simple := n.Param.(*parser.Identifier)
			if !simple {
				w.push(varFrame{node: n})
			}
			w.walk(n.Handler, false)
			if !simple {
				w.pop()
			}
		}
		if n.Finalizer != nil {
			w.walk(n.Finalizer, false)
		}
	case *parser.SwitchStmt:
		w.push(varFrame{node: n})
		for _, cs := range n.Cases {
			for _, st := range cs.Body {
				w.walk(st, false)
			}
		}
		w.pop()
	case *parser.LabeledStmt:
		w.walk(n.Body, top)
	case *parser.WithStmt:
		w.walk(n.Body, false)
	case *parser.FuncDecl:
		if !top && w.annexB != nil && !w.conflicts(n.F.Name.Name) {
			w.annexB(n)
		}
	case *parser.ExportDecl:
		w.walk(n.Decl, top)
	}
}

// declareLexical declares the lexically scoped declarations of a statement
// list in sc. topLevel indicates a function/program body (where function
// declarations are var-scoped).
func (rs *resolver) declareLexical(stmts []parser.Stmt, sc *scope, topLevel bool) {
	for _, s := range stmts {
		rs.declareLexicalStmt(s, sc, topLevel)
	}
}

func (rs *resolver) declareLexicalStmt(s parser.Stmt, sc *scope, topLevel bool) {
	switch n := s.(type) {
	case *parser.VarDecl:
		var kind varKind
		switch n.Kind {
		case parser.DeclVar:
			return
		case parser.DeclLet:
			kind = vkLet
		case parser.DeclConst:
			kind = vkConst
		default:
			kind = vkUsing
			sc.hasUsing = true
			if n.Kind == parser.DeclAwaitUsing {
				sc.awaitUsing = true
			}
		}
		for _, d := range n.List {
			parser.WalkPatternNames(d.Target, func(id *parser.Identifier) {
				if old := sc.get(id.Name); old != nil && old.kind != vkHidden {
					rs.c.syntaxErrorAt(id.Pos(), "Identifier '"+id.Name+"' has already been declared")
				}
				sc.declare(id.Name, kind)
			})
		}
	case *parser.ClassDecl:
		if n.C.Name != nil {
			if old := sc.get(n.C.Name.Name); old != nil && old.kind != vkHidden {
				rs.c.syntaxErrorAt(n.Pos(), "Identifier '"+n.C.Name.Name+"' has already been declared")
			}
			sc.declare(n.C.Name.Name, vkClass)
		}
	case *parser.FuncDecl:
		if !topLevel {
			// Annex B permits a duplicate only when both declarations are
			// ordinary functions in a non-strict block.
			plain := !n.F.IsAsync && !n.F.IsGenerator
			if old := sc.find(n.F.Name.Name); old != nil && (sc.fn.strict || !plain || !old.plainBlockFunc) {
				rs.c.syntaxErrorAt(n.Pos(), "Identifier '"+n.F.Name.Name+"' has already been declared")
			}
			v := sc.declare(n.F.Name.Name, vkFunc)
			v.plainBlockFunc = plain
			sc.funcDecls = append(sc.funcDecls, n)
		}
	case *parser.LabeledStmt:
		rs.declareLexicalStmt(n.Body, sc, topLevel)
	case *parser.ExportDecl:
		rs.declareLexicalStmt(n.Decl, sc, topLevel)
	case *parser.ExportDefault:
		if n.Decl != nil {
			rs.declareLexicalStmt(n.Decl, sc, topLevel)
		}
	}
}

// ---------------------------------------------------------------------------
// walking

func (rs *resolver) walkStmts(stmts []parser.Stmt, sc *scope) {
	for _, s := range stmts {
		rs.walkStmt(s, sc)
	}
}

func (rs *resolver) blockScope(node any, stmts []parser.Stmt, parent *scope) *scope {
	needs := false
	for _, s := range stmts {
		switch n := s.(type) {
		case *parser.VarDecl:
			if n.Kind != parser.DeclVar {
				needs = true
			}
		case *parser.ClassDecl, *parser.FuncDecl:
			needs = true
		case *parser.LabeledStmt:
			if _, ok := unlabelledStatement(n.Body).(*parser.FuncDecl); ok {
				needs = true
			}
		}
	}
	if !needs {
		return parent
	}
	sc := newScope(scBlock, parent, parent.fn)
	rs.setScope(node, sc)
	rs.declareLexical(stmts, sc, false)
	rs.checkVarConflicts(stmts, sc)
	return sc
}

// checkVarConflicts reports var declarations in stmts (a statement list or
// a single Stmt) of names lexically declared in sc: LexicallyDeclaredNames
// and VarDeclaredNames must not overlap.
func (rs *resolver) checkVarConflicts(stmts any, sc *scope) {
	var list []parser.Stmt
	switch s := stmts.(type) {
	case []parser.Stmt:
		list = s
	case parser.Stmt:
		list = []parser.Stmt{s}
	}
	collectVarNames(list, func(id *parser.Identifier) {
		if sc.get(id.Name) != nil {
			rs.c.syntaxErrorAt(id.Pos(), "Identifier '"+id.Name+"' has already been declared")
		}
	}, nil)
}

func (rs *resolver) walkStmt(s parser.Stmt, sc *scope) {
	switch n := s.(type) {
	case *parser.VarDecl:
		for _, d := range n.List {
			rs.walkPattern(d.Target, sc)
			if d.Init != nil {
				rs.walkExpr(d.Init, sc)
			}
		}
	case *parser.FuncDecl:
		rs.walkFunc(n.F, sc)
	case *parser.ClassDecl:
		rs.walkClass(n.C, sc)
		if n.C.Name != nil {
			rs.addRef(n.C.Name.Name, sc)
		}
	case *parser.ExprStmt:
		rs.walkExpr(n.X, sc)
	case *parser.BlockStmt:
		inner := rs.blockScope(n, n.Body, sc)
		rs.walkStmts(n.Body, inner)
	case *parser.IfStmt:
		rs.walkExpr(n.Test, sc)
		rs.walkStmt(n.Cons, sc)
		if n.Alt != nil {
			rs.walkStmt(n.Alt, sc)
		}
	case *parser.ForStmt:
		inner := sc
		if d, ok := n.Init.(*parser.VarDecl); ok && d.Kind != parser.DeclVar {
			inner = newScope(scBlock, sc, sc.fn)
			rs.setScope(n, inner)
			rs.declareLexicalStmt(d, inner, false)
			rs.checkVarConflicts(n.Body, inner)
		}
		switch init := n.Init.(type) {
		case *parser.VarDecl:
			rs.walkStmt(init, inner)
		case parser.Expr:
			rs.walkExpr(init, inner)
		}
		if n.Test != nil {
			rs.walkExpr(n.Test, inner)
		}
		if n.Update != nil {
			rs.walkExpr(n.Update, inner)
		}
		rs.walkStmt(n.Body, inner)
	case *parser.ForInStmt:
		rs.walkForInOf(n, n.Left, n.Right, n.Body, sc)
	case *parser.ForOfStmt:
		rs.walkForInOf(n, n.Left, n.Right, n.Body, sc)
	case *parser.WhileStmt:
		rs.walkExpr(n.Test, sc)
		rs.walkStmt(n.Body, sc)
	case *parser.DoWhileStmt:
		rs.walkStmt(n.Body, sc)
		rs.walkExpr(n.Test, sc)
	case *parser.ReturnStmt:
		if n.X != nil {
			rs.walkExpr(n.X, sc)
		}
		if sc.fn.isDerivedCtor() {
			rs.addRef("this", sc)
		}
	case *parser.ThrowStmt:
		rs.walkExpr(n.X, sc)
	case *parser.TryStmt:
		rs.walkStmt(n.Block, sc)
		if n.Handler != nil {
			csc := sc
			if n.Param != nil {
				csc = newScope(scCatch, sc, sc.fn)
				rs.setScope(n, csc)
				// Only a simple catch parameter may share its name with a
				// var declaration. Pattern bindings also need TDZ checks.
				if id, simple := n.Param.(*parser.Identifier); simple {
					csc.declare(id.Name, vkCatch)
				} else {
					parser.WalkPatternNames(n.Param, func(id *parser.Identifier) {
						if csc.find(id.Name) != nil {
							rs.c.syntaxErrorAt(id.Pos(), "Identifier '"+id.Name+"' has already been declared")
						}
						csc.declare(id.Name, vkLet)
					})
					rs.checkVarConflicts(n.Handler.Body, csc)
				}
				rs.walkPattern(n.Param, csc)
			}
			inner := rs.blockScope(n.Handler, n.Handler.Body, csc)
			if n.Param != nil && inner != csc {
				for _, v := range csc.order {
					if inner.find(v.name) != nil {
						rs.c.syntaxErrorAt(n.Handler.Pos(), "Identifier '"+v.name+"' has already been declared")
					}
				}
			}
			rs.walkStmts(n.Handler.Body, inner)
		}
		if n.Finalizer != nil {
			rs.walkStmt(n.Finalizer, sc)
		}
	case *parser.SwitchStmt:
		rs.walkExpr(n.Disc, sc)
		var all []parser.Stmt
		for _, cs := range n.Cases {
			all = append(all, cs.Body...)
		}
		inner := rs.blockScope(n, all, sc)
		if inner != sc {
			inner.isSwitch = true
		}
		for _, cs := range n.Cases {
			if cs.Test != nil {
				rs.walkExpr(cs.Test, inner)
			}
			rs.walkStmts(cs.Body, inner)
		}
	case *parser.LabeledStmt:
		rs.walkStmt(n.Body, sc)
	case *parser.WithStmt:
		rs.walkExpr(n.Obj, sc)
		wsc := newScope(scWith, sc, sc.fn)
		wsc.withVar = wsc.newVariable("<with>", vkHidden)
		rs.setScope(n, wsc)
		rs.walkStmt(n.Body, wsc)
	case *parser.ImportDecl:
	case *parser.ExportNamed:
		if !n.HasSrc {
			for _, sp := range n.Specs {
				rs.addRef(sp.Local, sc)
			}
		}
	case *parser.ExportAll:
	case *parser.ExportDefault:
		if n.Decl != nil {
			rs.walkStmt(n.Decl, sc)
		} else {
			rs.walkExpr(n.X, sc)
		}
	case *parser.ExportDecl:
		rs.walkStmt(n.Decl, sc)
	case *parser.EmptyStmt, *parser.BreakStmt, *parser.ContinueStmt, *parser.DebuggerStmt:
	}
}

func (rs *resolver) walkForInOf(node parser.Stmt, left parser.Node, right parser.Expr, body parser.Stmt, sc *scope) {
	inner := sc
	if d, ok := left.(*parser.VarDecl); ok && d.Kind != parser.DeclVar {
		inner = newScope(scBlock, sc, sc.fn)
		rs.setScope(node, inner)
		rs.declareLexicalStmt(d, inner, false)
		rs.checkVarConflicts(body, inner)
		// TDZ scope for the right-hand side
		rs.walkExpr(right, inner)
	} else {
		rs.walkExpr(right, sc)
	}
	switch l := left.(type) {
	case *parser.VarDecl:
		for _, dc := range l.List {
			rs.walkPattern(dc.Target, inner)
			if dc.Init != nil {
				rs.walkExpr(dc.Init, inner)
			}
		}
	case parser.Expr:
		rs.walkPattern(l, inner)
	}
	rs.walkStmt(body, inner)
}

func (rs *resolver) walkPattern(e parser.Expr, sc *scope) {
	switch n := e.(type) {
	case *parser.Identifier:
		rs.addRef(n.Name, sc)
	case *parser.AssignPattern:
		rs.walkPattern(n.Target, sc)
		rs.walkExpr(n.Default, sc)
	case *parser.RestElement:
		rs.walkPattern(n.Target, sc)
	case *parser.ArrayPattern:
		for _, el := range n.Elems {
			if el != nil {
				rs.walkPattern(el, sc)
			}
		}
		if n.Rest != nil {
			rs.walkPattern(n.Rest, sc)
		}
	case *parser.ObjectPattern:
		for _, p := range n.Props {
			if p.Computed {
				rs.walkExpr(p.KeyExpr, sc)
			}
			rs.walkPattern(p.Value, sc)
		}
		if n.Rest != nil {
			rs.walkPattern(n.Rest, sc)
		}
	default:
		rs.walkRef(e, sc)
	}
}

func (rs *resolver) walkExprs(list []parser.Expr, sc *scope) {
	for _, e := range list {
		if e != nil {
			rs.walkExpr(e, sc)
		}
	}
}

func (rs *resolver) walkExpr(e parser.Expr, sc *scope) {
	switch n := e.(type) {
	case nil:
	case *parser.Identifier:
		rs.addRef(n.Name, sc)
	case *parser.ThisExpr:
		rs.addRef("this", sc)
	case *parser.NewTargetExpr:
		rs.addRef("new.target", sc)
	case *parser.SuperExpr:
		rs.addRef("<home>", sc)
		rs.addRef("this", sc)
	case *parser.TemplateLit:
		rs.walkExprs(n.Exprs, sc)
	case *parser.TaggedTemplate:
		rs.templates = true
		rs.walkRef(n.Tag, sc)
		rs.walkExprs(n.Quasi.Exprs, sc)
	case *parser.ArrayLit:
		rs.walkExprs(n.Elems, sc)
	case *parser.ObjectLit:
		if n.CoverInit {
			for _, p := range n.Props {
				if p.CoverInit != nil {
					rs.c.syntaxErrorAt(p.Pos(), "Invalid shorthand property initializer")
				}
			}
		}
		if n.DupProto > 0 {
			rs.c.syntaxErrorAt(n.DupProto-1, "Duplicate __proto__ fields are not allowed in object literals")
		}
		for _, p := range n.Props {
			if p.Computed {
				rs.walkExpr(p.KeyExpr, sc)
			}
			rs.walkExpr(p.Value, sc)
		}
	case *parser.FuncLit:
		rs.walkFunc(n.F, sc)
	case *parser.ClassLit:
		rs.walkClass(n.C, sc)
	case *parser.UnaryExpr:
		if n.Op == parser.Delete {
			rs.walkRef(n.X, sc)
		} else {
			rs.walkExpr(n.X, sc)
		}
	case *parser.UpdateExpr:
		rs.walkRef(n.X, sc)
	case *parser.BinaryExpr:
		if pi, ok := n.L.(*parser.PrivateIdent); ok {
			rs.addPrivateRef(pi.Name, sc, pi.Pos())
		} else {
			rs.walkExpr(n.L, sc)
		}
		rs.walkExpr(n.R, sc)
	case *parser.AssignExpr:
		rs.walkPattern(n.Target, sc)
		rs.walkExpr(n.Value, sc)
	case *parser.CondExpr:
		rs.walkExpr(n.Test, sc)
		rs.walkExpr(n.Cons, sc)
		rs.walkExpr(n.Alt, sc)
	case *parser.CallExpr:
		if _, ok := n.Callee.(*parser.SuperExpr); ok {
			rs.addRef("this", sc)
			rs.addRef("new.target", sc)
			rs.addRef("<func>", sc)
		} else {
			rs.walkRef(n.Callee, sc)
		}
		if sc.forwardsArgs(n) {
			sc.fn.forward = n // any other reference or direct eval cancels this
			rs.walkExpr(n.Args[0], sc)
			return
		}
		rs.walkExprs(n.Args, sc)
		if id, ok := n.Callee.(*parser.Identifier); ok && id.Name == "eval" && !n.Optional {
			rs.evalSites = append(rs.evalSites, evalSite{sc, sc.fn})
			sc.fn.hasEval = true
		}
	case *parser.NewExpr:
		rs.walkExpr(n.Callee, sc)
		rs.walkExprs(n.Args, sc)
	case *parser.MemberExpr:
		if isArgRead(n) {
			rs.argReads = append(rs.argReads, argRead{n, sc})
			if n.Computed {
				rs.walkExpr(n.Prop, sc)
			}
			return
		}
		rs.walkExpr(n.Obj, sc)
		if n.Computed {
			rs.walkExpr(n.Prop, sc)
		}
		if n.Private {
			rs.addPrivateRef(n.Name, sc, rs.c.dotBefore(n.At)) // where V8 reports it
		}
	case *parser.OptionalChain:
		rs.walkExpr(n.X, sc)
	case *parser.SeqExpr:
		rs.walkExprs(n.List, sc)
	case *parser.SpreadElement:
		rs.walkExpr(n.X, sc)
	case *parser.YieldExpr:
		rs.walkExpr(n.X, sc)
	case *parser.AwaitExpr:
		rs.walkExpr(n.X, sc)
	case *parser.ImportCall:
		rs.walkExpr(n.X, sc)
		rs.walkExpr(n.Options, sc)
	case *parser.ObjectPattern, *parser.ArrayPattern, *parser.AssignPattern, *parser.RestElement:
		rs.walkPattern(e, sc)
	}
}

// walkFunc analyzes a nested function.
func (rs *resolver) walkFunc(f *parser.Func, outer *scope) *funcState {
	if f.Dropped != nil {
		return rs.walkDropped(f, outer)
	}
	fs := rs.c.newFuncState(f, outer.fn)
	rs.setState(f, fs)
	sc := newScope(scFunc, outer, fs)
	fs.scope = sc
	rs.setScope(f, sc)
	// What the body declares is in the scope of the parameters, unless these
	// have expressions, which must not see it (FunctionDeclarationInstantiation,
	// steps 27 and 28).
	body := sc
	if f.ExprBody == nil && !f.SimpleParams && slices.ContainsFunc(f.Params, hasExpression) {
		body = newScope(scBlock, sc, fs)
		fs.body = body
	}
	isArrow := f.Kind == parser.FuncArrow
	if !isArrow {
		sc.implicit = true
	}
	// parameters
	for i, p := range f.Params {
		_ = i
		parser.WalkPatternNames(p, func(id *parser.Identifier) {
			v := sc.declare(id.Name, vkParam)
			v.kind = vkParam
		})
	}
	// arguments object: not needed when the body declares, in the same scope,
	// a function, let or const named arguments
	// (FunctionDeclarationInstantiation, step 18; a class cannot be named
	// arguments)
	if !isArrow && f.Kind != parser.FuncClassFieldInit && f.Kind != parser.FuncStaticBlock {
		if sc.get("arguments") == nil {
			shadowed := false
			for _, st := range f.Body {
				if body != sc {
					break
				}
				switch n := st.(type) {
				case *parser.FuncDecl:
					shadowed = shadowed || n.F.Name.Name == "arguments"
				case *parser.VarDecl:
					if n.Kind != parser.DeclVar {
						for _, d := range n.List {
							parser.WalkPatternNames(d.Target, func(id *parser.Identifier) {
								shadowed = shadowed || id.Name == "arguments"
							})
						}
					}
				}
			}
			if !shadowed {
				sc.args = true
			}
		}
	}
	rs.c.checkRedeclarations(f.Body)
	// var declarations
	declareVar := func(name string) {
		if body.get(name) != nil {
			return
		}
		v := body.declare(name, vkVar)
		if o := sc.get(name); o != nil && o != v {
			v.outer = o
			rs.addRef(name, sc)
		}
	}
	var annexB func(*parser.FuncDecl)
	if !fs.strict {
		annexB = func(fd *parser.FuncDecl) {
			if fd.F.IsAsync || fd.F.IsGenerator {
				return
			}
			if v := sc.get(fd.F.Name.Name); v != nil && v.kind == vkParam {
				return // B.3.2.1: F is not a parameter name
			}
			declareVar(fd.F.Name.Name)
			rs.c.annexB[fd] = -1
		}
	}
	collectVarNames(f.Body, func(id *parser.Identifier) { declareVar(id.Name) }, annexB)
	// top-level function declarations
	for _, st := range f.Body {
		st2 := unlabelledStatement(st)
		if fd, ok := st2.(*parser.FuncDecl); ok {
			v := body.declare(fd.F.Name.Name, vkFunc)
			// (a simple parameter stays one: arguments[i] is the function)
			if v.kind == vkArguments || v.kind == vkParam && !f.SimpleParams {
				v.kind = vkFunc
			}
			body.funcDecls = append(body.funcDecls, fd)
		}
	}
	// lexical declarations of the body
	declared := func(name string) bool {
		if v := sc.get(name); v != nil && v.kind != vkHidden && v.kind != vkArguments {
			return true
		}
		return body != sc && body.get(name) != nil
	}
	for _, st := range f.Body {
		switch n := st.(type) {
		case *parser.VarDecl:
			if n.Kind != parser.DeclVar {
				for _, d := range n.List {
					parser.WalkPatternNames(d.Target, func(id *parser.Identifier) {
						if declared(id.Name) {
							rs.c.syntaxErrorAt(id.Pos(), "Identifier '"+id.Name+"' has already been declared")
						}
					})
				}
			}
		case *parser.ClassDecl:
			if n.C.Name != nil {
				if declared(n.C.Name.Name) {
					rs.c.syntaxErrorAt(n.Pos(), "Identifier '"+n.C.Name.Name+"' has already been declared")
				}
			}
		}
		rs.declareLexicalStmt(st, body, true)
	}
	// named function expression binding
	if f.Name != nil && !f.IsDecl && !f.IsDynamic && f.Kind != parser.FuncArrow {
		if f.Name.Name == rs.c.src.handler && !rs.c.handler {
			rs.c.handler = true
		} else if sc.get(f.Name.Name) == nil {
			v := sc.declare(f.Name.Name, vkFuncName)
			v.isConst = true
		}
	}
	// walk params & body
	for _, p := range f.Params {
		rs.walkPattern(p, sc)
	}
	// (evals in the parameters and in the body declare their variables in
	// different places)
	evalObject := func(s *scope) {
		if fs.hasEval && !fs.strict && s.varObj == nil {
			s.varObj = s.newVariable("<varobj>", vkHidden)
		}
	}
	evalObject(sc)
	fs.hasEval = false
	switch f.Kind {
	case parser.FuncClassConstructor:
		rs.addRef("this", sc)
		rs.addRef("<func>", sc)
	case parser.FuncDerivedConstructor:
		rs.addRef("this", sc)
		if f.Class != nil && f.Class.Constructor == nil {
			rs.addRef("<func>", sc)
			rs.addRef("new.target", sc)
		}
	case parser.FuncClassFieldInit:
		rs.addRef("this", sc)
		rs.addRef("<home>", sc)
	}
	if f.ExprBody != nil {
		rs.walkExpr(f.ExprBody, sc)
	} else {
		rs.walkStmts(f.Body, body)
	}
	evalObject(body)
	return fs
}

// hasExpression reports whether a parameter has an initializer or a computed
// key (ContainsExpression).
func hasExpression(p parser.Expr) bool {
	switch n := p.(type) {
	case *parser.AssignPattern:
		return true
	case *parser.RestElement:
		return hasExpression(n.Target)
	case *parser.ArrayPattern:
		return slices.ContainsFunc(n.Elems, hasExpression) || hasExpression(n.Rest)
	case *parser.ObjectPattern:
		for _, p := range n.Props {
			if p.Computed || hasExpression(p.Value) {
				return true
			}
		}
	}
	return false
}

// walkClass analyzes a class definition.
func (rs *resolver) walkClass(cd *parser.ClassDef, outer *scope) {
	if cd.Super != nil {
		// the heritage is evaluated in the class scope (name in TDZ)
	}
	csc := newScope(scClass, outer, outer.fn)
	rs.setScope(cd, csc)
	if cd.Name != nil {
		csc.declare(cd.Name.Name, vkClassName)
	}
	fieldKey := 0
	for _, m := range cd.Members {
		if m.Private {
			// read by the synthetic field initializer functions too
			v := csc.declare("#"+m.Key, vkHidden)
			v.used = true
			v.captured = true
		}
		if m.Computed && (m.Kind == parser.ClassField || m.Kind == parser.ClassAccessor) {
			v := csc.declare(fieldKeyName(fieldKey), vkHidden)
			v.used = true
			v.captured = true
			fieldKey++
		}
	}
	if cd.Super != nil {
		// the heritage sees the outer private environment
		rs.heritage = append(rs.heritage, csc)
		rs.walkExpr(cd.Super, csc)
		rs.heritage = rs.heritage[:len(rs.heritage)-1]
	}
	// constructor
	ctor := cd.Constructor
	if ctor == nil {
		ctor = rs.c.defaultConstructor(cd)
	}
	rs.walkFunc(ctor, csc)
	for _, m := range cd.Members {
		if m.Computed {
			rs.walkExpr(m.KeyExpr, csc)
		}
		switch m.Kind {
		case parser.ClassMethod, parser.ClassGetter, parser.ClassSetter:
			rs.walkFunc(m.Func, csc)
		case parser.ClassStaticBlock:
		}
	}
	// synthetic initializer functions
	inst, stat := rs.c.classInitFuncs(cd)
	if inst != nil {
		isc := rs.walkFunc(inst, csc).scope
		for _, m := range cd.Members {
			if !m.Static && (m.Kind == parser.ClassField || m.Kind == parser.ClassAccessor) && m.Value != nil {
				rs.walkExpr(m.Value, isc)
			}
		}
		rs.addRef("this", isc)
	}
	if stat != nil {
		ssc := rs.walkFunc(stat, csc).scope
		for _, m := range cd.Members {
			if m.Static {
				switch m.Kind {
				case parser.ClassField, parser.ClassAccessor:
					if m.Value != nil {
						rs.walkExpr(m.Value, ssc)
					}
				case parser.ClassStaticBlock:
					rs.walkFunc(m.Func, ssc)
				}
			}
		}
		rs.addRef("this", ssc)
	}
}

// resolve resolves all recorded references, marking captured variables.
func (rs *resolver) resolve() {
	for _, r := range rs.private {
		if !rs.privateVisible(r) {
			if rs.free != nil {
				rs.free.private = append(rs.free.private, privateRef{ref: ref{name: r.name}, pos: r.pos})
				continue
			}
			rs.c.syntaxErrorAt(r.pos, "Private field '"+r.name+"' must be declared in an enclosing class")
		}
		rs.resolveRef(r.name, r.sc)
	}
	for i, chunk := range rs.refs {
		n := len(chunk)
		if i == len(rs.refs)-1 {
			n = rs.nrefs
		}
		for _, r := range chunk[:n] {
			rs.resolveRef(r.name, r.sc)
		}
		clear(chunk[:n])
		refChunks.Put(chunk)
	}
	clear(rs.refs)
	rs.refs, rs.nrefs = rs.refs[:0], 0
	for _, es := range rs.evalSites {
		for s := es.sc; s != nil; s = s.parent {
			s.declareAll()
			for _, v := range s.order {
				v.used = true
				v.captured = true
			}
			if s.withVar != nil {
				s.withVar.used = true
				s.withVar.captured = true
			}
			if s.varObj != nil {
				s.varObj.used = true
				s.varObj.captured = true
			}
		}
	}
	rs.resolveArgReads()
}

// privateVisible reports whether a private name reference resolves to a
// class's private name (or may, inside direct eval code).
func (rs *resolver) privateVisible(r privateRef) bool {
	for s := r.sc; s != nil; s = s.parent {
		if s.kind == scEvalOuter {
			if s.get(r.name) != nil {
				return true
			}
			continue
		}
		if s.kind == scClass && slices.Contains(r.skip, s) {
			continue
		}
		if s.get(r.name) != nil {
			return true
		}
	}
	return false
}

func (rs *resolver) resolveRef(name string, sc *scope) *variable {
	fn := sc.fn
	for s := sc; s != nil; s = s.parent {
		if s.withVar != nil {
			s.withVar.used = true
			if s.fn != fn {
				s.withVar.captured = true
			}
		}
		if s.varObj != nil {
			s.varObj.used = true
			if s.fn != fn {
				s.varObj.captured = true
			}
		}
		if v := s.get(name); v != nil {
			v.used = true
			if v.sc.fn != fn {
				v.captured = true
			}
			return v
		}
	}
	if rs.free != nil {
		rs.addFree(name)
	}
	return nil
}
