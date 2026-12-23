package parser

import (
	"math"
	"strconv"
	"strings"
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
	s := strconv.FormatFloat(x, 'e', -1, 64) // d.ddde±XX
	mant, expStr, _ := strings.Cut(s, "e")
	digits := strings.Replace(mant, ".", "", 1)
	e, _ := strconv.Atoi(expStr)
	k := len(digits)
	n := e + 1
	var b strings.Builder
	switch {
	case k <= n && n <= 21:
		b.WriteString(digits)
		for i := 0; i < n-k; i++ {
			b.WriteByte('0')
		}
	case 0 < n && n <= 21:
		b.WriteString(digits[:n])
		b.WriteByte('.')
		b.WriteString(digits[n:])
	case -6 < n && n <= 0:
		b.WriteString("0.")
		for i := 0; i < -n; i++ {
			b.WriteByte('0')
		}
		b.WriteString(digits)
	default:
		b.WriteByte(digits[0])
		if k > 1 {
			b.WriteByte('.')
			b.WriteString(digits[1:])
		}
		b.WriteByte('e')
		if n-1 >= 0 {
			b.WriteByte('+')
		} else {
			b.WriteByte('-')
		}
		ex := n - 1
		if ex < 0 {
			ex = -ex
		}
		b.WriteString(strconv.Itoa(ex))
	}
	return b.String()
}
