package browser

import (
	"fmt"
	"os"
	"testing"
)

// TestLiveListsRandom checks live lists, getElementById and queries by id,
// which are cached, against walks of a tree that changes at random.
func TestLiveListsRandom(t *testing.T) {
	src, err := os.ReadFile("testdata/livelists.js")
	if err != nil {
		t.Fatal(err)
	}
	_, p := newTestPage(t)
	setContent(t, p, `<!DOCTYPE html><body></body>`)
	for seed := 1; seed <= 60; seed++ {
		if got := eval(t, p, fmt.Sprintf("%s(%d, 250)", src, seed*7919)); got != "" {
			t.Fatalf("seed %d:\n%s", seed, got)
		}
	}
}

// TestSelectOptionInserts checks which option is selected as others come
// and go.
func TestSelectOptionInserts(t *testing.T) {
	_, p := newTestPage(t)
	setContent(t, p, `<!DOCTYPE html><select id=s></select>`)
	for _, c := range [][2]string{
		{`s.add(new Option('a')); s.add(new Option('b')); s.selectedIndex + s.value`, "0a"},
		{`s.value = 'b'; s.add(new Option('c'), s.options[0]); s.selectedIndex + s.value`, "2b"},
		{`s.add(new Option('d', 'd', false, true)); s.add(new Option('e')); s.selectedIndex + s.value`, "3d"},
		{`s.remove(3); s.selectedIndex + s.value`, "0c"},
		{`s.options[1].selected = true; s.append(new Option('f')); s.options[0].remove(); s.selectedIndex + s.value`, "0a"},
		{`const g = document.createElement('optgroup'); s.append(g); g.append(s.options[0]); s.selectedIndex + s.value`, "3a"},
		{`s.selectedIndex = -1; s.append(new Option('g')); s.selectedIndex + s.value`, "0b"},
		{`s.multiple = true; s.options[1].selected = true; s.append(new Option('h', 'h', true, true)); [...s.selectedOptions].map((o) => o.value).join()`, "b,e,h"},
		{`s.multiple = false; s.append(new Option('i')); [...s.selectedOptions].map((o) => o.value).join()`, "b"},
		{`s.length = 0; s.append(new Option('j')); s.selectedIndex + s.value + s.length`, "0j1"},
	} {
		if got := eval(t, p, "{"+c[0]+"}"); got != c[1] {
			t.Errorf("%s = %s, want %s", c[0], got, c[1])
		}
	}
}
