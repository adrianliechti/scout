package search

import (
	"net/url"
	"testing"
)

func TestProviders(t *testing.T) {
	if Default() != DuckDuckGo {
		t.Errorf("the default is %+v", Default())
	}
	for _, p := range All {
		if got, ok := Find(p.ID); !ok || got != p {
			t.Errorf("Find(%q) = %+v, %v (are two IDs the same?)", p.ID, got, ok)
		}
		const text = `50% of "a&b" + ü?`
		u, err := url.Parse(p.URL(text))
		if err != nil || u.Scheme != "https" || u.Query().Get("q") != text || p.Name == "" {
			t.Errorf("%s searches at %v, %v", p.ID, u, err)
		}
	}
	if p, ok := Find(""); ok {
		t.Errorf("found %+v without an ID", p)
	}
}
