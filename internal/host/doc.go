// Package host is what compiled WebAssembly and JavaScript need of the
// operating system: memory that machine code can be written to and run from
// (MapCode, BeginWrite, EndWrite), and memory for the stacks of compiled
// WebAssembly (MapStack). It is roomette's internal/host, cut down to those.
package host
