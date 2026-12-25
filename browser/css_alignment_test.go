package browser

import (
	"context"
	"testing"
	"time"
)

func TestCSSPlaceAlignment(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<!doctype html><div style="place-items: safe center legacy left; place-self: last baseline unsafe end; place-content: first baseline"></div>`); err != nil {
		t.Fatal(err)
	}
	expect(t, p, `(() => {
		const s=getComputedStyle(document.querySelector('div'))
		return [s.alignItems,s.justifyItems,s.alignSelf,s.justifySelf,s.placeContent].join('|')
	})()`, "safe center|legacy left|last baseline|unsafe end|baseline start")
	for _, value := range []string{"safe", "unsafe normal", "first stretch", "last", "safe safe center", "center legacy top"} {
		if got := eval(t, p, `CSS.supports("place-items","`+value+`")`); got != "false" {
			t.Errorf("accepted place-items: %s", value)
		}
	}
}
