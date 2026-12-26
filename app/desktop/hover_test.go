package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/adrianliechti/scout/browser"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

// desktopInputs runs page.js with space for the toolbar and returns the
// messages sent by the web view for each group of interactions.
func desktopInputs(t *testing.T, b *browser.Browser) func(func(*browser.Context)) []input {
	t.Helper()
	script, err := web.ReadFile("web/page.js")
	if err != nil {
		t.Fatal(err)
	}
	window := b.NewPage()
	window.AddBinding("sendInput")
	var inputs []input
	window.Subscribe(func(e browser.Event) {
		if call, ok := e.(browser.BindingCalledEvent); ok {
			var in input
			if err := json.Unmarshal([]byte(call.Payload), &in); err != nil {
				t.Error(err)
			}
			inputs = append(inputs, in)
		}
	})
	if err := window.SetContent(t.Context(), `<!doctype html><body style="margin:0;padding-left:20px">
		<nav style="height:40px">Toolbar</nav>
		<div class="viewport" tabindex="0" style="width:240px;height:200px"><div class="page"></div></div>
		<script type="module">`+string(script)+`
		window.testPage = new Page(document.body, (Type, data) => sendInput(JSON.stringify({Type, ...data})));
		</script>`); err != nil {
		t.Fatal(err)
	}

	return func(act func(*browser.Context)) []input {
		t.Helper()
		if err := window.Do(func(c *browser.Context) {
			inputs = nil
			act(c)
		}); err != nil {
			t.Fatal(err)
		}
		return inputs
	}
}

func desktopMouse(t *testing.T, b *browser.Browser) func(x, y float64) input {
	t.Helper()
	run := desktopInputs(t, b)
	placed := false
	return func(x, y float64) input {
		t.Helper()
		moves := run(func(c *browser.Context) {
			c.MouseEvent("mouseMoved", browser.MouseInit{X: x + 20, Y: y + 40})
		})
		// the first event tells where the page is in the window
		if !placed && len(moves) > 1 && moves[0].Type == "window" {
			placed = true
			if w := moves[0].Window; w.ViewX != 20 || w.Zoom != 1 {
				t.Errorf("window: %+v", w)
			}
			moves = moves[1:]
		}
		if len(moves) != 1 || moves[0].Type != "move" || moves[0].Mouse.X != x || moves[0].Mouse.Y != y {
			t.Fatalf("at (%g, %g), expected one move at those page coordinates, got %+v", x, y, moves)
		}
		return moves[0]
	}
}

// hoverPage delivers the desktop's moves to the document and checks the
// fixture's state after each step, including moves outside the viewport.
func hoverPage(t *testing.T, html string) func(x, y float64, want string) {
	t.Helper()
	b := browser.New(browser.Options{})
	t.Cleanup(b.Close)
	mouse := desktopMouse(t, b)
	page := b.NewPage()
	page.SetViewport(240, 200)
	if err := page.SetContent(t.Context(), html); err != nil {
		t.Fatal(err)
	}
	return func(x, y float64, want string) {
		t.Helper()
		in := mouse(x, y)
		if err := page.Do(func(c *browser.Context) {
			c.MouseEvent("mouseMoved", in.Mouse)
			got, err := c.Evaluate("state()")
			if err != nil {
				t.Error(err)
			} else if got.String() != want {
				t.Errorf("at (%g, %g), got %q, want %q", x, y, got.String(), want)
			}
		}); err != nil {
			t.Fatal(err)
		}
	}
}

func TestHeaderMenuMouseEnterLeave(t *testing.T) {
	check := hoverPage(t, `<!doctype html><style>
		body { margin:0 }
		header { display:flex }
		nav { position:relative; width:120px; height:40px }
		button, a { display:block; width:120px; height:40px }
		nav div { position:absolute; top:40px }
		main { height:160px }
		</style>
		<header>
			<nav id="shop">
				<button id="products">Products</button>
				<div hidden><a id="new" href="#new">New</a><a id="sale" href="#sale">Sale</a></div>
			</nav>
			<nav id="help"><button id="support">Support</button><div hidden><a id="docs" href="#docs">Docs</a></div></nav>
		</header>
		<main id="content">Content</main>
		<script>
		const menus = [...document.querySelectorAll('nav')], events = [];
		for (const menu of menus) {
			for (const type of ['mouseenter', 'mouseleave']) {
				menu.addEventListener(type, e => {
					events.push(e.type + '@' + menu.id + '(' + (e.relatedTarget?.id ?? 'null') + ')');
					menu.querySelector('div').hidden = e.type === 'mouseleave';
				});
			}
		}
		function state() {
			const hover = menus.filter(m => m.matches(':hover')).map(m => m.id);
			const open = menus.filter(m => m.querySelector('a').offsetHeight).map(m => m.id);
			return 'hover=' + hover + ' open=' + open + ' events=' + events.splice(0).join(' ');
		}
		</script>`)
	move := func(x, y float64, menu, events string) {
		t.Helper()
		check(x, y, "hover="+menu+" open="+menu+" events="+events)
	}
	move(30, 120, "", "")
	move(30, 20, "shop", "mouseenter@shop(content)")
	move(31, 21, "shop", "")
	move(30, 60, "shop", "")  // the dropdown is outside the header's box
	move(30, 100, "shop", "") // sibling link
	move(30, 20, "shop", "")
	move(30, 60, "shop", "")
	move(150, 20, "help", "mouseleave@shop(support) mouseenter@help(new)")
	move(150, 60, "help", "")
	move(150, 120, "", "mouseleave@help(content)")
	move(30, 20, "shop", "mouseenter@shop(content)")
	move(30, -10, "", "mouseleave@shop(null)") // up into the toolbar
	move(30, 20, "shop", "mouseenter@shop(null)")
}

// Crossing a viewport edge leaves the innermost target first. Coming back
// enters its ancestors first, even when returning to the very same target.
func TestMouseViewportEdges(t *testing.T) {
	move := hoverPage(t, `<!doctype html><body style="margin:0">
		<nav id="menu"><div id="item" style="height:200px"></div></nav>
		<script>
		const events = [];
		for (const node of document.querySelectorAll('nav, div')) {
			for (const type of ['pointerenter', 'pointerleave', 'mouseenter', 'mouseleave']) {
				node.addEventListener(type, e => {
					if (e.bubbles || !e.isTrusted || e.relatedTarget !== null) events.push('invalid');
					events.push(e.type + '@' + e.target.id);
				});
			}
		}
		document.onmousemove = e => events.push('move(' + e.movementX + ',' + e.movementY + ')');
		function state() { return events.splice(0).join(' '); }
		</script>`)
	const enter = "pointerenter@menu pointerenter@item mouseenter@menu mouseenter@item move(0,0)"
	const leave = "pointerleave@item pointerleave@menu mouseleave@item mouseleave@menu"
	move(30, 20, enter)
	move(34, 18, "move(4,-2)")
	move(34, -1, leave)
	move(0, 0, enter)
	move(-1, 0, leave)
	move(239, 0, enter)
	move(240, 0, leave)
	move(239, 199, enter)
	move(239, 200, leave)
}

func TestMouseLeavesFrame(t *testing.T) {
	move := hoverPage(t, `<!doctype html><body style="margin:0">
		<iframe id="frame" style="border:0;width:120px;height:80px"
			srcdoc="<body style='margin:0'><nav id='menu' style='height:80px'>Menu</nav>"></iframe>
		<script>
		const events = [];
		const frame = document.querySelector('iframe');
		function watch(node) {
			node.onmouseenter = () => events.push('enter ' + node.id);
			node.onmouseleave = () => events.push('leave ' + node.id);
		}
		watch(frame);
		frame.onload = () => watch(frame.contentDocument.querySelector('nav'));
		function state() { return events.splice(0).join(', '); }
		</script>`)
	move(20, 20, "enter frame, enter menu")
	move(20, 30, "")
	move(20, -1, "leave menu, leave frame")
	move(20, 20, "enter frame, enter menu")
	move(150, 20, "leave menu, leave frame")
	move(150, -1, "") // both have already received their leave
}

// A CSS-only dropdown opens a second level to its right. Both levels extend
// beyond the sticky header, over the scrolled content.
func TestStickyHeaderHover(t *testing.T) {
	move := hoverPage(t, `<!doctype html><style>
		body { margin:0 }
		header { position:sticky; top:0; height:40px; width:100px; z-index:1 }
		#dropdown, #flyout { display:none; position:absolute; width:100px; height:40px }
		#dropdown { top:40px; left:0 }
		#flyout { top:0; left:100px }
		header:hover #dropdown, #dropdown:hover #flyout { display:block }
		main { height:1200px }
		</style>
		<header id="menu">Shop<div id="dropdown">Books<a id="flyout" href="#new">New</a></div></header>
		<main>Content</main>
		<script>
		scrollTo(0, 300);
		function state() {
			const hovered = [...document.querySelectorAll('[id]:hover')].map(n => n.id);
			const visible = [...document.querySelectorAll('[id]')].filter(n => n.offsetHeight).map(n => n.id);
			return [scrollY, hovered, visible].join('|');
		}
		</script>`)
	move(20, 120, "300||menu")
	move(20, 20, "300|menu|menu,dropdown")
	move(20, 60, "300|menu,dropdown|menu,dropdown,flyout")
	move(150, 60, "300|menu,dropdown,flyout|menu,dropdown,flyout")
	move(20, 20, "300|menu|menu,dropdown")
	move(20, -1, "300||menu")
	move(20, 60, "300||menu") // the former dropdown is no longer a hit target
}

// Exercise the tab's actual input queue and the cursor and link that the
// desktop shows. Wait for each change so the tab cannot coalesce the moves.
func TestTabSocketHover(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	b := browser.New(browser.Options{})
	defer b.Close()
	mouse := desktopMouse(t, b)
	handler, shutdown := application("", nil)
	defer shutdown()
	server := httptest.NewServer(handler)
	defer server.Close()
	conn, _, err := websocket.Dial(ctx, server.URL+"/tab", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	conn.SetReadLimit(4 << 20)
	send := func(in input) {
		t.Helper()
		if err := wsjson.Write(ctx, conn, in); err != nil {
			t.Fatal(err)
		}
	}
	const html = `<!doctype html><title>Menu</title><style>
		body { margin:0 }
		nav { position:relative; height:40px; cursor:help }
		a { display:none; position:absolute; top:40px; width:120px; cursor:pointer }
		nav:hover a, span { display:block; height:40px }
		main { height:160px; cursor:crosshair }
		</style>
		<nav>Help<a href="https://example.org/docs"><span>Docs</span></a></nav>
		<main>Content</main>`
	send(input{Type: "open", Text: "data:text/html;base64," + base64.StdEncoding.EncodeToString([]byte(html)),
		Width: 240, Height: 200, Scale: 1})
	read := func(kind string) json.RawMessage {
		t.Helper()
		for {
			typ, data, err := conn.Read(ctx)
			if err != nil {
				t.Fatalf("waiting for %s: %v", kind, err)
			}
			if typ == websocket.MessageBinary {
				send(input{Type: "painted"})
				continue
			}
			var msg struct {
				Type string
				Data json.RawMessage
			}
			if err := json.Unmarshal(data, &msg); err != nil {
				t.Fatal(err)
			}
			if msg.Type == kind {
				return msg.Data
			}
		}
	}
	var loc struct{ Title string }
	for loc.Title != "Menu" {
		if err := json.Unmarshal(read("location"), &loc); err != nil {
			t.Fatal(err)
		}
	}
	move := func(y float64, want hover) {
		t.Helper()
		send(mouse(30, y))
		var got hover
		if err := json.Unmarshal(read("hover"), &got); err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Fatalf("at y=%g, got %+v, want %+v", y, got, want)
		}
	}
	move(20, hover{Cursor: "help"})
	move(60, hover{Cursor: "pointer", Link: "https://example.org/docs"})
	move(-1, hover{Cursor: "default"})
	move(60, hover{Cursor: "crosshair"})
}
