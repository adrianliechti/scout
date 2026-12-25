package metal

import (
	"fmt"
	"math"
	"runtime"
	"sync"
	"syscall"
	"unsafe"
)

// A small bridge for the macOS arm64 ABI. Resolve the system frameworks on
// first use, so even a binary built without cgo can use Metal. Go's Darwin
// syscall trampoline switches to the system stack and handles scheduling.
//
//go:cgo_import_dynamic scout_dlopen dlopen "/usr/lib/libSystem.B.dylib"
//go:cgo_import_dynamic scout_dlsym dlsym "/usr/lib/libSystem.B.dylib"

//go:linkname call syscall.syscall6
//go:uintptrescapes
func call(fn, a1, a2, a3, a4, a5, a6 uintptr) (uintptr, uintptr, syscall.Errno)

func trampolines() (open, sym, fp, wide, fpResult uintptr)

type object uintptr

var (
	message, getClass, register, floating, many, interval uintptr
	selectors                                             sync.Map
)

var loadMetal = sync.OnceValues(func() (func() object, error) {
	open, sym, fp, wide, fpResult := trampolines()
	floating, many, interval = fp, wide, fpResult
	const now = 2
	path := []byte("/System/Library/Frameworks/Metal.framework/Metal\x00")
	h, _, _ := call(open, uintptr(unsafe.Pointer(&path[0])), now, 0, 0, 0, 0)
	if h == 0 {
		return nil, ErrUnavailable
	}
	symbol := func(s string) uintptr {
		b := []byte(s + "\x00")
		p, _, _ := call(sym, h, uintptr(unsafe.Pointer(&b[0])), 0, 0, 0, 0)
		return p
	}
	message, getClass, register = symbol("objc_msgSend"), symbol("objc_getClass"), symbol("sel_registerName")
	create := symbol("MTLCreateSystemDefaultDevice")
	if message == 0 || getClass == 0 || register == 0 || create == 0 {
		return nil, ErrUnavailable
	}
	return func() object {
		d, _, _ := call(create, 0, 0, 0, 0, 0, 0)
		return object(d)
	}, nil
})

func class(name string) object {
	s := []byte(name + "\x00")
	c, _, _ := call(getClass, uintptr(unsafe.Pointer(&s[0])), 0, 0, 0, 0, 0)
	return object(c)
}

func sel(name string) uintptr {
	if s, ok := selectors.Load(name); ok {
		return s.(uintptr)
	}
	b := []byte(name + "\x00")
	s, _, _ := call(register, uintptr(unsafe.Pointer(&b[0])), 0, 0, 0, 0, 0)
	selectors.Store(name, s)
	return s
}

// send handles word arguments. Structs over 16 bytes (except homogeneous
// floating point aggregates) are passed indirectly. Pointer arguments are
// borrowed only for the call and converted at the call site.
//
//go:uintptrescapes
func (o object) send(name string, args ...object) object {
	if len(args) > 4 {
		var a [10]object
		copy(a[:len(args)], args)
		r, _, _ := call(many, uintptr(o), sel(name), message, uintptr(unsafe.Pointer(&a)), 0, 0)
		return object(r)
	}
	var a [4]object
	copy(a[:], args)
	r, _, _ := call(message, uintptr(o), sel(name), uintptr(a[0]), uintptr(a[1]), uintptr(a[2]), uintptr(a[3]))
	return object(r)
}

func (o object) seconds(name string) float64 {
	r, _, _ := call(interval, uintptr(o), sel(name), message, 0, 0, 0)
	return math.Float64frombits(uint64(r))
}

func (o object) floats(name string, values ...float32) {
	var f [4]uint64
	for i, v := range values {
		f[i] = uint64(math.Float32bits(v))
	}
	o.fp(name, f)
}

func (o object) fp(name string, f [4]uint64) {
	call(floating, uintptr(o), sel(name), message, uintptr(unsafe.Pointer(&f)), 0, 0)
}

func flag(b bool) object {
	if b {
		return 1
	}
	return 0
}

func (o object) retain() object { return o.send("retain") }
func (o object) release() {
	if o != 0 {
		o.send("release")
	}
}
func alloc(name string) object { return class(name).send("new") }

func pool() object {
	runtime.LockOSThread()
	return alloc("NSAutoreleasePool")
}

func (p object) drain() {
	p.send("drain")
	runtime.UnlockOSThread()
}

func nsString(s string) object {
	b := []byte(s + "\x00")
	return class("NSString").send("stringWithUTF8String:", object(unsafe.Pointer(&b[0])))
}

func (s object) text() string {
	if s == 0 {
		return ""
	}
	n := s.send("lengthOfBytesUsingEncoding:", 4) // NSUTF8StringEncoding
	return string(s.send("UTF8String").memory(int(n)))
}

// memory views storage owned by Objective-C, never the Go heap. Its owner
// must remain alive for the duration of the access.
func (p object) memory(n int) []byte {
	return unsafe.Slice(*(**byte)(unsafe.Pointer(&p)), n)
}

func metalError(op string, err object) error {
	if err == 0 {
		return fmt.Errorf("metal: %s failed", op)
	}
	return fmt.Errorf("metal: %s: %s", op, err.send("localizedDescription").text())
}

func (device object) library(source string) (object, error) {
	opt := alloc("MTLCompileOptions")
	defer opt.release()
	opt.send("setFastMathEnabled:", 0)
	var err object
	lib := device.send("newLibraryWithSource:options:error:", nsString(source), opt, object(unsafe.Pointer(&err)))
	if lib == 0 {
		return 0, metalError("compile shader", err)
	}
	return lib, nil
}

func (b object) bytes(n int) []byte { return b.send("contents").memory(n) }

func (device object) buffer(n int) object {
	b := device.send("newBufferWithLength:options:", object(max(n, 4)), 0)
	if b == 0 {
		panic(fmt.Sprintf("metal: could not allocate a %d byte buffer", n))
	}
	return b
}
