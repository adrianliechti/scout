package engine

import (
	"testing"
	"time"

	"github.com/adrianliechti/scout/browser"
)

type clipboardView struct {
	*testView
	item   browser.ClipboardItem
	writes int
}

func (v *clipboardView) SetClipboard(item browser.ClipboardItem) {
	v.item = item
	v.writes++
}

func TestTabClipboardShortcuts(t *testing.T) {
	b := browser.New(browser.Options{})
	defer b.Close()
	v := &clipboardView{testView: newTestView()}
	tab := NewTab(b, v, browser.Window{}, 240, 200, 1, false, dataURL(`<!doctype html><title>Editing</title>
	<body style="height:1500px"><input value="old"><script>
	const el=document.querySelector("input"), events=[];
	el.focus();
	let block = false;
	document.onkeydown=e=>{ if (block) e.preventDefault(); };
	document.oncopy=e=>{
		e.clipboardData.setData("text/plain","new");
		e.clipboardData.setData("text/html","<b>new</b>");
		e.preventDefault();
	};
	document.onpaste=e=>events.push(e.clipboardData.getData("text/html"));
	</script>`))
	defer tab.Close()
	v.waitFor(t, "editor", func() bool { return v.loc.Title == "Editing" && !v.loc.Loading })
	// Queue a barrier so a canceled command is observable without sleeps.
	check := func(expr, want string) {
		t.Helper()
		done := make(chan struct{})
		tab.post(func() { close(done) })
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("input queue did not drain")
		}
		if !tab.do(func(c *browser.Context) {
			val, err := c.Evaluate(expr)
			if err != nil || val.String() != want {
				t.Errorf("%s = %q (%v), want %q", expr, val.String(), err, want)
			}
		}) {
			t.Fatal("editor closed")
		}
	}
	reads := 0
	read := func() browser.ClipboardItem { reads++; return v.item }
	shortcut := func(key string, modifiers int) {
		k := browser.KeyInit{Key: key, Modifiers: modifiers, Text: key}
		tab.Key(true, k)
		if key == "v" {
			tab.Paste(read)
		}
		tab.Key(false, k)
	}
	shortcut("a", 4)
	shortcut("x", 4)
	check("el.value", "")
	if string(v.item["text/plain"]) != "old" {
		t.Errorf("cut = %q", v.item)
	}
	shortcut("c", 2)
	shortcut("v", 2)
	check("[el.value,events].join('|')", "new|<b>new</b>")
	check("block=true; el.select(); el.value", "new")
	shortcut("x", 2)
	shortcut("c", 4)
	shortcut("v", 4)
	check("[el.value,events].join('|')", "new|<b>new</b>")
	if v.writes != 2 || reads != 1 {
		t.Errorf("writes=%d, reads=%d, want 2 and 1", v.writes, reads)
	}
	// Menu actions work after the canceled shortcut and don't require a shortcut.
	tab.Cut()
	tab.Paste(read)
	check("el.value", "new")
	if v.writes != 3 || reads != 2 {
		t.Errorf("menu writes=%d, reads=%d, want 3 and 2", v.writes, reads)
	}
	check("el.blur(); scrollY", "0")
	tab.Key(true, browser.KeyInit{Key: "PageDown"})
	check("scrollY", "0")
}
