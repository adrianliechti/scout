//go:build (amd64 || arm64) && (linux || darwin || windows)

package js

import (
	"fmt"
	"os"
	"strings"
	"sync"
)

// # Profiles of compiled code
//
// Go's profiler has compiled code as one entry, runtime._ExternalCode. With
// SCOUT_JS_PERF=ops in the environment, /tmp/perf-<pid>.map tells Linux's perf
// (perf record -e cpu-clock, perf report --sort symbol) which instruction of
// which function it is, and with SCOUT_JS_PERF=functions which function. (As
// V8 has it with --perf-basic-prof.)

var jitPerf = os.Getenv("SCOUT_JS_PERF")

// A perfMark says what the code from at on is for.
type perfMark struct {
	at   int
	name string
}

var perfMap struct {
	sync.Mutex
	f *os.File
}

// mark notes that the code from here on is for the instruction at pc, or if
// late what that has out of the way.
func (c *jitCompiler) mark(pc int, late bool) {
	if jitPerf != "ops" {
		return
	}
	at := c.a.Pos()
	for n := len(c.marks); n > 0 && c.marks[n-1].at >= at; n-- { // (inlineCall went back)
		c.marks = c.marks[:n-1]
	}
	name := fmt.Sprintf("%s:%d:%v", perfName(c.fc), pc, c.fc.code[pc].op)
	if late {
		name += ":late"
	}
	c.marks = append(c.marks, perfMark{at, name})
}

func perfName(fc *funcCode) string {
	name := fc.name
	if name == "" {
		name = fc.inferred
	}
	line, _ := fc.position(0)
	return fmt.Sprintf("js:%s:%d", strings.ReplaceAll(name, " ", "_"), line)
}

// writePerf adds code at base to the map.
func writePerf(base uintptr, size int, name string, marks []perfMark) {
	p := &perfMap
	p.Lock()
	defer p.Unlock()
	if p.f == nil {
		var err error
		if p.f, err = os.Create(fmt.Sprintf("/tmp/perf-%d.map", os.Getpid())); err != nil {
			jitPerf = ""
			return
		}
	}
	marks = append([]perfMark{{0, name}}, marks...)
	for i, m := range marks {
		end := size
		if i+1 < len(marks) {
			end = marks[i+1].at
		}
		if end > m.at {
			fmt.Fprintf(p.f, "%x %x %s\n", base+uintptr(m.at), end-m.at, m.name)
		}
	}
}
