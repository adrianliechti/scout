package browser

import (
	"os"
	"strings"
	"testing"
	"time"
)

// TestMutationObservers compares the records observers get with Chrome's
// (testdata/mutobs.txt).
func TestMutationObservers(t *testing.T) {
	src, err := os.ReadFile("testdata/mutobs.js")
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile("testdata/mutobs.txt")
	if err != nil {
		t.Fatal(err)
	}
	_, p := newTestPage(t)
	setContent(t, p, `<!DOCTYPE html><body></body>`)
	eval(t, p, "globalThis.res = ''; "+string(src)+".then((r) => { res = r }); 0")
	var res string
	for i := 0; res == "" && i < 500; i++ {
		time.Sleep(10 * time.Millisecond)
		res = eval(t, p, "res")
	}
	got := strings.Split(res, "\n")
	exp := strings.Split(strings.TrimRight(string(want), "\n"), "\n")
	for i := range max(len(got), len(exp)) {
		var g, w string
		if i < len(got) {
			g = got[i]
		}
		if i < len(exp) {
			w = exp[i]
		}
		if g != w {
			t.Errorf("line %d\n got %s\nwant %s", i+1, g, w)
		}
	}
}
