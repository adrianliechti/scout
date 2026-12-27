package layout

import (
	"testing"
	"unsafe"
)

// A page has a box for every element and text run, and rebuilds many of them
// at a change. The allocator has classes of 768 and 896 bytes, a header of 8
// included.
func TestBoxSize(t *testing.T) {
	if unsafe.Sizeof(uintptr(0)) == 8 && unsafe.Sizeof(Box{}) > 760 {
		t.Errorf("a Box takes %d bytes, more than the 760 that fit its size class", unsafe.Sizeof(Box{}))
	}
}
