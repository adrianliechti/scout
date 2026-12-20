# Scout app

[Scout](desktop) is a tabbed browser for macOS 14+ and Windows 11 built on
scout. Run its commands from [`desktop`](desktop): `task run -- go.dev` to
open a page, `task build` to package the app and `task test` to run its
tests.

This directory is a [Go module](go.mod) of its own, which uses scout from
this checkout. Go downloads [go-shell](https://github.com/adrianliechti/go-shell)
and the other desktop dependencies automatically.
