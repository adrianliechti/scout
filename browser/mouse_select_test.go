package browser

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

// TestSelectWithMouse replays the mouse input of testdata/mouse/record.mjs
// and compares the selection and the events with Chrome's.
func TestSelectWithMouse(t *testing.T) {
	for _, name := range []string{"selection", "ends"} {
		t.Run(name, func(t *testing.T) { testSelectWithMouse(t, "testdata/mouse/"+name) })
	}
}

func testSelectWithMouse(t *testing.T, file string) {
	page, err := os.ReadFile(file + ".html")
	if err != nil {
		t.Fatal(err)
	}
	record, err := os.ReadFile(file + ".txt")
	if err != nil {
		t.Fatal(err)
	}
	for _, rec := range strings.Split("\n"+strings.TrimSpace(string(record)), "\n") {
		if rec == "" || rec[0] == '\t' {
			continue
		}
		name := strings.TrimSuffix(rec, ":")
		_, steps, _ := strings.Cut("\n"+string(record), "\n"+rec+"\n")
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, p := newTestPage(t)
			p.SetViewport(1280, 720)
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			if err := p.SetContent(ctx, string(page)); err != nil {
				t.Fatal(err)
			}
			m := &testMouse{t: t, p: p}
			for _, step := range strings.Split(steps, "\n") {
				step, ok := strings.CutPrefix(step, "\t")
				if !ok {
					break
				}
				do, want, _ := strings.Cut(step, ": ")
				m.step(do)
				got := ""
				if err := p.Do(func(c *Context) {
					got = evalString(t, c, `S() + " " + L.splice(0).join()`)
				}); err != nil {
					t.Fatal(err)
				}
				if got != want {
					t.Errorf("%s:\n got %s\nwant %s", do, got, want)
				}
			}
		})
	}
}

// testMouse is a mouse following the steps of testdata/mouse/record.mjs.
type testMouse struct {
	t    *testing.T
	p    *Page
	x, y float64
}

func evalString(t *testing.T, c *Context, expr string) string {
	t.Helper()
	v, err := c.Evaluate(expr)
	if err != nil {
		t.Fatal(err)
	}
	return v.String()
}

func (m *testMouse) event(kind string, x, y float64, init MouseInit) {
	m.t.Helper()
	init.X, init.Y, m.x, m.y = x, y, x, y
	if err := m.p.Do(func(c *Context) { c.MouseEvent(kind, init) }); err != nil {
		m.t.Fatal(err)
	}
}

func (m *testMouse) step(do string) {
	t := m.t
	t.Helper()
	op, rest, _ := strings.Cut(do, " ")
	args := strings.Fields(rest)
	if op == "click" || op == "dbl" || op == "triple" || op == "right" || op == "shift" {
		args = []string{rest}
	}
	if op == "pd" {
		_ = m.p.Do(func(c *Context) { evalString(t, c, "window.pd = '"+rest+"'") })
		return
	}
	var pts [][2]float64
	for _, a := range args {
		var pt [2]float64
		spec, _ := json.Marshal(a)
		if err := m.p.Do(func(c *Context) {
			if err := json.Unmarshal([]byte(evalString(t, c, "JSON.stringify(at("+string(spec)+"))")), &pt); err != nil {
				t.Fatal(err)
			}
		}); err != nil {
			t.Fatal(err)
		}
		pts = append(pts, pt)
	}
	press := func(n int, button, mods int) {
		m.event("mouseMoved", pts[0][0], pts[0][1], MouseInit{Button: -1, Modifiers: mods})
		at := pts[0]
		for i := 1; i <= n; i++ {
			m.event("mousePressed", at[0], at[1], MouseInit{Button: button, Buttons: ButtonBit(button), ClickCount: i, Modifiers: mods})
			if i == n && len(pts) > 1 {
				to := pts[1]
				m.event("mouseMoved", (at[0]+to[0])/2, (at[1]+to[1])/2, MouseInit{Button: button, Buttons: ButtonBit(button)})
				m.event("mouseMoved", to[0], to[1], MouseInit{Button: button, Buttons: ButtonBit(button)})
				at = to
			}
			m.event("mouseReleased", at[0], at[1], MouseInit{Button: button, ClickCount: i, Modifiers: mods})
		}
	}
	switch op {
	case "click", "drag":
		press(1, 0, 0)
	case "dbl", "dbldrag":
		press(2, 0, 0)
	case "triple", "tripledrag":
		press(3, 0, 0)
	case "right":
		press(1, 2, 0)
	case "shift":
		press(1, 0, 8)
	case "down":
		m.event("mouseMoved", pts[0][0], pts[0][1], MouseInit{Button: -1})
		m.event("mousePressed", pts[0][0], pts[0][1], MouseInit{Buttons: 1, ClickCount: 1})
	case "up":
		m.event("mouseReleased", m.x, m.y, MouseInit{ClickCount: 1})
	case "wait": // (the click count says what a press belongs to)
	default:
		t.Fatalf("unknown step %q", do)
	}
}
