// Command desktop runs Scout in a go-shell window on macOS or Windows.
package main

import (
	"context"
	"embed"
	"html/template"
	"io"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/adrianliechti/go-shell"
	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/devtools"
	"github.com/adrianliechti/scout/internal/engine"
)

//go:embed web
var web embed.FS

func main() {
	var renderer *shell.Renderer
	if os.Getenv("SCOUT_RENDERER") != "canvas" {
		renderer = new(shell.Renderer)
	}
	handler, shutdown := application(strings.Join(os.Args[1:], " "), renderer)
	prepareSettingsMenu()
	err := shell.Run(shell.Options{
		Title:      "Scout",
		Handler:    handler,
		Renderer:   renderer,
		OnShutdown: shutdown,
		Width:      1280, Height: 800, MinWidth: 480, MinHeight: 320,
		// The page zooms, not the window's interface.
		ZoomCommands: true,
		// macOS centers the traffic lights on the strip, as on a toolbar
		// (the tabs line up with them, scout.css); Windows' caption buttons
		// fill its height.
		TitleBar: shell.TitleBarOptions{Overlay: true, Height: 40},
		FileMenu: []shell.MenuItem{
			{Title: "New Tab", Command: "new", Key: "t"},
			{Title: "New Window", Command: "window", Key: "n"},
			{Title: "New Private Window", Command: "private-window", Key: "n", Shift: true},
			{Title: "Close Tab", Command: "close", Key: "w", Disabled: true},
			{Separator: true},
			{Title: "Open Location…", Command: "address", Key: "l"},
			{Title: "Back", Command: "back", Key: "[", Disabled: true},
			{Title: "Forward", Command: "forward", Key: "]", Disabled: true},
			{Title: "Show All History", Command: "history", Key: "y"},
			{Title: "Reload Tab", Command: "reload", Key: "r"},
			{Title: "Web Inspector", Command: "inspect", Key: "i", Alt: true},
			{Separator: true},
			{Title: "Export as PDF…", Command: "export-pdf", Key: "p"},
			{Title: "Export as Image…", Command: "export-image", Key: "s", Shift: true},
			{Title: "Settings…", Command: "settings", Key: ","},
			{Separator: true},
		},
	})
	if err != nil {
		log.Fatal(err)
	}
}

// go-shell serves this handler on its authenticated loopback listener.
// Only the window UI, Settings, History and the inspector run in the web
// view. The first window paints with renderer (nil: in canvas mode); the
// windows it opens get renderers of their own.
func application(start string, renderer *shell.Renderer) (http.Handler, func()) {
	engine.ManageMemory()
	ctx, cancel := context.WithCancel(context.Background())
	dir := profileDir()
	prefs := openPreferences(ctx, dir)
	options := func(private bool) browser.Options {
		opts := browser.Options{FilePicker: pickFiles, Download: prefs.saveDownload,
			ContentBlocker: &prefs.blocker, Developer: &prefs.developer,
			UserAgent: userAgent(), Languages: acceptLanguages(systemLanguages()), Device: thisDevice(),
			LoadImages: true, LoadFonts: true, SystemFonts: true,
			ScriptTimeout: 2 * time.Minute} // (the user can close the tab)
		if renderer != nil { // (videos show in its surfaces)
			opts.Video, opts.Audio = mediaPlayers()
		}
		if private {
			// Nothing of a private window outlives it: its cache is in
			// memory, and it has no storage on disk.
			opts.Cache, opts.CacheSize = browser.MemoryCache(), privateCacheSize
		} else {
			opts.Cache, opts.Storage = httpCache(), profileStorage(dir)
		}
		return opts
	}
	hist := openHistoryWithAge(dir, prefs.general().HistoryAge())
	prefs.history = hist
	a := newApp(ctx, browser.New(options(false)), hist, renderer)
	a.prefs = prefs
	a.newPrivate = func() *browser.Browser { return browser.New(options(true)) }
	files, _ := fs.Sub(web, "web")
	index := template.Must(template.ParseFS(files, "index.html"))
	mux := http.NewServeMux()
	mux.Handle("/", http.FileServerFS(files))
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("settings") == "1" {
			http.ServeFileFS(w, r, files, "settings.html")
			return
		}
		// A further window has its ID and what it opens in its address.
		page := struct {
			Start, Window string
			Private       bool
		}{Start: start}
		if q := r.URL.Query(); q.Get("window") != "" {
			page.Start, page.Window = q.Get("open"), q.Get("window")
			page.Private = a.isPrivate(page.Window)
		}
		if page.Start == "" {
			g := prefs.general()
			page.Start = g.StartPage(g.NewWindows)
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_ = index.Execute(w, page)
	})
	mux.HandleFunc("POST /window", func(w http.ResponseWriter, r *http.Request) {
		if err := a.newWindow("", r.URL.Query().Has("private")); err != nil {
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	hist.handle(mux)
	prefs.handle(mux)
	a.settingsRoutes(mux)
	mux.HandleFunc("GET /tab", func(w http.ResponseWriter, r *http.Request) {
		serveTab(a, w, r)
	})
	mux.HandleFunc("GET /inspector", func(w http.ResponseWriter, r *http.Request) {
		// Install the frontend's host before it connects. Its owning tab
		// supplies the transport.
		const host = `<script>
window.devtoolsHost = {post: s => frameElement.post(s)};
window.receive = batch => DevTools.receive(batch);
</script>`
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		io.WriteString(w, strings.Replace(devtools.FrontendHTML(), "</head>", host+"</head>", 1))
	})
	return mux, func() {
		cancel()
		<-prefs.done
		a.close()
		hist.close()
	}
}

// privateCacheSize bounds the HTTP cache of private windows, which they
// keep in memory.
const privateCacheSize = 64 << 20

// profileDir is the directory of the profile: what pages store (cookies,
// localStorage, IndexedDB, the Cache API and their file systems) and the
// browsing history, kept across runs as a browser's profile. It is
// Scout/Default in the user's configuration directory (Application
// Support on macOS, AppData on Windows), or the directory SCOUT_PROFILE
// names. SCOUT_PROFILE=off keeps nothing ("").
func profileDir() string {
	dir := os.Getenv("SCOUT_PROFILE")
	switch dir {
	case "off":
		return ""
	case "":
		base, err := os.UserConfigDir()
		if err != nil {
			return ""
		}
		dir = filepath.Join(base, "Scout", "Default")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		log.Printf("profile: %v", err)
		return ""
	}
	return dir
}

// profileStorage is where the browser keeps what pages store: Storage in
// the profile (nil without one).
func profileStorage(dir string) browser.CacheFS {
	if dir == "" {
		return nil
	}
	fsys, err := browser.DirCache(filepath.Join(dir, "Storage"))
	if err != nil {
		log.Printf("profile: %v", err)
		return nil
	}
	return fsys
}

// httpCache is where the tabs' HTTP cache keeps responses across runs, as
// a browser's disk cache: Scout/http in the user's cache directory, or the
// directory SCOUT_CACHE names. SCOUT_CACHE=off turns it off (nil).
func httpCache() browser.CacheFS {
	dir := os.Getenv("SCOUT_CACHE")
	switch dir {
	case "off":
		return nil
	case "":
		base, err := os.UserCacheDir()
		if err != nil {
			return nil
		}
		dir = filepath.Join(base, "Scout", "http")
	}
	fsys, err := browser.DirCache(dir)
	if err != nil {
		log.Printf("http cache: %v", err)
		return nil
	}
	return fsys
}
