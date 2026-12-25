package js

import (
	"slices"
	"sort"
	"strings"
)

// ModuleLoader resolves an import specifier relative to the referring
// module and returns the resolved module name and source. For a bytes
// import the source string holds the original bytes, without decoding.
type ModuleLoader func(specifier, referrer string) (name, source string, err error)

// SetModuleLoader installs the host hook used to load imported modules.
func (r *Runtime) SetModuleLoader(l ModuleLoader) { r.moduleLoader = l }

// A module request is the specifier, plus NUL and the type attribute for
// non-JavaScript modules (import … with { type: "json" }). The host hooks
// receive the specifier separately from the type. Each type has its own
// entry in the module map.
func moduleRequestKey(specifier, typ string) string {
	if typ == "" {
		return specifier
	}
	return specifier + "\x00" + typ
}

// splitModuleRequest returns the specifier and type of a module request,
// or an error for an unsupported type.
func (r *Runtime) splitModuleRequest(req string) (spec, typ string, err error) {
	spec, typ, _ = strings.Cut(req, "\x00")
	if typ != "" && typ != "json" && typ != "text" && typ != "bytes" && !(typ == "css" && r.moduleSourceFetcher != nil) {
		return spec, typ, r.newTypeError("cannot load module '%s': unsupported module type '%s'", spec, typ)
	}
	return spec, typ, nil
}

// moduleFromSource creates a JavaScript module or a synthetic module
// with a default export. The module map distinguishes module types.
func (r *Runtime) moduleFromSource(source ModuleSource, typ string) (m *moduleRecord, key string, err error) {
	name, src := source.Name, source.Source
	key = moduleRequestKey(name, typ)
	var v Value
	switch typ {
	case "":
		m, err = r.parseModuleSource(source)
		return m, name, err
	case "json":
		if exc := r.tryCall(func() {
			v = r.parseJSON(NewString(src))
		}); exc != nil {
			return nil, key, exc
		}
	case "text":
		v = Str(src)
	case "bytes":
		// CreateBytesModule constructs the view over an already immutable
		// buffer, so stores cannot use the writable typed array fast path.
		r.need(lazyTyped)
		buf := r.newArrayBuffer([]byte(src))
		buf.internal().(*arrayBuffer).immutable = true
		v = objVal(r.newTypedArrayObject(taUint8, r.typedArrayProtos[taUint8], buf, 0, len(src), false))
	default:
		if source.Default == nil {
			return nil, key, r.newTypeError("missing default export for '%s'", name)
		}
		v = *source.Default
	}
	m = &moduleRecord{name: name, synthetic: map[string]*Cell{"default": {v: v}}, status: modEvaluated}
	return m, key, nil
}

const (
	modUnlinked = iota
	modLinking
	modLinked
	modEvaluating
	modEvaluatingAsync
	modEvaluated
	modErrored
)

type moduleRecord struct {
	name      string
	from      *scriptCode // keeps the code in the runtime's cache
	code      *funcCode
	info      *moduleInfo
	cells     []*Cell
	status    int
	err       *Exception
	requested map[string]*moduleRecord
	namespace *Object
	nsCell    *Cell
	meta      *Object
	// synthetic (host) module exports
	synthetic map[string]*Cell
	// Evaluation state (§16.2.1.6.1.3).
	ancestor  int
	cycleRoot *moduleRecord
	async     *asyncModule
	evalCap   *promiseCapability
}

// RegisterModule defines a synthetic module whose exports are the given
// values (e.g. host-provided modules).
func (r *Runtime) RegisterModule(name string, exports map[string]Value) {
	m := &moduleRecord{name: name, synthetic: map[string]*Cell{}, status: modEvaluated}
	for k, v := range exports {
		m.synthetic[k] = &Cell{v: v}
	}
	r.modules[name] = m
}

func (r *Runtime) parseModule(name, src string) (*moduleRecord, error) {
	return r.parseModuleSource(ModuleSource{Name: name, Source: src})
}

func (r *Runtime) parseModuleSource(s ModuleSource) (*moduleRecord, error) {
	name := s.Name
	si := &sourceInfo{file: s.Name, src: s.Source}
	var sc *scriptCode
	var err error
	if p := s.prepared; p != nil && p.name == name && p.src == s.Source {
		sc, err = r.compileParsed(si, true, false, p.program.Swap(nil))
	} else {
		sc, err = r.compileOnce(si, true, false)
	}
	if err != nil {
		return nil, r.syntaxErrorFrom(err)
	}
	mi := sc.module
	m := &moduleRecord{name: name, from: sc, code: sc.fc, info: mi, requested: map[string]*moduleRecord{}}
	m.cells = make([]*Cell, mi.nslots)
	for i := range m.cells {
		if mi.slotTDZ[i] {
			m.cells[i] = &Cell{v: uninit}
		} else {
			m.cells[i] = &Cell{}
		}
	}
	return m, nil
}

// loadModule returns the (possibly cached) module for specifier.
func (r *Runtime) loadModule(specifier, referrer string) *moduleRecord {
	if m := r.realm.lookupModule(referrer, specifier); m != nil {
		return m
	}
	if r.moduleLoader == nil {
		panic(r.newTypeError("cannot load module '%s': no module loader", specifier))
	}
	spec, typ, err := r.splitModuleRequest(specifier)
	if err != nil {
		panic(err)
	}
	name, src, err := r.moduleLoader(spec, referrer)
	if err != nil {
		if e, ok := err.(*Exception); ok {
			panic(e)
		}
		panic(r.newTypeError("cannot load module '%s': %s", spec, err.Error()))
	}
	if r.moduleAliases == nil {
		r.moduleAliases = map[modKey]*moduleRecord{}
	}
	key := name
	if typ != "" {
		key = moduleRequestKey(name, typ)
	}
	if m, ok := r.modules[key]; ok {
		r.moduleAliases[modKey{referrer, specifier}] = m
		return m
	}
	m, key, err := r.moduleFromSource(ModuleSource{Name: name, Source: src}, typ)
	if err != nil {
		panic(err.(*Exception))
	}
	r.modules[key] = m
	r.moduleAliases[modKey{referrer, specifier}] = m
	return m
}

// linkModule loads the module graph of m and links it (§16.2.1.5.3 Link).
func (r *Runtime) linkModule(m *moduleRecord) {
	if m.synthetic != nil || m.status != modUnlinked {
		return
	}
	// Every module of the graph knows its requested modules before any is
	// linked (LoadRequestedModules): resolving an export through a cycle
	// reaches modules that are not linked yet.
	r.loadRequested(m, map[*moduleRecord]bool{})
	r.link(m)
}

// loadRequested sets the requested modules of the modules of m's graph.
func (r *Runtime) loadRequested(m *moduleRecord, seen map[*moduleRecord]bool) {
	if m.synthetic != nil || m.status >= modLinked || seen[m] {
		return
	}
	seen[m] = true
	for _, req := range m.info.requests {
		dep := m.requested[req]
		if dep == nil {
			dep = r.loadModule(req, m.name)
			m.requested[req] = dep
		}
		r.loadRequested(dep, seen)
	}
}

// link binds the imports of m and of the modules it requests, in the
// order of its requests.
func (r *Runtime) link(m *moduleRecord) {
	if m.synthetic != nil || m.status != modUnlinked {
		return
	}
	m.status = modLinking
	// A failed link leaves the module unlinked (§16.2.1.5.3 Link step 4),
	// so the next import links it again instead of reading the requested
	// modules it never got to.
	linked := false
	defer func() {
		if !linked {
			m.status = modUnlinked
		}
	}()
	for _, req := range m.info.requests {
		r.link(m.requested[req])
	}
	// resolve imports
	for slot, im := range m.info.imports {
		dep := m.requested[im.source]
		if im.namespace {
			m.cells[slot] = r.namespaceCell(dep)
			continue
		}
		cell := r.resolveExport(dep, im.name)
		if cell == nil {
			panic(r.newSyntaxError("module '%s' does not provide an export named '%s'", dep.name, im.name))
		}
		m.cells[slot] = cell
	}
	// indirect exports must resolve too (InitializeEnvironment step 1)
	for _, e := range m.info.exports {
		if e.slot < 0 && !e.namespace && r.resolveExport(m, e.name) == nil {
			panic(r.newSyntaxError("module '%s' does not provide an export named '%s'", e.source, e.importName))
		}
	}
	m.status = modLinked
	linked = true
	r.initModuleEnvironment(m)
}

// initModuleEnvironment instantiates the module's function declarations
// (InitializeEnvironment), so that modules of a cycle can call them before
// the module is evaluated.
func (r *Runtime) initModuleEnvironment(m *moduleRecord) {
	fnObj := r.newClosure(m.code, newCodeInst(m.code), m.cells)
	r.runModuleCode(m, fnObj, Bool(true))
}

// runModuleCode calls the function of m's code.
func (r *Runtime) runModuleCode(m *moduleRecord, fnObj *Object, this Value) Value {
	if m.code.isAsync {
		gs := r.newCoroutine(fnObj, fnObj.closure(), this, nil)
		gs.fr.module = m
		return r.startCoroutine(gs)
	}
	fr := r.newFrame(fnObj, fnObj.closure(), this, nil)
	fr.module = m
	v, _ := r.exec(fr)
	return v
}

type resolveKey struct {
	m    *moduleRecord
	name string
}

func (mi *moduleInfo) namedExport(name string) *moduleExport {
	if mi.exportIndex != nil {
		if i, ok := mi.exportIndex[name]; ok {
			return &mi.exports[i]
		}
		return nil
	}
	for i := range mi.exports {
		if mi.exports[i].name == name {
			return &mi.exports[i]
		}
	}
	return nil
}

// resolveExport returns nil for both missing and ambiguous exports.
func (r *Runtime) resolveExport(m *moduleRecord, name string) *Cell {
	cell, _ := r.resolveExportPath(m, name, nil)
	return cell
}

// resolveExportPath implements ResolveExport. A missing name allows
// another star export to supply it. An ambiguous result is final at every
// level, even if a sibling would resolve the same name.
func (r *Runtime) resolveExportPath(m *moduleRecord, name string, set map[resolveKey]bool) (cell *Cell, ambiguous bool) {
	if m.synthetic != nil {
		return m.synthetic[name], false
	}
	e := m.info.namedExport(name)
	if e != nil && e.slot >= 0 {
		return m.cells[e.slot], false
	}
	if set == nil {
		set = map[resolveKey]bool{}
	}
	k := resolveKey{m, name}
	if set[k] {
		return nil, false
	}
	set[k] = true
	if e != nil {
		dep := m.requested[e.source]
		if dep == nil {
			dep = r.loadModule(e.source, m.name)
			m.requested[e.source] = dep
			r.linkModule(dep)
		}
		if e.namespace {
			return r.namespaceCell(dep), false
		}
		return r.resolveExportPath(dep, e.importName, set)
	}
	if name == "default" {
		return nil, false
	}
	var found *Cell
	for _, src := range m.info.starExports {
		dep := m.requested[src]
		c, ambiguous := r.resolveExportPath(dep, name, set)
		if ambiguous || c != nil && found != nil && c != found {
			return nil, true
		}
		if c != nil {
			found = c
		}
	}
	return found, false
}

// exportedNames gathers namespace candidates across star exports. Resolve
// duplicates once, after sorting, rather than scanning the accumulated list
// for every name from every dependency.
func exportedNames(m *moduleRecord, seen map[*moduleRecord]bool, names []string) []string {
	if seen[m] {
		return names
	}
	root := len(seen) == 0
	seen[m] = true
	if m.synthetic != nil {
		names = slices.Grow(names, len(m.synthetic))
		for k := range m.synthetic {
			if root || k != "default" {
				names = append(names, k)
			}
		}
		return names
	}
	names = slices.Grow(names, len(m.info.exports))
	for _, e := range m.info.exports {
		if root || e.name != "default" {
			names = append(names, e.name)
		}
	}
	for _, src := range m.info.starExports {
		names = exportedNames(m.requested[src], seen, names)
	}
	return names
}

// evaluateModule runs a linked graph. Only an externally requested root
// needs a promise. Internal edges are recorded directly so that completing
// an async module can run its ready parents within the same job.
func (r *Runtime) evaluateModule(m *moduleRecord) *promiseCapability {
	if m.status == modLinked {
		var stack []*moduleRecord
		if exc := r.tryCall(func() { r.innerModuleEvaluation(m, &stack) }); exc != nil {
			// Only the open components failed. Previously completed components
			// keep their own result, even if this importer failed.
			for _, a := range stack {
				a.status, a.err, a.async = modErrored, exc, nil
			}
			panic(exc)
		}
	}
	if m.cycleRoot != nil {
		m = m.cycleRoot
	}
	if m.status == modErrored {
		panic(m.err)
	}
	if m.status == modEvaluatingAsync && m.evalCap == nil {
		m.evalCap = r.newNativeCapability()
	}
	return m.evalCap
}

// innerModuleEvaluation visits imports in source order. The stack index
// doubles as the DFS number, since only open components can be joined.
// An edge within a cycle waits on the individual member. Once the cycle
// has closed, an edge into any member waits on its root (§16.2.1.6.1.3).
func (r *Runtime) innerModuleEvaluation(m *moduleRecord, stack *[]*moduleRecord) {
	index := len(*stack)
	m.status, m.ancestor = modEvaluating, index
	*stack = append(*stack, m)
	pending := 0
	for _, req := range m.info.requests {
		dep := m.requested[req]
		if dep.status == modLinked {
			r.innerModuleEvaluation(dep, stack)
		}
		if dep.status == modEvaluating {
			m.ancestor = min(m.ancestor, dep.ancestor)
		} else if dep.cycleRoot != nil {
			dep = dep.cycleRoot
		}
		if dep.status == modErrored {
			panic(dep.err)
		}
		if dep.async != nil {
			pending++
			dep.async.parents = append(dep.async.parents, m)
		}
	}
	if pending != 0 || m.code.isAsync {
		r.moduleOrder++
		m.async = &asyncModule{pending: pending, order: r.moduleOrder}
	}
	if pending == 0 {
		r.executeModule(m)
	}
	if m.ancestor == index {
		for _, a := range (*stack)[index:] {
			a.cycleRoot = m
			if a.async != nil {
				a.status = modEvaluatingAsync
			} else {
				a.status = modEvaluated
			}
		}
		*stack = (*stack)[:index]
	}
}

// asyncModule is retained only while waiting on top-level await or on
// dependencies. The evaluation order is shared by overlapping graphs.
type asyncModule struct {
	order   int
	pending int
	parents []*moduleRecord
}

func (r *Runtime) executeModule(m *moduleRecord) {
	result := r.runModuleCode(m, r.newClosure(m.code, newCodeInst(m.code), m.cells), Undefined)
	if m.code.isAsync {
		r.performPromiseThenNative(result.obj(), func(Value) Value {
			r.moduleFulfilled(m)
			return Undefined
		}, func(v Value) Value {
			r.moduleRejected(m, r.exception(v))
			return Undefined
		})
	}
}

func (r *Runtime) moduleRejected(m *moduleRecord, exc *Exception) {
	if m.async == nil {
		return // a different dependency already failed
	}
	parents := m.async.parents
	m.status, m.err, m.async = modErrored, exc, nil
	if m.evalCap != nil {
		m.evalCap.doReject(r, exc.val)
	}
	for _, parent := range parents {
		r.moduleRejected(parent, exc)
	}
}

// gatherAvailableAncestors includes synchronous parents transitively.
// Modules with their own await release their parents only when they settle.
func (m *moduleRecord) gatherAvailableAncestors(ready *[]*moduleRecord) {
	for _, p := range m.async.parents {
		if p.async == nil || p.cycleRoot.status == modErrored {
			continue
		}
		p.async.pending--
		if p.async.pending == 0 {
			*ready = append(*ready, p)
			if !p.code.isAsync {
				p.gatherAvailableAncestors(ready)
			}
		}
	}
}

func (r *Runtime) finishModule(m *moduleRecord) {
	m.status, m.async = modEvaluated, nil
	if m.evalCap != nil {
		m.evalCap.doResolve(r, Undefined)
	}
}

func (r *Runtime) moduleFulfilled(m *moduleRecord) {
	if m.async == nil {
		return
	}
	var ready []*moduleRecord
	m.gatherAvailableAncestors(&ready)
	r.finishModule(m)
	if len(ready) > 1 {
		sort.Slice(ready, func(i, j int) bool { return ready[i].async.order < ready[j].async.order })
	}
	for _, p := range ready {
		if p.async == nil {
			continue // an earlier parent threw
		}
		if exc := r.tryCall(func() { r.executeModule(p) }); exc != nil {
			r.moduleRejected(p, exc)
		} else if !p.code.isAsync {
			r.finishModule(p)
		}
	}
}

// RunModule loads, links and evaluates a module from source. The returned
// value is the module namespace object. Jobs are not drained.
func (r *Runtime) RunModule(name, src string) (ns Value, err error) {
	err = r.try(func() {
		m, perr := r.parseModule(name, src)
		if perr != nil {
			panic(perr.(*Exception))
		}
		r.modules[name] = m
		r.linkModule(m)
		if cap := r.evaluateModule(m); cap != nil {
			pd := promiseOf(cap.native)
			r.RunJobs()
			if pd.state == promiseRejected {
				panic(r.exception(pd.result))
			}
		}
		ns = objVal(r.moduleNamespace(m))
	})
	return ns, err
}

// moduleBySource finds the realm's module record compiled from src.
func (re *realm) moduleBySource(src *sourceInfo) *moduleRecord {
	for _, m := range re.modules {
		if m.code != nil && m.code.source == src {
			return m
		}
	}
	return nil
}

// dynamicImport implements import() (§13.3.10.1).
func (r *Runtime) dynamicImport(fr *frame, specifier, options Value) Value {
	cap := r.newNativeCapability()
	referrer := ""
	if fr.code.source != nil {
		referrer = fr.code.source.importReferrer()
	}
	exc := r.tryCall(func() {
		spec := moduleRequestKey(r.toString(specifier).String(), r.importType(options))
		if r.realm.dynamicImportDisabled {
			panic(r.newTypeError("Dynamic import is not allowed in this realm"))
		}
		if s := r.importScheduler; s != nil {
			if r.moduleSourceFetcher != nil {
				r.importAsync(spec, referrer, cap, s)
				return
			}
			re := r.realm
			s((*Realm)(re), func() {
				r.enter(re, func() { r.importAsync(spec, referrer, cap, nil) })
			})
			return
		}
		r.enqueueJob(func() { r.importAsync(spec, referrer, cap, nil) })
	})
	if exc != nil {
		cap.doReject(r, exc.val)
	}
	return cap.promise
}

// importType validates the options of import(specifier, options)
// (EvaluateImportCall) and returns the type attribute.
func (r *Runtime) importType(options Value) string {
	if options.IsUndefined() {
		return ""
	}
	if !options.IsObject() {
		panic(r.newTypeError("the second argument of import() must be an object"))
	}
	with := r.get(options.obj(), r.atoms.internGo("with"), options)
	if with.IsUndefined() {
		return ""
	}
	if !with.IsObject() {
		panic(r.newTypeError("the 'with' option of import() must be an object"))
	}
	typ := ""
	o := with.obj()
	for _, k := range r.ownPropertyKeys(o) {
		if r.atoms.isSymbol(k) {
			continue
		}
		if d, ok := r.getOwnProperty(o, k); !ok || !d.Enumerable {
			continue
		}
		v := r.get(o, k, with)
		if !v.IsString() {
			panic(r.newTypeError("import attribute values must be strings"))
		}
		if r.atoms.goString(k) == "type" {
			typ = r.toString(v).String()
		}
	}
	return typ
}

// importMetaFor returns import.meta for the running function's
// [[ScriptOrModule]]: the module whose source contains the function's code
// (not the module of the caller), found in the function's realm.
func (r *Runtime) importMetaFor(fr *frame) Value {
	m := fr.module // a module's own top-level code
	if m == nil && fr.code != nil && fr.code.source != nil {
		re := r.realm
		if fr.clo != nil && fr.clo.realm != nil {
			re = fr.clo.realm
		}
		m = re.moduleBySource(fr.code.source)
		if m == nil && re != r.realm {
			m = r.realm.moduleBySource(fr.code.source)
		}
	}
	if m == nil {
		return objVal(r.newObjectProto(nil, classObject))
	}
	if m.meta == nil {
		m.meta = r.newObjectProto(nil, classObject)
		r.createDataProperty(m.meta, r.atoms.internGo("url"), StringValue(m.name))
		if r.importMeta != nil {
			r.importMeta(m, m.meta)
		}
	}
	return objVal(m.meta)
}

// ---------------------------------------------------------------------------
// module namespace exotic objects (§10.4.6)

type nsData struct {
	m     *moduleRecord
	names []string
	atoms []Atom
	cells map[Atom]*Cell
}

type nsExotic struct{ baseExotic }

func (r *Runtime) moduleNamespace(m *moduleRecord) *Object {
	if m.namespace != nil {
		return m.namespace
	}
	names := exportedNames(m, map[*moduleRecord]bool{}, nil)
	slices.SortFunc(names, compareExportNames)
	names = slices.Compact(names)
	nd := &nsData{m: m, names: names[:0], atoms: make([]Atom, 0, len(names)), cells: make(map[Atom]*Cell, len(names))}
	o := newExtObject(Object{shape: r.exoticRoot, class: classModuleNS}, objExt{internal: nd, exotic: nsExotic{}})
	r.addProp(o, symToStringTag, StringValue("Module"), 0)
	m.namespace = o // before resolving: export * as ns from itself
	for _, n := range names {
		c := r.resolveExport(m, n)
		if c == nil {
			continue
		}
		a := r.atoms.internGo(n)
		nd.names = append(nd.names, n)
		nd.atoms = append(nd.atoms, a)
		nd.cells[a] = c
	}
	return o
}

// namespaceCell is the binding of `export * as ns from m`: one cell per
// module, so that star exports reaching it twice are not ambiguous.
func (r *Runtime) namespaceCell(m *moduleRecord) *Cell {
	if m.nsCell == nil {
		m.nsCell = &Cell{}
		m.nsCell.v = objVal(r.moduleNamespace(m))
	}
	return m.nsCell
}

// compareExportNames uses UTF-16 order. Comparing the initial ASCII bytes
// directly avoids allocating a pair of JS strings for ordinary identifiers.
func compareExportNames(a, b string) int {
	for i := 0; i < min(len(a), len(b)); i++ {
		if a[i] >= 128 || b[i] >= 128 {
			return NewString(a[i:]).Compare(NewString(b[i:]))
		}
		if a[i] != b[i] {
			return int(a[i]) - int(b[i])
		}
	}
	return len(a) - len(b)
}

func (nsExotic) getOwnProperty(r *Runtime, o *Object, key Atom) (PropertyDescriptor, bool) {
	nd := o.internal().(*nsData)
	if c, ok := nd.cells[key]; ok {
		if c.v.isUninit() {
			panic(r.newReferenceError("Cannot access '%s' before initialization", r.atoms.goString(key)))
		}
		return dataDesc(c.v, propWritable|propEnumerable), true
	}
	return r.ordinaryGetOwnProperty(o, key)
}

func (e nsExotic) defineOwnProperty(r *Runtime, o *Object, key Atom, d *PropertyDescriptor) bool {
	nd := o.internal().(*nsData)
	if _, ok := nd.cells[key]; !ok {
		if r.atoms.isSymbol(key) {
			return r.ordinaryDefineOwnProperty(o, key, d)
		}
		return false
	}
	cur, _ := e.getOwnProperty(r, o, key)
	if d.HasConfigurable && d.Configurable || d.HasEnumerable && !d.Enumerable || d.isAccessor() || d.HasWritable && !d.Writable {
		return false
	}
	if d.HasValue {
		return sameValue(d.Value, cur.Value)
	}
	return true
}

func (nsExotic) hasProperty(r *Runtime, o *Object, key Atom) bool {
	nd := o.internal().(*nsData)
	if _, ok := nd.cells[key]; ok {
		return true
	}
	return o.shape.find(key) >= 0
}

func (nsExotic) get(r *Runtime, o *Object, key Atom, receiver Value) Value {
	nd := o.internal().(*nsData)
	if c, ok := nd.cells[key]; ok {
		if c.v.isUninit() {
			panic(r.newReferenceError("Cannot access '%s' before initialization", r.atoms.goString(key)))
		}
		return c.v
	}
	if i := o.shape.find(key); i >= 0 {
		return o.slots[i]
	}
	return Undefined
}

func (nsExotic) set(r *Runtime, o *Object, key Atom, v, receiver Value) bool { return false }

func (nsExotic) deleteProperty(r *Runtime, o *Object, key Atom) bool {
	nd := o.internal().(*nsData)
	if _, ok := nd.cells[key]; ok {
		return false
	}
	if i := o.shape.find(key); i >= 0 {
		return false
	}
	return true
}

func (nsExotic) ownKeys(r *Runtime, o *Object) []Atom {
	nd := o.internal().(*nsData)
	keys := append([]Atom(nil), nd.atoms...)
	return append(keys, symToStringTag)
}

func (nsExotic) getPrototypeOf(r *Runtime, o *Object) *Object { return nil }
func (nsExotic) setPrototypeOf(r *Runtime, o *Object, p *Object) bool {
	return p == nil
}
func (nsExotic) isExtensible(r *Runtime, o *Object) bool      { return false }
func (nsExotic) preventExtensions(r *Runtime, o *Object) bool { return true }

var _ = strings.TrimSpace
