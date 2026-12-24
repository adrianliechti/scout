//go:build !((amd64 || arm64) && (linux || darwin || windows))

package js

// There is no compiler for this platform: all is interpreted.

type jitArena struct{}

type optInst struct{}

type codeInfo struct{}

type optimState struct{}

func (*optimState) wipe() {}

func (fr *frame) notOptimized() {}

func (r *Runtime) appendPlaces(frames []*frame, _ *frame, _ int32) []*frame { return frames }

func (r *Runtime) jitCompile(fr *frame) bool { return false }

func machineEntry(*MachineFunc) uintptr { return 0 }

func (r *Runtime) runJIT(base int) (Value, bool, *Exception) {
	panic("js: no compiled code")
}
