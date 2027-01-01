module github.com/adrianliechti/scout/app/desktop

go 1.27.5

require (
	github.com/adrianliechti/go-shell v0.1.13-0.20261231135209-5fe5b85c0f0d
	github.com/adrianliechti/scout v0.0.0
	github.com/coder/websocket v1.8.16
	golang.org/x/image v0.49.0
	golang.org/x/sys v0.51.0
)

require (
	github.com/ugorji/go/codec v1.3.2 // indirect
	golang.org/x/net v0.65.0 // indirect
	golang.org/x/text v0.45.0 // indirect
)

replace github.com/adrianliechti/scout => ../..

tool github.com/adrianliechti/go-shell/cmd/appbundle
