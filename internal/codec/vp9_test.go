package codec

import "testing"

func TestVP9Size(t *testing.T) {
	for _, c := range []struct {
		name          string
		data          []byte
		width, height int
	}{
		// The first bytes of libvpx's key frames.
		{"profile 0", []byte{0x82, 0x49, 0x83, 0x42, 0x00, 0x18, 0x10, 0x0d, 0x96, 0x04, 0x38, 0x24}, 386, 218},
		{"profile 1, 4:4:4", []byte{0xa2, 0x49, 0x83, 0x42, 0x00, 0x03, 0x02, 0x01, 0xb2, 0xc0, 0x47, 0x04}, 386, 218},
		{"profile 2, 10 bits", []byte{0x92, 0x49, 0x83, 0x42, 0x00, 0x0c, 0x08, 0x06, 0xcb, 0x02, 0x1c, 0x12}, 386, 218},
		{"not a key frame", []byte{0x86, 0x00, 0x40, 0x92, 0xf0, 0xa1, 0x40, 0x00, 0x00, 0x5c, 0x7f, 0xcd}, 0, 0},
		{"cut", []byte{0x82, 0x49, 0x83, 0x42, 0x00, 0x18}, 0, 0},
		{"other", []byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}, 0, 0},
		{"empty", nil, 0, 0},
	} {
		if w, h := VP9Size(c.data); w != c.width || h != c.height {
			t.Errorf("%s: %d×%d, want %d×%d", c.name, w, h, c.width, c.height)
		}
	}
}

func TestVP9Superframe(t *testing.T) {
	for _, c := range []struct {
		name string
		data []byte
		want bool
	}{
		{"two frames", []byte{0x82, 0x49, 0x86, 0xc1, 2, 1, 0xc1}, true},
		{"two frames, sizes of two bytes", []byte{0x82, 0x49, 0x86, 0xc9, 2, 0, 1, 0, 0xc9}, true},
		{"one frame", []byte{0x82, 0x49, 0xc0, 2, 0xc0}, false},
		{"no index", []byte{0x82, 0x49, 0x83, 0x42, 0x00, 0xc1}, false},
		{"cut", []byte{1, 0xc1}, false},
		{"empty", nil, false},
	} {
		if got := VP9Superframe(c.data); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}
