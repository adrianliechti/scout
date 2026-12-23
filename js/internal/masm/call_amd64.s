#include "funcdata.h"
#include "textflag.h"

// func Call(state unsafe.Pointer, addr uintptr)
//
// (The frame is what the code, and Go's write barrier when that calls it,
// may use.)
TEXT ·Call(SB), 0, $256-16
	NO_LOCAL_POINTERS
	MOVQ	state+0(FP), R12
	MOVQ	addr+8(FP), AX
	MOVQ	(TLS), R14
	CALL	AX
	RET
