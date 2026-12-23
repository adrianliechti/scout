package js

import (
	"fmt"
	"os"
	"strings"
)

// debugDisassemble makes the compiler print bytecode listings to stderr.
var debugDisassemble bool

// SetDisassemble enables printing of compiled bytecode (debugging aid).
func SetDisassemble(on bool) { debugDisassemble = on }

// InstallConsole defines minimal console.log/console.error and print
// functions writing to stdout/stderr.
func InstallConsole(r *Runtime) {
	out := func(w *os.File) nativeFn {
		return func(r *Runtime, this Value, args []Value) Value {
			parts := make([]string, len(args))
			for i, a := range args {
				if a.k == KindString {
					parts[i] = a.str().String()
				} else {
					parts[i] = Inspect(r, a)
				}
			}
			fmt.Fprintln(w, strings.Join(parts, " "))
			return Undefined
		}
	}
	console := r.NewObject()
	r.defineFunc(console, "log", 0, out(os.Stdout))
	r.defineFunc(console, "info", 0, out(os.Stdout))
	r.defineFunc(console, "warn", 0, out(os.Stderr))
	r.defineFunc(console, "error", 0, out(os.Stderr))
	r.setOwn(r.global, r.atoms.internGo("console"), objVal(console), propHidden)
	r.defineFunc(r.global, "print", 0, out(os.Stdout))
}

// Inspect returns a human-readable rendering of v (for REPLs and
// debugging). It never throws.
func Inspect(r *Runtime, v Value) string {
	var b strings.Builder
	r.inspect(&b, v, 0, map[*Object]bool{})
	return b.String()
}

func (r *Runtime) inspect(b *strings.Builder, v Value, depth int, seen map[*Object]bool) {
	switch v.k {
	case KindString:
		if depth == 0 {
			b.WriteString(v.str().String())
		} else {
			fmt.Fprintf(b, "%q", v.str().String())
		}
		return
	case KindObject:
	default:
		b.WriteString(r.safeToString(v))
		return
	}
	o := v.obj()
	if seen[o] || depth > 2 {
		if o.flags&objCallable != 0 {
			b.WriteString("[Function]")
		} else if o.class == classArray {
			b.WriteString("[Array]")
		} else {
			b.WriteString("[Object]")
		}
		return
	}
	seen[o] = true
	defer delete(seen, o)
	switch {
	case o.flags&objCallable != 0:
		fmt.Fprintf(b, "[Function: %s]", r.functionNameOf(o))
		return
	case o.class == classError:
		if i := o.shape.find(atomStack); i >= 0 && o.slots[i].k == KindString {
			b.WriteString(r.safeToString(v) + "\n" + strings.TrimRight(o.slots[i].str().String(), "\n"))
			return
		}
		b.WriteString(r.safeToString(v))
		return
	case o.class == classArray && !o.isExotic():
		b.WriteString("[")
		n := int(arrayLen(o))
		for i := 0; i < n && i < 100; i++ {
			if i > 0 {
				b.WriteString(", ")
			}
			var e Value
			ok := r.try(func() { e = r.get(o, indexAtom(uint32(i)), v) }) == nil
			if ok {
				r.inspect(b, e, depth+1, seen)
			}
		}
		if n > 100 {
			b.WriteString(", ...")
		}
		b.WriteString("]")
		return
	}
	if o.isExotic() || o.class != classObject {
		b.WriteString(r.safeToString(v))
		return
	}
	b.WriteString("{")
	first := true
	for i, e := range o.shape.entries {
		if e.flags&propEnumerable == 0 || r.atoms.isSymbol(e.key) {
			continue
		}
		if !first {
			b.WriteString(",")
		}
		first = false
		b.WriteString(" " + r.atoms.goString(e.key) + ": ")
		if e.flags&propAccessor != 0 {
			b.WriteString("[Getter/Setter]")
			continue
		}
		v := o.slots[i]
		if v.k == kindLazy {
			v = r.get(o, e.key, objVal(o))
		}
		r.inspect(b, v, depth+1, seen)
	}
	if !first {
		b.WriteString(" ")
	}
	b.WriteString("}")
}
