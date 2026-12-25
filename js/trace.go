package js

import (
	"strconv"
	"strings"
	"sync"
)

// Trace, when set, receives one line per native call, and per computed
// property read (o[k]) or "in" test on a host object, made by a page's
// scripts (the embedder's builtin scripts are left out): what a page
// probes, as "r1 get Navigator[\"webdriver\"] => false" or
// "r1 call Navigator.get userAgent() => \"...\"", where r1 names the realm.
// It is a debugging aid: set it before scripts run, and do not call back
// into the runtime from it. Values are summarized without side effects.
var Trace func(line string)

var (
	traceMu     sync.Mutex
	traceRealms = map[*realm]int{}
)

func (r *Runtime) traceSummary(v Value) string {
	switch v.Kind() {
	case KindUndefined:
		return "undefined"
	case KindNull:
		return "null"
	case KindBool:
		if v.BoolValue() {
			return "true"
		}
		return "false"
	case KindNumber:
		return strconv.FormatFloat(v.num(), 'g', -1, 64)
	case KindString:
		s := v.str().String()
		if len(s) > 120 {
			s = s[:120] + "…"
		}
		return strconv.Quote(s)
	case KindObject:
		o := v.obj()
		if o.closure() != nil {
			return "fn:" + r.functionNameOf(o)
		}
		if _, ok := o.internal().(*nativeFunc); ok {
			return "native:" + r.functionNameOf(o)
		}
		if o.class == classArray {
			n := arrayLen(o)
			elems := o.elements()
			if n > 0 && int(n) <= len(elems) {
				var sb strings.Builder
				ok := true
				for _, e := range elems[:n] {
					if !e.IsNumber() || e.num() < 9 || e.num() > 126 || e.num() != float64(int(e.num())) {
						ok = false
						break
					}
					sb.WriteByte(byte(e.num()))
				}
				if ok && n > 3 {
					t := sb.String()
					if len(t) > 600 {
						t = t[:600] + "…"
					}
					return "[chars " + strconv.Itoa(int(n)) + ": " + strconv.Quote(t) + "]"
				}
			}
			var parts []string
			for i := int64(0); i < int64(n) && i < 12; i++ {
				if int(i) < len(elems) {
					parts = append(parts, r.traceSummary(elems[i]))
				}
			}
			return "[Array " + strconv.Itoa(int(n)) + ": " + strings.Join(parts, ",") + "]"
		}
		return "[" + o.ConstructorName() + "]"
	}
	return "kind" + strconv.Itoa(int(v.Kind()))
}

func (r *Runtime) traceHost(o *Object) bool {
	if o.class == classProxy {
		if t, _, ok := o.ProxyTarget(); ok && t != nil {
			return t.ConstructorName() == "Window"
		}
		return false
	}
	return o == r.global || o.hclass() != nil || o.isExotic() && o.class != classArray || o.ConstructorName() == "Window"
}

func (r *Runtime) traceName(o *Object) string {
	if o.class == classProxy {
		if t, _, ok := o.ProxyTarget(); ok && t != nil {
			return "WindowProxy"
		}
	}
	return o.ConstructorName()
}

// traceFrom reports whether the innermost script frame is page code (not
// the browser's own builtin scripts), with a realm tag.
func (r *Runtime) traceFrom() (string, bool) {
	frames := r.allFrames()
	for i := len(frames) - 1; i >= 0; i-- {
		if c := frames[i].code; c != nil {
			if c.source != nil && c.source.builtin {
				return "", false
			}
			break
		}
	}
	traceMu.Lock()
	id, ok := traceRealms[r.realm]
	if !ok {
		id = len(traceRealms) + 1
		traceRealms[r.realm] = id
	}
	traceMu.Unlock()
	return "r" + strconv.Itoa(id) + " ", true
}

func (r *Runtime) traceNative(f *Object, this Value, args []Value, v Value) {
	tag, ok := r.traceFrom()
	if !ok {
		return
	}
	var b strings.Builder
	b.WriteString(tag)
	b.WriteString("call ")
	if this.IsObject() {
		b.WriteString(this.obj().ConstructorName())
		b.WriteByte('.')
	}
	b.WriteString(r.functionNameOf(f))
	b.WriteByte('(')
	for i, a := range args {
		if i > 0 {
			b.WriteByte(',')
		}
		if i == 4 {
			b.WriteString("…")
			break
		}
		b.WriteString(r.traceSummary(a))
	}
	b.WriteString(") => ")
	b.WriteString(r.traceSummary(v))
	Trace(b.String())
}

func (r *Runtime) traceGet(op string, o *Object, key Atom, v Value) {
	if !r.traceHost(o) || r.atoms.isSymbol(key) {
		return
	}
	tag, ok := r.traceFrom()
	if !ok {
		return
	}
	Trace(tag + op + " " + r.traceName(o) + "[" + strconv.Quote(r.atoms.goString(key)) + "] => " + r.traceSummary(v))
}
