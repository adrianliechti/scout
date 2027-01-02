//go:build js && wasm

package main

import (
	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/internal/engine"
)

// input is a message of the page: page.js's, and the open message, the
// first, which also has the proxy to fetch through.
type input struct {
	engine.Input
	Proxy string

	popup *browser.WindowOpenEvent // not from page.js: the page opens a window
}
