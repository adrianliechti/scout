package browser

import (
	_ "embed"
	"fmt"
	"strings"
	"sync"

	"github.com/adrianliechti/scout/js"
)

// Most of the platform's JavaScript implements interfaces a page never
// touches (WebGL, WebRTC, IndexedDB, media, ...). A window's realm runs
// such a lazy file when a script, or Go code, first uses something the file
// defines. Until then its properties are placeholders (js.LazyGroup) in
// their places, with their attributes.
//
// Every file gets the globals it reads by name as they were before the
// page's scripts, which may replace them. Accessors (document, navigator)
// it reads from globalThis.
//
// platformfiles.txt lists the files, what each reads, and what the lazy ones
// define. A test derives it from running them all and says when it is stale
// (TestPlatformFiles).

//go:embed platformfiles.txt
var platformFilesText string

// platformFile is a file's entry in platformfiles.txt.
type platformFile struct {
	lazy    bool
	reads   []string
	defines []lazyObject // by a lazy file
}

// lazyObject are the properties a file defines on an object: "window", "N"
// (the native helpers) or a path as in chromesurface.txt.
type lazyObject struct {
	path string
	keys []lazyKey
}

type lazyKey struct {
	name     string
	accessor bool
	secure   bool // only in secure contexts
	flags    js.PropFlags
}

var platformFiles = sync.OnceValue(func() map[string]*platformFile {
	out := map[string]*platformFile{}
	var cur *platformFile
	for line := range strings.SplitSeq(platformFilesText, "\n") {
		f := strings.Fields(line)
		if len(f) == 0 || f[0][0] == '#' {
			continue
		}
		switch f[0] {
		case "file", "lazy":
			cur = &platformFile{lazy: f[0] == "lazy"}
			out[f[1]] = cur
		case "late":
			out[""] = &platformFile{reads: f[1:]}
		case "reads":
			cur.reads = f[1:]
		default:
			o := lazyObject{path: f[0]}
			for _, t := range f[1:] {
				var k lazyKey
				t, k.secure = strings.CutSuffix(t, "!")
				name, flags, _ := strings.Cut(t, ":")
				k.name = name
				k.accessor = strings.Contains(flags, "a")
				for _, c := range flags {
					switch c {
					case 'w':
						k.flags |= js.Writable
					case 'e':
						k.flags |= js.Enumerable
					case 'c':
						k.flags |= js.Configurable
					}
				}
				o.keys = append(o.keys, k)
			}
			cur.defines = append(cur.defines, o)
		}
	}
	return out
})

// lateReads are the globals files get from N.global, lazyReads these and
// those that lazy files read but no lazy file defines, and lazyOwners the
// files that define the others.
var (
	lateReads = sync.OnceValue(func() []string {
		if f := platformFiles()[""]; f != nil {
			return f.reads
		}
		return nil
	})
	lazyReads = sync.OnceValue(func() (names []string) {
		seen := map[string]bool{}
		for _, n := range lateReads() {
			seen[n] = true
			names = append(names, n)
		}
		for _, f := range platformFiles() {
			for _, n := range f.reads {
				if f.lazy && !seen[n] && lazyOwners()[n] == "" {
					seen[n] = true
					names = append(names, n)
				}
			}
		}
		return names
	})
	lazyOwners = sync.OnceValue(func() map[string]string {
		owners := map[string]string{}
		for name, f := range platformFiles() {
			for _, o := range f.defines {
				if o.path == "window" {
					for _, k := range o.keys {
						owners[k.name] = name
					}
				}
			}
		}
		return owners
	})
)

// filesTest is how a test sees a page's realms run the platform's files:
// all at once, with after called before the first and after each.
type filesTest struct {
	all    bool
	after  func(c *Context, file string)
	failed func(error) // a file that ran on first use
}

// lazyObjectOf returns the object of c a path of platformfiles.txt names.
func (c *Context) lazyObjectOf(path string) *js.Object {
	if path == "N" {
		return c.native()
	}
	if name, ok := strings.CutPrefix(path, "N."); ok {
		v, _ := c.native().OwnData(name)
		return v.Object()
	}
	return c.surfaceTarget(path)
}

// deferrable reports whether what f defines in c's realm is what the table
// says. navapis.js defines what its user agent string's browser has, and the
// table is of desktop Chrome.
func (c *Context) deferrable(f *polyfillFile) bool {
	if !f.lazy || c.worker != nil {
		return false
	}
	if ft := c.page.filesTest; ft != nil && ft.all {
		return false
	}
	if f.name == "navapis.js" {
		ua := c.page.userAgentString()
		return strings.HasPrefix(ua, "Mozilla/") && strings.Contains(ua, "Chrome/") && !strings.Contains(ua, "Mobile") && !strings.Contains(ua, "Android")
	}
	return true
}

// installLazyNatives adds what files use of each other: a global as the
// file that has it defined it, and whether a file has run.
func (c *Context) installLazyNatives(n *js.Object) {
	_ = n.Set("global", newFn(c.realm(), "global", func(call *js.Call) (js.Value, error) {
		name := call.Arg(0).String()
		return c.pristine(name), nil
	}))
	_ = n.Set("hasRun", newFn(c.realm(), "hasRun", func(call *js.Call) (js.Value, error) {
		g := c.lazyGroups[call.Arg(0).String()]
		return js.Bool(g == nil || g.Built()), nil
	}))
	_ = n.Set("userAgent", js.Str(c.page.userAgentString()))
}

// deferFile gives c's realm the placeholders of what f defines.
func (c *Context) deferFile(f *polyfillFile) {
	g := c.realm().NewLazyGroup(func() { c.runLazyFile(f) })
	if c.lazyGroups == nil {
		c.lazyGroups = map[string]*js.LazyGroup{}
	}
	c.lazyGroups[f.name] = g
	secure := c.isSecureContext()
	for _, d := range f.defines {
		o := c.lazyObjectOf(d.path)
		if o == nil {
			continue
		}
		for _, k := range d.keys {
			if k.secure && !secure {
				continue
			}
			if key, ok := c.surfaceAtom(k.name); ok {
				g.Add(o, key, k.accessor, k.flags)
			}
		}
	}
}

// snapshotted are the builtins whose functions the files call and scripts
// replace: the files get a copy.
var snapshotted = map[string]bool{"Object": true, "Reflect": true, "Array": true, "Math": true, "JSON": true, "Date": true}

// keepGlobal notes a global that files read, before the page's scripts run.
func (c *Context) keepGlobal(name string) {
	if _, ok := c.kept[name]; ok {
		return
	}
	v, ok := c.window().OwnData(name)
	if !ok {
		return // not in this realm, or a later file's
	}
	if snapshotted[name] {
		v = v.Object().Snapshot().Value()
	}
	if c.kept == nil {
		c.kept = map[string]js.Value{}
	}
	c.kept[name] = v
}

// keepGlobals notes those that files read later.
func (c *Context) keepGlobals() {
	names := lateReads()
	if len(c.lazyGroups) > 0 {
		names = lazyReads()
	}
	for _, name := range names {
		if !c.window().IsLazy(name) { // the engine keeps those
			c.keepGlobal(name)
		}
	}
}

// pristine returns the value a global that files read had before the page's
// scripts ran.
func (c *Context) pristine(name string) js.Value {
	if g := c.lazyGroups[lazyOwners()[name]]; g != nil {
		return g.Global(name)
	}
	if v, ok := c.kept[name]; ok {
		return v
	}
	if v := c.realm().Builtin(name); !v.IsUndefined() {
		if snapshotted[name] {
			v = v.Object().Snapshot().Value()
			c.kept[name] = v
		}
		return v
	}
	return js.Undefined
}

// runFile runs f in c's realm.
func (c *Context) runFile(f *polyfillFile) error {
	return c.runGo(func() {
		reads := c.realm().NewObject()
		for _, name := range f.reads {
			if c.lazyGroups[f.name] == nil {
				c.keepGlobal(name)
			}
			_ = reads.Set(name, c.pristine(name))
		}
		fn := must(c.realm().Run(f.prg()))
		file := must(fn.Object().Call(js.Undefined, reads.Value()))
		must(file.Object().Call(js.Undefined, c.native().Value()))
	})
}

// runLazyFile is the build function of f's group.
func (c *Context) runLazyFile(f *polyfillFile) {
	if err := c.runFile(f); err != nil {
		c.page.b.log.Error("scout: platform file failed", "file", f.name, "err", err)
		if ft := c.page.filesTest; ft != nil {
			ft.failed(fmt.Errorf("%s: %w", f.name, err))
		}
	}
	c.finishLazyFile(f)
}

// finishLazyFile gives what f defined the shape Chrome has (surface.go).
func (c *Context) finishLazyFile(f *polyfillFile) {
	index := surfaceIndex()
	for _, d := range f.defines {
		o := c.lazyObjectOf(d.path)
		if o == nil || d.path == "N" || strings.HasPrefix(d.path, "N.") {
			continue
		}
		so := index[d.path]
		for _, k := range d.keys {
			key, ok := c.surfaceAtom(k.name)
			if !ok {
				continue
			}
			o.NameMember(key)
			if so != nil {
				if i, ok := so.rank[k.name]; ok && so.keys[i].length >= 0 {
					o.ConformLength(key, so.keys[i].length)
				}
			}
			if d.path != "window" {
				continue
			}
			// the file's object, not one a script put in its place
			v := c.lazyGroups[f.name].Global(k.name).Object()
			if v == nil {
				continue
			}
			for _, path := range surfaceRoots()[k.name] {
				_, rest, _ := strings.Cut(path, ".")
				if o := surfaceMember(v, rest); o != nil {
					c.conformTo(o, index[path], nil)
				}
			}
			c.realm().NameInterface(v)
		}
	}
}
