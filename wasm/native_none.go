//go:build !((amd64 || arm64) && (linux || darwin || windows))

package wasm

// Without a code generator for this system, all modules are interpreted.

// Interpret has modules interpreted; here they always are.
var Interpret = true

type nativeState struct{ ts []uint64 }

type nativeCode struct{}

func (m *Module) compileNative()                             {}
func (in *Instance) setupNative()                            {}
func (t *Thread) allocNative()                               { t.noNative = true }
func (t *Thread) nativeStart(*Func, int) error               { panic("wasm: no compiled code") }
func (t *Thread) nativeResume(*suspension, *Exception) error { panic("wasm: no compiled code") }
func (t *Thread) nativeAbort()                               {}

// The memory of a heap (heap.go) is Go's, held on to by its arena.

func mapArena(size int) []byte { return make([]byte, size) }

func unmapArena([]byte) {}

func describeType(*typeDef) {}
