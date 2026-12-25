package pdf

import (
	"math"
	"slices"
	"strconv"
)

// PDF functions used for color ramps and mask transfer. Resolve them
// while reading a page and retain only the samples for painting.
type function func(float64) ([4]float64, bool)

func (d *decoder) numbers(o object, n int) []float64 {
	a := d.array(o)
	if len(a) != n {
		return nil
	}
	v := make([]float64, n)
	for i, o := range a {
		x, ok := numeric(d.resolve(o))
		if !ok {
			return nil
		}
		v[i] = x
	}
	return v
}

func (d *decoder) function(o object, outputs, depth int) function {
	if outputs < 1 || outputs > 4 || depth > 8 || !d.reserveMappings(1) {
		return nil
	}
	if parts := d.array(o); parts != nil {
		if len(parts) != outputs {
			return nil
		}
		var channels [4]function
		for i, part := range parts {
			channels[i] = d.function(part, 1, depth+1)
			if channels[i] == nil {
				return nil
			}
		}
		return func(x float64) (v [4]float64, ok bool) {
			for i := range outputs {
				c, ok := channels[i](x)
				if !ok {
					return v, false
				}
				v[i] = c[0]
			}
			return v, true
		}
	}
	f := d.dict(o)
	domain := d.numbers(f["Domain"], 2)
	switch d.number(f["FunctionType"]) {
	case 0:
		return d.sampledFunction(o, f, domain, outputs)
	case 2: // exponential interpolation (N=1 for linear)
		a, b := d.numbers(f["C0"], outputs), d.numbers(f["C1"], outputs)
		if outputs == 1 && f["C0"] == nil {
			a = []float64{0}
		}
		if outputs == 1 && f["C1"] == nil {
			b = []float64{1}
		}
		n, ok := numeric(d.resolve(f["N"]))
		if !ok || a == nil || b == nil || domain == nil {
			return nil
		}
		return func(x float64) (v [4]float64, ok bool) {
			x = min(domain[1], max(domain[0], x))
			if n != 1 {
				x = math.Pow(x, n)
			}
			for i := range a {
				v[i] = a[i] + x*(b[i]-a[i])
			}
			return v, !math.IsNaN(x) && !math.IsInf(x, 0)
		}
	case 3: // stitch functions at Bounds, rescaling each input to Encode
		fs := d.array(f["Functions"])
		if domain == nil || len(fs) < 1 || len(fs) > 256 || !d.reserveMappings(len(fs)) {
			return nil
		}
		bounds := d.numbers(f["Bounds"], len(fs)-1)
		enc := d.numbers(f["Encode"], 2*len(fs))
		if bounds == nil || enc == nil {
			return nil
		}
		bounds = append(append(domain[:1:1], bounds...), domain[1])
		parts := make([]function, len(fs))
		for i, sub := range fs {
			if bounds[i] >= bounds[i+1] {
				return nil
			}
			parts[i] = d.function(sub, outputs, depth+1)
			if parts[i] == nil {
				return nil
			}
		}
		return func(x float64) ([4]float64, bool) {
			x = min(domain[1], max(domain[0], x))
			i, _ := slices.BinarySearch(bounds[1:len(fs)], x)
			if i+1 < len(fs) && x == bounds[i+1] {
				i++
			}
			t := (x - bounds[i]) / (bounds[i+1] - bounds[i])
			return parts[i](enc[2*i] + t*(enc[2*i+1]-enc[2*i]))
		}
	case 4:
		data, err := d.streamBytes(o)
		if err != nil || len(data) > 8192 {
			return nil
		}
		l := lexer{data: data}
		ops, ok := calculator(&l, 0)
		l.skipSpace()
		if !ok || l.pos != len(data) || len(ops) == 0 {
			return nil
		}
		// Function-based shadings take (x,y). A ramp can discard y.
		if len(d.array(f["Domain"])) == 4 && ops[0].op == "pop" {
			ops = ops[1:]
			domain = d.numbers(f["Domain"], 4)
		}
		if domain == nil || !d.reserveMappings(len(data)) {
			return nil
		}
		return func(x float64) (v [4]float64, ok bool) {
			stack := [64]float64{min(domain[1], max(domain[0], x))}
			n := calculate(ops, &stack, 1)
			if n != outputs {
				return v, false
			}
			copy(v[:], stack[:n])
			return v, true
		}
	}
	return nil
}

// A one-dimensional sampled function linearly interpolates a packed
// table. Read just the two samples on either side of each requested point.
func (d *decoder) sampledFunction(o object, f dict, domain []float64, outputs int) function {
	sizes := d.array(f["Size"])
	if len(sizes) != 1 || domain == nil || domain[0] >= domain[1] || d.number(f["Order"]) > 1 {
		return nil
	}
	size, bits := d.number(sizes[0]), d.number(f["BitsPerSample"])
	if size < 1 || bits < 1 || bits > 32 {
		return nil
	}
	limits := d.numbers(f["Range"], 2*outputs)
	decode := d.numbers(f["Decode"], 2*outputs)
	if decode == nil {
		decode = limits
	}
	encode := d.numbers(f["Encode"], 2)
	if encode == nil {
		encode = []float64{0, float64(size - 1)}
	}
	if limits == nil {
		return nil
	}
	data, err := d.streamBytes(o)
	if err != nil || size > len(data)*8/bits/outputs {
		return nil
	}
	denom := float64(uint64(1)<<bits - 1)
	sample := func(i int) float64 {
		var raw uint32
		for j := i * bits; j < (i+1)*bits; j++ {
			raw = raw<<1 | uint32(data[j/8]>>(7-j%8)&1)
		}
		return float64(raw) / denom
	}
	return func(x float64) (v [4]float64, ok bool) {
		t := (min(domain[1], max(domain[0], x)) - domain[0]) / (domain[1] - domain[0])
		u := min(float64(size-1), max(0, encode[0]+t*(encode[1]-encode[0])))
		if math.IsNaN(u) {
			return v, false
		}
		left, right := int(u), min(int(u)+1, size-1)
		for i := range outputs {
			a, b := sample(left*outputs+i), sample(right*outputs+i)
			s := a + (u-float64(left))*(b-a)
			v[i] = min(limits[2*i+1], max(limits[2*i], decode[2*i]+s*(decode[2*i+1]-decode[2*i])))
		}
		return v, true
	}
}

// A bounded subset of the PDF calculator syntax. Only numeric constants,
// fixed arithmetic and forward conditionals are allowed. No names,
// variables, loops, recursion or calls to an external interpreter.
type calculation struct {
	op      string
	num     float64
	yes, no []calculation
}

func calculator(l *lexer, depth int) ([]calculation, bool) {
	l.skipSpace()
	if depth > 12 || l.pos >= len(l.data) || l.data[l.pos] != '{' {
		return nil, false
	}
	l.pos++
	var ops []calculation
	for {
		l.skipSpace()
		if l.pos >= len(l.data) || len(ops) > 512 {
			return nil, false
		}
		var op calculation
		switch l.data[l.pos] {
		case '}':
			l.pos++
			return ops, true
		case '{':
			var ok bool
			op.yes, ok = calculator(l, depth+1)
			if !ok {
				return nil, false
			}
			l.skipSpace()
			op.op = "if"
			if l.pos < len(l.data) && l.data[l.pos] == '{' {
				op.no, ok = calculator(l, depth+1)
				if !ok {
					return nil, false
				}
				op.op = "ifelse"
				l.skipSpace()
			}
			if l.readKeyword() != op.op {
				return nil, false
			}
		default:
			op.op = l.readKeyword()
			switch op.op {
			case "pop", "dup", "exch", "roll", "abs", "neg", "add", "sub", "mul", "div",
				"lt", "le", "gt", "ge", "eq", "ne", "and", "or":
			default:
				v, err := strconv.ParseFloat(op.op, 64)
				if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
					return nil, false
				}
				op.op, op.num = "", v
			}
		}
		ops = append(ops, op)
	}
}

func calculate(ops []calculation, s *[64]float64, n int) int {
	for _, op := range ops {
		switch op.op {
		case "", "dup":
			if n == len(s) || op.op == "dup" && n == 0 {
				return -1
			}
			s[n] = op.num
			if op.op == "dup" {
				s[n] = s[n-1]
			}
			n++
		case "pop", "if", "ifelse", "abs", "neg":
			if n < 1 {
				return -1
			}
			switch op.op {
			case "pop":
				n--
			case "abs":
				s[n-1] = math.Abs(s[n-1])
			case "neg":
				s[n-1] = -s[n-1]
			default:
				branch := op.yes
				if s[n-1] == 0 {
					branch = op.no
				}
				n = calculate(branch, s, n-1)
				if n < 0 {
					return -1
				}
			}
		default:
			if n < 2 {
				return -1
			}
			a, b := s[n-2], s[n-1]
			n--
			var truth bool
			switch op.op {
			case "exch":
				s[n-1], s[n] = b, a
				n++
				continue
			case "roll":
				n--
				if !(a >= 1 && a <= float64(n)) || a != math.Trunc(a) || math.Abs(b) > 1<<30 {
					return -1
				}
				part := s[n-int(a) : n]
				k := (int(b)%len(part) + len(part)) % len(part)
				slices.Reverse(part)
				slices.Reverse(part[:k])
				slices.Reverse(part[k:])
				continue
			case "add":
				s[n-1] = a + b
			case "sub":
				s[n-1] = a - b
			case "mul":
				s[n-1] = a * b
			case "div":
				s[n-1] = a / b
			case "lt":
				truth = a < b
			case "le":
				truth = a <= b
			case "gt":
				truth = a > b
			case "ge":
				truth = a >= b
			case "eq":
				truth = a == b
			case "ne":
				truth = a != b
			case "and":
				truth = a != 0 && b != 0
			case "or":
				truth = a != 0 || b != 0
			}
			switch op.op {
			case "add", "sub", "mul", "div":
				if math.IsNaN(s[n-1]) || math.IsInf(s[n-1], 0) {
					return -1
				}
			default:
				s[n-1] = 0
				if truth {
					s[n-1] = 1
				}
			}
		}
	}
	return n
}
