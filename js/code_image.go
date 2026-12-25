package js

import (
	"hash/maphash"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"unsafe"
)

// # Code for further runtimes
//
// Tabs that open pages of one site load the same scripts, each in a runtime of
// its own. Compiled code can't go from one to another as it is: it has the
// atoms of its runtime in it. An image of the code has the names instead, and
// where they go: making the code for another runtime of that takes a fraction
// of the time that compiling it would, and the script isn't even parsed.
//
// Images have the functions that were called in a runtime so far. The first
// one that calls another function compiles it (lazy_code.go), and adds it.

// A codeImage is the image of a function. What is in it never changes, except
// that full is set once.
type codeImage struct {
	head codeHead
	// lazy is what to make of it before it is called, if that is when it is
	// compiled.
	lazy *funcImage
	full atomic.Pointer[funcImage]
}

type funcImage struct {
	// body has atoms of the image where those of a runtime have to be: atomLocalBit
	// and an index in names. The strings of its constants, too, are those of
	// each runtime.
	body  codeBody
	names []string
	// atoms are the places in body.code: 4 times the index of an instruction,
	// and which of its operands it is.
	atoms   []uint32
	strings []int32 // constants that are strings, or strings of a template
	funcs   []*codeImage
	lazy    *lazyCode

	frameSize         int32
	bindThis, special bool
}

const (
	atomInA = iota
	atomInB
	atomInB1 // the atom and 1 (see calleeAtom)
)

// atomOperand returns which operand of an instruction is an atom.
func atomOperand(op Op) (which uint32, ok bool) {
	switch op {
	case OpResolveGlobal, OpCheckGlobal, OpGetGlobal, OpGetGlobalTypeof, OpPutGlobal, OpDeleteVar, OpThrowConst, OpWithGet, OpWithGetRef, OpWithResolve, OpWithPut, OpWithDelete,
		OpGetField, OpGetField2, OpPutField, OpDeleteField, OpSuperBase, OpPrivateSym, OpDefineField, OpDefineMethod, OpDefineVarObj:
		return atomInA, true
	case OpGetLocChk, OpPutLocChk, OpGetCellChk, OpPutCellChk, OpGetCloChk, OpPutCloChk:
		return atomInB, true
	case OpCall, OpNew, OpCallSpread, OpArraySpread, OpGetIter:
		return atomInB1, true
	}
	return 0, false
}

// ofImage says that a is one of an image's names.
func (a Atom) ofImage() bool { return a&(atomIndexBit|atomLocalBit) == atomLocalBit }

// isNamed says that a runtime may have another atom for the name of a. Those
// of the global table are no exception: a runtime that met the name before it
// was in there has its own (atomTable).
func (a Atom) isNamed() bool { return a&atomIndexBit == 0 && a >= atomFirstDynamic }

// imageOf returns the image of the function fc, which was compiled with the
// atoms t and has not run yet.
func imageOf(fc *funcCode, t *atomTable) *codeImage {
	img := &codeImage{head: fc.codeHead}
	if fc.lazy != nil {
		img.lazy = newFuncImage(fc, t)
	} else {
		img.full.Store(newFuncImage(fc, t))
	}
	fc.img = img
	return img
}

func newFuncImage(fc *funcCode, t *atomTable) *funcImage {
	x := &funcImage{body: fc.codeBody, lazy: fc.lazy, frameSize: fc.frameSize, bindThis: fc.bindThis, special: fc.special}
	index := map[Atom]Atom{}
	in := func(a Atom) Atom {
		if !a.isNamed() {
			return a
		}
		i, ok := index[a]
		if !ok {
			i = Atom(len(x.names)) | atomLocalBit
			index[a] = i
			x.names = append(x.names, t.entry(a).key())
		}
		return i
	}
	b := &x.body
	b.code = slices.Clone(b.code)
	for i := range b.code {
		n := &b.code[i]
		which, ok := atomOperand(n.op)
		if !ok {
			continue
		}
		switch which {
		case atomInA:
			ok = Atom(n.a).isNamed()
			n.a = int32(in(Atom(n.a)))
		case atomInB:
			ok = Atom(n.b).isNamed()
			n.b = int32(in(Atom(n.b)))
		case atomInB1:
			if ok = n.b > 0 && Atom(n.b-1).isNamed(); ok {
				n.b = int32(in(Atom(n.b-1))) + 1
			}
		}
		if ok {
			x.atoms = append(x.atoms, uint32(i)<<2|which)
		}
	}
	b.mapAtoms(in)
	b.consts = slices.Clone(b.consts)
	for i, v := range b.consts {
		if v.Kind() == KindString || v.Kind() == kindInternal && (*templateSite)(v.p) != nil {
			b.consts[i] = ownStrings(v)
			x.strings = append(x.strings, int32(i))
		}
	}
	b.nameStr = nil
	b.funcs = nil
	for _, f := range fc.funcs {
		x.funcs = append(x.funcs, imageOf(f, t))
	}
	return x
}

// mapAtoms replaces the atoms that are not in the instructions.
func (b *codeBody) mapAtoms(to func(Atom) Atom) {
	list := func(l []Atom) []Atom {
		l = slices.Clone(l)
		for i, a := range l {
			l[i] = to(a)
		}
		return l
	}
	if b.extra == nil {
		return
	}
	x := *b.extra
	b.extra = &x
	x.litKeys = slices.Clone(x.litKeys)
	for i, l := range x.litKeys {
		x.litKeys[i] = list(l)
	}
	x.globalDecls = slices.Clone(x.globalDecls)
	for i, d := range x.globalDecls {
		c := *d
		c.vars, c.funcs, c.lexical = list(d.vars), list(d.funcs), list(d.lexical)
		c.annexB = list(d.annexB)
		x.globalDecls[i] = &c
	}
}

// ownStrings returns a constant like v, with strings that no other runtime
// has: they note their atoms.
func ownStrings(v Value) Value {
	own := func(v Value) Value {
		if !v.IsString() {
			return v
		}
		s := v.str()
		s.flatten()
		return strVal(&String{p: s.p, size: s.size, form: s.form})
	}
	if v.IsString() {
		return own(v)
	}
	site, c := (*templateSite)(v.p), &templateSite{}
	for _, x := range site.cooked {
		c.cooked = append(c.cooked, own(x))
	}
	for _, x := range site.raw {
		c.raw = append(c.raw, own(x))
	}
	return internalVal(unsafe.Pointer(c))
}

// fromImage returns the code of img for r.
func (r *Runtime) fromImage(img *codeImage) *funcCode {
	fc := &funcCode{codeHead: img.head}
	x := img.lazy
	if x == nil {
		x = img.full.Load()
	}
	r.fillFrom(fc, x)
	fc.img = img
	return fc
}

func (r *Runtime) fillFrom(fc *funcCode, x *funcImage) {
	fc.codeBody = x.body
	atoms := make([]Atom, len(x.names))
	for i, name := range x.names {
		atoms[i] = r.atoms.internGo(name)
	}
	out := func(a Atom) Atom {
		if a.ofImage() {
			return atoms[a&^atomLocalBit]
		}
		return a
	}
	fc.code = slices.Clone(fc.code)
	for _, at := range x.atoms {
		in := &fc.code[at>>2]
		switch at & 3 {
		case atomInA:
			in.a = int32(out(Atom(in.a)))
		case atomInB:
			in.b = int32(out(Atom(in.b)))
		case atomInB1:
			in.b = int32(out(Atom(in.b-1))) + 1
		}
	}
	fc.mapAtoms(out)
	if len(x.strings) > 0 {
		fc.consts = slices.Clone(fc.consts)
		for _, i := range x.strings {
			fc.consts[i] = ownStrings(fc.consts[i])
		}
	}
	if len(x.funcs) > 0 {
		fc.funcs = make([]*funcCode, len(x.funcs))
		for i, img := range x.funcs {
			fc.funcs[i] = r.fromImage(img)
		}
	}
	fc.frameSize, fc.bindThis, fc.special = x.frameSize, x.bindThis, x.special
	fc.lazy = x.lazy
}

// addToImage adds fc, which was compiled now with the atoms t, to its image.
func addToImage(fc *funcCode, t *atomTable) {
	img := fc.img
	if !img.full.CompareAndSwap(nil, newFuncImage(fc, t)) {
		// another runtime was faster: its functions are the same
		for i, f := range img.full.Load().funcs {
			fc.funcs[i].img = f
		}
	}
}

// scriptImage is the image of a script or module.
type scriptImage struct {
	key    imageKey
	src    string
	top    *codeImage
	module *moduleInfo
}

type imageKey struct {
	codeKey
	hash uint64 // of the text
}

// scriptImages has the images of the scripts that were compiled a second time,
// up to a limit. Few pages come again: of a script that is new only its hash
// is kept.
type scriptImages struct {
	mu   sync.Mutex
	seen map[uint64]bool
	m    map[imageKey]*scriptImage
	used []*scriptImage // the last used last
	size int            // of their texts
}

const (
	imagesKept = 16 << 20 // text of the scripts kept
	imagesSeen = 1 << 14
)

var images scriptImages

var imageSeed = maphash.MakeSeed()

// find returns the image of the script src, or whether to make one.
func (im *scriptImages) find(k imageKey, src string) (si *scriptImage, again bool) {
	im.mu.Lock()
	defer im.mu.Unlock()
	if si = im.m[k]; si != nil {
		if si.src != src {
			return nil, false
		}
		i := slices.Index(im.used, si)
		copy(im.used[i:], im.used[i+1:])
		im.used[len(im.used)-1] = si
		return si, false
	}
	h := maphash.Comparable(imageSeed, k)
	if again = im.seen[h]; !again {
		if im.seen == nil || len(im.seen) >= imagesSeen {
			im.seen = map[uint64]bool{}
		}
		im.seen[h] = true
	}
	return nil, again && len(src) <= imagesKept
}

func (im *scriptImages) add(si *scriptImage) {
	im.mu.Lock()
	defer im.mu.Unlock()
	if im.m[si.key] != nil {
		return // (another runtime was faster)
	}
	if im.m == nil {
		im.m = map[imageKey]*scriptImage{}
	}
	im.m[si.key] = si
	im.used = append(im.used, si)
	im.size += len(si.src)
	n := 0
	for im.size > imagesKept {
		im.size -= len(im.used[n].src)
		delete(im.m, im.used[n].key)
		im.used[n] = nil
		n++
	}
	im.used = im.used[n:]
}

// imageAlways has all scripts run from an image, for tests, that is made with
// atoms which no runtime has: SCOUT_JS_IMAGE=always.
var imageAlways = os.Getenv("SCOUT_JS_IMAGE") == "always"

// compileRuntime returns the runtime to compile with.
func (r *Runtime) compileRuntime() *Runtime {
	if !imageAlways {
		return r
	}
	if r.imageRuntime == nil {
		x := &Runtime{atoms: newAtomTable()}
		for range 5000 {
			x.atoms.entries = append(x.atoms.entries, atomEntry{str: emptyString})
		}
		r.imageRuntime = x
	}
	return r.imageRuntime
}
