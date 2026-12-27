package stability

import (
	"testing"

	"github.com/adrianliechti/scout/browser"
)

// Manually advance animation frames. No wall clock delay or network is
// involved, and the production sampler still queries the layout engine.
func TestSamples(t *testing.T) {
	b := browser.New(browser.Options{ViewportWidth: 400, ViewportHeight: 300})
	defer b.Close()
	p := b.NewPage()
	if err := p.SetContent(t.Context(), `<!doctype html><style>
	body {margin:0;height:2000px}
	p {position:absolute;margin:0;width:100px;height:20px;top:10px}
	</style><p id="a">A</p><p id="b" style="opacity:0">B</p>`); err != nil {
		t.Fatal(err)
	}
	run := func(src string) {
		t.Helper()
		var evalErr error
		if err := p.Do(func(c *browser.Context) {
			_, evalErr = c.Evaluate(src)
		}); err != nil {
			t.Fatal(err)
		}
		if evalErr != nil {
			t.Fatal(evalErr)
		}
	}
	run(`window.requestAnimationFrame = cb => {window.tick=cb;return 1};
		window.cancelAnimationFrame = () => {window.tick=null};` + Init("p") + `;
		tick(10);
		a.style.top='12px'; b.style.top='120px'; tick(20);
		a.style.top='32px'; a.style.width='150px'; tick(30);
		scrollTo(0,10); tick(40); tick(50);`)
	got, err := Collect(p, true)
	if err != nil {
		t.Fatal(err)
	}
	if got.Frames != 5 || got.Pairs != 3 || got.Seen != 1 || got.Moves != 1 || got.Resizes != 1 ||
		got.Move.Node != "p#a" || got.Move.Pixels != 20 || got.Move.At != 30 || got.Resize.Pixels != 50 ||
		got.Displacement == nil || got.Displacement.Pixels != 22 || got.Displacement.From[1] != 10 {
		t.Fatalf("samples: %+v", got)
	}
	run(`tick(60); a.style.top='34px'; tick(70); a.style.top='35px'; tick(80);
		scrollTo(0,30); tick(90); a.style.display='none'; tick(100);
		a.style.display='block'; a.style.top='70px'; tick(110)`)
	got, err = Collect(p, true)
	if err != nil || got.Moves != 0 || got.Displacement == nil || got.Displacement.Pixels != 3 {
		t.Fatalf("gradual movement, scroll and reappearance: %+v, %v", got, err)
	}
	run("tick(120)")
	got, err = Collect(p, false)
	if err != nil || got.Frames != 1 || got.Pairs != 0 || got.String() != "insufficient samples" {
		t.Fatalf("new interval: %+v, %v", got, err)
	}
}

func TestFailedSample(t *testing.T) {
	if _, err := Read(func(string) (string, error) { return "undefined", nil }, false); err == nil {
		t.Fatal("missing sampler reported a successful load")
	}
}
