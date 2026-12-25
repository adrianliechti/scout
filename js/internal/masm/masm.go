// Package masm is the assembler of the JavaScript engine's compiler
// (js/jit*.go): a small set of operations that x86-64 and ARM64 both have,
// each a machine instruction or a few. It has no register allocation and no
// optimizations; the compiler decides what is in which register.
//
// Registers have roles rather than names. Four are the compiled code's
// context (State, Base, Frame, Caches), T0 to T3 are scratch, P0 up to
// NumP-1 more hold values for longer. The assembler uses registers of its
// own for what an instruction cannot encode, so every operand may be any
// register, offset or immediate.
package masm

import (
	"encoding/binary"
	"errors"
)

// R is a general register, F a floating-point one.
type (
	R uint8
	F uint8
)

// Cond is the condition of a comparison of integers.
type Cond uint8

const (
	EQ Cond = iota
	NE
	LT // signed
	GE
	LE
	GT
	LO // unsigned
	HS
	LS
	HI
)

// FCond is the condition of a comparison of floats. The N conditions are
// the negations: they hold for NaN too.
type FCond uint8

const (
	FEQ FCond = iota
	FNE
	FLT
	FNLT
	FLE
	FNLE
	FGT
	FNGT
	FGE
	FNGE
)

// Not returns the opposite of c.
func (c FCond) Not() FCond { return c ^ 1 }

// Not returns the opposite of c.
func (c Cond) Not() Cond { return c ^ 1 }

// Rounding is how RoundF rounds.
type Rounding uint8

const (
	Floor Rounding = iota
	Ceil
	Truncate
)

// Label is a place in the code, bound at most once.
type Label int32

type fixup struct {
	at    int32
	label Label
	kind  uint8
}

// Asm assembles code that can be put anywhere, but at once.
type Asm struct {
	b      []byte
	labels []int32 // offset, -1 until bound
	fixups []fixup
}

// Reset empties the assembler for other code.
func (a *Asm) Reset() {
	a.b, a.labels, a.fixups = a.b[:0], a.labels[:0], a.fixups[:0]
}

// ResetFor starts a new function with estimates for the code size in
// bytes, label count and branch fixups. Replace undersized buffers
// before emitting anything so there is no old code to copy.
func (a *Asm) ResetFor(code, labels, fixups int) {
	a.Reset()
	if cap(a.b) < code {
		a.b = make([]byte, 0, code)
	}
	if cap(a.labels) < labels {
		a.labels = make([]int32, 0, labels)
	}
	if cap(a.fixups) < fixups {
		a.fixups = make([]fixup, 0, fixups)
	}
}

// A Mark is a state of the assembler that BackTo returns to: what it
// assembled since is gone, and so are the labels made since. Older ones must
// not have been bound meanwhile.
type Mark struct{ b, labels, fixups int }

func (a *Asm) Mark() Mark { return Mark{len(a.b), len(a.labels), len(a.fixups)} }
func (a *Asm) BackTo(m Mark) {
	a.b, a.labels, a.fixups = a.b[:m.b], a.labels[:m.labels], a.fixups[:m.fixups]
}

// Pos is how many bytes of code there are.
func (a *Asm) Pos() int { return len(a.b) }

// NewLabel returns a label to bind later.
func (a *Asm) NewLabel() Label {
	a.labels = append(a.labels, -1)
	return Label(len(a.labels) - 1)
}

// Bind puts l here.
func (a *Asm) Bind(l Label) {
	if a.labels[l] >= 0 {
		panic("masm: label bound twice")
	}
	a.labels[l] = int32(len(a.b))
}

// Offset is where l is bound (-1: nowhere).
func (a *Asm) Offset(l Label) int { return int(a.labels[l]) }

func (a *Asm) fix(l Label, kind uint8) {
	a.fixups = append(a.fixups, fixup{int32(len(a.b)), l, kind})
}

// Word puts a word of data here, where no code gets to.
func (a *Asm) Word(w uint32) { a.b = binary.LittleEndian.AppendUint32(a.b, w) }

// WordTo is Word for how far l is from here.
func (a *Asm) WordTo(l Label) {
	a.fix(l, fixWord)
	a.Word(0)
}

// fixWord is the fixup of WordTo.
const fixWord = 0xff

var errFar = errors.New("masm: a branch is too far")

// Finish resolves the branches and returns the code, which is the
// assembler's until Reset.
func (a *Asm) Finish() ([]byte, error) {
	for _, f := range a.fixups {
		to := a.labels[f.label]
		if to < 0 {
			return nil, errors.New("masm: a label is not bound")
		}
		if f.kind == fixWord {
			binary.LittleEndian.PutUint32(a.b[f.at:], uint32(to-f.at))
			continue
		}
		if !a.patch(int(f.at), int(to), f.kind) {
			return nil, errFar
		}
	}
	return a.b, nil
}
