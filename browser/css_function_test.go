package browser

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestCSSFunctionCycles(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<!doctype html><style>
		@function --a() { --x: --b(); result: var(--x, wrong) }
		@function --b() { result: if(style(--yes): --a()) }
		@function --by-attr() { --local: attr(data-cycle type(*)); result: var(--local) }
		@function --unused() { --x: --unused(); result: wrong }
		@function --default(--x: --default(test)) { result: wrong }
		@function --global() { --x: var(--outside); result: var(--x) }
		@function --locals() { --x: var(--y, wrong); --y: var(--x, wrong); result: var(--x, ok) }
		@function --id(--x) { result: var(--x) }
		body {
			--yes: true; --outside: --global();
			--one: --a(); --two: --by-attr(); --three: --unused();
			--four: --default(); --five: --global();
			--ok: --id(--id(--id(ok))); --local: --locals();
		}
	</style><body data-cycle="--by-attr()">`); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"one", "two", "three", "four", "five", "ok", "local"} {
		want := ""
		if name == "ok" || name == "local" {
			want = "ok"
		}
		if got := eval(t, p, `getComputedStyle(document.body).getPropertyValue("--`+name+`")`); got != want {
			t.Errorf("--%s = %q, want %q", name, got, want)
		}
	}
}

func TestCSSSubstitutionSize(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	var page strings.Builder
	page.WriteString(`<!doctype html><style>body { --v0: word;`)
	for i := 1; i <= 24; i++ {
		fmt.Fprintf(&page, "--v%d: var(--v%d) var(--v%d);", i, i-1, i-1)
	}
	fmt.Fprintf(&page, "--big: %s; --twice: var(--big) var(--big);", strings.Repeat("a", cssMaxSubstBytes/2+1))
	page.WriteString(`--small: var(--v9); --value: var(--v24, ok); --bounded: var(--twice, ok) }</style><body>`)
	if err := p.SetContent(ctx, page.String()); err != nil {
		t.Fatal(err)
	}
	expect(t, p, `getComputedStyle(document.body).getPropertyValue('--small').split(' ').length`, "512")
	expect(t, p, `getComputedStyle(document.body).getPropertyValue('--value')`, "ok")
	expect(t, p, `getComputedStyle(document.body).getPropertyValue('--bounded')`, "ok")
}
