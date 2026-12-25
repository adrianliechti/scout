#include "textflag.h"

// These entries are called by the runtime with the C ABI.
TEXT open<>(SB), NOSPLIT|NOFRAME, $0
    JMP scout_dlopen(SB)

TEXT sym<>(SB), NOSPLIT|NOFRAME, $0
    JMP scout_dlsym(SB)

// Metal setters taking one to four floats or doubles, including MTLClearColor.
// The receiver and selector are already in R0 and R1.
TEXT fp<>(SB), NOSPLIT|NOFRAME, $0
    FLDPD 0(R3), (F0, F1)
    FLDPD 16(R3), (F2, F3)
    JMP (R2)

// Blits take more arguments than fit in the six-word syscall wrapper.
// The first eight words go in registers, the rest on the C stack.
TEXT wide<>(SB), NOSPLIT, $0
    MOVD R2, R9
    MOVD R3, R10
    LDP 0(R10), (R2, R3)
    LDP 16(R10), (R4, R5)
    LDP 32(R10), (R6, R7)
    SUB $32, RSP
    LDP 48(R10), (R11, R12)
    STP (R11, R12), 0(RSP)
    LDP 64(R10), (R11, R12)
    STP (R11, R12), 16(RSP)
    CALL (R9)
    ADD $32, RSP
    RET

// A CFTimeInterval result is returned in D0. Pass its bits through the
// integer syscall trampoline.
TEXT interval<>(SB), NOSPLIT, $0
    CALL (R2)
    FMOVD F0, R0
    RET

TEXT ·trampolines(SB), NOSPLIT, $0-40
    MOVD $open<>(SB), R0
    MOVD R0, open+0(FP)
    MOVD $sym<>(SB), R0
    MOVD R0, sym+8(FP)
    MOVD $fp<>(SB), R0
    MOVD R0, fp+16(FP)
    MOVD $wide<>(SB), R0
    MOVD R0, wide+24(FP)
    MOVD $interval<>(SB), R0
    MOVD R0, fpResult+32(FP)
    RET
