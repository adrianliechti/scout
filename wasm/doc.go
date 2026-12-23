// Package wasm is a WebAssembly runtime in pure Go: it decodes and
// validates modules, and compiles their functions to machine code or
// interprets them.
//
// It has WebAssembly 3.0 but for memories of 64-bit addresses, several
// memories and the relaxed vector instructions: structs and arrays (garbage
// collection), typed function references, exceptions (try_table,
// throw_ref), tail calls and extended constant expressions, and what 2.0
// has. It also has threads (shared memories and atomics) and the legacy
// exceptions (try, catch, delegate, rethrow).
//
// # Compiling
//
// Compile decodes a module, validates it and compiles each function in one
// pass. The compiled code works on the slots of a function's frame: its
// locals, then one slot for each position of its operand stack. Like the
// compiler of roomette's kernel, the pass keeps a local or a constant on
// the operand stack as such until something needs it in its slot, so that
// local.get costs nothing, an instruction reads a local or takes a
// constant directly, and the instruction that computes a value for
// local.set writes the local. A comparison followed by br_if or if becomes
// one compare-and-branch instruction.
//
// # Machine code
//
// On x86-64 and ARM64, under Linux, macOS and Windows, functions run as
// machine code (native.go, native_amd64.go, native_arm64.go), made as
// roomette does its kernel: from the instructions above, each to a few
// machine instructions on the same frames, in code that runs on a stack of
// its own and leaves for the host through the thread's state block, with a
// word that says why and from where (exitWord). Compile only prepares it: a
// function is compiled at its first call (native_code.go).
//
// Before that, small functions that it calls go into it (inline.go), and
// the values that it uses most get registers, by the webs of its slots
// (regs.go). Every access of the memory is checked but where a check before
// has shown that it is inside (known.go). Vector instructions are SSE, up to
// 4.2, AVX's encodings of them, and NEON (native_simd_*.go). Structs and
// arrays are allocated, read and written without the host, and their types
// tested (native_gc_*.go).
//
// Compiled functions call each other directly, those of other instances
// too, and machine code of the embedder's can call them (Thread.Direct). The
// code leaves for the host to call anything else, for what is rare (the
// instructions on tables, a memory that grows, waiting on one, an allocation
// that finds no room), to throw and to trap. The host finds the frames of
// compiled code from their return addresses, to unwind exceptions through
// them. Where code cannot be compiled, or Interpret is set
// (SCOUT_WASM_INTERPRET), the interpreter runs it.
//
// # The heap
//
// Structs and arrays are not Go's: they have a heap of their own (Heap),
// outside of the memory that Go's collector knows, with a collector that
// marks what code and the embedder can reach. Threads, tables and globals
// belong to a heap, and what they have in common are its objects; a heap is
// one agent's, whose code runs one at a time.
//
// # Running
//
// A Module is instantiated with its imports as objects (Func, Table,
// Memory, Global, Tag), not by name. A Thread runs code: its frames and
// values live on its own stacks, so a call of code from code does not use
// the Go stack, and a thread can be suspended in a host function and
// resumed later (Thread.Start, ErrSuspend, Thread.Resume), which is what
// JavaScript Promise Integration needs. A host function may call into code
// again on the thread it was called on.
//
// Traps are *Trap errors. Exceptions are *Exception errors: a host
// function returns one to throw it into code, which may catch it, and an
// exception that code does not catch is the error of the call.
//
// References are numbers, 0 is null: a function's is Heap.FuncRef, and a
// struct's or an array's is its address. The embedder's values (anyref and
// externref) have the numbers that Externs gives them.
package wasm
