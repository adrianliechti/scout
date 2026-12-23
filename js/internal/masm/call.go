//go:build amd64 || arm64

package masm

import "unsafe"

// Call runs the code at addr with State set to state, until it leaves
// (Leave). The code runs on the goroutine's stack and may use 64 bytes of
// it; it may change every register but the stack and frame pointers, Go's g
// and, on ARM64, the platform's. While it runs the goroutine cannot be
// preempted, so that neither a phase of the garbage collector begins nor
// does its stack move.
func Call(state unsafe.Pointer, addr uintptr)
