//go:build (amd64 || arm64) && (linux || darwin || windows)

package regexp

import (
	"fmt"
	"math/rand"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"unicode/utf16"
)

// nativePattern returns a random pattern with groups of the numbers from *n
// on.
func nativePattern(rnd *rand.Rand, depth int, n *int) string {
	atoms := []string{"a", "b", "c", "[ab]", "[^a]", ".", `\w`, `\d`, `\s`, `\b`, `\B`, "^", "$", "é", `\W`, "ab", "abc", "", "[a-c]", "[^b-c]", "[^ab]", "[]", "[^]",
		"abcabcabcab", `\n`, "[0-9a-f]", "_", "[^\\n1]", "[à-ü]", "日", "[^é日]", "[一-龥é]", `[\s日]`, `[\u2028\u0131-\u0140]`, "日a", `\S`}
	repeats := []string{"*", "+", "?", "{2}", "{1,2}", "{0,3}", "{2,}", "{5,7}", "{6}", "{0}", "{1,}", "{0,1}"}
	some := func(s []string) string { return s[rnd.Intn(len(s))] }
	repeat := func() string { return some(repeats) + some([]string{"", "", "?"}) }
	if depth <= 0 {
		return some(atoms)
	}
	sub := func() string { return nativePattern(rnd, depth-1, n) }
	switch rnd.Intn(16) {
	case 0, 1, 2, 3:
		return sub() + sub()
	case 4, 5:
		return "(?:" + sub() + "|" + sub() + ")"
	case 6:
		return "(?:" + sub() + "|" + sub() + "|" + sub() + ")" + repeat()
	case 7:
		*n++
		return "(" + sub() + ")" + repeat()
	case 8, 9:
		*n++
		return "(" + sub() + ")"
	case 10:
		return "(?:" + sub() + ")" + repeat()
	case 11:
		return some([]string{"a", "b", "[ab]", ".", `\w`, "[^a]", `\s`, "[^]", "é"}) + repeat()
	case 12:
		return some([]string{"(?=", "(?!", "(?<=", "(?<!"}) + sub() + ")"
	case 13:
		return some([]string{"(?i:", "(?m:", "(?s:", "(?-i:"}) + sub() + ")"
	case 14:
		if *n > 0 {
			return `\` + strconv.Itoa(1+rnd.Intn(*n)) + "(?:)"
		}
	}
	return some(atoms)
}

// interpreted returns re without what is known of how matches start, so that
// nothing but the program decides.
func interpreted(re *Regexp) *Regexp {
	plain := &Regexp{ngroups: re.ngroups, names: re.names, flags: re.flags, unicode: re.unicode,
		prog: re.prog, classes: re.classes, lits: re.lits, brefs: re.brefs, nregs: re.nregs}
	plain.once.Do(func() {})
	for i := range plain.code {
		plain.code[i].uses.Store(-1)
	}
	return plain
}

// generated returns a regular expression with its program.
func generated(pattern, flags string) (*Regexp, error) {
	re, err := Compile(utf16.Encode([]rune(pattern)), flags)
	if err == nil {
		re.once.Do(re.generate)
	}
	return re, err
}

// Compiled code finds what the interpreter does.
func TestNative(t *testing.T) {
	seed, patterns := int64(1), 40000
	if s := os.Getenv("REGEXP_SEED"); s != "" {
		seed, _ = strconv.ParseInt(s, 10, 64)
		patterns *= 10
	}
	rnd := rand.New(rand.NewSource(seed))
	compiled, matched, all := 0, 0, 0
	var m, p Machine
	for range patterns {
		groups := 0
		pattern := nativePattern(rnd, 1+rnd.Intn(5), &groups)
		flags := []string{"", "", "i", "u", "m", "iu", "s", "im"}[rnd.Intn(8)]
		re, err := generated(pattern, flags)
		if err != nil {
			continue
		}
		all++
		wide := rnd.Intn(2) == 0
		c := compileNative(re, wide)
		if c == nil {
			if strings.ContainsAny(flags, "iu") && wide || strings.Contains(pattern, "?i") && wide {
				all--
			}
			continue
		}
		compiled++
		kind, chars := 0, "aabbccA B\n _1e"
		if wide {
			kind, chars = 1, "aabbccA B\n _1eéÉ日ſK\u2028ĳ"
		}
		re.code[kind].native.Store(c)
		plain := interpreted(re)
		for range 12 {
			var b []rune
			for range rnd.Intn(20) {
				if rnd.Intn(5) == 0 {
					b = append(b, 'a', 'b', 'c')
				}
				b = append(b, []rune(chars)[rnd.Intn(len([]rune(chars)))])
			}
			s, u := string(b), []uint16(nil)
			n := len(s)
			if wide {
				s, u = "", append(make([]uint16, 0, 1), utf16.Encode(b)...)
				n = len(u)
			}
			start, sticky := rnd.Intn(n+1), rnd.Intn(4) == 0
			if rnd.Intn(3) == 0 {
				start = 0
			}
			// (a pattern may take exponentially long)
			limit := func() { panic("long") }
			var want []int
			long := false
			func() {
				defer func() { long = recover() != nil }()
				p.steps = 0 // (it asks after 1<<14)
				want = p.Exec(plain, s, u, start, sticky, limit)
			}()
			if long {
				continue
			}
			if want != nil {
				matched++
			}
			if got := m.Exec(re, s, u, start, sticky, nil); !slices.Equal(got, want) {
				t.Fatalf("/%s/%s of %q from %d (sticky: %v, wide: %v): %v, want %v", pattern, flags, string(b), start, sticky, wide, got, want)
			}
		}
	}
	t.Logf("%d patterns, %d compiled, %d matches", all, compiled, matched)
	if compiled < all*8/10 || matched < 3*compiled {
		t.Errorf("only %d of %d patterns were compiled, with %d matches", compiled, all, matched)
	}
}

// Inputs that need a large stack, and interrupts.
func TestNativeStack(t *testing.T) {
	for _, n := range []int{10, 1000, 100000} {
		s := strings.Repeat("ab", n) + "c" + strings.Repeat("ab", min(n, 1000))
		for _, pattern := range []string{`(?:a|b)*c`, `(a|b)*c`, `^(?:(a)|(b))*(?:d|c)`, `(?:a(?=(b))b)*?c(a)`, `[ab]*bc`, `^(.)*(..)$`, `(?:[ab]{2,3}?)*c`, `^(?=(?:a|b)*(c)).*(?<=(?:a|b)*)$`} {
			re, err := generated(pattern, "")
			if err != nil {
				t.Fatal(err)
			}
			for kind := range 2 {
				c := compileNative(re, kind == 1)
				if c == nil {
					t.Fatalf("/%s/ is not compiled", pattern)
				}
				re.code[kind].native.Store(c)
			}
			var m, p Machine
			u := utf16.Encode([]rune(s))
			got, wide, want := slices.Clone(m.Exec(re, s, nil, 0, false, nil)), m.Exec(re, "", u, 0, false, nil), p.Exec(interpreted(re), s, nil, 0, false, nil)
			if !slices.Equal(got, want) || !slices.Equal(wide, want) {
				t.Errorf("/%s/ of %d characters: %v and %v, want %v", pattern, len(s), got, wide, want)
			}
		}
	}
	re, _ := generated(`^(?:a*)*[bc]`, "")
	re.code[0].native.Store(compileNative(re, false))
	var m Machine
	checks := 0
	func() {
		defer func() {
			if fmt.Sprint(recover()) != "enough" {
				t.Error("it was not interrupted")
			}
		}()
		m.Exec(re, strings.Repeat("a", 40)+"?", nil, 0, false, func() {
			if checks++; checks == 100 {
				panic("enough")
			}
		})
	}()
}

// TestNativeShared has goroutines use a regular expression, as pages do that
// share one, while it is being compiled.
func TestNativeShared(t *testing.T) {
	defer func(was int32) { CompileAfter = was }(CompileAfter)
	CompileAfter = 50
	for range 20 {
		re, err := Compile(utf16.Encode([]rune(`(\w+)@(\w+)\.(?:com|org)|é+`)), "")
		if err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		for range 4 {
			wg.Go(func() {
				var m Machine
				wide := utf16.Encode([]rune("ab, 日本é"))
				for range 200 {
					if got := m.Exec(re, "to: foo@bar.org", nil, 0, false, nil); !slices.Equal(got, []int{4, 15, 4, 7, 8, 11}) {
						t.Error(got)
					}
					if got := m.Exec(re, "", wide, 0, false, nil); len(got) < 2 || got[0] != 6 || got[1] != 7 {
						t.Error(got)
					}
				}
			})
		}
		wg.Wait()
	}
}

// TestNativeMissing has patterns that try exponentially many ways to match an
// input that lacks a character which every match has.
func TestNativeMissing(t *testing.T) {
	defer func(was int32) { CompileAfter = was }(CompileAfter)
	CompileAfter = 0
	for _, src := range []string{`^(?:\w+\s?)*!$`, `(?:a|a)*b`, `(?:a|a)*é`} {
		re, err := Compile(utf16.Encode([]rune(src)), "")
		if err != nil {
			t.Fatal(err)
		}
		for _, n := range []int{40, 400} {
			for _, sticky := range []bool{false, true} {
				for _, wide := range []bool{false, true} {
					s, u := strings.Repeat("a", n), []uint16(nil)
					if wide {
						s, u = "", utf16.Encode([]rune(s+"日"))
					}
					var m Machine
					if got := m.Exec(re, s, u, 0, sticky, func() { panic("it takes long") }); got != nil {
						t.Errorf("%s: %v", src, got)
					}
					if re.code[0].native.Load() == nil && re.code[1].native.Load() == nil {
						t.Errorf("%s is not compiled", src)
					}
				}
			}
		}
	}
}

func TestNativeBufferBoundaries(t *testing.T) {
	for _, pattern := range []string{`\Ax\z`, `\Z`, `x*\Z`, `\Z\n`, `(?<=x\Z)`} {
		re, err := generated(pattern, "mu")
		if err != nil {
			t.Fatal(err)
		}
		c := compileNative(re, false)
		if c == nil {
			t.Fatalf("could not compile /%s/mu", pattern)
		}
		re.code[0].native.Store(c)
		plain := interpreted(re)
		var m, p Machine
		for _, s := range []string{"", "x", "x\n", "x\r", "x\r\n", "\nx", "x\nx", "\nx\n", "x\n\n", "x\r\r", "x\ry"} {
			for start := 0; start <= len(s); start++ {
				want := p.Exec(plain, s, nil, start, false, nil)
				if got := m.Exec(re, s, nil, start, false, nil); !slices.Equal(got, want) {
					t.Fatalf("/%s/mu on %q at %d: %v, want %v", pattern, s, start, got, want)
				}
			}
		}
	}
}
