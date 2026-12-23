//go:build amd64 || arm64

package host

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	kernel32                  = windows.NewLazySystemDLL("kernel32.dll")
	procFlushInstructionCache = kernel32.NewProc("FlushInstructionCache")
)

func MapCode(size int) ([]byte, error) { return virtualAlloc(size, windows.PAGE_EXECUTE_READWRITE) }

func UnmapCode(b []byte) { virtualFree(b) }

func BeginWrite() {}

func EndWrite(p unsafe.Pointer, n int) {
	procFlushInstructionCache.Call(uintptr(windows.CurrentProcess()), uintptr(p), uintptr(n))
}

func MapStack(size int) ([]byte, error) { return virtualAlloc(size, windows.PAGE_READWRITE) }

func UnmapStack(b []byte) { virtualFree(b) }

func virtualAlloc(size int, protect uint32) ([]byte, error) {
	p, err := windows.VirtualAlloc(0, uintptr(size), windows.MEM_COMMIT|windows.MEM_RESERVE, protect)
	if err != nil {
		return nil, err
	}
	// The address is not Go's memory, so it is converted without vet's
	// check for pointers kept in integers.
	return unsafe.Slice(*(**byte)(unsafe.Pointer(&p)), size), nil
}

func virtualFree(b []byte) {
	windows.VirtualFree(uintptr(unsafe.Pointer(&b[0])), 0, windows.MEM_RELEASE)
}
