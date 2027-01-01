package browser

import (
	_ "embed"
	"fmt"
	"strings"
	"sync"

	"github.com/adrianliechti/scout/js"
)

// The JavaScript part of the platform is split by area. Each file is a
// function expression called with the native helper object N, in this order.
var (
	//go:embed polyfill.js
	polyfillSource string
	//go:embed webcrypto.js
	webcryptoSource string
	//go:embed idb.js
	idbSource string
	//go:embed urlpattern.js
	urlpatternSource string
	//go:embed streams.js
	streamsSource string
	//go:embed geometry.js
	geometrySource string
	//go:embed fetch.js
	fetchSource string
	//go:embed xhr.js
	xhrSource string
	//go:embed net.js
	netSource string
	//go:embed perf.js
	perfSource string
	//go:embed observers.js
	observersSource string
	//go:embed navapis.js
	navapisSource string
	//go:embed credentials.js
	credentialsSource string
	//go:embed cache.js
	cacheSource string
	//go:embed media.js
	mediaSource string
	//go:embed canvas.js
	canvasSource string
	//go:embed gpu.js
	gpuSource string
	//go:embed rtc.js
	rtcSource string
	//go:embed webrtc.js
	webrtcSource string
	//go:embed clipboard.js
	clipboardSource string
	//go:embed webapis.js
	webapisSource string
	//go:embed dom.js
	domPolyfillSource string
	//go:embed cssom.js
	cssomPolyfillSource string
	//go:embed worker.js
	workerSource string
	//go:embed serviceworker.js
	serviceWorkerSource string
	//go:embed swservices.js
	swServicesSource string
	//go:embed opfs.js
	opfsSource string
	//go:embed wasm.js
	wasmSource string
)

// polyfillFile is a file of the platform's JavaScript.
type polyfillFile struct {
	name, src     string
	*platformFile // its entry in platformfiles.txt
	// prg is the compiled file: a function that takes the globals it reads
	// (platformFile.reads) and returns the file's own. It is compiled on
	// first use.
	prg func() *js.Script
}

var polyfillFiles = sync.OnceValue(func() []*polyfillFile {
	table := platformFiles()
	var out []*polyfillFile
	for _, f := range []struct{ name, src string }{
		{"polyfill.js", polyfillSource},
		{"webcrypto.js", webcryptoSource},
		{"idb.js", idbSource},
		{"urlpattern.js", urlpatternSource},
		{"streams.js", streamsSource},
		{"geometry.js", geometrySource},
		{"fetch.js", fetchSource},
		{"xhr.js", xhrSource},
		{"net.js", netSource},
		{"perf.js", perfSource},
		{"observers.js", observersSource},
		{"navapis.js", navapisSource},
		{"credentials.js", credentialsSource},
		{"cache.js", cacheSource},
		{"media.js", mediaSource},
		{"canvas.js", canvasSource},
		{"gpu.js", gpuSource},       // after canvas.js: WebGL's and WebGPU's interfaces
		{"rtc.js", rtcSource},       // after canvas.js: canvas capture
		{"webrtc.js", webrtcSource}, // after rtc.js: its media streams
		{"clipboard.js", clipboardSource},
		{"webapis.js", webapisSource},
		{"dom.js", domPolyfillSource},
		{"cssom.js", cssomPolyfillSource},
		{"svg.js", svgSource},
		{"navigation.js", navigationSource},       // navigation.go
		{"worker.js", workerSource},               // reshapes a worker realm's global
		{"serviceworker.js", serviceWorkerSource}, // after worker.js too
		{"swservices.js", swServicesSource},       // after serviceworker.js: its registrations' managers
		{"opfs.js", opfsSource},                   // after worker.js: it needs the shaped worker globals
		{"wasm.js", wasmSource},                   // wasm.go
	} {
		pf := &polyfillFile{name: f.name, src: f.src, platformFile: table[f.name]}
		if pf.platformFile == nil {
			pf.platformFile = &platformFile{} // new: the test adds it
		}
		pf.prg = sync.OnceValue(func() *js.Script {
			p, err := js.CompileBuiltin("scout:"+f.name, "(function ({"+strings.Join(pf.reads, ",")+"}) { return ("+f.src+"\n)})")
			if err != nil {
				panic(fmt.Sprintf("%s: %v", f.name, err))
			}
			return p
		})
		out = append(out, pf)
	}
	return out
})

// preparePolyfill readies what the files need before the first runtime:
// their names (js.ShareNames), and the files every page runs, compiled in
// the background.
var preparePolyfill = sync.OnceFunc(func() {
	var names sync.WaitGroup
	for _, f := range polyfillFiles() {
		names.Go(func() { js.ShareNames(f.src) })
	}
	names.Wait()
	for _, f := range polyfillFiles() {
		if !f.lazy {
			go f.prg()
		}
	}
})

// runPolyfill installs the JavaScript part of the platform (URL, fetch,
// Blob, observers, ...). Each file receives the native helper object.
func (c *Context) runPolyfill() {
	c.installEventParents()
	c.installWebAPIHelpers(c.native())
	c.installClipboardNatives(c.native())
	c.installPasskeyNatives(c.native())
	c.installWorkerNatives(c.native())
	c.installStorageNatives(c.native())       // storage_natives.go
	c.installServiceWorkerNatives(c.native()) // serviceworker_natives.go
	c.installWasmNatives(c.native())          // wasm_natives.go
	c.installNavigationNatives(c.native())    // navigation.go
	c.installCustomStateNatives(c.native())   // internals.go
	c.installObserverNatives(c.native())      // observe.go
	c.installLazyNatives(c.native())          // platformfiles.go
	ft := c.page.filesTest
	if ft != nil && ft.after != nil {
		ft.after(c, "")
	}
	for _, f := range polyfillFiles() {
		if c.worker != nil && windowFiles[f.name] {
			continue
		}
		if c.deferrable(f) {
			c.deferFile(f)
			continue
		}
		if err := c.runFile(f); err != nil {
			panic(fmt.Sprintf("%s: %v", f.name, err))
		}
		if ft != nil && ft.after != nil {
			ft.after(c, f.name)
		}
	}
}
