package js

import (
	"github.com/adrianliechti/scout/js/parser"
)

// evalContext carries the caller's scope into a direct eval compilation.
type evalContext struct {
	scope  *evalScope
	cells  []*Cell
	direct bool
}

// capFor returns how fs reaches the cell of variable v.
func (fs *funcState) capFor(v *variable) capture {
	if v.sc.fn == fs {
		if v.cloIdx >= 0 {
			return capture{fromCell: false, idx: int32(v.cloIdx)}
		}
		if !v.allocated {
			fs.allocVar(v)
		}
		return capture{fromCell: true, idx: int32(v.idx)}
	}
	return capture{fromCell: false, idx: int32(fs.captureIndex(v))}
}

// makeEvalScope snapshots the scope chain at a direct eval call site.
func (fs *funcState) makeEvalScope(sc *scope) int32 {
	es := &evalScope{strict: fs.strict, funcScopeDepth: -1, inParams: fs.inParams}
	if fs.isEval && fs.c.evalOuter != nil {
		es.inParams = fs.c.evalOuter.inParams
	}
	// parse context from the nearest non-arrow function
	for f := fs; f != nil && !f.dummy; f = f.parent {
		if f.isArrow {
			continue
		}
		if f.program {
			if f.isEval && f.c.evalOuter != nil {
				es.allowNewTarget = f.c.evalOuter.allowNewTarget
				es.allowSuperProp = f.c.evalOuter.allowSuperProp
				es.allowSuperCall = f.c.evalOuter.allowSuperCall
				es.inClassField = f.c.evalOuter.inClassField
			}
			break
		}
		es.allowNewTarget = true
		switch f.kind {
		case parser.FuncMethod, parser.FuncGetter, parser.FuncSetter, parser.FuncClassConstructor:
			es.allowSuperProp = true
		case parser.FuncDerivedConstructor:
			es.allowSuperProp = true
			es.allowSuperCall = true
		case parser.FuncClassFieldInit, parser.FuncStaticBlock:
			es.allowSuperProp = true
			es.inClassField = true
		}
		break
	}
	depth := 0
	for s := sc; s != nil; s = s.parent {
		if s.withVar != nil && (s.withVar.allocated || s.withVar.cloIdx >= 0) {
			es.vars = append(es.vars, evalVar{withObj: true, cap: fs.capFor(s.withVar), scopeDepth: depth})
		}
		isVarScope := (s.kind == scFunc || s == s.fn.body) && !s.fn.program
		hasVarScope := false
		for _, v := range s.order {
			if !v.allocated && v.cloIdx < 0 {
				continue
			}
			if v.kind == vkHidden && v.sc.kind != scEvalOuter && !v.isCell && v.sc.fn == fs {
				continue
			}
			ev := evalVar{name: v.name, kind: v.kind, tdz: v.tdz, isConst: v.isConst, scopeDepth: depth}
			if s.kind == scEvalOuter {
				ev.inVarScope = v.inVarScope
			} else if isVarScope && es.funcScopeDepth < 0 {
				ev.inVarScope = !v.kind.isLexical() && v.kind != vkFuncName
			}
			if ev.inVarScope {
				hasVarScope = true
			}
			ev.cap = fs.capFor(v)
			es.vars = append(es.vars, ev)
		}
		if s.varObj != nil && (s.varObj.allocated || s.varObj.cloIdx >= 0) {
			es.vars = append(es.vars, evalVar{varObj: true, cap: fs.capFor(s.varObj), scopeDepth: depth, inVarScope: true})
			es.hasVarObj = true
			hasVarScope = true
		}
		if es.funcScopeDepth < 0 && (isVarScope || (s.kind == scEvalOuter && hasVarScope)) {
			es.funcScopeDepth = depth
		}
		depth++
	}
	x := fs.code.more()
	x.evalScopes = append(x.evalScopes, es)
	return int32(len(x.evalScopes) - 1)
}

// setupEvalScopes builds the synthetic outer scopes of direct eval code
// and returns the innermost one.
func (c *compiler) setupEvalScopes(fs *funcState, ev *evalContext) *scope {
	outer := c.dummyParent()
	fs.parent = outer
	if ev.scope == nil {
		return fs.scope
	}
	if !fs.strict && ev.scope.strict {
		fs.strict = true
	}
	c.evalOuter = ev.scope
	maxDepth := -1
	for _, v := range ev.scope.vars {
		if v.scopeDepth > maxDepth {
			maxDepth = v.scopeDepth
		}
	}
	scopes := make([]*scope, maxDepth+1)
	var parent *scope
	for d := maxDepth; d >= 0; d-- {
		scopes[d] = newScope(scEvalOuter, parent, outer)
		parent = scopes[d]
	}
	fs.captures = make([]capture, len(ev.scope.vars))
	for i, evv := range ev.scope.vars {
		s := scopes[evv.scopeDepth]
		v := s.outerVariable(i, evv.name, evv.kind, evv.tdz, evv.isConst)
		v.inVarScope = evv.inVarScope
		switch {
		case evv.withObj:
			v.name = "<with>"
			s.withVar = v
		case evv.varObj:
			v.name = "<varobj>"
			s.varObj = v
		default:
			if s.get(v.name) == nil {
				s.add(v)
			}
		}
		fs.captures[i] = capture{idx: int32(i)}
	}
	if len(scopes) > 0 {
		fs.scope.parent = scopes[0]
	}
	return fs.scope
}

// declareEvalVars handles var/function declarations of sloppy direct eval
// code running inside a function: they go to the caller's variable
// environment (existing bindings or the eval variable object).
func (c *compiler) declareEvalVars(fs *funcState, ev *evalContext, rs *resolver) {
	top := fs.scope
	existing := func(name string) bool {
		for s := top.parent; s != nil; s = s.parent {
			if v := s.get(name); v != nil && v.inVarScope {
				return true
			}
		}
		return false
	}
	add := func(name string) {
		if existing(name) {
			return
		}
		for _, n := range fs.evalVarDefs {
			if n == name {
				return
			}
		}
		fs.evalVarDefs = append(fs.evalVarDefs, name)
	}
	// not what the scopes up to there declare, or the parameters that the
	// eval is in (EvalDeclarationInstantiation, step 3)
	check := func(id *parser.Identifier) {
		s := top.parent
		for d := 0; s != nil && d <= ev.scope.funcScopeDepth; d++ {
			if v := s.get(id.Name); v != nil && (v.kind.isLexical() || v.kind == vkFunc && !v.inVarScope || v.inVarScope && ev.scope.inParams) {
				c.syntaxErrorAt(id.Pos(), "Identifier '"+id.Name+"' has already been declared")
			}
			s = s.parent
		}
	}
	collectVarNames(c.prog.Body, func(id *parser.Identifier) {
		check(id)
		add(id.Name)
	}, func(fd *parser.FuncDecl) {
		if fd.F.IsAsync || fd.F.IsGenerator {
			return
		}
		// B.3.2.3: not if a lexical binding of the caller would conflict
		for s := top.parent; s != nil; s = s.parent {
			if v := s.get(fd.F.Name.Name); v != nil {
				if !v.inVarScope {
					return
				}
				break
			}
		}
		add(fd.F.Name.Name)
		c.annexB[fd] = -1
	})
	for _, st := range c.prog.Body {
		if fd, ok := unlabelledStatement(st).(*parser.FuncDecl); ok {
			check(fd.F.Name)
			add(fd.F.Name.Name)
			top.funcDecls = append(top.funcDecls, fd)
		}
	}
	rs.declareLexical(c.prog.Body, top, true)
}

// Function declarations in sloppy eval write to the caller's variable
// environment, bypassing any with object. Keep resolving reads normally.
func (fs *funcState) emitEvalFunctionBinding(name string) {
	for s := fs.scope.parent; s != nil; s = s.parent {
		if v := s.get(name); v != nil && v.inVarScope {
			fs.emitPutVar(v)
			return
		}
		if s.varObj != nil {
			fs.emitGetVarRaw(s.varObj)
			fs.op(OpSwap)
			fs.emit(OpPutField, fs.atom(name), fs.newCache())
			return
		}
	}
	fs.emit(OpPutGlobal, fs.atom(name), 0)
}

// emitEvalVarDefs defines eval var names on the caller's variable object.
func (fs *funcState) emitEvalVarDefs() {
	if len(fs.evalVarDefs) == 0 {
		return
	}
	var vo *variable
	for s := fs.scope.parent; s != nil; s = s.parent {
		if s.varObj != nil {
			vo = s.varObj
			break
		}
	}
	for _, name := range fs.evalVarDefs {
		if vo == nil {
			fs.op(OpUndef)
			fs.emit(OpPutGlobal, fs.atom(name), 0)
			continue
		}
		fs.emitGetVarRaw(vo)
		fs.emit(OpDefineVarObj, fs.atom(name), 0)
	}
}

// ---------------------------------------------------------------------------
// modules

type moduleImport struct {
	source    string
	name      string
	namespace bool // import * as ns, distinct from import {"*" as ns}
}

type moduleExport struct {
	name       string
	slot       int32 // local cell index, -1 for indirect exports
	namespace  bool
	source     string
	importName string
}

type moduleInfo struct {
	requests    []string
	imports     []moduleImport
	exports     []moduleExport
	exportIndex map[string]int // only for larger modules
	starExports []string
	nslots      int
	slotTDZ     []bool
	slotNames   []string
}

const defaultExportName = "*default*"

func (c *compiler) declareModuleScope(fs *funcState, rs *resolver) {
	top := fs.scope
	mi := &moduleInfo{}
	c.module = mi
	// module requests carry their type attribute (import … with {type: …})
	for _, st := range c.prog.Body {
		switch n := st.(type) {
		case *parser.ImportDecl:
			n.Source = moduleRequestKey(n.Source, n.Attrs["type"])
		case *parser.ExportNamed:
			n.Source = moduleRequestKey(n.Source, n.Attrs["type"])
		case *parser.ExportAll:
			n.Source = moduleRequestKey(n.Source, n.Attrs["type"])
		}
	}
	addReq := func(src string) {
		for _, r := range mi.requests {
			if r == src {
				return
			}
		}
		mi.requests = append(mi.requests, src)
	}
	newSlot := func(name string, kind varKind) *variable {
		v := top.declare(name, kind)
		if v.cloIdx < 0 {
			v.cloIdx = mi.nslots
			v.allocated = true
			v.isCell = true
			mi.nslots++
			mi.slotTDZ = append(mi.slotTDZ, v.tdz)
			mi.slotNames = append(mi.slotNames, name)
		}
		return v
	}
	checkRedecl := func(name string, pos int) {
		if top.get(name) != nil {
			c.syntaxErrorAt(pos, "Identifier '"+name+"' has already been declared")
		}
	}
	// [[RequestedModules]] in source order (evaluation order)
	for _, st := range c.prog.Body {
		switch n := st.(type) {
		case *parser.ImportDecl:
			addReq(n.Source)
		case *parser.ExportNamed:
			if n.HasSrc {
				addReq(n.Source)
			}
		case *parser.ExportAll:
			addReq(n.Source)
		}
	}
	// Imports occupy the first slots in order, so a binding slot is also
	// the index of its entry in mi.imports.
	for _, st := range c.prog.Body {
		if d, ok := st.(*parser.ImportDecl); ok {
			addReq(d.Source)
			if d.Default != "" {
				checkRedecl(d.Default, d.Pos())
				v := newSlot(d.Default, vkImport)
				v.tdz = true
				mi.imports = append(mi.imports, moduleImport{source: d.Source, name: "default"})
			}
			if d.Namespace != "" {
				checkRedecl(d.Namespace, d.Pos())
				newSlot(d.Namespace, vkImport)
				mi.imports = append(mi.imports, moduleImport{source: d.Source, namespace: true})
			}
			for _, sp := range d.Specs {
				checkRedecl(sp.Local, d.Pos())
				v := newSlot(sp.Local, vkImport)
				v.tdz = true
				mi.imports = append(mi.imports, moduleImport{source: d.Source, name: sp.Imported})
			}
		}
	}
	collectVarNames(c.prog.Body, func(id *parser.Identifier) { newSlot(id.Name, vkVar) }, nil)
	for _, st := range c.prog.Body {
		var decl parser.Stmt = st
		switch n := st.(type) {
		case *parser.ExportDecl:
			decl = n.Decl
		case *parser.ExportDefault:
			if n.Decl != nil {
				decl = n.Decl
			} else {
				newSlot(defaultExportName, vkLet)
				decl = nil
			}
		}
		switch d := decl.(type) {
		case *parser.FuncDecl:
			name := defaultExportName
			if d.F.Name != nil {
				name = d.F.Name.Name
			} else {
				d.F.Name = nil
			}
			checkRedecl(name, d.Pos())
			newSlot(name, vkFunc)
			top.funcDecls = append(top.funcDecls, d)
		case *parser.ClassDecl:
			name := defaultExportName
			if d.C.Name != nil {
				name = d.C.Name.Name
			}
			checkRedecl(name, d.Pos())
			newSlot(name, vkClass)
		case *parser.VarDecl:
			if d.Kind != parser.DeclVar {
				var kind varKind
				switch d.Kind {
				case parser.DeclLet:
					kind = vkLet
				case parser.DeclConst:
					kind = vkConst
				default:
					kind = vkUsing
					top.hasUsing = true
					if d.Kind == parser.DeclAwaitUsing {
						top.awaitUsing = true
					}
				}
				for _, dc := range d.List {
					parser.WalkPatternNames(dc.Target, func(id *parser.Identifier) {
						checkRedecl(id.Name, id.Pos())
						newSlot(id.Name, kind)
					})
				}
			}
		}
	}
	// exports
	for _, st := range c.prog.Body {
		switch n := st.(type) {
		case *parser.ExportDecl:
			switch d := n.Decl.(type) {
			case *parser.FuncDecl:
				mi.exports = append(mi.exports, moduleExport{name: d.F.Name.Name, slot: int32(top.get(d.F.Name.Name).cloIdx)})
			case *parser.ClassDecl:
				mi.exports = append(mi.exports, moduleExport{name: d.C.Name.Name, slot: int32(top.get(d.C.Name.Name).cloIdx)})
			case *parser.VarDecl:
				for _, dc := range d.List {
					parser.WalkPatternNames(dc.Target, func(id *parser.Identifier) {
						mi.exports = append(mi.exports, moduleExport{name: id.Name, slot: int32(top.get(id.Name).cloIdx)})
					})
				}
			}
		case *parser.ExportDefault:
			name := defaultExportName
			if n.Decl != nil {
				switch d := n.Decl.(type) {
				case *parser.FuncDecl:
					if d.F.Name != nil {
						name = d.F.Name.Name
					}
				case *parser.ClassDecl:
					if d.C.Name != nil {
						name = d.C.Name.Name
					}
				}
			}
			mi.exports = append(mi.exports, moduleExport{name: "default", slot: int32(top.get(name).cloIdx)})
		case *parser.ExportNamed:
			if n.HasSrc {
				addReq(n.Source)
				for _, sp := range n.Specs {
					mi.exports = append(mi.exports, moduleExport{name: sp.Exported, slot: -1, source: n.Source, importName: sp.Local})
				}
			} else {
				for _, sp := range n.Specs {
					v := top.get(sp.Local)
					if v == nil {
						c.syntaxErrorAt(n.Pos(), "export '"+sp.Local+"' is not defined")
					}
					if v.kind == vkImport {
						im := mi.imports[v.cloIdx]
						mi.exports = append(mi.exports, moduleExport{name: sp.Exported, slot: -1, source: im.source, importName: im.name, namespace: im.namespace})
						continue
					}
					mi.exports = append(mi.exports, moduleExport{name: sp.Exported, slot: int32(v.cloIdx)})
				}
			}
		case *parser.ExportAll:
			addReq(n.Source)
			if n.HasName {
				mi.exports = append(mi.exports, moduleExport{name: n.Exported, slot: -1, source: n.Source, namespace: true})
			} else {
				mi.starExports = append(mi.starExports, n.Source)
			}
		}
	}
	// Check for duplicate exports (§16.2.1.1). Keep the name index for
	// linking large modules. A handful of names need no map at all.
	if len(mi.exports) > 8 {
		mi.exportIndex = make(map[string]int, len(mi.exports))
	}
	for i, e := range mi.exports {
		if mi.exportIndex != nil {
			if _, ok := mi.exportIndex[e.name]; ok {
				c.syntaxErrorAt(0, "duplicate export of '"+e.name+"'")
			}
			mi.exportIndex[e.name] = i
		} else {
			for _, prev := range mi.exports[:i] {
				if prev.name == e.name {
					c.syntaxErrorAt(0, "duplicate export of '"+e.name+"'")
				}
			}
		}
	}
	// module code is strict and has no var object
	fs.strict = true
}

func (fs *funcState) emitExportDefault(n *parser.ExportDefault, sc *scope) {
	if n.Decl != nil {
		switch d := n.Decl.(type) {
		case *parser.FuncDecl:
			// hoisted
		case *parser.ClassDecl:
			name := "default"
			binding := defaultExportName
			if d.C.Name != nil {
				name = d.C.Name.Name
				binding = name
			}
			fs.emitClass(d.C, sc, name)
			fs.emitInitName(binding, sc)
		}
		return
	}
	fs.emitExprNamed(n.X, sc, "default")
	fs.emitInitName(defaultExportName, sc)
}

// ---------------------------------------------------------------------------
// explicit resource management (using declarations)

// disposeScope is the codegen state of a block with using declarations.
type disposeScope struct {
	e      *ctrlEntry
	catchL *label
}

// beginDispose opens a disposal region for scope sc if it declares using
// bindings (nil otherwise).
func (fs *funcState) beginDispose(sc *scope) *disposeScope {
	if sc == nil || !sc.hasUsing {
		return nil
	}
	return fs.beginDisposeAlways(sc.awaitUsing)
}

func (fs *funcState) beginDisposeAlways(async bool) *disposeScope {
	loc := fs.newReg()
	fs.emit(OpCreateDisposeStack, int32(loc), 0)
	e := fs.pushCtrl(&ctrlEntry{kind: ctrlDispose, disposeLoc: loc, async: async})
	ds := &disposeScope{e: e, catchL: fs.newLabel()}
	ti := fs.emit(OpTry, 0, 0)
	fs.labelRef(ti, ds.catchL, 0)
	fs.pushCtrl(&ctrlEntry{kind: ctrlTry})
	return ds
}

// endDispose closes a disposal region: resources are disposed on normal
// completion and, on exceptions, before the exception is rethrown.
func (fs *funcState) endDispose(ds *disposeScope) {
	if ds == nil {
		return
	}
	fs.popCtrl()
	fs.op(OpEndTry)
	fs.popCtrl()
	fs.emitDisposeCall(ds.e)
	end := fs.newLabel()
	d := fs.depth
	fs.jump(OpJmp, end, 0)
	fs.bindDepth(ds.catchL, d+1)
	if ds.e.async {
		fs.emitAsyncDispose(ds.e, true)
	} else {
		fs.emit(OpDispose, int32(ds.e.disposeLoc), 1)
	}
	fs.bindDepth(end, d)
}

func (fs *funcState) exitBlockDispose(sc *scope) {
	if sc != nil && sc.dispose != nil {
		ds := sc.dispose
		sc.dispose = nil
		fs.endDispose(ds)
	}
}

// emitUsing registers the value on the stack with the innermost disposal
// region (value stays on the stack).
func (fs *funcState) emitUsing(async bool, sc *scope) {
	for e := fs.ctrl; e != nil; e = e.parent {
		if e.kind == ctrlDispose {
			a := int32(0)
			if async {
				a = 1
			}
			fs.emit(OpUsing, a, int32(e.disposeLoc))
			return
		}
	}
	fs.c.syntaxErrorAt(fs.curPos, "using declaration not allowed here")
}

func (fs *funcState) emitDisposeCall(e *ctrlEntry) {
	if e.async {
		fs.emitAsyncDispose(e, false)
	} else {
		fs.emit(OpDispose, int32(e.disposeLoc), 0)
	}
}

// emitAsyncDispose waits only when DisposeResources reaches an Await.
// Rejections and the original abrupt completion both enter at failed.
func (fs *funcState) emitAsyncDispose(e *ctrlEntry, abrupt bool) {
	next, failed, check, done := fs.newLabel(), fs.newLabel(), fs.newLabel(), fs.newLabel()
	loc, value := int32(e.disposeLoc), int32(fs.newReg())
	depth := fs.depth
	if abrupt {
		depth--
		fs.jump(OpJmp, failed, 0)
	}
	fs.bindDepth(next, depth)
	fs.emit3(OpDisposeAsync, loc, 0, value)
	fs.jump(OpJmp, check, 0)
	fs.bindDepth(failed, depth+1)
	fs.emit3(OpDisposeAsync, loc, 1, value)
	fs.bindDepth(check, depth+1)
	fs.jump(OpJmpFalse, done, 0)
	fs.labelRef(fs.emit(OpTry, 0, 0), failed, 0)
	fs.emit(OpGetLoc, value, 0)
	fs.op(OpAwait)
	fs.op(OpEndTry)
	fs.op(OpPop)
	fs.jump(OpJmp, next, 0)
	fs.bindDepth(done, depth)
}
