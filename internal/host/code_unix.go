//go:build (linux || darwin) && (amd64 || arm64) && !(darwin && arm64) && !ios

package host

import (
	"runtime"
	"unsafe"

	"golang.org/x/sys/unix"
)

// MapCode maps size bytes, writable and executable at once (MAP_JIT on
// macOS, which a hardened runtime requires). It fails where a security
// policy forbids such memory: the code is then interpreted.
func MapCode(size int) ([]byte, error) {
	flags := unix.MAP_PRIVATE | unix.MAP_ANON
	if runtime.GOOS == "darwin" {
		flags |= mapJIT
	}
	return unix.Mmap(-1, 0, size, unix.PROT_READ|unix.PROT_WRITE|unix.PROT_EXEC, flags)
}

func UnmapCode(b []byte) { unix.Munmap(b) }

// BeginWrite and EndWrite bracket writes of code. An x86 processor sees new
// code at once; an ARM64 one is told (flushICache).
func BeginWrite() {}

func EndWrite(p unsafe.Pointer, n int) { flushICache(uintptr(p), uintptr(n)) }

// MapStack maps size bytes of memory for a stack, which the system gives
// pages as they are touched.
func MapStack(size int) ([]byte, error) {
	return unix.Mmap(-1, 0, size, unix.PROT_READ|unix.PROT_WRITE, unix.MAP_PRIVATE|unix.MAP_ANON)
}

func UnmapStack(b []byte) { unix.Munmap(b) }
