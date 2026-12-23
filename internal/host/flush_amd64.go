//go:build linux || darwin || windows

package host

// An x86 processor sees what is written to code at once.
func flushICache(start, n uintptr) {}
