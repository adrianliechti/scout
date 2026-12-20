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

	"github.com/adrianliechti/go-shell"
	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/devtools"
)

//go:embed web
var web embed.FS

func main() {
	var renderer *shell.Renderer
	if os.Getenv("SCOUT_RENDERER") != "canvas" {
		renderer = new(shell.Renderer)
	}
	handler, shutdown := application(strings.Join(os.Args[1:], " "), renderer)
	err := shell.Run(shell.Options{
		Title:      "Scout",
		Handler:    handler,
		Renderer:   renderer,
		OnShutdown: shutdown,
		Width:      1280, Height: 800, MinWidth: 480, MinHeight: 320,
		// The page zooms, not the window's interface.
		ZoomCommands: true,
		TitleBar: shell.TitleBarOptions{
			Overlay: true, Height: 40, ControlsOffsetX: 6, ControlsOffsetY: 4,
		},
		FileMenu: []shell.MenuItem{
			{Title: "New Tab", Command: "new", Key: "t"},
			{Title: "New Window", Command: "window", Key: "n"},
			{Title: "Close Tab", Command: "close", Key: "w"},
			{Separator: true},
			{Title: "Open Location…", Command: "address", Key: "l"},
			{Title: "Back", Command: "back", Key: "[", Disabled: true},
			{Title: "Forward", Command: "forward", Key: "]", Disabled: true},
			{Title: "Reload Tab", Command: "reload", Key: "r"},
			{Title: "Web Inspector", Command: "inspect", Key: "i", Alt: true},
			{Separator: true},
		},
	})
	if err != nil {
		log.Fatal(err)
	}
}

// go-shell serves this handler on its authenticated loopback listener.
// Only the window UI and the inspector run in the web view. The first
// window paints with renderer (nil: in canvas mode); the windows it opens
// get renderers of their own.
func application(start string, renderer *shell.Renderer) (http.Handler, func()) {
	ctx, cancel := context.WithCancel(context.Background())
	opts := browser.Options{FilePicker: pickFiles, Download: saveDownload, Cache: httpCache()}
	if renderer != nil { // (videos show in its surfaces)
		opts.Video, opts.Audio = mediaPlayers()
	}
	a := newApp(ctx, browser.New(opts), renderer)
	files, _ := fs.Sub(web, "web")
	index := template.Must(template.ParseFS(files, "index.html"))
	mux := http.NewServeMux()
	mux.Handle("/", http.FileServerFS(files))
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		// A further window has its ID and what it opens in its address.
		page := struct{ Start, Window string }{Start: start}
		if q := r.URL.Query(); q.Get("window") != "" {
			page = struct{ Start, Window string }{q.Get("open"), q.Get("window")}
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_ = index.Execute(w, page)
	})
	mux.HandleFunc("POST /window", func(w http.ResponseWriter, r *http.Request) {
		if err := a.newWindow(""); err != nil {
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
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
		a.browser.Close()
	}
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
