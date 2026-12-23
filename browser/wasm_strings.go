package browser

import (
	"math"

	"github.com/adrianliechti/scout/js"
	"github.com/adrianliechti/scout/wasm"
)

// What a module's compile options provide of its imports (the JavaScript
// API's compile-time imports): with builtins 'js-string', the functions of
// module "wasm:js-string", which work on JavaScript strings, and with
// importedStringConstants the globals of the module of that name, each a
// string that its own name spells.

type wasmOptions struct {
	strings   bool
	constants *string
}

// wasmOptionsOf reads the options from arguments i on: whether there are the
// string builtins, and the module of the constants or undefined.
func wasmOptionsOf(call *js.Call, i int) (o wasmOptions) {
	o.strings = call.Arg(i).Truthy()
	if v := call.Arg(i + 1); v.IsString() {
		s := v.String()
		o.constants = &s
	}
	return
}

// wasmModule is a compiled module with its options.
type wasmModule struct {
	*wasm.Module
	opts wasmOptions
}

const (
	notProvided = iota
	providedFunc
	providedString
)

const wasmStrings = "wasm:js-string"

// provided says what the options provide for import i.
func (m *wasmModule) provided(i int) int {
	im := &m.Imports[i]
	switch {
	case m.opts.constants != nil && im.Module == *m.opts.constants && im.Kind == wasm.KindGlobal:
		return providedString
	case m.opts.strings && im.Module == wasmStrings && im.Kind == wasm.KindFunc && stringBuiltins[im.Name].fn != nil:
		return providedFunc
	}
	return notProvided
}

// module checks that m imports what the options provide as what it is.
func (o wasmOptions) module(m *wasm.Module) (*wasmModule, error) {
	wm := &wasmModule{Module: m, opts: o}
	for i := range m.Imports {
		im := &m.Imports[i]
		switch wm.provided(i) {
		case providedFunc:
			if !stringBuiltins[im.Name].sig().Matches(&im.Func) {
				return nil, &wasmError{"CompileError", `Imported builtin function "` + im.Module + `" "` + im.Name + `" has incorrect signature`}
			}
		case providedString:
			if im.Global.Mutable || im.Global.Type.OrNull() != wasm.ExternRef {
				return nil, &wasmError{"CompileError", `String constant "` + im.Name + `" is not an immutable subtype of externref`}
			}
		}
	}
	return wm, nil
}

// wasmProvided is import i of the module if its options provide it, else
// nil.
func (c *Context) wasmProvided(m *wasmModule, i int) wasm.Extern {
	im := &m.Imports[i]
	a := c.wasmAgent()
	switch m.provided(i) {
	case providedFunc:
		fn := stringBuiltins[im.Name].fn
		return im.NewHostFunc(func(_ *wasm.Thread, s []uint64) error {
			if code := fn(a, s); code != noTrap {
				return &wasm.Trap{Code: code}
			}
			return nil
		})
	case providedString:
		return wasm.NewGlobal(im.Global, a.externs.Ref(js.Str(im.Name)))
	}
	return nil
}

const noTrap wasm.TrapCode = -1

// str is the string that an externref refers to, nil for anything else.
func (a *wasmAgent) str(ref uint64) *js.String {
	v, _ := a.externs.Value(ref)
	return v.StringPtr()
}

// A stringBuiltin is a function of wasm:js-string: its signature, of the
// letters i (i32), s (externref), S (ref extern) and a (an array of i16),
// and what it does to its arguments, where it leaves the result.
type stringBuiltin struct {
	params, result string
	fn             func(a *wasmAgent, s []uint64) wasm.TrapCode
}

func (b stringBuiltin) sig() *wasm.FuncType {
	types := func(s string) []wasm.ValType {
		ts := []wasm.ValType{}
		for _, c := range s {
			switch c {
			case 'i':
				ts = append(ts, wasm.I32)
			case 's':
				ts = append(ts, wasm.ExternRef)
			case 'S':
				ts = append(ts, wasm.ExternRef.NonNull())
			case 'a':
				ts = append(ts, wasm.CharArrayRef())
			}
		}
		return ts
	}
	return &wasm.FuncType{Params: types(b.params), Results: types(b.result)}
}

var stringBuiltins = map[string]stringBuiltin{
	"cast": {"s", "S", func(a *wasmAgent, s []uint64) wasm.TrapCode {
		if a.str(s[0]) == nil {
			return wasm.TrapIllegalCast
		}
		return noTrap
	}},
	"test": {"s", "i", func(a *wasmAgent, s []uint64) wasm.TrapCode {
		s[0] = b2u(a.str(s[0]) != nil)
		return noTrap
	}},
	"fromCharCode": {"i", "S", func(a *wasmAgent, s []uint64) wasm.TrapCode {
		s[0] = a.externs.Ref(js.StringU16([]uint16{uint16(s[0])}))
		return noTrap
	}},
	"fromCodePoint": {"i", "S", func(a *wasmAgent, s []uint64) wasm.TrapCode {
		cp := uint32(s[0])
		switch {
		case cp > 0x10ffff:
			return wasm.TrapInvalidCodePoint
		case cp > 0xffff:
			s[0] = a.externs.Ref(js.StringU16([]uint16{uint16(0xd800 + (cp-0x10000)>>10), uint16(0xdc00 + cp&0x3ff)}))
		default:
			s[0] = a.externs.Ref(js.StringU16([]uint16{uint16(cp)}))
		}
		return noTrap
	}},
	"fromCharCodeArray": {"aii", "S", func(a *wasmAgent, s []uint64) wasm.TrapCode {
		if s[0] == 0 {
			return wasm.TrapNullReference
		}
		u, from, to := wasm.CharArray(s[0]), uint32(s[1]), uint32(s[2])
		if from > to || uint64(to) > uint64(len(u)) {
			return wasm.TrapArrayOutOfBounds
		}
		s[0] = a.externs.Ref(js.StringU16(u[from:to]))
		return noTrap
	}},
	"intoCharCodeArray": {"sai", "i", func(a *wasmAgent, s []uint64) wasm.TrapCode {
		str := a.str(s[0])
		switch {
		case str == nil:
			return wasm.TrapIllegalCast
		case s[1] == 0:
			return wasm.TrapNullReference
		}
		u, at := wasm.CharArray(s[1]), uint64(uint32(s[2]))
		if at+uint64(str.Len()) > uint64(len(u)) {
			return wasm.TrapArrayOutOfBounds
		}
		str.AppendU16(u[:at])
		s[0] = uint64(str.Len())
		return noTrap
	}},
	"charCodeAt": {"si", "i", func(a *wasmAgent, s []uint64) wasm.TrapCode {
		str, i := a.str(s[0]), uint32(s[1])
		switch {
		case str == nil:
			return wasm.TrapIllegalCast
		case uint64(i) >= uint64(str.Len()):
			return wasm.TrapStringOutOfBounds
		}
		s[0] = uint64(str.At(int(i)))
		return noTrap
	}},
	"codePointAt": {"si", "i", func(a *wasmAgent, s []uint64) wasm.TrapCode {
		str, i := a.str(s[0]), uint32(s[1])
		switch {
		case str == nil:
			return wasm.TrapIllegalCast
		case uint64(i) >= uint64(str.Len()):
			return wasm.TrapStringOutOfBounds
		}
		c := uint32(str.At(int(i)))
		if c&0xfc00 == 0xd800 && int(i)+1 < str.Len() {
			if d := uint32(str.At(int(i) + 1)); d&0xfc00 == 0xdc00 {
				c = 0x10000 + (c&0x3ff)<<10 + d&0x3ff
			}
		}
		s[0] = uint64(c)
		return noTrap
	}},
	"length": {"s", "i", func(a *wasmAgent, s []uint64) wasm.TrapCode {
		str := a.str(s[0])
		if str == nil {
			return wasm.TrapIllegalCast
		}
		s[0] = uint64(str.Len())
		return noTrap
	}},
	"concat": {"ss", "S", func(a *wasmAgent, s []uint64) wasm.TrapCode {
		x, y := a.str(s[0]), a.str(s[1])
		if x == nil || y == nil {
			return wasm.TrapIllegalCast
		}
		v, ok := js.Concat(x, y)
		if !ok {
			return wasm.TrapStringTooLong
		}
		s[0] = a.externs.Ref(v)
		return noTrap
	}},
	"substring": {"sii", "S", func(a *wasmAgent, s []uint64) wasm.TrapCode {
		str := a.str(s[0])
		if str == nil {
			return wasm.TrapIllegalCast
		}
		from, to := uint32(s[1]), min(uint32(s[2]), uint32(min(str.Len(), math.MaxUint32)))
		if from > to {
			from = to
		}
		s[0] = a.externs.Ref(js.StringOf(str.Substring(int(from), int(to))))
		return noTrap
	}},
	"equals": {"ss", "i", func(a *wasmAgent, s []uint64) wasm.TrapCode {
		x, y := a.str(s[0]), a.str(s[1])
		if x == nil && s[0] != 0 || y == nil && s[1] != 0 {
			return wasm.TrapIllegalCast
		}
		if x == nil || y == nil {
			s[0] = b2u(x == y)
		} else {
			s[0] = b2u(x.Equals(y))
		}
		return noTrap
	}},
	"compare": {"ss", "i", func(a *wasmAgent, s []uint64) wasm.TrapCode {
		x, y := a.str(s[0]), a.str(s[1])
		if x == nil || y == nil {
			return wasm.TrapIllegalCast
		}
		s[0] = uint64(uint32(int32(x.Compare(y))))
		return noTrap
	}},
}

func b2u(b bool) uint64 {
	if b {
		return 1
	}
	return 0
}
