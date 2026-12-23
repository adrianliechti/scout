//go:build !((amd64 || arm64) && (linux || darwin || windows))

package wasm

// Without a code generator for this system, all modules are interpreted.

// Interpret has modules interpreted; here they always are.
var Interpret = true

type nativeState struct{ ts []uint64 }

type nativeCode struct{}

func (m *Module) compileNative()                             {}
func (m *Module) address(int) uintptr                        { return 0 }
func (in *Instance) setupNative()                            {}
func (t *Thread) allocNative()                               { t.noNative = true }
func (t *Thread) nativeStart(*Func, int) error               { panic("wasm: no compiled code") }
func (t *Thread) nativeResume(*suspension, *Exception) error { panic("wasm: no compiled code") }
func (t *Thread) nativeAbort()                               {}
func (t *Thread) nativeTop()                                 {}

// Direct is for compiled code only.
type Direct struct{}

func DirectCode() uintptr                   { return 0 }
func (t *Thread) Direct(f *Func) *Direct    { return nil }
func (d *Direct) TopWord() *uint64          { return nil }
func (d *Direct) Finish() ([]uint64, error) { return nil, nil }

// The memory of a heap (heap.go) is Go's, held on to by its arena.

func mapArena(size int) []byte { return make([]byte, size) }

func unmapArena([]byte) {}

func describeType(*typeDef) {}
