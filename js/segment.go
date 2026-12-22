package js

import "github.com/adrianliechti/scout/js/internal/intl"

// Word is a segment of a text between two word boundaries, in bytes: a
// word, or what separates words (WordLike false).
type Word struct {
	Start, End int
	WordLike   bool
}

// Words splits s at its word boundaries, as Intl.Segmenter does.
func Words(s string) []Word {
	segs := intl.Words(s)
	out := make([]Word, len(segs))
	for i, g := range segs {
		out[i] = Word(g)
	}
	return out
}

// Sentences splits s at its sentence boundaries, as Intl.Segmenter does.
func Sentences(s string) []Word {
	segs := intl.Sentences(s)
	out := make([]Word, len(segs))
	for i, g := range segs {
		out[i] = Word(g)
	}
	return out
}
