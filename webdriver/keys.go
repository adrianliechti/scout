package webdriver

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/js"
)

// Modifier bits of browser.KeyInit and MouseInit (CDP's bit field).
const (
	modAlt   = 1
	modCtrl  = 2
	modMeta  = 4
	modShift = 8
)

// keyDef describes the key a WebDriver key value stands for (US layout).
type keyDef struct {
	key, code string
	keyCode   int
	location  int
	text      string
	shifted   bool // the character needs Shift
	modifier  int  // bit, for modifier keys
}

// special keys: WebDriver's Private Use Area code points.
var specialKeys = map[rune]keyDef{
	'': {key: "Unidentified"},
	'': {key: "Cancel", code: "Abort", keyCode: 3},
	'': {key: "Help", code: "Help", keyCode: 6},
	'': {key: "Backspace", code: "Backspace", keyCode: 8},
	'': {key: "Tab", code: "Tab", keyCode: 9},
	'': {key: "Clear", code: "NumpadClear", keyCode: 12, location: 3},
	'': {key: "Enter", code: "NumpadEnter", keyCode: 13, text: "\r"},
	'': {key: "Enter", code: "Enter", keyCode: 13, text: "\r"},
	'': {key: "Shift", code: "ShiftLeft", keyCode: 16, location: 1, modifier: modShift},
	'': {key: "Control", code: "ControlLeft", keyCode: 17, location: 1, modifier: modCtrl},
	'': {key: "Alt", code: "AltLeft", keyCode: 18, location: 1, modifier: modAlt},
	'': {key: "Pause", code: "Pause", keyCode: 19},
	'': {key: "Escape", code: "Escape", keyCode: 27},
	'': {key: " ", code: "Space", keyCode: 32, text: " "},
	'': {key: "PageUp", code: "PageUp", keyCode: 33},
	'': {key: "PageDown", code: "PageDown", keyCode: 34},
	'': {key: "End", code: "End", keyCode: 35},
	'': {key: "Home", code: "Home", keyCode: 36},
	'': {key: "ArrowLeft", code: "ArrowLeft", keyCode: 37},
	'': {key: "ArrowUp", code: "ArrowUp", keyCode: 38},
	'': {key: "ArrowRight", code: "ArrowRight", keyCode: 39},
	'': {key: "ArrowDown", code: "ArrowDown", keyCode: 40},
	'': {key: "Insert", code: "Insert", keyCode: 45},
	'': {key: "Delete", code: "Delete", keyCode: 46},
	'': {key: ";", code: "Semicolon", keyCode: 186, text: ";"},
	'': {key: "=", code: "Equal", keyCode: 187, text: "="},
	'': {key: "*", code: "NumpadMultiply", keyCode: 106, location: 3, text: "*"},
	'': {key: "+", code: "NumpadAdd", keyCode: 107, location: 3, text: "+"},
	'': {key: ",", code: "NumpadComma", keyCode: 108, location: 3, text: ","},
	'': {key: "-", code: "NumpadSubtract", keyCode: 109, location: 3, text: "-"},
	'': {key: ".", code: "NumpadDecimal", keyCode: 110, location: 3, text: "."},
	'': {key: "/", code: "NumpadDivide", keyCode: 111, location: 3, text: "/"},
	'': {key: "Meta", code: "MetaLeft", keyCode: 91, location: 1, modifier: modMeta},
	'': {key: "ZenkakuHankaku", code: "Lang5", keyCode: 244},
	'': {key: "Shift", code: "ShiftRight", keyCode: 16, location: 2, modifier: modShift},
	'': {key: "Control", code: "ControlRight", keyCode: 17, location: 2, modifier: modCtrl},
	'': {key: "Alt", code: "AltRight", keyCode: 18, location: 2, modifier: modAlt},
	'': {key: "Meta", code: "MetaRight", keyCode: 92, location: 2, modifier: modMeta},
	'': {key: "PageUp", code: "Numpad9", keyCode: 33, location: 3},
	'': {key: "PageDown", code: "Numpad3", keyCode: 34, location: 3},
	'': {key: "End", code: "Numpad1", keyCode: 35, location: 3},
	'': {key: "Home", code: "Numpad7", keyCode: 36, location: 3},
	'': {key: "ArrowLeft", code: "Numpad4", keyCode: 37, location: 3},
	'': {key: "ArrowUp", code: "Numpad8", keyCode: 38, location: 3},
	'': {key: "ArrowRight", code: "Numpad6", keyCode: 39, location: 3},
	'': {key: "ArrowDown", code: "Numpad2", keyCode: 40, location: 3},
	'': {key: "Insert", code: "Numpad0", keyCode: 45, location: 3},
	'': {key: "Delete", code: "NumpadDecimal", keyCode: 46, location: 3},
}

func init() {
	for i := 0; i < 10; i++ {
		d := string(rune('0' + i))
		specialKeys[''+rune(i)] = keyDef{key: d, code: "Numpad" + d, keyCode: 96 + i, location: 3, text: d}
	}
	for i := 1; i <= 12; i++ {
		f := "F" + itoa(i)
		specialKeys[''+rune(i-1)] = keyDef{key: f, code: f, keyCode: 111 + i}
	}
}

func itoa(i int) string {
	if i < 10 {
		return string(rune('0' + i))
	}
	return string(rune('0'+i/10)) + string(rune('0'+i%10))
}

// punctuation of the US layout: unshifted and shifted characters per code.
var punctuation = []struct {
	plain, shifted rune
	code           string
	keyCode        int
}{
	{'`', '~', "Backquote", 192}, {'-', '_', "Minus", 189}, {'=', '+', "Equal", 187},
	{'[', '{', "BracketLeft", 219}, {']', '}', "BracketRight", 221}, {'\\', '|', "Backslash", 220},
	{';', ':', "Semicolon", 186}, {'\'', '"', "Quote", 222}, {',', '<', "Comma", 188},
	{'.', '>', "Period", 190}, {'/', '?', "Slash", 191},
	{'1', '!', "Digit1", 49}, {'2', '@', "Digit2", 50}, {'3', '#', "Digit3", 51}, {'4', '$', "Digit4", 52},
	{'5', '%', "Digit5", 53}, {'6', '^', "Digit6", 54}, {'7', '&', "Digit7", 55}, {'8', '*', "Digit8", 56},
	{'9', '(', "Digit9", 57}, {'0', ')', "Digit0", 48},
}

// lookupKey describes key value raw; with shift held, characters that have
// a shifted form produce it.
func lookupKey(raw string, shift bool) keyDef {
	r, size := utf8.DecodeRuneInString(raw)
	if size == len(raw) {
		if d, ok := specialKeys[r]; ok {
			return d
		}
		switch {
		case r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z':
			up := unicode.ToUpper(r)
			ch := r
			if shift {
				ch = up
			}
			return keyDef{key: string(ch), code: "Key" + string(up), keyCode: int(up), text: string(ch), shifted: r >= 'A' && r <= 'Z'}
		case r == ' ':
			return keyDef{key: " ", code: "Space", keyCode: 32, text: " "}
		case r == '\n' || r == '\r':
			return specialKeys['']
		case r == '\t':
			return specialKeys['']
		}
		for _, p := range punctuation {
			if r == p.plain {
				ch := p.plain
				if shift {
					ch = p.shifted
				}
				return keyDef{key: string(ch), code: p.code, keyCode: p.keyCode, text: string(ch)}
			}
			if r == p.shifted {
				return keyDef{key: string(r), code: p.code, keyCode: p.keyCode, text: string(r), shifted: true}
			}
		}
	}
	return keyDef{key: raw, text: raw}
}

// keyboard is the state of a key input source.
type keyboard struct {
	pressed []string // key values held, in press order
	mods    int
}

func (kb *keyboard) isPressed(raw string) bool {
	for _, p := range kb.pressed {
		if p == raw {
			return true
		}
	}
	return false
}

func (kb *keyboard) release(raw string) {
	for i, p := range kb.pressed {
		if p == raw {
			kb.pressed = append(kb.pressed[:i], kb.pressed[i+1:]...)
			return
		}
	}
}

// keyDown dispatches a key press of raw on c (page loop).
func (ss *Session) keyDown(c *browser.Context, kb *keyboard, raw string) {
	d := lookupKey(raw, kb.mods&modShift != 0)
	if !kb.isPressed(raw) {
		kb.pressed = append(kb.pressed, raw)
	}
	if d.modifier != 0 {
		kb.mods |= d.modifier
		c.KeyDown(browser.KeyInit{Key: d.key, Code: d.code, KeyCode: d.keyCode, Modifiers: kb.mods, Location: d.location})
		return
	}
	k := browser.KeyInit{Key: d.key, Code: d.code, KeyCode: d.keyCode, Text: d.text, Modifiers: kb.mods, Location: d.location}
	if kb.mods&(modCtrl|modMeta) != 0 {
		k.Text = ""
		c.KeyDown(k)
		if !c.Disposed() {
			ss.editingCommand(c, strings.ToLower(d.key))
		}
		return
	}
	if k.Text == " " && activationTarget(c) {
		k.Text = "" // space activates buttons and checkboxes
	}
	c.KeyDown(k)
}

// keyUp dispatches a key release of raw.
func (ss *Session) keyUp(c *browser.Context, kb *keyboard, raw string) {
	if !kb.isPressed(raw) {
		return
	}
	kb.release(raw)
	d := lookupKey(raw, kb.mods&modShift != 0)
	if d.modifier != 0 {
		kb.mods &^= d.modifier
	}
	c.KeyUp(browser.KeyInit{Key: d.key, Code: d.code, KeyCode: d.keyCode, Modifiers: kb.mods, Location: d.location})
}

// releaseAll releases the held keys, last pressed first.
func (ss *Session) releaseAll(c *browser.Context, kb *keyboard) {
	for len(kb.pressed) > 0 && !c.Disposed() {
		ss.keyUp(c, kb, kb.pressed[len(kb.pressed)-1])
	}
	kb.pressed, kb.mods = nil, 0
}

// typeText dispatches the key events for a string (Element Send Keys):
// modifier keys toggle, the null key releases everything, characters that
// need Shift get it.
func (ss *Session) typeText(c *browser.Context, text string) {
	kb := &keyboard{}
	for _, r := range text {
		if c.Disposed() {
			return
		}
		raw := string(r)
		d := lookupKey(raw, kb.mods&modShift != 0)
		switch {
		case r == '':
			ss.releaseAll(c, kb)
		case d.modifier != 0:
			if kb.isPressed(raw) {
				ss.keyUp(c, kb, raw)
			} else {
				ss.keyDown(c, kb, raw)
			}
		case d.shifted && kb.mods&modShift == 0:
			ss.keyDown(c, kb, "")
			ss.keyDown(c, kb, raw)
			if !c.Disposed() {
				ss.keyUp(c, kb, raw)
				ss.keyUp(c, kb, "")
			}
		default:
			ss.keyDown(c, kb, raw)
			if !c.Disposed() {
				ss.keyUp(c, kb, raw)
			}
		}
	}
	if !c.Disposed() {
		ss.releaseAll(c, kb)
	}
}

// activationTarget reports whether the focused element is activated by
// the space key rather than receiving a space.
func activationTarget(c *browser.Context) bool {
	n := activeElementOf(c)
	if n == nil || n.Type != html.ElementNode {
		return false
	}
	if isTag(n, "button") {
		return true
	}
	if isTag(n, "input") {
		switch strings.ToLower(attr(n, "type")) {
		case "checkbox", "radio", "button", "submit", "reset", "image":
			return true
		}
	}
	return false
}

// editingCommand performs the editing shortcuts of Control/Meta + key:
// select all, copy, cut and paste (with the browser's clipboard).
func (ss *Session) editingCommand(c *browser.Context, key string) {
	switch key {
	case "a":
		_, _, _ = helperEval(c, `(() => {
			const e = document.activeElement;
			if (e && typeof e.select === 'function') { e.select(); return; }
			const s = window.getSelection && getSelection();
			if (!s) return;
			const r = document.createRange();
			r.selectNodeContents(e && e.isContentEditable ? e : document.body);
			s.removeAllRanges();
			s.addRange(r);
		})()`)
	case "c", "x":
		v, _, err := helperEval(c, `(() => {
			const e = document.activeElement;
			try {
				if (e && typeof e.value === 'string' && typeof e.selectionStart === 'number') {
					return e.value.slice(e.selectionStart, e.selectionEnd);
				}
			} catch (x) {}
			return String(window.getSelection ? getSelection() : '');
		})()`)
		if err != nil {
			return
		}
		text := valueString(v)
		if text == "" {
			return
		}
		ss.b.SetClipboard(text)
		if key == "x" {
			bs := browser.KeyInit{Key: "Backspace", Code: "Backspace", KeyCode: 8}
			c.KeyDown(bs)
			c.KeyUp(bs)
		}
	case "v":
		if t := ss.b.Clipboard(); t != "" {
			c.InsertText(t)
		}
	}
}

func valueString(v js.Value) string {
	if s, ok := v.AsString(); ok {
		return s
	}
	return ""
}
