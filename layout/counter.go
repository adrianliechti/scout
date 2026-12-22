package layout

import (
	"strconv"
	"strings"
)

// counterDigits are the zeros of the numeric counter styles.
var counterDigits = map[string]rune{
	"arabic-indic": 0x660, "persian": 0x6F0, "urdu": 0x6F0, "devanagari": 0x966, "bengali": 0x9E6, "gurmukhi": 0xA66,
	"gujarati": 0xAE6, "oriya": 0xB66, "tamil": 0xBE6, "telugu": 0xC66, "kannada": 0xCE6, "malayalam": 0xD66,
	"thai": 0xE50, "lao": 0xED0, "tibetan": 0xF20, "myanmar": 0x1040, "cambodian": 0x17E0, "khmer": 0x17E0,
	"mongolian": 0x1810,
}

// counterLetters are the symbols of the alphabetic counter styles.
var counterLetters = map[string][]rune{
	"lower-alpha":    []rune("abcdefghijklmnopqrstuvwxyz"),
	"upper-alpha":    []rune("ABCDEFGHIJKLMNOPQRSTUVWXYZ"),
	"lower-greek":    []rune("αβγδεζηθικλμνξοπρστυφχψω"),
	"hiragana":       []rune("あいうえおかきくけこさしすせそたちつてとなにぬねのはひふへほまみむめもやゆよらりるれろわゐゑをん"),
	"katakana":       []rune("アイウエオカキクケコサシスセソタチツテトナニヌネノハヒフヘホマミムメモヤユヨラリルレロワヰヱヲン"),
	"hiragana-iroha": []rune("いろはにほへとちりぬるをわかよたれそつねならむうゐのおくやまけふこえてあさきゆめみしゑひもせす"),
	"katakana-iroha": []rune("イロハニホヘトチリヌルヲワカヨタレソツネナラムウヰノオクヤマケフコエテアサキユメミシヱヒモセス"),
}

func init() {
	counterLetters["lower-latin"] = counterLetters["lower-alpha"]
	counterLetters["upper-latin"] = counterLetters["upper-alpha"]
}

// CounterText returns the text of the number v in a predefined counter
// style, without its suffix: "" is decimal, as are unknown ones.
func CounterText(style string, v int) string {
	switch style = strings.ToLower(style); style {
	case "none":
		return ""
	case "disc":
		return "•"
	case "circle":
		return "◦"
	case "square":
		return "▪"
	case "disclosure-closed":
		return "▸"
	case "disclosure-open":
		return "▾"
	case "lower-roman":
		return strings.ToLower(roman(v))
	case "upper-roman":
		return roman(v)
	case "decimal-leading-zero":
		switch {
		case v >= 0 && v < 10:
			return "0" + strconv.Itoa(v)
		case v < 0 && v > -10:
			return "-0" + strconv.Itoa(-v)
		}
	case "cjk-decimal":
		if v >= 0 {
			return counterMap(v, func(d rune) rune { return []rune("〇一二三四五六七八九")[d] })
		}
	}
	if zero := counterDigits[style]; zero != 0 {
		return counterMap(v, func(d rune) rune { return zero + d })
	}
	if letters := counterLetters[style]; letters != nil && v > 0 {
		var out []rune
		for n := len(letters); v > 0; v = (v - 1) / n {
			out = append([]rune{letters[(v-1)%n]}, out...)
		}
		return string(out)
	}
	return strconv.Itoa(v)
}

func counterMap(v int, digit func(rune) rune) string {
	return strings.Map(func(r rune) rune {
		if r == '-' {
			return r
		}
		return digit(r - '0')
	}, strconv.Itoa(v))
}
