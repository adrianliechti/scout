#include "funcdata.h"
#include "textflag.h"

// func Call(state unsafe.Pointer, addr uintptr)
//
// (The frame is what the code, and Go's write barrier when that calls it,
// may use.)
TEXT ·Call(SB), 0, $256-16
	NO_LOCAL_POINTERS
	MOVD	state+0(FP), R19
	MOVD	addr+8(FP), R16
	CALL	(R16)
	RET
