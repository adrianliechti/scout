package parser

import (
	"math"
	"strconv"
)

// NumberToString implements Number::toString(x) for radix 10
// (ECMA-262 §6.1.6.1.20).
func NumberToString(x float64) string {
	if x != x {
		return "NaN"
	}
	if x == 0 {
		return "0"
	}
	if math.IsInf(x, 1) {
		return "Infinity"
	}
	if math.IsInf(x, -1) {
		return "-Infinity"
	}
	if x < 0 {
		return "-" + NumberToString(-x)
	}
	if x < 1<<53 && x == math.Trunc(x) {
		return strconv.FormatInt(int64(x), 10)
	}
	if 1e-6 <= x && x < 1e21 {
		return strconv.FormatFloat(x, 'f', -1, 64)
	}
	// d.ddde±XX, whose exponent has no zero in front here
	s := strconv.FormatFloat(x, 'e', -1, 64)
	if i := len(s) - 2; s[i] == '0' && (s[i-1] == '-' || s[i-1] == '+') {
		s = s[:i] + s[i+1:]
	}
	return s
}
