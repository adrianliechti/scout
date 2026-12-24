// Package codemem has the memory for the machine code that the engine's
// compilers make: those of JavaScript (js/jit*.go, js/opt*.go) and of regular
// expressions (js/regexp/native.go).
package codemem

// arena is memory for machine code, which is freed when none of the code in
// it is used any more.
type arena struct {
	mem  []byte
	used int
	live int // bytes, of code that is still used
}

// Code is machine code that can run.
type Code struct {
	arena *arena
	size  int
}
