//go:build !((amd64 || arm64) && (linux || darwin || windows))

package regexp

// There is no compiler for this platform: all is interpreted.

type native struct{}

type nativeState struct{}

func compileNative(*Regexp, bool) *native { return nil }

func (m *Machine) releaseNative() {}

func (m *Machine) execNative(*Regexp, *native, string, []uint16, int, bool, func()) []int {
	panic("regexp: no compiled code")
}
