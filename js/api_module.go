package js

import (
	"errors"

	"github.com/adrianliechti/scout/js/parser"
)

// ModuleFetcher loads the source of an imported module asynchronously (the
// HTML "fetch a single module script" step). specifier is the text of the
// import, referrer the name of the importing module ("" for an import()
// from a classic script). The fetcher must eventually call done exactly
// once, with the resolved module name (absolute URL; it keys the realm's
// module map and becomes import.meta.url and the referrer of the module's
// own imports) and its source, or with an error. done may be called before
// the fetcher returns, or later from the host's event loop, but always on
// the goroutine that owns the Runtime.
type ModuleFetcher func(re *Realm, specifier, referrer string, done func(name, src string, err error))

// SetModuleFetcher installs the asynchronous module hook used by
// Realm.LoadModule and by import(). Without one, the synchronous
// ModuleLoader is used for both.
func (r *Runtime) SetModuleFetcher(f ModuleFetcher) {
	r.moduleFetcher = f
	r.moduleSourceFetcher = nil
}

// ModuleSourceFetcher also receives the requested module type ("" for
// JavaScript, "json", "text", "bytes" or "css"). It may reject types the
// host does not allow. Return raw bytes in ModuleSource.Source for bytes,
// a ModuleSource.Default for CSS or optionally a prepared JavaScript module.
type ModuleSourceFetcher func(re *Realm, specifier, referrer, typ string, done func(ModuleSource, error))

// SetModuleSourceFetcher installs a type-aware ModuleFetcher. With this
// hook import() starts fetching immediately. An installed ImportScheduler
// defers evaluation and settlement until a later task.
func (r *Runtime) SetModuleSourceFetcher(f ModuleSourceFetcher) {
	r.moduleSourceFetcher = f
	r.moduleFetcher = nil
}

// LoadModule parses the module src named name, fetches its dependency
// graph (with the ModuleFetcher, or the ModuleLoader), links and evaluates
// it in the realm, then calls done with the module namespace or the error.
// For a module using top-level await, done is called when evaluation
// settles. Jobs are not drained beyond the usual automatic checkpoint.
// done may be called before LoadModule returns. A module the realm's
// module map already has under name (loaded before, or imported) is not
// parsed again: it is evaluated once, as HTML's module map has it for
// two <script type=module> elements of the same URL.
func (re *Realm) LoadModule(name, src string, done func(ns *Object, err error)) {
	re.FetchModuleGraph(ModuleSource{Name: name, Source: src}, func(g *ModuleGraph, err error) {
		if err != nil {
			done(nil, err)
			return
		}
		g.Evaluate(done)
	})
}

// ModuleGraph is a fetched graph in a realm. Evaluation may wait for
// earlier scripts to run or for the document's parser to finish.
type ModuleGraph struct {
	re   *realm
	root *moduleRecord
}

// Link links g, as Evaluate does first: an import of a name that no module
// exports fails before any of them runs.
func (g *ModuleGraph) Link() error {
	r := g.re.rt
	return r.enter(g.re, func() { r.linkModule(g.root) })
}

// Evaluate links and evaluates g, with the same completion as LoadModule.
func (g *ModuleGraph) Evaluate(done func(ns *Object, err error)) {
	g.re.rt.evaluateLoaded(g.re, g.root, done)
}

// FetchModuleGraph parses source and fetches its static imports without
// running them. done runs on the realm's goroutine, possibly synchronously.
func (re *Realm) FetchModuleGraph(source ModuleSource, done func(*ModuleGraph, error)) {
	r := re.rt
	m := re.modules[source.Name]
	if m == nil {
		var err error
		r.inRealm(re.in(), func() { m, err = r.parseModuleSource(source) })
		if err != nil {
			done(nil, err)
			return
		}
		re.modules[source.Name] = m
	}
	g := &graphLoad{r: r, re: re.in(), visited: map[*moduleRecord]bool{}, pending: 1}
	g.finish = func(err error) {
		if err != nil {
			done(nil, err)
			return
		}
		done(&ModuleGraph{re.in(), m}, nil)
	}
	g.visit(m)
	g.release()
}

// evaluateLoaded links and evaluates a fully fetched module graph and
// reports the namespace (after top-level await settles).
func (r *Runtime) evaluateLoaded(re *realm, m *moduleRecord, done func(ns *Object, err error)) {
	var ns *Object
	var cap *promiseCapability
	err := r.enter(re, func() {
		r.linkModule(m)
		cap = r.evaluateModule(m)
		ns = r.moduleNamespace(m)
	})
	if err != nil {
		done(nil, err)
		return
	}
	if cap == nil {
		done(ns, nil)
		return
	}
	r.enter(re, func() {
		r.performPromiseThenNative(cap.native, func(Value) Value {
			done(ns, nil)
			return Undefined
		}, func(v Value) Value {
			done(nil, r.exception(v))
			return Undefined
		})
	})
}

// ModuleRequests returns the module specifiers imported (or re-exported)
// by the module source src, in source order, without duplicates.
func ModuleRequests(src string) ([]string, error) {
	prog, err := parser.Parse(src, parser.Options{Module: true})
	if err != nil {
		return nil, err
	}
	var out []string
	seen := map[string]bool{}
	add := func(s string) {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	for _, st := range prog.Body {
		switch n := st.(type) {
		case *parser.ImportDecl:
			add(n.Source)
		case *parser.ExportNamed:
			if n.HasSrc {
				add(n.Source)
			}
		case *parser.ExportAll:
			add(n.Source)
		}
	}
	return out, nil
}

// ---------------------------------------------------------------------------
// module graph fetching

// modKey identifies an import: (referrer module name, specifier).
type modKey struct{ referrer, specifier string }

// modFetch is an in-flight fetch shared by every graph that needs it.
type modFetch struct {
	done    bool
	m       *moduleRecord
	err     error
	waiters []func()
}

// graphLoad fetches a module graph. pending counts outstanding fetches plus
// one for the caller (see release), so the graph cannot complete while it
// is still being traversed.
type graphLoad struct {
	r        *Runtime
	re       *realm
	pending  int
	err      error
	failed   map[modKey]error
	root     *moduleRecord
	finished bool
	visited  map[*moduleRecord]bool
	finish   func(err error)
}

// lookupModule returns an already loaded module for an import.
func (re *realm) lookupModule(referrer, specifier string) *moduleRecord {
	if m := re.moduleAliases[modKey{referrer, specifier}]; m != nil {
		return m
	}
	return re.modules[specifier]
}

func (g *graphLoad) visit(m *moduleRecord) {
	if m.synthetic != nil || g.visited[m] {
		return
	}
	if g.root == nil {
		g.root = m
	}
	g.visited[m] = true
	for _, req := range m.info.requests {
		g.request(m.name, req, nil)
	}
}

// request makes sure the module imported by (referrer, specifier) and its
// dependencies are loaded; then (if non-nil) receives the module.
func (g *graphLoad) request(referrer, specifier string, then func(*moduleRecord)) {
	re := g.re
	if m := re.lookupModule(referrer, specifier); m != nil {
		if then != nil {
			then(m)
		}
		g.visit(m)
		return
	}
	key := modKey{referrer, specifier}
	if re.moduleFetches == nil {
		re.moduleFetches = map[modKey]*modFetch{}
	}
	f := re.moduleFetches[key]
	g.pending++
	cont := func() {
		if f.err != nil {
			if g.err == nil {
				g.err = f.err
				g.failed = map[modKey]error{}
			}
			g.failed[key] = f.err
		} else {
			if then != nil {
				then(f.m)
			}
			g.visit(f.m)
		}
		g.release()
	}
	if f != nil {
		f.waiters = append(f.waiters, cont)
		return
	}
	f = &modFetch{waiters: []func(){cont}}
	re.moduleFetches[key] = f
	spec, typ, terr := g.r.splitModuleRequest(specifier)
	complete := func(source ModuleSource, err error) {
		name := source.Name
		if f.done {
			return
		}
		f.done = true
		delete(re.moduleFetches, key)
		if err == nil {
			mkey := name
			if typ != "" {
				mkey = moduleRequestKey(name, typ)
			}
			m := re.modules[mkey]
			if m == nil {
				var perr error
				g.r.inRealm(re, func() { m, mkey, perr = g.r.moduleFromSource(source, typ) })
				if perr != nil {
					err = perr
				} else {
					re.modules[mkey] = m
				}
			}
			if err == nil {
				if re.moduleAliases == nil {
					re.moduleAliases = map[modKey]*moduleRecord{}
				}
				re.moduleAliases[key] = m
				f.m = m
			}
		}
		f.err = err
		for _, w := range f.waiters {
			w()
		}
		f.waiters = nil
	}
	if terr != nil {
		complete(ModuleSource{}, terr)
	} else if fetch := g.r.moduleSourceFetcher; fetch != nil {
		fetch((*Realm)(re), spec, referrer, typ, complete)
	} else {
		g.r.fetchModule((*Realm)(re), spec, referrer, func(name, src string, err error) {
			complete(ModuleSource{Name: name, Source: src}, err)
		})
	}
}

// release drops one pending reference and completes the graph at zero.
func (g *graphLoad) release() {
	g.pending--
	if g.pending <= 0 && !g.finished {
		g.finished = true
		if len(g.failed) > 1 {
			if err := g.firstError(g.root); err != nil {
				g.err = err
			}
		}
		g.finish(g.err)
	}
}

// Concurrent requests finish in network order. With several errors, walk
// this root's imports in source order, once, to choose the error to report.
// A different root in the same cycle can see a different error first.
func (g *graphLoad) firstError(m *moduleRecord) error {
	if !g.visited[m] {
		return nil
	}
	delete(g.visited, m)
	for _, spec := range m.info.requests {
		if err := g.failed[modKey{m.name, spec}]; err != nil {
			return err
		}
		if err := g.firstError(g.re.lookupModule(m.name, spec)); err != nil {
			return err
		}
	}
	return nil
}

// fetchModule calls the ModuleFetcher, or adapts the synchronous
// ModuleLoader.
func (r *Runtime) fetchModule(re *Realm, specifier, referrer string, done func(name, src string, err error)) {
	if r.moduleFetcher != nil {
		r.moduleFetcher(re, specifier, referrer, done)
		return
	}
	if r.moduleLoader == nil {
		done("", "", errors.New("cannot load module '"+specifier+"': no module loader"))
		return
	}
	prev := r.realm
	r.realm = re.in()
	name, src, err := r.moduleLoader(specifier, referrer)
	r.realm = prev
	done(name, src, err)
}

// importAsync implements import() through the graph loader: cap is
// settled with the namespace once the graph is fetched and evaluated.
func (r *Runtime) importAsync(specifier, referrer string, cap *promiseCapability, schedule func(*Realm, func())) {
	re := r.realm
	var root *moduleRecord
	g := &graphLoad{r: r, re: re, visited: map[*moduleRecord]bool{}, pending: 1}
	g.finish = func(err error) {
		if err != nil {
			r.enter(re, func() { cap.doReject(r, r.errorValue(err)) })
			return
		}
		r.evaluateLoaded(re, root, func(ns *Object, err error) {
			r.enter(re, func() {
				if err != nil {
					cap.doReject(r, r.errorValue(err))
				} else {
					cap.doResolve(r, objVal(ns))
				}
			})
		})
	}
	if schedule != nil {
		finish := g.finish
		g.finish = func(err error) { schedule((*Realm)(re), func() { finish(err) }) }
	}
	g.request(referrer, specifier, func(m *moduleRecord) { root = m })
	g.release()
}

// errorValue converts a Go error to the JavaScript value it throws.
func (r *Runtime) errorValue(err error) Value {
	switch e := r.exceptionFromGo(err).(type) {
	case *Exception:
		return e.val
	default:
		return r.newTypeError("%s", err.Error()).val
	}
}

// Throw throws err as a JavaScript exception from Go code called by the
// engine: natives (where returning the error is equivalent) and Exotic
// hooks, which have no error result. err is converted like an error
// returned by a native (Throwable, TypeError, DOMException, *Exception,
// other errors). Throw does not return.
func (r *Runtime) Throw(err error) {
	r.throwGoError(err)
}

// Realm returns the realm of a function object (GetFunctionRealm,
// §7.3.24): the realm it was created in; for bound functions and proxies
// that of their target. It returns nil for non-callable objects and for
// revoked proxies.
func (o *Object) Realm() *Realm {
	if re := realmOf(o); re != nil {
		return (*Realm)(re)
	}
	return nil
}

// SetJobsEnabled enables or disables the realm's jobs. While disabled, jobs
// whose realm is re (promise reactions of its functions, its awaits and
// module evaluations, Realm.EnqueueJob) are dropped when they would run,
// including jobs queued before the call: HTML's "check if we can run
// script" for a discarded document.
func (re *Realm) SetJobsEnabled(on bool) { re.jobsDisabled = !on }

// SetCallbacksEnabled enables or disables calling back into the realm's
// script: while disabled, a promise reaction job or queueMicrotask callback
// whose handler is an ECMAScript function of re (bound functions: their
// target) is dropped, as are re.EnqueueJob jobs. Builtin and host
// functions, thenable jobs, await continuations and module evaluation of re
// still run, so APIs of a navigated-away document called by another realm
// keep settling their promises (what browsers do).
func (re *Realm) SetCallbacksEnabled(on bool) { re.callbacksDisabled = !on }

// SetDynamicImportEnabled controls import() for this realm, including
// requests for modules already in its module map. Static imports are
// unaffected. New realms allow both.
func (re *Realm) SetDynamicImportEnabled(on bool) { re.dynamicImportDisabled = !on }

// SetImportScheduler makes import() continue in a later task. Instead of
// starting the module load in a microtask, the engine calls s with the
// importing realm and a continuation, which the host calls from a task of
// its event loop. The continuation loads (or finds in the module map),
// evaluates and settles the import promise, then runs the microtasks.
// With SetModuleSourceFetcher only evaluation and settlement are deferred.
func (r *Runtime) SetImportScheduler(s func(re *Realm, cont func())) { r.importScheduler = s }
