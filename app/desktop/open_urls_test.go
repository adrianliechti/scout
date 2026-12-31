package main

import (
	"context"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/adrianliechti/go-shell"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

func TestOpenURLsAtLaunchAndWhileRunning(t *testing.T) {
	const home = "https://example.org/home"
	const first = "https://example.org/page?x=1&y=2#fragment"
	const second = "https://example.org/a%20b"
	const third = "http://localhost:8080/third"
	a, shutdown := application(home, nil)
	defer shutdown()
	a.openURLs("", []string{first, second})
	a.openURLs("", []string{third})
	get := func(path string) string {
		t.Helper()
		w := httptest.NewRecorder()
		a.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		return w.Body.String()
	}
	if body := get("/settings.html"); !strings.Contains(body, `src="settings.js"`) {
		t.Fatal("the Settings page is missing")
	}
	if body := get("/"); !strings.Contains(body, `data-start="`+html.EscapeString(first)+`"`) || strings.Contains(body, home) {
		t.Fatalf("first link did not replace homepage: %s", body)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	server := httptest.NewServer(a)
	defer server.Close()
	endpoint := server.URL + "/open-urls"
	_, resp, err := websocket.Dial(ctx, endpoint, &websocket.DialOptions{HTTPHeader: http.Header{"Origin": {"https://other.example"}}})
	if err == nil || resp == nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-origin URL feed response %v, error %v", resp, err)
	}
	// The native View menu can reload the interface before it connects.
	// It restores its old tabs from sessionStorage and ignores data-start.
	if body := get("/"); !strings.Contains(body, `data-start="`+home+`"`) {
		t.Fatal("reload took a pending link as the start page")
	}
	c, _, err := websocket.Dial(ctx, endpoint, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	check := func(want ...string) {
		t.Helper()
		var urls []string
		if err := wsjson.Read(ctx, c, &urls); err != nil || !slices.Equal(urls, want) {
			t.Fatalf("got %q, %v, want %q", urls, err, want)
		}
	}
	check(second, third)
	a.openURLs("", []string{first, second})
	check(first, second)
	if body := get("/"); !strings.Contains(body, `data-start="`+home+`"`) {
		t.Fatal("a consumed URL was replayed")
	}
}

// The first tab is already spoken for when a tab gets a window of its
// own. Links from other apps must reach the window in additional tabs.
func TestOpenURLsDuringMove(t *testing.T) {
	a, shutdown := application("", nil)
	defer shutdown()
	var opened windowLog
	a.open = opened.open
	const tab = `{"Location":{"URL":"https://example.org/moved"}}`
	if err := a.openWindow(openWindow{tab: tab}); err != nil {
		t.Fatal(err)
	}
	o := opened[0]
	id := o.Params["window"]
	const link = "https://example.org/external"
	o.OnOpenURLs([]string{link})
	w := httptest.NewRecorder()
	a.ServeHTTP(w, httptest.NewRequest("GET", "/?window="+id, nil))
	if !strings.Contains(html.UnescapeString(w.Body.String()), tab) {
		t.Error("the first page did not get the moved tab")
	}
	if got := a.links[id].take(); !slices.Equal(got, []string{link}) {
		t.Errorf("queued links = %q, want [%s]", got, link)
	}
	if a.startTab(id) != "" {
		t.Error("the window would replay a previously moved tab")
	}
}

func TestOpenURLsChooseRegularWindows(t *testing.T) {
	a, shutdown := application("", nil)
	defer shutdown()
	opened := make(chan shell.WindowOptions, 3)
	a.open = func(o shell.WindowOptions) (appWindow, error) {
		opened <- o
		return new(shell.Window), nil
	}
	if err := a.newWindow("", true); err != nil {
		t.Fatal(err)
	}
	private := <-opened
	if !private.Auxiliary || private.OnOpenURLs != nil {
		t.Fatal("a private window could accept OS events")
	}
	w := httptest.NewRecorder()
	a.ServeHTTP(w, httptest.NewRequest("GET", "/open-urls?window="+private.Params["window"], nil))
	if w.Code != http.StatusGone {
		t.Fatalf("private URL feed returned %d", w.Code)
	}
	if err := a.newWindow("", false); err != nil {
		t.Fatal(err)
	}
	other := <-opened
	if other.Auxiliary || other.OnOpenURLs == nil {
		t.Fatal("a regular window cannot receive links")
	}
	const link = "https://example.org/external"
	other.OnOpenURLs([]string{link})
	if a.firstURL("") != "" || a.firstURL(other.Params["window"]) != link {
		t.Fatal("link delivered to the wrong window")
	}
	other.OnClose()
	a.forget("") // only the private window remains
	resume := make(chan struct{})
	defer close(resume)
	a.open = func(o shell.WindowOptions) (appWindow, error) {
		opened <- o
		<-resume
		return new(shell.Window), nil
	}
	a.openURLs("", []string{link})
	select {
	case regular := <-opened:
		const next = "https://example.org/next"
		a.openURLs("", []string{next})
		if regular.Auxiliary || a.firstURL(regular.Params["window"]) != link || a.firstURL(private.Params["window"]) != "" {
			t.Fatal("the link did not open in a new regular window")
		}
		if got := a.links[regular.Params["window"]].take(); !slices.Equal(got, []string{next}) {
			t.Fatalf("links queued during window creation = %q", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no regular window opened")
	}
}

func TestProfilePathBeforeStartup(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("SCOUT_PROFILE", "profile")
	relative := profilePath()
	if !filepath.IsAbs(relative) {
		t.Fatalf("profile identity %q isn't absolute", relative)
	}
	t.Setenv("SCOUT_PROFILE", relative+string(filepath.Separator))
	if profilePath() != relative {
		t.Fatal("two identities for one profile")
	}
	if _, err := os.Stat(relative); !os.IsNotExist(err) {
		t.Fatal("identifying the profile for registration created it")
	}
	t.Setenv("SCOUT_PROFILE", "off")
	if profilePath() != "" || profileDir() != "" {
		t.Fatal("temporary profile has a directory")
	}
}

func TestOnlyOpenedHTMLDocumentIsGranted(t *testing.T) {
	t.Setenv("SCOUT_PROFILE", t.TempDir())
	dir := t.TempDir()
	makeFile := func(name, body string) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		path = filepath.ToSlash(path)
		if runtime.GOOS == "windows" {
			path = "/" + path
		}
		return (&url.URL{Scheme: "file", Path: path}).String()
	}
	doc := makeFile("selected #1.html", `<title>Selected</title><script src="other.js"></script>`)
	makeFile("other.js", `document.title = "Other"`)
	other := makeFile("another.html", "<title>Another</title>")
	a, shutdown := application("", nil)
	defer shutdown()
	p := a.browser.NewPage()
	if err := p.Navigate(t.Context(), doc); err == nil {
		t.Fatal("a local file loaded before a native open event")
	}
	a.openURLs("", []string{doc})
	if err := p.Navigate(t.Context(), doc); err != nil || p.Title() != "Selected" {
		t.Fatalf("selected document: %q, %v", p.Title(), err)
	}
	if err := p.Navigate(t.Context(), other); err == nil {
		t.Fatal("another local file was allowed")
	}
	private := a.newPrivate()
	defer private.Close()
	if err := private.NewPage().Navigate(t.Context(), doc); err == nil {
		t.Fatal("a private window inherited the document grant")
	}
}

// As in a local screenshot gallery, the page builds images from links
// after the user opens it. The images themselves are not document grants.
func TestOpenLocalGallery(t *testing.T) {
	t.Setenv("SCOUT_PROFILE", t.TempDir())
	dir := t.TempDir()
	doc := filepath.Join(dir, "gallery #1.html")
	const gallery = `<!doctype html><body style="margin:0">
		<a href="frame%20%231.png"></a>
		<script>
		const image = new Image();
		image.src = document.querySelector('a').href;
		document.body.append(image);
		</script>`
	if err := os.WriteFile(doc, []byte(gallery), 0600); err != nil {
		t.Fatal(err)
	}
	if err := writeExport(filepath.Join(dir, "frame #1.png"), testCapture(), time.Now()); err != nil {
		t.Fatal(err)
	}
	a, shutdown := application("", nil)
	defer shutdown()
	a.pickDocument(t.Context(), "", func(opts shell.FilePickerOptions) ([]string, error) {
		if !slices.Contains(opts.Extensions, "html") || !slices.Contains(opts.Extensions, "xhtml") {
			t.Fatalf("missing web pages in picker: %v", opts.Extensions)
		}
		return []string{doc}, nil
	})
	raw := a.firstURL("")
	w := openWindowPage(t, a.browser, raw+"#first")
	w.wait("local image", "document.images[0]?.naturalWidth > 0", "true")
	if a.documents.allowed(w.eval("image.src")) {
		t.Error("a displayed image was granted as a separate document")
	}

	// Browsing the gallery changes only the fragment. Reload and Back
	// must still be able to open the original file and show its images.
	w.eval(`location.hash = "next"; 0`)
	w.wait("next screen", "location.hash", "#next")
	done := make(chan error, 1)
	w.page.Reload(func(_ string, err error) { done <- err })
	if err := <-done; err != nil {
		t.Fatalf("reload: %v", err)
	}
	w.wait("image after reload", "document.images[0]?.naturalWidth > 0", "true")
	w.eval(`history.replaceState(null, "", "#more"); 0`)
	if err := w.page.Navigate(t.Context(), "data:text/html,<title>Away</title>"); err != nil {
		t.Fatal(err)
	}
	w.page.GoHistory(-1)
	w.wait("back to the gallery", "location.hash", "#more")
	w.wait("image after Back", "document.images[0]?.naturalWidth > 0", "true")
}
