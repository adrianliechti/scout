package browser

import (
	"os"
	"strings"
	"testing"
	"time"
)

func TestFrameDuringUnload(t *testing.T) {
	_, p := newTestPage(t)
	loadHTML(t, p, `<body><iframe id="f" srcdoc="ready"></iframe>`)
	got := eval(t, p, `(() => {
		const f = document.getElementById('f'), w = f.contentWindow, d = f.contentDocument;
		const seen = [];
		const record = e => seen.push([e.type, f.contentWindow === w, f.contentDocument === d,
			w.frameElement === f, w.closed, window.length, !!f.parentNode].join());
		w.addEventListener('pagehide', record);
		w.addEventListener('unload', record);
		f.remove();
		seen.push([f.contentWindow === null, f.contentDocument === null, w.closed].join());
		return seen.join(' ');
	})()`)
	want := "pagehide,true,true,true,false,1,true unload,true,true,true,false,1,true true,true,true"
	if got != want {
		t.Errorf("removing iframe = %s, want %s", got, want)
	}
}

func TestFrameNavigationDuringUnload(t *testing.T) {
	_, p := newTestPage(t)
	loadHTML(t, p, `<body><iframe id="f" srcdoc="old"></iframe>`)
	got := evalAsync(t, p, `
		const f = document.getElementById("f"), w = f.contentWindow, d = f.contentDocument;
		const seen = [], next = new Promise(resolve => f.onload = () => resolve());
		const record = e => {
			const stayed = f.contentDocument === d && d.open() === d && d.body.textContent === "old";
			seen.push([e.type, stayed, d.visibilityState].join());
		};
		for (const name of ['beforeunload', 'pagehide', 'unload']) w.addEventListener(name, record);
		d.addEventListener('visibilitychange', record);
		f.srcdoc = "new";
		await next;
		seen.push(f.contentDocument.body.textContent); seen.join(' ')`)
	const want = "beforeunload,true,visible pagehide,true,visible visibilitychange,true,hidden unload,true,hidden new"
	if got != want {
		t.Fatalf("navigating iframe = %s, want %s", got, want)
	}
}

func TestInsertionAfterFrameUnload(t *testing.T) {
	for _, tc := range []struct{ name, action, want string }{
		{"parent moved", `
			unload(() => fresh.appendChild(box));
			return [attempt(() => box.replaceChildren(fresh)), box.parentNode === fresh,
				fresh.parentNode === null, box.childNodes.length, observer.takeRecords()[0]?.removedNodes.length];`,
			"HierarchyRequestError,true,true,0,1"},
		{"document populated", `
			const doc = document.implementation.createDocument(null, null);
			unload(() => doc.appendChild(doc.createElement('first')));
			return [attempt(() => doc.replaceChildren(box)), doc.childElementCount, doc.documentElement.localName, box.parentNode === null];`,
			"HierarchyRequestError,1,first,true"},
		{"reference moved", `
			const ref = fresh.appendChild(document.createElement('i'));
			unload(() => ref.remove());
			return [attempt(() => fresh.insertBefore(box, ref)), fresh.childNodes.length, box.parentNode === null];`,
			"NotFoundError,0,true"},
		{"node reattached", `
			const elsewhere = document.createElement('div');
			unload(() => elsewhere.appendChild(box));
			return [attempt(() => fresh.appendChild(box)), fresh.childNodes.length, box.parentNode === elsewhere];`,
			"HierarchyRequestError,0,true"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, p := newTestPage(t)
			setContent(t, p, `<!DOCTYPE html><div id="box"><iframe id="f" srcdoc="ready"></iframe></div>`)
			waitFor(t, p, "f.contentDocument.body.textContent", "ready")
			got := eval(t, p, `(() => {
				const box = document.getElementById('box'), fresh = document.createElement('div');
				const observer = new MutationObserver(() => {});
				observer.observe(box, { childList: true });
				const unload = fn => f.contentWindow.addEventListener('unload', fn);
				const attempt = fn => { try { fn(); } catch (e) { return e.name; } };
				`+tc.action+`
			})().join(',')`)
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

// TestMutationObservers compares the records observers get with Chrome's
// (testdata/mutobs.txt).
func TestMutationObservers(t *testing.T) {
	src, err := os.ReadFile("testdata/mutobs.js")
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile("testdata/mutobs.txt")
	if err != nil {
		t.Fatal(err)
	}
	_, p := newTestPage(t)
	setContent(t, p, `<!DOCTYPE html><body></body>`)
	eval(t, p, "globalThis.res = ''; "+string(src)+".then((r) => { res = r }); 0")
	var res string
	for i := 0; res == "" && i < 500; i++ {
		time.Sleep(10 * time.Millisecond)
		res = eval(t, p, "res")
	}
	got := strings.Split(res, "\n")
	exp := strings.Split(strings.TrimRight(string(want), "\n"), "\n")
	for i := range max(len(got), len(exp)) {
		var g, w string
		if i < len(got) {
			g = got[i]
		}
		if i < len(exp) {
			w = exp[i]
		}
		if g != w {
			t.Errorf("line %d\n got %s\nwant %s", i+1, g, w)
		}
	}
}
