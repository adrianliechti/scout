module github.com/adrianliechti/scout/app/desktop

go 1.27.5

require (
	github.com/adrianliechti/go-shell v0.1.13-0.20261220195249-0a3941f3fff4
	github.com/adrianliechti/scout v0.0.0
	github.com/coder/websocket v1.8.16
	golang.org/x/image v0.49.0
)

require (
	github.com/jchv/go-webview2 v0.0.0-20260205173254-56598839c808 // indirect
	github.com/jchv/go-winloader v0.0.0-20250406163304-c1995be93bd1 // indirect
	github.com/nfnt/resize v0.0.0-20180221191011-83c6a9932646 // indirect
	github.com/tc-hib/winres v0.3.1 // indirect
	golang.org/x/net v0.65.0 // indirect
	golang.org/x/sys v0.51.0 // indirect
	golang.org/x/text v0.45.0 // indirect
)

replace github.com/adrianliechti/scout => ../..

tool github.com/adrianliechti/go-shell/cmd/appbundle
