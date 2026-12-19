package main

import (
	"testing"

	"github.com/adrianliechti/scout/browser"
)

func TestDesktopClipboardEvents(t *testing.T) {
	b := browser.New(browser.Options{})
	defer b.Close()
	run := desktopInputs(t, b)
	run(func(c *browser.Context) {
		if _, err := c.Evaluate("document.querySelector('.viewport').focus()"); err != nil {
			t.Error(err)
		}
	})
	for _, mod := range []int{2, 4} {
		for _, key := range []string{"a", "c", "x", "v"} {
			k := browser.KeyInit{Key: key, Modifiers: mod}
			msgs := run(func(c *browser.Context) {
				if allowed := c.KeyDown(k); allowed != (key == "v") {
					t.Errorf("native action allowed for %s = %v", key, allowed)
				}
				if key == "v" {
					c.Paste(browser.ClipboardItem{"text/plain": []byte("private")})
				}
				c.KeyUp(k)
			})
			want := 2
			if key == "v" {
				want++
			}
			if len(msgs) != want || msgs[0].Type != "keydown" || msgs[0].Key.Modifiers != mod ||
				msgs[0].Key.Key != key || msgs[want-1].Type != "keyup" ||
				key == "v" && (msgs[1].Type != "paste" || msgs[1].Text != "") {
				t.Errorf("shortcut %d/%s sent %+v", mod, key, msgs)
			}
		}
	}
	msgs := run(func(c *browser.Context) {
		c.Copy()
		c.Cut()
		c.Paste(browser.ClipboardItem{"text/plain": []byte("private")})
		if _, err := c.Evaluate(`for (const type of ['paste','copy','cut'])
			document.activeElement.dispatchEvent(new ClipboardEvent(type,{bubbles:true}))`); err != nil {
			t.Error(err)
		}
	})
	if len(msgs) != 3 || msgs[0].Type != "copy" || msgs[1].Type != "cut" || msgs[2].Type != "paste" {
		t.Errorf("only trusted Edit menu events should be forwarded, got %+v", msgs)
	}
}
