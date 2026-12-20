package font

import (
	"sort"
	"strconv"
	"strings"
	"sync"
)

// Syllable machines: the complex-script shapers split text into
// syllables by a grammar over the characters' shaping categories, as
// HarfBuzz's Ragel scanners do. A machine is a list of patterns (regular
// expressions over categories); at each position the longest match wins,
// the first pattern among equally long ones (Ragel's longest-match
// scanner). Patterns are built with the combinators below into an NFA,
// turned into a DFA the first time the machine runs.

// pat is a pattern: a fragment of the NFA (Thompson construction).
type pat func(n *nfa) (start, end int)

type nfaState struct {
	eps  []int
	set  uint64 // the categories of the edge to next, 0: none
	next int
}

type nfa struct{ states []nfaState }

func (n *nfa) add() int {
	n.states = append(n.states, nfaState{})
	return len(n.states) - 1
}

// cats matches one character of the categories cs.
func cats(cs ...uint8) pat {
	var set uint64
	for _, c := range cs {
		set |= 1 << c
	}
	return func(n *nfa) (int, int) {
		s, e := n.add(), n.add()
		n.states[s].set, n.states[s].next = set, e
		return s, e
	}
}

// anyCat matches any one character.
func anyCat() pat {
	return func(n *nfa) (int, int) {
		s, e := n.add(), n.add()
		n.states[s].set, n.states[s].next = ^uint64(0), e
		return s, e
	}
}

func seq(ps ...pat) pat {
	return func(n *nfa) (int, int) {
		s := n.add()
		e := s
		for _, p := range ps {
			a, b := p(n)
			n.states[e].eps = append(n.states[e].eps, a)
			e = b
		}
		return s, e
	}
}

func alt(ps ...pat) pat {
	return func(n *nfa) (int, int) {
		s, e := n.add(), n.add()
		for _, p := range ps {
			a, b := p(n)
			n.states[s].eps = append(n.states[s].eps, a)
			n.states[b].eps = append(n.states[b].eps, e)
		}
		return s, e
	}
}

func star(p pat) pat {
	return func(n *nfa) (int, int) {
		s, e := n.add(), n.add()
		a, b := p(n)
		n.states[s].eps = append(n.states[s].eps, a, e)
		n.states[b].eps = append(n.states[b].eps, a, e)
		return s, e
	}
}

func opt(p pat) pat { return alt(p, seq()) }

func plus(p pat) pat { return seq(p, star(p)) }

// machine is a compiled syllable machine.
type machine struct {
	patterns []pat
	once     sync.Once
	trans    [][64]int32 // DFA transitions by category, -1: none
	accept   []int8      // the pattern a DFA state accepts, -1: none
}

func newMachine(ps ...pat) *machine { return &machine{patterns: ps} }

func (m *machine) compile() {
	var n nfa
	start := n.add()
	acceptOf := map[int]int{}
	for i, p := range m.patterns {
		s, e := p(&n)
		n.states[start].eps = append(n.states[start].eps, s)
		acceptOf[e] = i
	}
	closure := func(set []int) []int {
		seen := map[int]bool{}
		stack := append([]int(nil), set...)
		for _, s := range set {
			seen[s] = true
		}
		for len(stack) > 0 {
			s := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			for _, t := range n.states[s].eps {
				if !seen[t] {
					seen[t] = true
					stack = append(stack, t)
				}
			}
		}
		out := make([]int, 0, len(seen))
		for s := range seen {
			out = append(out, s)
		}
		sort.Ints(out)
		return out
	}
	key := func(set []int) string {
		var b strings.Builder
		for _, s := range set {
			b.WriteString(strconv.Itoa(s))
			b.WriteByte(',')
		}
		return b.String()
	}
	index := map[string]int{}
	var sets [][]int
	addState := func(set []int) int {
		k := key(set)
		if i, ok := index[k]; ok {
			return i
		}
		i := len(sets)
		index[k] = i
		sets = append(sets, set)
		var row [64]int32
		for c := range row {
			row[c] = -1
		}
		m.trans = append(m.trans, row)
		acc := int8(-1)
		for _, s := range set {
			if a, ok := acceptOf[s]; ok && (acc < 0 || int8(a) < acc) {
				acc = int8(a)
			}
		}
		m.accept = append(m.accept, acc)
		return i
	}
	addState(closure([]int{start}))
	for i := 0; i < len(sets); i++ {
		for c := range 64 {
			var next []int
			for _, s := range sets[i] {
				if st := n.states[s]; st.set&(1<<c) != 0 {
					next = append(next, st.next)
				}
			}
			if len(next) == 0 {
				continue
			}
			m.trans[i][c] = int32(addState(closure(next)))
		}
	}
}

// match returns the length of the longest match at the start of cs (the
// categories of the characters) and the pattern it matches; 0 for none.
func (m *machine) match(cs []uint8) (n, which int) {
	m.once.Do(m.compile)
	s := int32(0)
	which = -1
	for i, c := range cs {
		s = m.trans[s][c&63]
		if s < 0 {
			break
		}
		if a := m.accept[s]; a >= 0 {
			n, which = i+1, int(a)
		}
	}
	return n, which
}
