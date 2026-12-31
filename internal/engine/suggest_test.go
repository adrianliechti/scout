package engine

import (
	"fmt"
	"slices"
	"testing"
)

func TestSuggestions(t *testing.T) {
	recent := []Suggestion{
		{URL: "https://other.example/about", Title: "A Go tutorial"},
		{URL: "https://docs.example/", Title: "Go — Zürich"},
		{URL: "https://go.example/", Title: "Go home"},
		{URL: "https://www.go.dev/doc", Title: "Guide"},
		{URL: "https://www.go.dev/doc", Title: "Old title"},
		{URL: "https://example.org/go", Title: "Quick start"},
	}
	for _, tc := range []struct {
		text string
		want []int
	}{
		{"", []int{0, 1, 2, 3, 5}},
		{" Go ", []int{3, 2, 1, 0, 5}},
		{"quick GO", []int{5}},
		{"ZÜRICH docs", []int{1}},
		{"go.dev/D", []int{3}},
		{"www.go", []int{3}},
		{"https://go", []int{2}},
		{"no results", nil},
	} {
		got := Suggest(123, tc.text, slices.Values(recent))
		var want []Suggestion
		for _, i := range tc.want {
			want = append(want, recent[i])
		}
		if got.Seq != 123 || !slices.Equal(got.Pages, want) {
			t.Errorf("%q: got %+v, want %+v", tc.text, got, want)
		}
	}
	for text, search := range map[string]bool{
		"": false, "go.dev": false, "Scout://History": false, "localhost:8080": false, "Go": true, "two words": true,
	} {
		if got := Suggest(1, text, nil); got.Search != search || len(got.Pages) != 0 {
			t.Errorf("without history %q: %+v", text, got)
		}
	}
}

// Every address starts with its scheme, and many go on with "www.": those
// are no match for a letter of theirs.
func TestSuggestionsScheme(t *testing.T) {
	visits := []Suggestion{{URL: "https://www.other.example/"}, {URL: "https://www.other.example/"}, {URL: "https://hello.example/w"}, {URL: "http://web.example/"}}
	for text, want := range map[string]string{
		"h": "https://hello.example/w", "w": "http://web.example/", "www.": "https://www.other.example/", "https://": "https://www.other.example/",
	} {
		if got := Suggest(1, text, slices.Values(visits)); len(got.Pages) == 0 || got.Pages[0].URL != want {
			t.Errorf("%q: got %+v, want %s first", text, got.Pages, want)
		}
	}
}

func TestSuggestionsLimit(t *testing.T) {
	recent := []Suggestion{{URL: "data:text/html,example"}, {URL: "scout://history"}}
	for i := range 20 {
		recent = append(recent, Suggestion{URL: fmt.Sprintf("https://example.org/%d", i)})
	}
	for _, q := range []string{"", "example"} {
		got := Suggest(1, q, slices.Values(recent))
		if !slices.Equal(got.Pages, recent[2:2+maxSuggestions]) {
			t.Errorf("%q: got %+v", q, got.Pages)
		}
	}
}
