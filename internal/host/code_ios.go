package host

import (
	"unsafe"

	"golang.org/x/sys/unix"
)

// Go also selects darwin files for iOS. Use the interpreters here, without
// mapping executable memory or importing macOS's JIT symbols.
func MapCode(int) ([]byte, error)  { return nil, unix.ENOTSUP }
func UnmapCode([]byte)             {}
func BeginWrite()                  {}
func EndWrite(unsafe.Pointer, int) {}

// WebAssembly uses ordinary writable memory for its heap even when interpreted.
func MapStack(size int) ([]byte, error) {
	return unix.Mmap(-1, 0, size, unix.PROT_READ|unix.PROT_WRITE, unix.MAP_PRIVATE|unix.MAP_ANON)
}

func UnmapStack(b []byte) { unix.Munmap(b) }
