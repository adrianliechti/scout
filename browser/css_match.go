package browser

// Fast rejection of style rules: the compounds a rule needs among an
// element's ancestors (the ones joined by descendant or child combinators)
// are hashed at compile time; an element's ancestors' tags, ids and classes
// form a Bloom filter, and a rule whose hashes are not all in it can't
// match. Names are ASCII-lowercased on both sides, so quirks mode (which
// matches classes and ids case-insensitively) needs nothing special.
//
// Only the features some rule of the tree's scope needs among ancestors go
// into the filter (cssScope.ancFeat): on pages of utility classes, elements
// have dozens of classes that rules only name in their subject compound,
// and with them the filters of deep elements would have every bit set.

import (
	"slices"

	"github.com/adrianliechti/scout/html"
)

// A candidate list depends only on which buckets gather reads and the
// ancestor filter. Keep the class text as a whole: tokenizing a long list
// of utility classes and sorting all its buckets often costs more than
// testing the selectors left over. The full matcher still checks every
// candidate, including its attribute values, position and element state.
type cssCandidateKey struct {
	classes string
	id, tag int
	attrs   [4]int
}

type cssCandidates struct {
	anc cssBloom
	idx []int
}

func (ix *cssIndex) candidateKey(n *html.Node) (k cssCandidateKey, ok bool) {
	if n.Parent == nil || n.Parent.Type == html.DocumentNode {
		return k, false // the root has its own bucket
	}
	k.tag = ix.byTag[cssLowerASCII(n.Data)]
	count := 0
	for _, a := range n.Attr {
		if a.Namespace != "" {
			return k, false
		}
		switch a.Key {
		case "id":
			if k.id != 0 {
				return k, false
			}
			if len(ix.byID) > 0 && a.Val != "" {
				k.id = ix.byID[cssLowerASCII(a.Val)]
			}
		case "class":
			if k.classes != "" || len(a.Val) > 1024 {
				return k, false
			}
			k.classes = a.Val
		}
		if len(ix.byAttr) != 0 {
			if b := ix.byAttr[cssLowerASCII(a.Key)]; b != 0 {
				if count == len(k.attrs) {
					return k, false
				}
				k.attrs[count] = b
				count++
			}
		}
	}
	return k, true
}

func (c *Context) cssAuthorCandidates(sc *cssScope, n *html.Node, pseudo string, buf []int) []int {
	ix := sc.lookupIndex(pseudo)
	if ix == nil {
		return buf
	}
	st := c.css
	var key cssCandidateKey
	var cache bool
	var bloom *cssBloom
	if pseudo == "" && sc.root == c.doc && len(sc.entries) >= 256 {
		if key, cache = ix.candidateKey(n); cache {
			if sc.ancFeat != nil {
				bloom = c.cssAncestorBloom(st, n, sc.ancFeat)
			}
			if hit := st.docCandidates[key]; hit != nil && (bloom == nil || hit.anc == *bloom) {
				return append(buf, hit.idx...)
			}
		}
	}
	buf = ix.gather(n, buf)
	if sc.ancFeat != nil {
		out := buf[:0]
		for _, i := range buf {
			if anc := sc.entries[i].anc; anc != nil {
				if bloom == nil {
					bloom = c.cssAncestorBloom(st, n, sc.ancFeat)
				}
				if !bloom.hasAll(anc) {
					continue
				}
			}
			out = append(out, i)
		}
		buf = out
	}
	slices.Sort(buf)
	buf = slices.Compact(buf)
	if cache && len(buf) <= 256 {
		if st.docCandidates == nil {
			st.docCandidates = make(map[cssCandidateKey]*cssCandidates)
		}
		entry := st.docCandidates[key]
		if entry == nil {
			if len(st.docCandidates) >= 1024 {
				clear(st.docCandidates)
			}
			entry = &cssCandidates{}
			st.docCandidates[key] = entry
		}
		entry.idx = append(entry.idx[:0], buf...)
		if bloom != nil {
			entry.anc = *bloom
		}
	}
	return buf
}

// cssBloom is a 1024-bit Bloom filter with two bits per feature.
type cssBloom [16]uint64

func (b *cssBloom) add(h uint64) {
	b[h&15] |= 1 << (h >> 4 & 63)
	h >>= 16
	b[h&15] |= 1 << (h >> 4 & 63)
}

func (b *cssBloom) has(h uint64) bool {
	if b[h&15]&(1<<(h>>4&63)) == 0 {
		return false
	}
	h >>= 16
	return b[h&15]&(1<<(h>>4&63)) != 0
}

func (b *cssBloom) hasAll(hs []uint64) bool {
	for _, h := range hs {
		if !b.has(h) {
			return false
		}
	}
	return true
}

// cssFeatureHash hashes a tag ('t'), id ('#') or class ('.') name,
// ASCII-lowercased.
func cssFeatureHash(kind byte, name string) uint64 {
	h := uint64(14695981039346656037)
	h = (h ^ uint64(kind)) * 1099511628211
	for i := 0; i < len(name); i++ {
		c := name[i]
		if 'A' <= c && c <= 'Z' {
			c += 'a' - 'A'
		}
		h = (h ^ uint64(c)) * 1099511628211
	}
	h ^= h >> 29
	h *= 0xbf58476d1ce4e5b9
	h ^= h >> 32
	return h
}

// cssAncestorHashes returns the hashes of the features a selector list
// needs among the ancestors, or nil when there is nothing to check (or
// several selectors).
func cssAncestorHashes(l *selectorList) []uint64 {
	if l == nil || len(l.sels) != 1 || l.sels[0].rel != 0 {
		return nil
	}
	return cssAncestorFeatures(l.sels[0], nil)
}

// cssAncestorFeatures adds the hashes of the features cs needs among the
// ancestors of its subject: those of its compounds that are ancestors of
// it, and those of the selector of an :is() or :where() of one selector
// in its subject compound (the subject matches it).
func cssAncestorFeatures(cs *complexSel, out []uint64) []uint64 {
	last := cs.comps[len(cs.comps)-1]
	for i := range last.simples {
		s := &last.simples[i]
		if s.kind == skPseudo && (s.pc == pcIs || s.pc == pcWhere) && s.list != nil && len(s.list.sels) == 1 && s.list.sels[0].rel == 0 {
			out = cssAncestorFeatures(s.list.sels[0], out)
		}
	}
	for i, comb := range cs.combs {
		if comb != ' ' && comb != '>' {
			continue
		}
		// comps[i] matches an ancestor of the subject
		for j := range cs.comps[i].simples {
			s := &cs.comps[i].simples[j]
			switch s.kind {
			case skType:
				if s.lname != "" && s.lname != "*" {
					out = append(out, cssFeatureHash('t', s.lname))
				}
			case skID:
				out = append(out, cssFeatureHash('#', s.name))
			case skClass:
				out = append(out, cssFeatureHash('.', s.name))
			}
		}
	}
	return out
}

// cssAncFeat is the set of the features the rules of a scope need among
// ancestors (cssEntry.anc).
type cssAncFeat struct {
	m map[uint64]struct{}
}

// addIf adds the feature h to b if a rule needs it.
func (rel *cssAncFeat) addIf(b *cssBloom, h uint64) {
	if _, ok := rel.m[h]; ok {
		b.add(h)
	}
}

// cssElemFeatures adds an element's tag, id and classes to a filter, those
// in rel.
func cssElemFeatures(b *cssBloom, n *html.Node, rel *cssAncFeat) {
	if rel == nil {
		return
	}
	rel.addIf(b, cssFeatureHash('t', selLocalName(n)))
	for _, a := range n.Attr {
		if a.Namespace != "" {
			continue
		}
		switch a.Key {
		case "id":
			if a.Val != "" {
				rel.addIf(b, cssFeatureHash('#', a.Val))
			}
		case "class":
			v := a.Val
			for i := 0; i < len(v); {
				for i < len(v) && selIsSpace(v[i]) {
					i++
				}
				j := i
				for j < len(v) && !selIsSpace(v[j]) {
					j++
				}
				if j > i {
					rel.addIf(b, cssFeatureHash('.', v[i:j]))
				}
				i = j
			}
		}
	}
}

// cssAncestorBloom returns the filter of n's ancestor elements in its tree
// (a shadow tree stops at its root: the host is featureless there), with
// the features in rel, those of the tree's scope. The filters of ancestors
// are cached with the styles (css_invalidate.go drops them together).
func (c *Context) cssAncestorBloom(st *cssState, n *html.Node, rel *cssAncFeat) *cssBloom {
	p := n.Parent
	if p == nil || p.Type != html.ElementNode {
		return &cssBloom{}
	}
	return &c.cssInclusiveBloom(st, p, rel).b
}

// cssBloomEntry is the cached filter of an element and its ancestors, and
// the features it was made with: a scope compiled again may need others.
type cssBloomEntry struct {
	b   cssBloom
	rel *cssAncFeat
}

// cssInclusiveBloom is the filter of n and its ancestor elements.
func (c *Context) cssInclusiveBloom(st *cssState, n *html.Node, rel *cssAncFeat) *cssBloomEntry {
	if e := st.blooms[n]; e != nil && e.rel == rel {
		return e
	}
	e := &cssBloomEntry{rel: rel}
	if p := n.Parent; p != nil && p.Type == html.ElementNode {
		e.b = c.cssInclusiveBloom(st, p, rel).b
	}
	cssElemFeatures(&e.b, n, rel)
	if st.blooms == nil {
		st.blooms = map[*html.Node]*cssBloomEntry{}
	}
	st.blooms[n] = e
	st.cleared = nil
	return e
}
