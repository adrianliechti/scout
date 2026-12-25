package intl

import (
	"math"
	"math/big"
	"strconv"
	"strings"
)

// Decimal is an exact decimal number: Digits (no leading or trailing
// zeros) × 10^(Exp - len(Digits)), so the first digit stands for
// 10^(Exp-1). Zero has no digits.
type Decimal struct {
	Neg      bool
	Digits   []byte // '0'..'9'
	Exp      int
	NaN, Inf bool
}

// FromFloat converts a float64 through its shortest round-tripping
// decimal form, as ICU formats doubles.
func FromFloat(f float64) Decimal {
	var d Decimal
	switch {
	case math.IsNaN(f):
		d.NaN = true
		return d
	case math.IsInf(f, 0):
		d.Inf, d.Neg = true, f < 0
		return d
	}
	d.Neg = math.Signbit(f)
	if f == 0 {
		return d
	}
	s := strconv.FormatFloat(math.Abs(f), 'e', -1, 64) // 1.2345e+03
	mant, exp, _ := strings.Cut(s, "e")
	e, _ := strconv.Atoi(exp)
	d.Digits = []byte(strings.Replace(mant, ".", "", 1))
	d.Exp = e + 1
	d.trim()
	return d
}

// FromInt converts a decimal integer string (a BigInt) with optional sign.
func FromInt(s string) Decimal {
	var d Decimal
	if strings.HasPrefix(s, "-") {
		d.Neg, s = true, s[1:]
	}
	d.Digits = []byte(s)
	d.Exp = len(s)
	d.trim()
	return d
}

// ParseDecimal implements ToIntlMathematicalValue for a StringNumericLiteral
// after JS whitespace trimming. Preserve all significant digits within the
// Number range. BigInt inputs go through FromInt and have no such limits.
func ParseDecimal(s string) (Decimal, bool) {
	var d Decimal
	if s == "" {
		return d, true
	}
	if len(s) > 2 && s[0] == '0' && strings.ContainsRune("xXoObB", rune(s[1])) {
		base := map[byte]int{'x': 16, 'X': 16, 'o': 8, 'O': 8, 'b': 2, 'B': 2}[s[1]]
		if s[2] == '-' || s[2] == '+' {
			return d, false
		}
		n, ok := new(big.Int).SetString(s[2:], base)
		if !ok {
			return d, false
		}
		if n.BitLen() >= 1024 {
			if v, _ := n.Float64(); math.IsInf(v, 1) {
				return Decimal{Inf: true}, true
			}
		}
		return FromInt(n.String()), true
	}
	switch s[0] {
	case '-':
		d.Neg, s = true, s[1:]
	case '+':
		s = s[1:]
	}
	if s == "Infinity" {
		return Decimal{Inf: true, Neg: d.Neg}, true
	}
	mant := s
	var exp int64
	if i := strings.IndexAny(s, "eE"); i >= 0 {
		mant = s[:i]
		e := s[i+1:]
		neg := strings.HasPrefix(e, "-")
		if neg || strings.HasPrefix(e, "+") {
			e = e[1:]
		}
		if e == "" {
			return Decimal{}, false
		}
		// Beyond the mantissa length plus the binary64 range, only the
		// sign of the exponent matters. Still validate every digit.
		limit := int64(len(mant)) + 324
		for i := 0; i < len(e); i++ {
			if e[i] < '0' || e[i] > '9' {
				return Decimal{}, false
			}
			if exp < limit {
				exp = exp*10 + int64(e[i]-'0')
			}
		}
		if neg {
			exp = -exp
		}
	}
	ip, fp, _ := strings.Cut(mant, ".")
	if ip == "" && fp == "" || !allDigits(ip) || !allDigits(fp) {
		return Decimal{}, false
	}
	d.Digits = []byte(ip + fp)
	d.Exp = len(ip)
	d.trim()
	if len(d.Digits) == 0 {
		return d, true
	}
	exp += int64(d.Exp)
	// Exp counts positions before the decimal point. Only the two
	// boundary decades need a conversion to decide overflow or zero.
	if exp > 309 {
		return Decimal{Inf: true, Neg: d.Neg}, true
	}
	if exp < -323 {
		return Decimal{Neg: d.Neg}, true
	}
	if exp == 309 || exp == -323 {
		v, _ := strconv.ParseFloat(s, 64)
		if math.IsInf(v, 1) || v == 0 {
			return Decimal{Neg: d.Neg, Inf: v != 0}, true
		}
	}
	d.Exp = int(exp)
	return d, true
}

func allDigits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func (d *Decimal) trim() {
	i := 0
	for i < len(d.Digits) && d.Digits[i] == '0' {
		i++
	}
	d.Digits = d.Digits[i:]
	d.Exp -= i
	j := len(d.Digits)
	for j > 0 && d.Digits[j-1] == '0' {
		j--
	}
	d.Digits = d.Digits[:j]
	if len(d.Digits) == 0 {
		d.Exp = 0
	}
}

// IsZero reports whether d is (positive or negative) zero.
func (d Decimal) IsZero() bool { return !d.NaN && !d.Inf && len(d.Digits) == 0 }

// Magnitude is the power of ten of the first digit (0 for zero).
func (d Decimal) Magnitude() int {
	if len(d.Digits) == 0 {
		return 0
	}
	return d.Exp - 1
}

// Shift multiplies by 10^n.
func (d Decimal) Shift(n int) Decimal {
	if len(d.Digits) > 0 {
		d.Exp += n
	}
	return d
}

// digitAt returns the digit for 10^p.
func (d Decimal) digitAt(p int) byte {
	i := d.Exp - 1 - p
	if i < 0 || i >= len(d.Digits) {
		return 0
	}
	return d.Digits[i] - '0'
}

// Cmp compares |a| and |b|.
func cmpAbs(a, b Decimal) int {
	if len(a.Digits) == 0 || len(b.Digits) == 0 {
		switch {
		case len(a.Digits) == len(b.Digits):
			return 0
		case len(a.Digits) == 0:
			return -1
		}
		return 1
	}
	if a.Exp != b.Exp {
		if a.Exp < b.Exp {
			return -1
		}
		return 1
	}
	return strings.Compare(string(a.Digits), string(b.Digits))
}

// Cmp compares a and b (neither NaN).
func Cmp(a, b Decimal) int {
	switch {
	case a.Inf && b.Inf:
		if a.Neg == b.Neg {
			return 0
		}
	case a.Inf:
		if a.Neg {
			return -1
		}
		return 1
	case b.Inf:
		if b.Neg {
			return 1
		}
		return -1
	}
	az, bz := a.IsZero(), b.IsZero()
	switch {
	case az && bz:
		return 0
	case az:
		if b.Neg {
			return 1
		}
		return -1
	case bz:
		if a.Neg {
			return -1
		}
		return 1
	case a.Neg != b.Neg:
		if a.Neg {
			return -1
		}
		return 1
	}
	c := cmpAbs(a, b)
	if a.Neg {
		return -c
	}
	return c
}

// RoundingMode is an ECMA-402 rounding mode.
type RoundingMode string

// roundUp tells whether rounding away the digits below position p of d
// moves |d| up, given the remainder: cmpHalf <0 below a half, 0 a half,
// >0 above; exact: no remainder at all.
func (m RoundingMode) roundUp(neg bool, lastOdd bool, exact bool, cmpHalf int) bool {
	if exact {
		return false
	}
	switch m {
	case "ceil":
		return !neg
	case "floor":
		return neg
	case "expand":
		return true
	case "trunc":
		return false
	case "halfCeil":
		return cmpHalf > 0 || cmpHalf == 0 && !neg
	case "halfFloor":
		return cmpHalf > 0 || cmpHalf == 0 && neg
	case "halfTrunc":
		return cmpHalf > 0
	case "halfEven":
		return cmpHalf > 0 || cmpHalf == 0 && lastOdd
	}
	return cmpHalf >= 0 // halfExpand
}

// RoundAt rounds d to a multiple of 10^p.
func (d Decimal) RoundAt(p int, mode RoundingMode) Decimal {
	if d.NaN || d.Inf || len(d.Digits) == 0 {
		return d
	}
	keep := d.Exp - p // digits kept
	if keep >= len(d.Digits) {
		return d
	}
	var rest []byte
	var kept []byte
	if keep > 0 {
		kept = append([]byte(nil), d.Digits[:keep]...)
		rest = d.Digits[keep:]
	} else {
		// all digits go; the remainder is 0.000ddd of the unit
		rest = append([]byte(strings.Repeat("0", -keep)), d.Digits...)
	}
	cmpHalf := 0
	switch {
	case rest[0] > '5':
		cmpHalf = 1
	case rest[0] < '5':
		cmpHalf = -1
	default:
		for _, c := range rest[1:] {
			if c != '0' {
				cmpHalf = 1
				break
			}
		}
	}
	exact := true
	for _, c := range rest {
		if c != '0' {
			exact = false
			break
		}
	}
	lastOdd := len(kept) > 0 && (kept[len(kept)-1]-'0')%2 == 1
	out := Decimal{Neg: d.Neg}
	if mode.roundUp(d.Neg, lastOdd, exact, cmpHalf) {
		// add one unit at position p
		i := len(kept) - 1
		for i >= 0 && kept[i] == '9' {
			kept[i] = '0'
			i--
		}
		if i < 0 {
			kept = append([]byte{'1'}, kept...)
			out.Exp = p + len(kept)
		} else {
			kept[i]++
			out.Exp = p + len(kept)
		}
	} else {
		out.Exp = p + len(kept)
	}
	out.Digits = kept
	out.trim()
	return out
}

// RoundIncrement rounds d to a multiple of inc × 10^p.
func (d Decimal) RoundIncrement(p int, inc int, mode RoundingMode) Decimal {
	if inc <= 1 {
		return d.RoundAt(p, mode)
	}
	if d.NaN || d.Inf || len(d.Digits) == 0 {
		return d
	}
	// the value as an integer count of 10^q units, q below every digit
	q := min(d.Exp-len(d.Digits), p)
	m := new(big.Int)
	m.SetString(string(d.Digits)+strings.Repeat("0", d.Exp-len(d.Digits)-q), 10)
	unit := new(big.Int).Mul(big.NewInt(int64(inc)), new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(p-q)), nil))
	quo, rem := new(big.Int).QuoRem(m, unit, new(big.Int))
	twice := new(big.Int).Lsh(rem, 1)
	up := mode.roundUp(d.Neg, quo.Bit(0) == 1, rem.Sign() == 0, twice.Cmp(unit))
	if up {
		quo.Add(quo, big.NewInt(1))
	}
	quo.Mul(quo, big.NewInt(int64(inc)))
	out := FromInt(quo.String()).Shift(p)
	out.Neg = d.Neg
	return out
}

// IntString returns the integer digits (at least "0").
func (d Decimal) IntDigits() string {
	if len(d.Digits) == 0 || d.Exp <= 0 {
		return "0"
	}
	if d.Exp >= len(d.Digits) {
		return string(d.Digits) + strings.Repeat("0", d.Exp-len(d.Digits))
	}
	return string(d.Digits[:d.Exp])
}

// FracDigits returns the digits after the decimal point.
func (d Decimal) FracDigits() string {
	if len(d.Digits) <= d.Exp {
		return ""
	}
	if d.Exp >= 0 {
		return string(d.Digits[d.Exp:])
	}
	return strings.Repeat("0", -d.Exp) + string(d.Digits)
}

// String formats d plainly (for tests and plural operands).
func (d Decimal) String() string {
	switch {
	case d.NaN:
		return "NaN"
	case d.Inf:
		if d.Neg {
			return "-Infinity"
		}
		return "Infinity"
	}
	s := d.IntDigits()
	if f := d.FracDigits(); f != "" {
		s += "." + f
	}
	if d.Neg {
		s = "-" + s
	}
	return s
}

// Float returns d as a float64.
func (d Decimal) Float() float64 {
	f, _ := strconv.ParseFloat(d.String(), 64)
	return f
}
