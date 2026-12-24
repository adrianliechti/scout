package js

import (
	"strconv"
	"sync"
	"sync/atomic"
	"unsafe"

	"github.com/adrianliechti/scout/js/parser"
)

// Atom is an interned property key: a string, a symbol or an array index.
// Atoms with the high bit set encode array indices 0..2^31-1 directly.
type Atom uint32

const atomIndexBit Atom = 1 << 31

// Predefined atoms. Their numbering is identical in every Runtime.
const (
	atomInvalid Atom = iota
	atomEmpty
	atomLength
	atomPrototype
	atomConstructor
	atomName
	atomMessage
	atomStack
	atomCause
	atomErrors
	atomToString
	atomValueOf
	atomValue
	atomWritable
	atomEnumerable
	atomConfigurable
	atomGet
	atomSet
	atomDone
	atomNext
	atomReturn
	atomThrow
	atomThen
	atomCatch
	atomFinally
	atomResolve
	atomReject
	atomCall
	atomApply
	atomArguments
	atomCaller
	atomCallee
	atomUndefined
	atomNaN
	atomInfinity
	atomIndex
	atomInput
	atomGroups
	atomIndices
	atomLastIndex
	atomSource
	atomFlags
	atomRaw
	atomJoin
	atomSize
	atomAdd
	atomHas
	atomDelete
	atomKeys
	atomProto
	atomToJSON
	atomEval
	atomDefault
	atomGlobalThis
	atomAnonymous
	atomExec
	atomObject
	atomFunction
	atomArray
	atomString
	atomNumber
	atomBoolean
	atomSymbol
	atomBigInt
	atomError
	atomPromise
	atomLineNumber
	atomColumnNumber
	atomFileName
	atomPrepareStackTrace
	atomStackTraceLimit
	atomGlobal
	atomUnicode
	atomUnicodeSets
	atomIgnoreCase
	atomMultiline
	atomDotAll
	atomSticky
	atomHasIndices
	atomError2 // "error"
	atomSuppressed
	atomFulfilled
	atomRejected
	atomStatus
	atomReason
	atomNamespace // "*namespace*"
	atomThis
	atomNewTarget
	atomHome
	atomFuncSelf
	atomVarObj
	atomSpecies2
	atomUse
	atomDisposed
	atomLastString

	// well-known symbols (created in this order by newAtomTable)
	symAsyncIterator
	symHasInstance
	symIsConcatSpreadable
	symIterator
	symMatch
	symMatchAll
	symReplace
	symSearch
	symSpecies
	symSplit
	symToPrimitive
	symToStringTag
	symUnscopables
	symDispose
	symAsyncDispose
	atomFirstDynamic
)

var predefinedAtomNames = [...]string{
	atomInvalid: "", atomEmpty: "", atomLength: "length", atomPrototype: "prototype",
	atomConstructor: "constructor", atomName: "name", atomMessage: "message", atomStack: "stack",
	atomCause: "cause", atomErrors: "errors", atomToString: "toString", atomValueOf: "valueOf",
	atomValue: "value", atomWritable: "writable", atomEnumerable: "enumerable",
	atomConfigurable: "configurable", atomGet: "get", atomSet: "set", atomDone: "done",
	atomNext: "next", atomReturn: "return", atomThrow: "throw", atomThen: "then",
	atomCatch: "catch", atomFinally: "finally", atomResolve: "resolve", atomReject: "reject",
	atomCall: "call", atomApply: "apply", atomArguments: "arguments", atomCaller: "caller",
	atomCallee: "callee", atomUndefined: "undefined", atomNaN: "NaN", atomInfinity: "Infinity",
	atomIndex: "index", atomInput: "input", atomGroups: "groups", atomIndices: "indices",
	atomLastIndex: "lastIndex", atomSource: "source", atomFlags: "flags", atomRaw: "raw",
	atomJoin: "join", atomSize: "size", atomAdd: "add", atomHas: "has", atomDelete: "delete",
	atomKeys: "keys", atomProto: "__proto__", atomToJSON: "toJSON", atomEval: "eval",
	atomDefault: "default", atomGlobalThis: "globalThis", atomAnonymous: "anonymous",
	atomExec: "exec", atomObject: "Object", atomFunction: "Function", atomArray: "Array",
	atomString: "String", atomNumber: "Number", atomBoolean: "Boolean", atomSymbol: "Symbol",
	atomBigInt: "BigInt", atomError: "Error", atomPromise: "Promise",
	atomLineNumber: "lineNumber", atomColumnNumber: "columnNumber", atomFileName: "fileName",
	atomPrepareStackTrace: "prepareStackTrace", atomStackTraceLimit: "stackTraceLimit",
	atomGlobal: "global", atomUnicode: "unicode", atomUnicodeSets: "unicodeSets",
	atomIgnoreCase: "ignoreCase", atomMultiline: "multiline", atomDotAll: "dotAll",
	atomSticky: "sticky", atomHasIndices: "hasIndices", atomError2: "error",
	atomSuppressed: "suppressed", atomFulfilled: "fulfilled", atomRejected: "rejected",
	atomStatus: "status", atomReason: "reason", atomNamespace: "*namespace*",
	atomThis: "this", atomNewTarget: "new.target", atomHome: "<home>", atomFuncSelf: "<func>",
	atomVarObj: "<varobj>", atomSpecies2: "species", atomUse: "use", atomDisposed: "disposed",
	atomLastString: "",
}

var wellKnownSymbolNames = []string{
	"Symbol.asyncIterator", "Symbol.hasInstance", "Symbol.isConcatSpreadable", "Symbol.iterator",
	"Symbol.match", "Symbol.matchAll", "Symbol.replace", "Symbol.search", "Symbol.species",
	"Symbol.split", "Symbol.toPrimitive", "Symbol.toStringTag", "Symbol.unscopables",
	"Symbol.dispose", "Symbol.asyncDispose",
}

// Symbol is a JavaScript symbol value.
type Symbol struct {
	desc    *String // nil when undefined
	atom    Atom
	key     *String // registry key for Symbol.for symbols
	private bool    // private name (#x)
	hidden  bool    // host-internal key: not listed, never shown to proxy traps
	// private methods / accessors attached to a private name (only on the
	// name's value, never on the atom table's Symbol: newPrivateSymbol)
	privMethod *Object
	privGet    *Object
	privSet    *Object
}

type atomEntry struct {
	str *String
	sym *Symbol
	// index holds the array index for string atoms that are canonical
	// array indices >= 2^31 (index atoms below that are encoded directly).
	index    uint32
	hasIndex bool
}

// Atoms live in two tables. The process-global table holds the predefined
// atoms, the well-known symbols and every name used by shareable compiled
// code (Compile); its entries are immutable once published, so bytecode
// referring to them can be shared by all runtimes. Each runtime has a local
// table (atomLocalBit set) for names created at run time and for symbols.
const atomLocalBit Atom = 1 << 30

const (
	gatomChunkBits = 12
	gatomChunkSize = 1 << gatomChunkBits
	gatomMaxChunks = 1 << 14 // 64M global atoms
)

type globalAtomTable struct {
	mu     sync.Mutex
	m      sync.Map // string -> Atom
	n      atomic.Uint32
	chunks [gatomMaxChunks]atomic.Pointer[[gatomChunkSize]atomEntry]
}

var gatoms = newGlobalAtomTable()

func newGlobalAtomTable() *globalAtomTable {
	g := &globalAtomTable{}
	for i := Atom(0); i < atomLastString; i++ {
		s := sharedString(predefinedAtomNames[i])
		if i >= atomLength {
			if _, dup := g.m.Load(predefinedAtomNames[i]); !dup {
				g.m.Store(predefinedAtomNames[i], i)
				s.atom = i
			}
		}
		g.publish(atomEntry{str: s})
	}
	g.m.Store("", atomEmpty)
	g.publish(atomEntry{str: emptyString}) // atomLastString placeholder
	for _, name := range wellKnownSymbolNames {
		a := Atom(g.n.Load())
		g.publish(atomEntry{sym: &Symbol{desc: sharedString(name), atom: a}})
	}
	if Atom(g.n.Load()) != atomFirstDynamic {
		panic("atom table mismatch")
	}
	return g
}

// publish appends an entry (caller holds mu, or is initializing).
func (g *globalAtomTable) publish(e atomEntry) Atom {
	n := g.n.Load()
	ci := n >> gatomChunkBits
	ch := g.chunks[ci].Load()
	if ch == nil {
		ch = new([gatomChunkSize]atomEntry)
		g.chunks[ci].Store(ch)
	}
	ch[n&(gatomChunkSize-1)] = e
	g.n.Store(n + 1)
	return Atom(n)
}

func (g *globalAtomTable) entry(a Atom) *atomEntry {
	return &g.chunks[a>>gatomChunkBits].Load()[a&(gatomChunkSize-1)]
}

func (g *globalAtomTable) lookup(key string) (Atom, bool) {
	if v, ok := g.m.Load(key); ok {
		return v.(Atom), true
	}
	return 0, false
}

// intern returns the global atom for key, creating it.
func (g *globalAtomTable) intern(key string) Atom {
	if idx, ok := isArrayIndexString(key); ok && idx < uint32(atomIndexBit) {
		return Atom(idx) | atomIndexBit
	}
	if a, ok := g.lookup(key); ok {
		return a
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if a, ok := g.lookup(key); ok {
		return a
	}
	s := sharedString(key)
	if !parser.IsASCII(key) {
		s = newStringU16(parser.DecodeWTF8(key))
		s.shared = true
	}
	e := atomEntry{str: s}
	if idx, ok := isArrayIndexString(key); ok {
		e.index, e.hasIndex = idx, true
	}
	a := Atom(g.n.Load())
	s.atom = a
	g.publish(e)
	g.m.Store(key, a)
	return a
}

type atomTable struct {
	m       map[string]Atom   // local atoms and cached global lookups
	recent  [recentAtoms]Atom // where find looks first
	entries []atomEntry       // local atoms
	// builtins > 0 while builtins are created: their names go to the
	// global table, so that shared code (Compile) using them later finds
	// the same atoms
	builtins int
}

const recentAtoms = 1 << 11

// recentAt returns the place in atomTable.recent of a string, which
// its ends decide.
func recentAt(key string) uint64 {
	p, n := unsafe.Pointer(unsafe.StringData(key)), len(key)
	var h uint64
	switch {
	case n >= 8:
		h = *(*uint64)(p)*0x9e3779b97f4a7c15 ^ *(*uint64)(unsafe.Add(p, n-8))
	case n >= 4:
		h = uint64(*(*uint32)(p))<<32 | uint64(*(*uint32)(unsafe.Add(p, n-4)))
	case n > 0:
		h = uint64(key[0])<<16 | uint64(key[n/2])<<8 | uint64(key[n-1])
	}
	return (h ^ uint64(n)) * 0x9e3779b97f4a7c15 >> (64 - 11)
}

// find returns the atom of a string (in WTF-8), if there is one: most have
// been asked for before.
func (t *atomTable) find(key string) (Atom, bool) {
	at := &t.recent[recentAt(key)]
	if a := *at; a != atomInvalid {
		if s := t.entry(a).str; s.n == len(key) && !s.isWide() && s.ascii() == key {
			return a, true
		}
	}
	a, ok := t.m[key]
	if !ok {
		if a, ok = gatoms.lookup(key); !ok {
			return 0, false
		}
		t.m[gatoms.entry(a).key()] = a // (key may be a part of something large)
	}
	*at = a
	return a, true
}

// key returns the table key (WTF-8) of a string atom.
func (e *atomEntry) key() string {
	if e.str == nil {
		return ""
	}
	e.str.flatten()
	if !e.str.isWide() {
		return e.str.ascii()
	}
	return e.str.WTF8()
}

func newAtomTable() *atomTable {
	return &atomTable{m: make(map[string]Atom, 64), entries: make([]atomEntry, 0, 32)}
}

// entry returns the table entry of a non-index atom.
func (t *atomTable) entry(a Atom) *atomEntry {
	if a&atomLocalBit != 0 {
		return &t.entries[a&^atomLocalBit]
	}
	return gatoms.entry(a)
}

func (t *atomTable) newSymbol(desc *String) *Symbol {
	s := &Symbol{desc: desc}
	s.atom = Atom(len(t.entries)) | atomLocalBit
	t.entries = append(t.entries, atomEntry{sym: s})
	return s
}

// isArrayIndexString parses a canonical array index (0..2^32-2).
func isArrayIndexString(s string) (uint32, bool) {
	n := len(s)
	if n == 0 || n > 10 || s[0] > '9' {
		return 0, false
	}
	if s[0] == '0' {
		return 0, n == 1
	}
	var v uint64
	for i := 0; i < n; i++ {
		c := s[i]
		if c < '0' || c > '9' {
			return 0, false
		}
		v = v*10 + uint64(c-'0')
	}
	if v >= 0xffffffff {
		return 0, false
	}
	return uint32(v), true
}

// intern returns the atom for a string.
func (t *atomTable) intern(s *String) Atom {
	if s.atom != 0 {
		return s.atom
	}
	s.flatten()
	var key string
	if !s.isWide() {
		key = s.ascii()
		if idx, ok := isArrayIndexString(key); ok && idx < uint32(atomIndexBit) {
			return Atom(idx) | atomIndexBit
		}
	} else {
		key = s.WTF8()
	}
	if a, ok := t.find(key); ok {
		if !s.shared {
			s.atom = a
		}
		return a
	}
	a := Atom(len(t.entries)) | atomLocalBit
	e := atomEntry{str: s}
	if !s.isWide() {
		if idx, ok := isArrayIndexString(key); ok {
			e.index, e.hasIndex = idx, true
		}
	}
	if s.shared {
		// keep a private copy so that the entry can cache nothing shared
		e.str = &String{p: s.p, n: s.n, form: s.form}
	}
	e.str.atom = a
	t.entries = append(t.entries, e)
	t.m[key] = a
	if !s.shared {
		s.atom = a
	}
	return a
}

// lookup returns the atom for s if it already exists.
func (t *atomTable) lookup(s *String) (Atom, bool) {
	if s.atom != 0 {
		return s.atom, true
	}
	s.flatten()
	var a Atom
	var ok bool
	if !s.isWide() {
		key := s.ascii()
		if idx, ok := isArrayIndexString(key); ok && idx < uint32(atomIndexBit) {
			return Atom(idx) | atomIndexBit, true
		}
		a, ok = t.find(key)
	} else {
		a, ok = t.find(s.WTF8())
	}
	if ok && !s.shared {
		s.atom = a
	}
	return a, ok
}

func (t *atomTable) internGo(s string) Atom {
	if a, ok := t.find(s); ok {
		return a
	}
	if t.builtins > 0 {
		return gatoms.intern(s) // builtin names: a finite set
	}
	return t.intern(NewString(s))
}

// internShared interns a name from a process-wide finite set (host class
// and member names): unless this runtime already has a local atom for it,
// the atom is created in the global table so that other runtimes reuse it.
func (t *atomTable) internShared(s string) Atom {
	if a, ok := t.m[s]; ok {
		return a
	}
	return gatoms.intern(s)
}

func indexAtom(i uint32) Atom { return Atom(i) | atomIndexBit }

func (a Atom) isIndex() bool { return a&atomIndexBit != 0 }

func (a Atom) index() uint32 { return uint32(a &^ atomIndexBit) }

// arrayIndex reports whether a is an array index and returns it.
func (t *atomTable) arrayIndex(a Atom) (uint32, bool) {
	if a&atomIndexBit != 0 {
		return uint32(a &^ atomIndexBit), true
	}
	e := t.entry(a)
	return e.index, e.hasIndex
}

func (t *atomTable) isSymbol(a Atom) bool {
	return a&atomIndexBit == 0 && t.entry(a).sym != nil
}

// toString returns the string form of a (symbols return their description).
func (t *atomTable) toString(a Atom) *String {
	if a&atomIndexBit != 0 {
		return intString(int64(a &^ atomIndexBit))
	}
	e := t.entry(a)
	if e.sym != nil {
		if e.sym.desc == nil {
			return emptyString
		}
		return e.sym.desc
	}
	return e.str
}

// toValue converts an atom to a string or symbol value.
func (t *atomTable) toValue(a Atom) Value {
	if a&atomIndexBit != 0 {
		return strVal(intString(int64(a &^ atomIndexBit)))
	}
	e := t.entry(a)
	if e.sym != nil {
		return symVal(e.sym)
	}
	return strVal(e.str)
}

func (t *atomTable) symbol(a Atom) *Symbol {
	if a&atomIndexBit != 0 {
		return nil
	}
	return t.entry(a).sym
}

// goString returns a printable Go string for an atom.
// startsUpper reports whether the string atom a starts with an ASCII
// capital letter, without converting it.
func (t *atomTable) startsUpper(a Atom) bool {
	if a&atomIndexBit != 0 {
		return false
	}
	e := t.entry(a)
	if e.sym != nil || e.str == nil || e.str.Len() == 0 {
		return false
	}
	c := e.str.At(0)
	return c >= 'A' && c <= 'Z'
}

func (t *atomTable) goString(a Atom) string {
	if a&atomIndexBit != 0 {
		return strconv.FormatUint(uint64(a&^atomIndexBit), 10)
	}
	e := t.entry(a)
	if e.sym != nil {
		if e.sym.desc == nil {
			return "Symbol()"
		}
		return "Symbol(" + e.sym.desc.String() + ")"
	}
	return e.str.String()
}
