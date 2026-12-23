package browser

import (
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/adrianliechti/scout/html"
)

// popupWindow is a window whose page has popups.
type popupWindow struct {
	*testWindow
	p  *Page
	cp *Compositor
}

func newPopupWindow(t *testing.T, body string) *popupWindow {
	t.Helper()
	_, p := newTestPage(t)
	p.SetViewport(500, 400)
	p.ShowPopups(true)
	loadHTML(t, p, `<!DOCTYPE html><style>body{margin:20px;font:16px/20px Arial}</style>`+body+`<script>
window.log = []; for (const t of ['input', 'change', 'keydown', 'mousedown', 'mouseup', 'click']) addEventListener(t, (e) => log.push(t + '@' + (e.target.id || e.target.nodeName)), true);
</script>`)
	return &popupWindow{newTestWindow(t), p, p.NewCompositor(nil)}
}

// frame shows the next frame, and returns what the window shows.
func (w *popupWindow) frame(name string) *image.RGBA {
	w.t.Helper()
	for {
		f, err := w.cp.Frame(CompositeOptions{Scale: 1, Live: true})
		if err != nil {
			w.t.Fatal(err)
		}
		if w.apply(f); !f.More {
			break
		}
	}
	img := w.compose(w.f.ScrollX, w.f.ScrollY)
	if dir := os.Getenv("SCOUT_COMPOSITOR_DEBUG"); dir != "" {
		fh, _ := os.Create(filepath.Join(dir, name+".png"))
		png.Encode(fh, img)
		fh.Close()
	}
	return img
}

func (w *popupWindow) mouse(kind string, x, y float64) {
	m := MouseInit{X: x, Y: y, ClickCount: 1}
	if kind == "mouseMoved" {
		m.ClickCount = 0
	}
	_ = w.p.Do(func(c *Context) { c.MouseEvent(kind, m) })
	_ = w.p.Do(func(*Context) {}) // (what a popup posted)
}

func (w *popupWindow) click(x, y float64) {
	w.mouse("mouseMoved", x-3, y)
	w.mouse("mouseMoved", x, y)
	w.mouse("mousePressed", x, y)
	w.mouse("mouseReleased", x, y)
}

// open returns the kind of the popup that shows, and its box.
func (w *popupWindow) open() (kind string, box image.Rectangle) {
	_ = w.p.Do(func(*Context) {
		if u := w.p.popup; u != nil {
			kind = u.kind
			box = image.Rect(int(u.box.X), int(u.box.Y), int(u.box.X+u.box.W), int(u.box.Y+u.box.H))
		}
	})
	return kind, box
}

func (w *popupWindow) want(name, script, want string) {
	w.t.Helper()
	time.Sleep(5 * time.Millisecond)
	if got := eval(w.t, w.p, script); got != want {
		w.t.Errorf("%s: %s is %v, want %v", name, script, got, want)
	}
}

const popupPage = `<select id=s><option>One<option selected>Two<option disabled>Three<optgroup label=Group><option>Four<option style="color:red">Five</optgroup><hr><option>Six</select>
<p><input type=date id=d value=2024-01-31> <input type=time id=t value=13:45> <input type=color id=c value=#3366cc></p>
<p><input id=l list=x><datalist id=x><option>Zurich<option value=Bern>Capital<option>Basel</datalist></p>`

func (w *popupWindow) press(keys ...string) {
	w.t.Helper()
	press(w.t, w.p, keys...)
	_ = w.p.Do(func(*Context) {})
}

// at returns where the open popup shows a text.
func (w *popupWindow) at(text string) (x, y float64) {
	w.t.Helper()
	_ = w.p.Do(func(*Context) {
		u := w.p.popup
		if u == nil {
			w.t.Fatal("no popup")
		}
		_ = u.page.Do(func(pc *Context) {
			var walk func(n *html.Node)
			walk = func(n *html.Node) {
				for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
					if ch.Type == html.TextNode && strings.TrimSpace(ch.Data) == text && pc.isRendered(n) {
						r := pc.box(n)
						x, y = u.rect.X+r.x+r.w/2, u.rect.Y+r.y+r.h/2
					}
					walk(ch)
				}
			}
			walk(docBody(pc.doc))
		})
	})
	if x == 0 && y == 0 {
		w.t.Fatalf("the popup has no %q", text)
	}
	return x, y
}

func differs(a, b *image.RGBA) bool {
	n, _ := diffRGBA(a, b, 0)
	return n != 0
}

const takeLog = `log.splice(0).join(' ')`

func TestSelectPopup(t *testing.T) {
	w := newPopupWindow(t, popupPage)
	w.click(40, 30)
	kind, box := w.open()
	if kind != "select" || box.Min.X != 20 || box.Min.Y < 38 || box.Min.Y > 45 {
		t.Fatalf("a press opened %q at %v", kind, box)
	}
	w.want("open", takeLog, "mousedown@s mouseup@s click@s")
	img := w.frame("select")
	x, y := w.at("Five")
	red := false
	for i := -20; i < 20; i++ {
		for j := -8; j < 8; j++ {
			p := img.RGBAAt(int(x)+i, int(y)+j)
			red = red || p.R > 200 && p.G < 60 && p.B < 60
		}
	}
	if !red {
		t.Error("the option in red is not shown")
	}
	// a disabled option and a group's label cannot be chosen
	for _, s := range []string{"Three", "Group"} {
		w.click(w.at(s))
		if kind, _ := w.open(); kind != "select" {
			t.Fatalf("a click on %s closed the popup", s)
		}
	}
	w.click(w.at("Four"))
	if kind, _ := w.open(); kind != "" {
		t.Error("the popup is open after a choice")
	}
	w.want("chosen", "s.value+'|'+"+takeLog, "Four|input@s change@s")
	if n := len(w.layers); w.frame("closed") == nil || len(w.layers) != n-1 {
		t.Errorf("%d layers after the popup closed, had %d", len(w.layers), n)
	}

	// the same option again: no events
	w.click(40, 30)
	w.want("open", takeLog, "mousedown@s mouseup@s click@s")
	w.click(w.at("Four"))
	w.want("same", "s.value+'|'+"+takeLog, "Four|")

	// a press on the control closes its popup, and one elsewhere
	w.click(40, 30)
	w.click(40, 30)
	if kind, _ := w.open(); kind != "" {
		t.Error("a second press leaves the popup open")
	}
	w.click(40, 30)
	w.click(400, 350)
	if kind, _ := w.open(); kind != "" {
		t.Error("a press elsewhere leaves the popup open")
	}
	eval(t, w.p, takeLog)

	// press, drag, release
	w.mouse("mousePressed", 40, 30)
	x, y = w.at("Six")
	w.mouse("mouseMoved", x, y-4)
	w.mouse("mouseMoved", x, y)
	w.mouse("mouseReleased", x, y)
	w.want("dragged", "s.value+'|'+"+takeLog, "Six|mousedown@s mouseup@s click@s input@s change@s")

	// the page changes the control away
	w.click(40, 30)
	eval(t, w.p, "s.remove()")
	w.frame("removed")
	if kind, _ := w.open(); kind != "" {
		t.Error("the popup of a removed control is open")
	}
}

func TestSelectPopupKeys(t *testing.T) {
	w := newPopupWindow(t, popupPage)
	w.click(40, 30)
	eval(t, w.p, takeLog)
	w.press("ArrowDown", "ArrowDown") // (over the disabled one)
	w.want("while open", "s.value+'|'+"+takeLog, "Two|")
	w.press("Enter")
	w.want("Enter", "s.value+'|'+"+takeLog, "Five|input@s change@s")
	w.click(40, 30)
	w.press("o", "Escape")
	if kind, _ := w.open(); kind != "" {
		t.Error("Escape leaves the popup open")
	}
	w.want("Escape", "s.value", "Five")
	w.click(40, 30)
	eval(t, w.p, takeLog)
	w.press("o", "n", "Enter")
	w.want("type-ahead", "s.value+'|'+"+takeLog, "One|input@s change@s")
}

func TestDatePopups(t *testing.T) {
	w := newPopupWindow(t, popupPage)
	at := func(id string) (x, y float64) {
		_ = w.p.Do(func(c *Context) { r := c.box(c.byID(id)); x, y = r.x+r.w-8, r.y+r.h/2 })
		return x, y
	}
	w.click(at("d"))
	if kind, _ := w.open(); kind != "date" {
		t.Fatalf("a click on the indicator opened %q", kind)
	}
	eval(t, w.p, takeLog)
	w.click(w.at("17"))
	w.want("a day", "d.value+'|'+"+takeLog, "2024-01-17|input@d change@d")
	if kind, _ := w.open(); kind != "" {
		t.Error("open after a day was chosen")
	}
	w.click(at("d"))
	eval(t, w.p, takeLog)
	w.press("ArrowDown", "ArrowRight", "Enter")
	w.want("keys", "d.value+'|'+"+takeLog, "2024-01-25|input@d change@d")
	w.click(at("d"))
	eval(t, w.p, takeLog)
	w.click(w.at("Clear"))
	w.want("clear", "d.value+'|'+"+takeLog, "|input@d change@d")

	w.click(at("t"))
	eval(t, w.p, takeLog)
	w.click(w.at("AM"))
	w.want("time", "t.value+'|'+"+takeLog, "01:45|input@t change@t")
	w.press("Escape")

	// a color changes at each step, and tells change at the end
	x, y := at("c")
	w.click(x-20, y)
	kind, box := w.open()
	if kind != "color" {
		t.Fatalf("a click opened %q", kind)
	}
	eval(t, w.p, takeLog)
	w.click(float64(box.Max.X-16), float64(box.Min.Y+15)) // (inside the area's rounded corner)
	w.want("color", "(c.value !== '#3366cc') + '|' +"+takeLog, "true|input@c")
	w.click(400, 390)
	w.want("closed", takeLog, "change@c mousedown@HTML mouseup@HTML click@HTML")
}

func TestDatalistPopup(t *testing.T) {
	w := newPopupWindow(t, popupPage)
	x, y := 0.0, 0.0
	_ = w.p.Do(func(c *Context) { r := c.box(c.byID("l")); x, y = r.x+20, r.y+r.h/2 })
	w.click(x, y)
	if kind, _ := w.open(); kind != "list" {
		t.Fatalf("a click opened %q", kind)
	}
	eval(t, w.p, takeLog)
	w.press("b")
	w.at("Bern")
	w.press("ArrowDown", "Enter")
	w.want("picked", "l.value+'|'+"+takeLog, "Bern|keydown@l input@l input@l change@l")
	if kind, _ := w.open(); kind != "" {
		t.Error("open after a suggestion was taken")
	}
	w.press("Backspace", "Backspace", "Backspace", "a")
	w.click(w.at("Basel"))
	w.want("clicked", "l.value", "Basel")
}

func TestShowPicker(t *testing.T) {
	w := newPopupWindow(t, popupPage+`<input type=date id=ro readonly>`)
	show := func(id string) any {
		return eval(t, w.p, "(() => { try { "+id+".showPicker(); return 'ok' } catch (e) { return e.name + ': ' + e.message } })()")
	}
	for id, want := range map[string]string{
		"d":  "NotAllowedError: Failed to execute 'showPicker' on 'HTMLInputElement': HTMLInputElement::showPicker() requires user activation.",
		"s":  "NotAllowedError: Failed to execute 'showPicker' on 'HTMLSelectElement': showPicker() requires user activation.",
		"ro": "InvalidStateError: Failed to execute 'showPicker' on 'HTMLInputElement': HTMLInputElement::showPicker() cannot be used on immutable controls.",
	} {
		if got := show(id); got != want {
			t.Errorf("%s: %v", id, got)
		}
	}
	for _, id := range []string{"d", "s", "c"} {
		_ = w.p.Do(func(c *Context) { c.UserGesture() })
		if got := show(id); got != "ok" {
			t.Errorf("%s with a gesture: %v", id, got)
		}
		if kind, _ := w.open(); kind == "" {
			t.Errorf("%s shows no popup", id)
		}
	}
}

// A long list scrolls with the wheel over it, the page does not; closing
// the page or hiding it closes the popup.
func TestPopupScrolls(t *testing.T) {
	w := newPopupWindow(t, `<select id=s></select><div style="height:3000px"></div><script>for (let i = 0; i < 300; i++) s.append(new Option('Option ' + i))</script>`)
	w.click(40, 30)
	_, box := w.open()
	if h := box.Dy(); h < 200 || h > 400 {
		t.Fatalf("the popup is %d high in a window of 400", h)
	}
	before := w.frame("long")
	x, y := float64(box.Min.X+20), float64(box.Min.Y+50)
	_ = w.p.Do(func(c *Context) { c.MouseEvent("mouseWheel", MouseInit{X: x, Y: y, DeltaY: 200}) })
	_ = w.p.Do(func(*Context) {})
	if after := w.frame("scrolled"); !differs(before, after) {
		t.Error("the wheel did not scroll the list")
	}
	w.want("the page", "scrollY", "0")
	w.click(x, y)
	w.want("a click after scrolling", "s.selectedIndex > 5 && s.selectedIndex < 40", "true")
	w.click(40, 30)
	w.p.SetVisible(false)
	if kind, _ := w.open(); kind != "" {
		t.Error("the popup of a hidden page is open")
	}
}
