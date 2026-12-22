package engine

import (
	"strings"
	"testing"
	"time"

	"github.com/adrianliechti/scout/browser"
)

type menuView struct {
	*testView
	menus chan ContextMenu
}

func (v *menuView) ShowContextMenu(m ContextMenu) { v.menus <- m }

// A right-click the page lets through shows a context menu for the link,
// image, selection or field under the mouse.
func TestTabContextMenu(t *testing.T) {
	b := browser.New(browser.Options{})
	defer b.Close()
	v := &menuView{testView: newTestView(), menus: make(chan ContextMenu, 4)}
	tab := NewTab(b, v, browser.Window{}, 400, 300, 1, false, dataURL(`<!doctype html><title>Menus</title>
	<body style="margin:0;font:16px/20px sans-serif">
	<div style="height:20px"><a href="https://example.com/a">a link</a></div>
	<div style="height:20px" oncontextmenu="event.preventDefault()">own menu</div>
	<div style="height:20px"><input value="hello world" style="height:20px"></div>
	<div style="height:20px"><input type=password value="secret" style="height:20px"></div>
	<p id=text style="margin:0;height:20px">plain text</p>
	<script>
	const [plain, secret] = document.querySelectorAll('input');
	plain.setSelectionRange(0, 5);
	secret.select();
	</script>`))
	defer tab.Close()
	v.waitFor(t, "the page", func() bool { return v.loc.Title == "Menus" && !v.loc.Loading })

	rightClick := func(y float64) (ContextMenu, bool) {
		t.Helper()
		tab.MouseDown(10, y, 2, 1, 0)
		tab.MouseUp(10, y, 2, 1, 0)
		done := make(chan struct{})
		tab.post(func() { close(done) })
		<-done
		select {
		case m := <-v.menus:
			return m, true
		case <-time.After(100 * time.Millisecond):
			return ContextMenu{}, false
		}
	}

	if m, ok := rightClick(10); !ok || m.Link != "https://example.com/a" || m.Editable || m.X != 10 || m.Y != 10 {
		t.Errorf("menu over the link: %+v %t", m, ok)
	}
	if m, ok := rightClick(30); ok {
		t.Errorf("the page canceled contextmenu, and a menu showed: %+v", m)
	}
	if m, ok := rightClick(50); !ok || !m.Editable || m.Selection != "hello" || m.Link != "" {
		t.Errorf("menu over the field: %+v %t", m, ok)
	}
	if m, ok := rightClick(70); !ok || !m.Editable || m.Selection != "" {
		t.Errorf("menu over the password: %+v %t", m, ok)
	}
	tab.post(func() {
		tab.do(func(c *browser.Context) {
			_, _ = c.Evaluate(`getSelection().selectAllChildren(document.getElementById('text'))`)
		})
	})
	if m, ok := rightClick(90); !ok || m.Editable || strings.TrimSpace(m.Selection) != "plain text" || m.CanGoBack {
		t.Errorf("menu over the selection: %+v %t", m, ok)
	}
}
