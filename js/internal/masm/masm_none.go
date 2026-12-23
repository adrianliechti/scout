//go:build !amd64 && !arm64

package masm

// Supported says that there is an assembler for this architecture.
const Supported = false

func (a *Asm) patch(at, to int, kind uint8) bool { return false }
