# Scout apps

- [Scout](desktop) is a tabbed browser for macOS 26+ and Windows 11 built
  on scout. Run its commands from [`desktop`](desktop): `task run -- go.dev`
  to open a page, `task build` to package the app and `task test` to run
  its tests.
- [Scout on the web](web) is scout compiled to WebAssembly, in a web page.
  Run `task run` in [`web`](web) and open `http://localhost:8080`.
- [Scout for iPhone and iPad](ios) uses UIKit. Run `task preview` in
  [`ios`](ios) on an Apple silicon Mac, or `task install` for a USB device
  after configuring development signing.

Each app is a Go module of its own, which uses scout from this checkout.
All three drive their tabs with [`internal/engine`](../internal/engine).
The desktop and web apps share [`page.js`](desktop/web/page.js) when they
paint in a web view. Go downloads [go-shell](https://github.com/adrianliechti/go-shell)
and the other desktop dependencies automatically.
