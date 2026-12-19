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
		Title:      "Scout Desktop",
		Handler:    handler,
		Renderer:   renderer,
		OnShutdown: shutdown,
		Width:      1280, Height: 800, MinWidth: 480, MinHeight: 320,
		TitleBar: shell.TitleBarOptions{
			Overlay: true, Height: 40, ControlsOffsetX: 6, ControlsOffsetY: 4,
		},
		FileMenu: []shell.MenuItem{
			{Title: "New Tab", Command: "new", Key: "t"},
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
// Only the window UI and the inspector run in the web view.
func application(start string, renderer *shell.Renderer) (http.Handler, func()) {
	ctx, cancel := context.WithCancel(context.Background())
	opts := browser.Options{FilePicker: pickFiles, Download: saveDownload}
	if renderer != nil { // (videos show in its surfaces)
		opts.Video, opts.Audio = mediaPlayers()
	}
	b := browser.New(opts)
	files, _ := fs.Sub(web, "web")
	index := template.Must(template.ParseFS(files, "index.html"))
	mux := http.NewServeMux()
	mux.Handle("/", http.FileServerFS(files))
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_ = index.Execute(w, start)
	})
	mux.HandleFunc("GET /tab", func(w http.ResponseWriter, r *http.Request) {
		serveTab(ctx, b, renderer, w, r)
	})
	mux.HandleFunc("GET /inspector", func(w http.ResponseWriter, r *http.Request) {
		// Install the frontend's host before it connects. Its owning tab
		// supplies the transport, just as it does in the Swift window.
		const host = `<script>
window.devtoolsHost = {post: s => frameElement.post(s)};
window.receive = batch => DevTools.receive(batch);
</script>`
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		io.WriteString(w, strings.Replace(devtools.FrontendHTML(), "</head>", host+"</head>", 1))
	})
	return mux, func() {
		cancel()
		b.Close()
	}
}
