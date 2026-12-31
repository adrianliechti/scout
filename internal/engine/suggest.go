package engine

import (
	"cmp"
	"iter"
	"slices"
	"strings"
)

// Suggestions answers one edit of the address field. Search describes
// what Enter does without a selection. Seq lets the window discard late
// replies, including replies for another tab.
type Suggestions struct {
	Seq    uint64
	Search bool
	Pages  []Suggestion
}

type Suggestion struct {
	URL, Title, Icon string
}

const maxSuggestions = 6

// Suggest reads visits newest first, once per address. Without a query
// show recent pages. When typing, prefer address prefixes (with or without
// the scheme and www.), then title prefixes, then matches anywhere. Break
// ties by frequency and finally by most recent visit.
func Suggest(seq uint64, text string, visits iter.Seq[Suggestion]) Suggestions {
	text = strings.TrimSpace(text)
	out := Suggestions{Seq: seq, Search: text != "" && addressURL(text) == ""}
	if visits == nil {
		return out
	}
	type match struct {
		Suggestion
		rank, count int
	}
	q := strings.ToLower(text)
	words := strings.Fields(q)
	var matches []match
	seen := map[string]int{}
	for page := range visits {
		if i, ok := seen[page.URL]; ok {
			matches[i].count++
			continue
		}
		if !recordable(page.URL) || len(page.URL) > 8192 {
			continue
		}
		rank := 0
		if q != "" {
			addr, title := strings.ToLower(page.URL), strings.ToLower(page.Title)
			if slices.ContainsFunc(words, func(w string) bool {
				return !strings.Contains(addr, w) && !strings.Contains(title, w)
			}) {
				continue
			}
			// (each address starts with "h", and many with "www.")
			if !strings.Contains(q, "://") {
				addr = strings.TrimPrefix(strings.TrimPrefix(addr, "https://"), "http://")
			}
			if !strings.HasPrefix(q, "www.") {
				addr = strings.TrimPrefix(addr, "www.")
			}
			switch {
			case strings.HasPrefix(addr, q):
				rank = 2
			case strings.HasPrefix(title, q):
				rank = 1
			}
		}
		seen[page.URL] = len(matches)
		matches = append(matches, match{page, rank, 1})
		if q == "" && len(matches) == maxSuggestions {
			break
		}
	}
	if q != "" {
		slices.SortStableFunc(matches, func(a, b match) int {
			return cmp.Or(cmp.Compare(b.rank, a.rank), cmp.Compare(b.count, a.count))
		})
	}
	for _, m := range matches[:min(len(matches), maxSuggestions)] {
		out.Pages = append(out.Pages, m.Suggestion)
	}
	return out
}
