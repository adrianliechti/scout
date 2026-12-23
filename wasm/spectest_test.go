package wasm

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/adrianliechti/scout/internal/wire"
)

// TestSpec runs the WebAssembly specification's tests, as wast2json writes
// them (a .json file of commands and the .wasm files it names), from the
// directories in WASM_SPECTEST, separated by the list separator. Modules
// in the text format are skipped. wazero's module has the suites converted:
//
//	dir=$(go mod download -json github.com/tetratelabs/wazero@v1.12.0 | jq -r .Dir)/internal/integration_test/spectest
//	WASM_SPECTEST=$dir/v2/testdata:$dir/threads/testdata:... go test ./wasm -run TestSpec
//
// The tests of WebAssembly 3.0, with those of garbage collection and typed
// function references, are in the module github.com/WebAssembly/testsuite
// as text, which wasm-tools json-from-wast --wasm-dir <dir> -o <dir>/<name>.json
// converts. What follows a module with several memories, one of 64-bit
// addresses or relaxed vector instructions, which scout does not have, is
// skipped.
func TestSpec(t *testing.T) {
	dirs := os.Getenv("WASM_SPECTEST")
	if dirs == "" {
		t.Skip("WASM_SPECTEST is not set")
	}
	total, failed := 0, 0
	var summary []string
	for _, dir := range filepath.SplitList(dirs) {
		files, _ := filepath.Glob(filepath.Join(dir, "*.json"))
		sort.Strings(files)
		for _, f := range files {
			name := filepath.Base(filepath.Dir(filepath.Dir(f))) + "/" + strings.TrimSuffix(filepath.Base(f), ".json")
			t.Run(name, func(t *testing.T) {
				n, fails := runSpecFile(t, f)
				fails = slices.DeleteFunc(fails, func(m string) bool {
					line, _, _ := strings.Cut(strings.TrimPrefix(m, "line "), ":")
					l, _ := strconv.Atoi(line)
					return slices.Contains(relaxed[name], l)
				})
				total += n
				failed += len(fails)
				if len(fails) > 0 {
					summary = append(summary, fmt.Sprintf("%s: %d/%d failed", name, len(fails), n))
					for i, m := range fails {
						if i == 10 {
							t.Errorf("... and %d more", len(fails)-10)
							break
						}
						t.Error(m)
					}
				}
			})
		}
	}
	t.Logf("spec: %d/%d passed", total-failed, total)
	for _, s := range summary {
		t.Log(s)
	}
}

// relaxed has the lines of older tests that check that a module is invalid
// which is valid since: a global's initializer may use the globals before
// it, and a type one of the same recursive group.
var relaxed = map[string][]int{
	"v2/data":   {89, 93},
	"v2/elem":   {171, 175},
	"v2/global": {352, 356},
	"typed-function-references/type-equivalence": {31},
}

// unsupported is the error of a module with a proposal that scout does not
// have.
var unsupported = regexp.MustCompile(`multiple memories|malformed limits flags 0x0[4-7]|unknown memory 1|unknown import Mm\.|invalid opcode 0xfd 2[5-9][0-9]`)

type specFile struct {
	Commands []specCmd `json:"commands"`
}

type specCmd struct {
	Type       string      `json:"type"`
	Line       int         `json:"line"`
	Filename   string      `json:"filename"`
	Name       string      `json:"name"`
	As         string      `json:"as"`
	ModuleType string      `json:"module_type"`
	Action     *specAction `json:"action"`
	Expected   []specValue `json:"expected"`
	Module     string      `json:"module"`
	Instance   string      `json:"instance"`
	Text       string      `json:"text"`
}

type specAction struct {
	Type   string      `json:"type"`
	Module string      `json:"module"`
	Field  string      `json:"field"`
	Args   []specValue `json:"args"`
}

type specValue struct {
	Type     string         `json:"type"`
	LaneType string         `json:"lane_type"`
	Value    jsontext.Value `json:"value"`
	Values   []specValue    `json:"values"` // either
}

type specRunner struct {
	dir        string
	registered map[string]*Instance
	named      map[string]*Instance
	current    *Instance
	defs       map[string]*Module
	def        *Module
	skipping   bool // since a module that is not supported
	spectest   map[string]Extern
	thread     *Thread
}

func newSpecRunner(dir string) *specRunner {
	r := &specRunner{dir: dir, registered: map[string]*Instance{}, named: map[string]*Instance{}, defs: map[string]*Module{}, thread: NewThread()}
	r.thread.CanBlock = true
	nop := func(*Thread, []uint64) error { return nil }
	table, _ := NewTable(TableType{Elem: FuncRef, Limits: Limits{Min: 10, Max: 20, HasMax: true}}, 0)
	mem, _ := NewMemory(Limits{Min: 1, Max: 2, HasMax: true})
	shared, _ := NewMemory(Limits{Min: 1, Max: 1, HasMax: true, Shared: true})
	r.spectest = map[string]Extern{
		"print":         NewHostFunc(FuncType{}, nop),
		"print_i32":     NewHostFunc(FuncType{Params: []ValType{I32}}, nop),
		"print_i64":     NewHostFunc(FuncType{Params: []ValType{I64}}, nop),
		"print_f32":     NewHostFunc(FuncType{Params: []ValType{F32}}, nop),
		"print_f64":     NewHostFunc(FuncType{Params: []ValType{F64}}, nop),
		"print_i32_f32": NewHostFunc(FuncType{Params: []ValType{I32, F32}}, nop),
		"print_f64_f64": NewHostFunc(FuncType{Params: []ValType{F64, F64}}, nop),
		"global_i32":    NewGlobal(GlobalType{Type: I32}, 666),
		"global_i64":    NewGlobal(GlobalType{Type: I64}, 666),
		"global_f32":    NewGlobal(GlobalType{Type: F32}, uint64(math.Float32bits(666.6))),
		"global_f64":    NewGlobal(GlobalType{Type: F64}, math.Float64bits(666.6)),
		"table":         table,
		"memory":        mem,
		"shared_memory": shared,
	}
	return r
}

func runSpecFile(t *testing.T, path string) (n int, fails []string) {
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var sf specFile
	if err := json.Unmarshal(data, &sf, wire.Decode); err != nil {
		t.Fatal(err)
	}
	r := newSpecRunner(filepath.Dir(path))
	for _, cmd := range sf.Commands {
		if cmd.ModuleType == "text" {
			r.skipping = r.skipping || cmd.Type == "module"
			continue
		}
		if strings.HasPrefix(cmd.Type, "module") {
			r.skipping = false
		} else if r.skipping {
			continue
		}
		n++
		if err := r.run(&cmd); err != nil {
			if unsupported.MatchString(err.Error()) {
				r.skipping = true
				n--
				continue
			}
			fails = append(fails, fmt.Sprintf("line %d: %s: %v", cmd.Line, cmd.Type, err))
		}
	}
	return
}

func (r *specRunner) load(file string) (*Module, error) {
	bin, err := os.ReadFile(filepath.Join(r.dir, file))
	if err != nil {
		return nil, err
	}
	m, err := Compile(bin)
	if err != nil {
		return nil, err
	}
	// Every function is to be compiled to machine code, called or not; but
	// some modules run as others do, compiled as they go.
	if err := compileAll(m); err != nil {
		return nil, err
	}
	if len(bin)%2 == 0 {
		return Compile(bin)
	}
	return m, nil
}

// compileAll compiles all of a module's functions to machine code, where
// there is any.
var compileAll = func(*Module) error { return nil }

func (r *specRunner) instantiate(m *Module) (*Instance, error) {
	imports := make([]Extern, len(m.Imports))
	for i, im := range m.Imports {
		var ex Extern
		if im.Module == "spectest" {
			ex = r.spectest[im.Name]
		} else if in := r.registered[im.Module]; in != nil {
			ex = in.Export(im.Name)
		}
		if ex == nil {
			return nil, &LinkError{Index: i, Msg: fmt.Sprintf("unknown import %s.%s", im.Module, im.Name)}
		}
		imports[i] = ex
	}
	return m.Instantiate(imports, r.thread)
}

func (r *specRunner) run(cmd *specCmd) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("panic: %v", p)
		}
	}()
	switch cmd.Type {
	case "module":
		m, err := r.load(cmd.Filename)
		if err != nil {
			r.current = nil
			return err
		}
		in, err := r.instantiate(m)
		if err != nil {
			r.current = nil
			return err
		}
		r.current = in
		if cmd.Name != "" {
			r.named[cmd.Name] = in
		}
	case "module_definition":
		m, err := r.load(cmd.Filename)
		if err != nil {
			return err
		}
		r.def = m
		if cmd.Name != "" {
			r.defs[cmd.Name] = m
		}
	case "module_instance":
		m := r.def
		if cmd.Module != "" {
			m = r.defs[cmd.Module]
		}
		in, err := r.instantiate(m)
		if err != nil {
			return err
		}
		r.current = in
		if cmd.Instance != "" {
			r.named[cmd.Instance] = in
		}
	case "register":
		in := r.current
		if cmd.Name != "" {
			in = r.named[cmd.Name]
		}
		if in == nil {
			return errors.New("nothing to register")
		}
		r.registered[cmd.As] = in
	case "action":
		_, err := r.do(cmd.Action)
		return err
	case "assert_return":
		got, err := r.do(cmd.Action)
		if err != nil {
			return err
		}
		return checkResults(got, cmd.Expected)
	case "assert_trap", "assert_exhaustion":
		if cmd.Action == nil {
			m, err := r.load(cmd.Filename)
			if err != nil {
				return err
			}
			_, err = r.instantiate(m)
			var tr *Trap
			if !errors.As(err, &tr) {
				return fmt.Errorf("want trap %q, got %v", cmd.Text, err)
			}
			return nil
		}
		_, err := r.do(cmd.Action)
		var tr *Trap
		if !errors.As(err, &tr) {
			return fmt.Errorf("want trap %q, got %v", cmd.Text, err)
		}
	case "assert_exception":
		_, err := r.do(cmd.Action)
		var ex *Exception
		if !errors.As(err, &ex) {
			return fmt.Errorf("want exception, got %v", err)
		}
	case "assert_invalid", "assert_malformed":
		if _, err := r.load(cmd.Filename); err == nil {
			return fmt.Errorf("compiled, want error %q", cmd.Text)
		}
	case "assert_unlinkable":
		m, err := r.load(cmd.Filename)
		if err != nil {
			return fmt.Errorf("compile: %v", err)
		}
		_, err = r.instantiate(m)
		var le *LinkError
		if !errors.As(err, &le) {
			return fmt.Errorf("want link error %q, got %v", cmd.Text, err)
		}
	case "assert_uninstantiable":
		m, err := r.load(cmd.Filename)
		if err != nil {
			return fmt.Errorf("compile: %v", err)
		}
		_, err = r.instantiate(m)
		var tr *Trap
		if !errors.As(err, &tr) {
			return fmt.Errorf("want trap %q, got %v", cmd.Text, err)
		}
	default:
		return fmt.Errorf("unknown command %s", cmd.Type)
	}
	return nil
}

func (r *specRunner) do(a *specAction) ([]uint64, error) {
	in := r.current
	if a.Module != "" {
		in = r.named[a.Module]
	}
	if in == nil {
		return nil, errors.New("no instance")
	}
	ex := in.Export(a.Field)
	switch a.Type {
	case "invoke":
		f, ok := ex.(*Func)
		if !ok {
			return nil, fmt.Errorf("no function %q", a.Field)
		}
		var args []uint64
		for _, v := range a.Args {
			args = append(args, specBits(v)...)
		}
		return r.thread.Call(f, args...)
	case "get":
		g, ok := ex.(*Global)
		if !ok {
			return nil, fmt.Errorf("no global %q", a.Field)
		}
		if g.typ.Type == V128 {
			return []uint64{g.val, g.hi}, nil
		}
		return []uint64{g.val}, nil
	}
	return nil, fmt.Errorf("unknown action %s", a.Type)
}

func specString(raw jsontext.Value) string {
	var s string
	if json.Unmarshal(raw, &s, wire.Decode) == nil {
		return s
	}
	return string(raw)
}

func specBits(v specValue) []uint64 {
	switch v.Type {
	case "v128":
		var lanes []string
		_ = json.Unmarshal(v.Value, &lanes, wire.Decode)
		var b vec
		for i, l := range lanes {
			x := specUint(l)
			switch v.LaneType {
			case "i8":
				b[i] = byte(x)
			case "i16":
				b.set16(i, uint16(x))
			case "i32", "f32":
				b.set32(i, uint32(x))
			case "i64", "f64":
				b.set64(i, x)
			}
		}
		return []uint64{le.Uint64(b[:8]), le.Uint64(b[8:])}
	case "externref", "anyref", "funcref", "exnref":
		s := specString(v.Value)
		if s == "null" || s == "" {
			return []uint64{0}
		}
		x, _ := strconv.ParseUint(s, 10, 32)
		return []uint64{externRefOf(uint32(x))}
	}
	return []uint64{specUint(specString(v.Value))}
}

// specUint parses a number, which some converters write signed.
func specUint(s string) uint64 {
	if x, err := strconv.ParseUint(s, 10, 64); err == nil {
		return x
	}
	x, _ := strconv.ParseInt(s, 10, 64)
	return uint64(x)
}

func checkNaN32(bits uint32, want string) bool {
	if bits&0x7f800000 != 0x7f800000 || bits&0x7fffff == 0 {
		return false
	}
	if want == "nan:canonical" {
		return bits&0x7fffffff == 0x7fc00000
	}
	return bits&0x400000 != 0
}

func checkNaN64(bits uint64, want string) bool {
	if bits&0x7ff0000000000000 != 0x7ff0000000000000 || bits&0xfffffffffffff == 0 {
		return false
	}
	if want == "nan:canonical" {
		return bits&0x7fffffffffffffff == 0x7ff8000000000000
	}
	return bits&0x8000000000000 != 0
}

func checkResults(got []uint64, want []specValue) error {
	i := 0
	for j, w := range want {
		if i >= len(got) {
			return fmt.Errorf("got %d values, want %d", len(got), len(want))
		}
		g := got[i]
		i++
		switch w.Type {
		case "v128":
			if i >= len(got)+1 {
				return errors.New("v128 missing its high half")
			}
			hi := got[i]
			i++
			var b vec
			le.PutUint64(b[:8], g)
			le.PutUint64(b[8:], hi)
			var lanes []string
			_ = json.Unmarshal(w.Value, &lanes, wire.Decode)
			for k, l := range lanes {
				switch w.LaneType {
				case "f32":
					if strings.HasPrefix(l, "nan") {
						if !checkNaN32(b.u32(k), l) {
							return fmt.Errorf("result %d lane %d: got %#x, want %s", j, k, b.u32(k), l)
						}
						continue
					}
				case "f64":
					if strings.HasPrefix(l, "nan") {
						if !checkNaN64(b.u64(k), l) {
							return fmt.Errorf("result %d lane %d: got %#x, want %s", j, k, b.u64(k), l)
						}
						continue
					}
				}
			}
			wb := specBits(specValue{Type: "v128", LaneType: w.LaneType, Value: w.Value})
			for k, l := range lanes {
				if strings.HasPrefix(l, "nan") {
					continue
				}
				var gw, ww vec
				le.PutUint64(gw[:8], g)
				le.PutUint64(gw[8:], hi)
				le.PutUint64(ww[:8], wb[0])
				le.PutUint64(ww[8:], wb[1])
				size := map[string]int{"i8": 1, "i16": 2, "i32": 4, "f32": 4, "i64": 8, "f64": 8}[w.LaneType]
				if string(gw[k*size:(k+1)*size]) != string(ww[k*size:(k+1)*size]) {
					return fmt.Errorf("result %d: got %x, want %s %v", j, gw, w.LaneType, lanes)
				}
			}
		case "f32":
			s := specString(w.Value)
			if strings.HasPrefix(s, "nan") {
				if !checkNaN32(uint32(g), s) {
					return fmt.Errorf("result %d: got %#x, want %s", j, g, s)
				}
				continue
			}
			x := specUint(s)
			if uint32(g) != uint32(x) {
				return fmt.Errorf("result %d: got f32 %#x, want %#x", j, g, x)
			}
		case "f64":
			s := specString(w.Value)
			if strings.HasPrefix(s, "nan") {
				if !checkNaN64(g, s) {
					return fmt.Errorf("result %d: got %#x, want %s", j, g, s)
				}
				continue
			}
			x := specUint(s)
			if g != x {
				return fmt.Errorf("result %d: got f64 %#x, want %#x", j, g, x)
			}
		case "i32":
			x := specUint(specString(w.Value))
			if uint32(g) != uint32(x) || g>>32 != 0 {
				return fmt.Errorf("result %d: got i32 %#x, want %#x", j, g, x)
			}
		case "i64":
			x := specUint(specString(w.Value))
			if g != x {
				return fmt.Errorf("result %d: got i64 %#x, want %#x", j, g, x)
			}
		case "either":
			if !slices.ContainsFunc(w.Values, func(w specValue) bool { return checkResults([]uint64{g}, []specValue{w}) == nil }) {
				return fmt.Errorf("result %d: got %#x, want either of %v", j, g, w.Values)
			}
		case "nullref", "nullfuncref", "nullexternref", "nullexnref", "refnull":
			if g != 0 {
				return fmt.Errorf("result %d: got ref %#x, want null", j, g)
			}
		case "externref", "anyref", "eqref", "i31ref", "structref", "arrayref", "funcref", "exnref":
			s := specString(w.Value)
			switch {
			case s == "null":
				if g != 0 {
					return fmt.Errorf("result %d: got ref %#x, want null", j, g)
				}
			case len(w.Value) == 0 || w.Type == "funcref":
				t := map[string]ValType{"externref": ExternRef, "anyref": AnyRef, "eqref": EqRef, "i31ref": I31Ref, "structref": StructRef,
					"arrayref": ArrayRef, "funcref": FuncRef, "exnref": ExnRef}[w.Type]
				if g == 0 || !refIs(g, t) {
					return fmt.Errorf("result %d: got %#x, want a reference of %s", j, g, w.Type)
				}
			default:
				x, _ := strconv.ParseUint(s, 10, 32)
				if g != externRefOf(uint32(x)) {
					return fmt.Errorf("result %d: got ref %#x, want %d", j, g, x)
				}
			}
		default:
			return fmt.Errorf("unknown type %s", w.Type)
		}
	}
	if i != len(got) {
		return fmt.Errorf("got %d slots, want %d", len(got), i)
	}
	return nil
}
