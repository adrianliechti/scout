package browser

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

const (
	chromeMacUA     = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
	chromeAndroidUA = "Mozilla/5.0 (Linux; Android 10; K) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Mobile Safari/537.36"
)

// fingerprintPage opens a page with opts on a local http server (a
// potentially trustworthy origin, like the https sites that probe).
func fingerprintPage(t *testing.T, opts Options) *Page {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.Write([]byte(`<!doctype html><title>fp</title>`))
	}))
	t.Cleanup(srv.Close)
	b := New(opts)
	t.Cleanup(b.Close)
	p := b.NewPage()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := p.Navigate(ctx, srv.URL+"/"); err != nil {
		t.Fatal(err)
	}
	return p
}

func expectEval(t *testing.T, p *Page, checks [][2]string) {
	t.Helper()
	for _, c := range checks {
		if g := eval(t, p, c[0]); g != c[1] {
			t.Errorf("%s = %q, want %q", c[0], g, c[1])
		}
	}
}

// TestFingerprintDesktop checks what fingerprinting scripts read in a
// desktop Chrome against what Chrome itself shows.
func TestFingerprintDesktop(t *testing.T) {
	p := fingerprintPage(t, Options{UserAgent: chromeMacUA})
	expectEval(t, p, [][2]string{
		// Media features follow the device profile.
		{`matchMedia('(hover: hover) and (any-hover: hover)').matches`, "true"},
		{`matchMedia('(pointer: fine) and (any-pointer: fine)').matches`, "true"},
		{`matchMedia('(pointer: coarse)').matches`, "false"},
		{`matchMedia('(resolution: ' + devicePixelRatio + 'dppx)').matches`, "true"},
		{`matchMedia('(-webkit-device-pixel-ratio: ' + devicePixelRatio + ')').matches`, "true"},
		{`matchMedia('(forced-colors: none) and (inverted-colors: none)').matches`, "true"},
		{`matchMedia('(color-gamut: srgb)').matches`, "true"},
		// The PDF viewer plugins of current Chrome.
		{`navigator.plugins.length + ',' + navigator.mimeTypes.length`, "5,2"},
		{`Array.from(navigator.plugins, p => p.name).join('|')`, "PDF Viewer|Chrome PDF Viewer|Chromium PDF Viewer|Microsoft Edge PDF Viewer|WebKit built-in PDF"},
		{`navigator.plugins[0].filename + ',' + navigator.plugins[0].length + ',' + navigator.plugins[0][0].type`, "internal-pdf-viewer,2,application/pdf"},
		{`navigator.mimeTypes['application/pdf'].enabledPlugin === navigator.plugins[0]`, "true"},
		{`navigator.plugins.namedItem('Chrome PDF Viewer') === navigator.plugins[1]`, "true"},
		{`Object.keys(navigator.plugins).join()`, "0,1,2,3,4"},
		{`navigator.pdfViewerEnabled`, "true"},
		// window.chrome.
		{`typeof chrome + ',' + typeof chrome.app + ',' + typeof chrome.loadTimes + ',' + typeof chrome.csi`, "object,object,function,function"},
		// configurable, as Chrome's ordinary Set makes it (stealth plugins
		// define it non-configurable)
		{`JSON.stringify(Object.getOwnPropertyDescriptor(window, 'chrome').configurable)`, "true"},
		// Navigator methods are data properties with V8's natives.
		{`typeof Object.getOwnPropertyDescriptor(Navigator.prototype, 'getGamepads').value`, "function"},
		{`navigator.getGamepads().length`, "8"},
		{`String(navigator.vibrate)`, "function vibrate() { [native code] }"},
		// Built-in functions read as V8's.
		{`String(Object.getOwnPropertyDescriptor(Navigator.prototype, 'plugins').get)`, "function get plugins() { [native code] }"},
		{`String(Intl.DateTimeFormat)`, "function DateTimeFormat() { [native code] }"},
		{`'prototype' in fetch`, "false"},
		{`(() => { try { new fetch(); return 'constructed' } catch (e) { return e.constructor.name } })()`, "TypeError"},
		{`new Intl.NumberFormat('en-US').format(1234.5)`, "1,234.5"},
		{`Intl.NumberFormat() instanceof Intl.NumberFormat`, "true"},
		{`(() => { try { Function.prototype.toString.call({}) } catch (e) { return e.message } })()`, "Function.prototype.toString requires that 'this' be a Function"},
		// The window's members are enumerable own properties in Chrome's
		// order; interfaces and ECMAScript globals are not enumerable.
		{`Object.keys(window).slice(0, 6).join()`, "window,self,document,name,location,customElements"},
		{`['fetch', 'atob', 'crypto', 'performance', 'onclick', 'speechSynthesis', 'locationbar'].every(k => Object.keys(window).includes(k))`, "true"},
		{`['Event', 'parseInt', 'console', 'WebKitMutationObserver', 'webkitURL', 'Math'].some(k => Object.keys(window).includes(k))`, "false"},
		{`Object.getOwnPropertyNames(Window.prototype).sort().join()`, "PERSISTENT,TEMPORARY,constructor"},
		{`String(Object.getOwnPropertyDescriptor(window, 'onclick').get)`, "function get onclick() { [native code] }"},
		{`[String(external), String(locationbar), locationbar.visible, String(speechSynthesis), speechSynthesis.getVoices().length, String(styleMedia)].join()`, "[object External],[object BarProp],true,[object SpeechSynthesis],0,[object StyleMedia]"},
		{`typeof navigator.getBattery + ',' + typeof navigator.webkitTemporaryStorage.queryUsageAndQuota + ',' + typeof showOpenFilePicker`, "function,function,function"},
		{`typeof SharedArrayBuffer + ',' + crossOriginIsolated`, "undefined,false"},
		// High-resolution time is coarsened to 100 µs, as in Chrome.
		{`[performance.now(), performance.timeOrigin].every(t => Math.abs(t * 10 - Math.round(t * 10)) < 1e-3)`, "true"},
	})
}

// TestFingerprintMobile checks the touch device profile of an Android Chrome.
func TestFingerprintMobile(t *testing.T) {
	p := fingerprintPage(t, Options{UserAgent: chromeAndroidUA})
	expectEval(t, p, [][2]string{
		{`matchMedia('(hover: none) and (pointer: coarse)').matches`, "true"},
		{`matchMedia('(resolution: ' + devicePixelRatio + 'dppx)').matches`, "true"},
		{`navigator.plugins.length + ',' + navigator.mimeTypes.length + ',' + navigator.pdfViewerEnabled`, "0,0,false"},
		{`typeof chrome + ',' + typeof chrome.app`, "object,undefined"},
	})
}

// TestTimeZone checks the emulated time zone across Date and Intl.
func TestTimeZone(t *testing.T) {
	p := fingerprintPage(t, Options{UserAgent: chromeMacUA, TimeZone: "Asia/Tokyo"})
	expectEval(t, p, [][2]string{
		{`new Date(0).toString()`, "Thu Jan 01 1970 09:00:00 GMT+0900 (Japan Standard Time)"},
		{`Intl.DateTimeFormat().resolvedOptions().timeZone`, "Asia/Tokyo"},
		{`new Date(0).getTimezoneOffset()`, "-540"},
		{`new Date(Date.UTC(2026, 6, 1, 12)).toLocaleString('en-US', {timeZone: 'America/New_York'})`, "7/1/2026, 8:00:00 AM"},
		{`(() => { try { new Intl.DateTimeFormat('en-US', {timeZone: 'Foo/Bar'}) } catch (e) { return String(e) } })()`, "RangeError: Invalid time zone specified: Foo/Bar"},
	})
	if err := p.SetTimeZone("Asia/Kolkata"); err != nil {
		t.Fatal(err)
	}
	if g := p.TimeZone(); g != "Asia/Calcutta" {
		t.Errorf("TimeZone() = %q", g)
	}
	expectEval(t, p, [][2]string{
		{`Intl.DateTimeFormat().resolvedOptions().timeZone`, "Asia/Calcutta"},
		{`new Date(0).getTimezoneOffset()`, "-330"},
		{`new Date(0).toString()`, "Thu Jan 01 1970 05:30:00 GMT+0530 (India Standard Time)"},
	})
	if err := p.SetTimeZone("Nowhere/Land"); err == nil {
		t.Error("SetTimeZone accepted an unknown zone")
	}
}

// TestIntlLocale checks that Intl's default locale is the profile's
// language (navigator.language), as Chrome's is its UI language.
func TestIntlLocale(t *testing.T) {
	p := fingerprintPage(t, Options{UserAgent: chromeMacUA, Languages: []string{"de-DE", "de"}, TimeZone: "UTC"})
	expectEval(t, p, [][2]string{
		{`navigator.language + ',' + new Intl.NumberFormat().resolvedOptions().locale`, "de-DE,de-DE"},
		{`(1234567.891).toLocaleString()`, "1.234.567,891"},
		{`new Date(Date.UTC(2026, 0, 5, 14, 3)).toLocaleString()`, "5.1.2026, 14:03:00"},
		{`new Date(Date.UTC(2026, 0, 5)).toLocaleDateString(undefined, {dateStyle: 'long'})`, "5. Januar 2026"},
		{`['b', 'ä', 'a', 'z'].sort((x, y) => x.localeCompare(y)).join('')`, "aäbz"},
		{`new Intl.NumberFormat('ja-JP', {style: 'currency', currency: 'JPY'}).format(1234)`, "￥1,234"},
	})
}

// TestCrossOriginIsolation checks that SharedArrayBuffer exists only in a
// document served with COOP same-origin and COEP require-corp.
func TestCrossOriginIsolation(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/isolated" {
			w.Header().Set("Cross-Origin-Opener-Policy", "same-origin")
			w.Header().Set("Cross-Origin-Embedder-Policy", "require-corp")
		}
		w.Header().Set("Content-Type", "text/html")
		w.Write([]byte(`<!doctype html><title>coi</title>`))
	}))
	defer srv.Close()
	b := New(Options{})
	defer b.Close()
	p := b.NewPage()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for path, want := range map[string]string{"/isolated": "function,true", "/plain": "undefined,false"} {
		if err := p.Navigate(ctx, srv.URL+path); err != nil {
			t.Fatal(err)
		}
		if g := eval(t, p, `typeof SharedArrayBuffer + ',' + crossOriginIsolated`); g != want {
			t.Errorf("%s: SharedArrayBuffer, crossOriginIsolated = %q, want %q", path, g, want)
		}
	}
}

// TestFingerprintSearchGuard checks what Google's SearchGuard challenge
// (a BotGuard VM) reads against Chrome: eval of a TrustedScript, a hidden
// same-origin iframe's secure context, the classes of navigator.connection
// and performance.memory, and receiver checks.
func TestFingerprintSearchGuard(t *testing.T) {
	p := fingerprintPage(t, Options{UserAgent: chromeMacUA})
	expectEval(t, p, [][2]string{
		// The loader picks its eval wrapper by this test.
		{`(() => { const p = trustedTypes.createPolicy('ks', { createScript: s => s }); return String(eval(p.createScript('1'))) + ' ' + (0, eval)(p.createScript('2 + 2')); })()`, "1 4"},
		{`(() => { const p = trustedTypes.createPolicy('k2', { createHTML: s => s }); return eval(p.createHTML('1')) instanceof TrustedHTML; })()`, "true"},
		// An about:blank iframe of a secure page is a secure context.
		{`(() => { const f = document.createElement('iframe'); document.body.appendChild(f); const w = f.contentWindow; const r = [w.isSecureContext, typeof w.navigator.userAgentData].join(); f.remove(); return r; })()`, "true,object"},
		// Interfaces, not plain objects.
		{`Object.prototype.toString.call(navigator.connection) + ' ' + (navigator.connection instanceof NetworkInformation) + ' ' + (navigator.connection instanceof EventTarget)`, "[object NetworkInformation] true true"},
		{`Object.getOwnPropertyNames(NetworkInformation.prototype).join()`, "onchange,effectiveType,rtt,downlink,saveData,constructor"},
		{`[navigator.connection.effectiveType, navigator.connection.rtt, navigator.connection.downlink, navigator.connection.saveData, navigator.connection.onchange].join()`, "4g,50,10,false,"},
		{`Object.prototype.toString.call(performance.memory) + ' ' + typeof MemoryInfo + ' ' + Object.getOwnPropertyNames(Object.getPrototypeOf(performance.memory)).join()`, "[object MemoryInfo] undefined totalJSHeapSize,usedJSHeapSize,jsHeapSizeLimit"},
		{`Object.getPrototypeOf(Object.getPrototypeOf(performance.memory)) === Object.prototype && performance.memory !== performance.memory`, "true"},
		{`Object.prototype.toString.call(navigator.mediaDevices) + ' ' + Object.getOwnPropertyNames(MediaDevices.prototype).join()`, "[object MediaDevices] ondevicechange,enumerateDevices,getSupportedConstraints,getUserMedia,getDisplayMedia,setCaptureHandleConfig,constructor"},
		{`Object.prototype.toString.call(navigator.userActivation) + ' ' + navigator.userActivation.hasBeenActive + ' ' + navigator.userActivation.isActive`, "[object UserActivation] false false"},
		{`(() => { try { new NetworkInformation(); } catch (e) { return e.message; } })()`, "Failed to construct 'NetworkInformation': Illegal constructor"},
		// Members check their receiver.
		{`(() => { try { Object.getOwnPropertyDescriptor(Navigator.prototype, 'userAgent').get.call({}); return 'no throw'; } catch (e) { return e.message; } })()`, "Illegal invocation"},
		{`(() => { try { Object.getOwnPropertyDescriptor(Navigator.prototype, 'connection').get.call(Object.create(Navigator.prototype)); return 'no throw'; } catch (e) { return e.message; } })()`, "Illegal invocation"},
		{`(() => { try { Object.getOwnPropertyDescriptor(Screen.prototype, 'width').get.call({}); return 'no throw'; } catch (e) { return e.message; } })()`, "Illegal invocation"},
		{`(() => { try { Object.getOwnPropertyDescriptor(Document.prototype, 'onvisibilitychange').get.call({}); return 'no throw'; } catch (e) { return e.message; } })()`, "Illegal invocation"},
		{`(() => { try { Object.getOwnPropertyDescriptor(NetworkInformation.prototype, 'rtt').get.call({}); return 'no throw'; } catch (e) { return e.message; } })()`, "Illegal invocation"},
		{`(() => { try { Object.getOwnPropertyDescriptor(Object.getPrototypeOf(performance.memory), 'jsHeapSizeLimit').get.call({}); return 'no throw'; } catch (e) { return e.message; } })()`, "Illegal invocation"},
		// [LegacyLenientThis] handlers read undefined; promise operations reject.
		{`String(Object.getOwnPropertyDescriptor(HTMLElement.prototype, 'onmouseenter').get.call({}))`, "undefined"},
		{`Object.prototype.toString.call(Element.prototype.requestFullscreen.call({}).catch(() => {}))`, "[object Promise]"},
		// Members still work on the real objects, the window included.
		{`navigator.userAgent.length > 0 && screen.width > 0 && typeof Object.getOwnPropertyDescriptor(Window.prototype, 'onload') + typeof window.onload`, "undefinedobject"},
		{`(() => { const f = Object.getOwnPropertyDescriptor(window, 'onload').get; return String(f.call(undefined)); })()`, "null"},
		{`document.createElement('p').classList.contains('x') + ' ' + getComputedStyle(document.body).getPropertyValue('display')`, "false block"},
	})
}

// TestUserActivation checks navigator.userActivation against trusted
// input: no activation until a mouse press, then sticky and transient.
func TestUserActivation(t *testing.T) {
	p := fingerprintPage(t, Options{UserAgent: chromeMacUA})
	expectEval(t, p, [][2]string{{`navigator.userActivation.hasBeenActive + ' ' + navigator.userActivation.isActive`, "false false"}})
	if err := p.Do(func(c *Context) {
		c.MouseEvent("mousePressed", MouseInit{X: 5, Y: 5, Button: 0, Buttons: 1, ClickCount: 1})
		c.MouseEvent("mouseReleased", MouseInit{X: 5, Y: 5, Button: 0, ClickCount: 1})
	}); err != nil {
		t.Fatal(err)
	}
	expectEval(t, p, [][2]string{{`navigator.userActivation.hasBeenActive + ' ' + navigator.userActivation.isActive`, "true true"}})
}

// TestChromeMembers checks members as Chrome 158 has them: present with
// Chrome's values, absent where Chrome has none, and on the same
// interface.
func TestChromeMembers(t *testing.T) {
	p := fingerprintPage(t, Options{UserAgent: chromeMacUA, Video: ChromeVideo, Audio: ChromeAudio})
	expectEval(t, p, [][2]string{
		// what Chrome lacks
		{`['VTTRegion', 'ModelContext', 'ToolActivatedEvent'].filter(k => k in window).join()`, ""},
		{`'modelContext' in navigator || 'modelContext' in document`, "false"},
		{`['fastSeek', 'getStartDate'].filter(k => k in HTMLMediaElement.prototype).join()`, ""},
		{`['headingOffset', 'onsearch'].filter(k => Object.hasOwn(HTMLElement.prototype, k)).join()`, ""},
		{`'region' in VTTCue.prototype || 'from' in ReadableStream || 'scrollPathIntoView' in CanvasRenderingContext2D.prototype`, "false"},
		{`'getModifierState' in TouchEvent.prototype || 'onmessageerror' in Worker.prototype || 'getElementsByTagName' in DocumentFragment.prototype`, "false"},
		// where Chrome has them
		{`Object.hasOwn(Element.prototype, 'onsearch') && Object.hasOwn(HTMLElement.prototype, 'oncommand') && 'onsearch' in window`, "true"},
		{`['nodeName', 'cloneNode'].filter(k => Object.hasOwn(Attr.prototype, k)).join()`, ""},
		{`(() => { const a = document.createAttribute('x'); a.value = 'v'; return a.nodeName + a.nodeType + a.textContent + a.cloneNode().value; })()`, "x2vv"},
		{`Object.getPrototypeOf(Range.prototype) === NodeRange.prototype && Object.hasOwn(NodeRange.prototype, 'startContainer') && !Object.hasOwn(AbstractRange.prototype, 'startContainer')`, "true"},
		{`new StaticRange({ startContainer: document, startOffset: 0, endContainer: document, endOffset: 0 }).startContainer === document`, "true"},
		{`Object.hasOwn(document, 'location') && !Object.getOwnPropertyDescriptor(document, 'location').configurable && !('location' in Document.prototype)`, "true"},
		{`document.location === location && document.implementation.createHTMLDocument('').location`, "null"},
		{`new Document().location + ' ' + Object.hasOwn(new Document(), 'location')`, "null true"},
		{`(() => { const t = new TaskController(); t.abort(); return [Object.hasOwn(TaskController.prototype, 'signal'), t.signal instanceof TaskSignal, t.signal.aborted].join(); })()`, "false,true,true"},
		{`typeof document.timeline.currentTime + Object.hasOwn(DocumentTimeline.prototype, 'currentTime')`, "numberfalse"},
		{`Object.hasOwn(XMLHttpRequestUpload.prototype, 'addEventListener')`, "false"},
		// media
		{`(() => { const v = document.createElement('video'); return [v.controlsList.supports('nodownload'), v.loading, v.remote.state, v.sinkId === '', v.webkitDecodedFrameCount, v.getVideoPlaybackQuality().totalVideoFrames].join(); })()`, "true,eager,disconnected,true,0,0"},
		// navigator
		{`[navigator.gpu.getPreferredCanvasFormat(), navigator.cpuPerformance, navigator.devicePosture.type, typeof navigator.scheduling.isInputPending()].join()`, "bgra8unorm,2,continuous,boolean"},
		{`new MediaMetadata({ title: 't' }).title + navigator.mediaSession.playbackState`, "tnone"},
		// document and element extras
		{`['radiogroup', 'TOOLBAR', 'feed', 'grid', 'itemcontrols', 'noitemcontrols', 'bogus'].map(t => document.documentElement.focusGroup.supports(t)).join()`, "true,true,false,false,false,false,false"},
		{`document.createElementNS('http://www.w3.org/2000/svg', 'svg').focusGroup.supports('wrap')`, "true"},
		{`(() => { try { document.body.classList.supports('feed') } catch (e) { return e.name } })()`, "TypeError"},
		{`[document.xmlVersion, document.webkitVisibilityState, document.pictureInPictureEnabled, document.fragmentDirective instanceof FragmentDirective].join()`, ",visible,true,true"},
		{`(() => { document.body.innerHTML = '<p id=a></p><p id=b></p><div aria-labelledby="a b"></div>'; return document.querySelector('div').ariaLabelledByElements.map(e => e.id).join(); })()`, "a,b"},
		{`getSelection().baseNode === getSelection().anchorNode && screen instanceof EventTarget && screen.isExtended`, "false"},
	})
	for _, c := range [][2]string{
		{`navigator.gpu.requestAdapter().then(a => a instanceof GPUAdapter)`, "true"},
		{`navigator.xr.isSessionSupported('inline')`, "true"},
		{`navigator.keyboard.getLayoutMap().then((m) => m.get('KeyQ') + m.size)`, "q49"},
		{`navigator.mediaCapabilities.decodingInfo({ type: 'file', audio: { contentType: 'audio/mpeg' } }).then((r) => [r.supported, r.smooth, r.powerEfficient].join())`, "true,true,true"},
		{`navigator.requestMediaKeySystemAccess('org.w3.clearkey', [{}]).catch((e) => e.name)`, "NotSupportedError"},
		{`navigator.wakeLock.request('screen').then(async (s) => { await s.release(); return s.released; })`, "true"},
		{`document.createElement('video').setSinkId('x').catch((e) => e.name)`, "SecurityError"},
	} {
		if g := await(t, p, c[0]); g != c[1] {
			t.Errorf("%s = %q, want %q", c[0], g, c[1])
		}
	}
	// interactions count, as Chrome's Event Timing does
	if err := p.Do(func(c *Context) {
		c.MouseEvent("mousePressed", MouseInit{X: 5, Y: 5, Button: 0, Buttons: 1, ClickCount: 1})
		c.MouseEvent("mouseReleased", MouseInit{X: 5, Y: 5, Button: 0, ClickCount: 1})
	}); err != nil {
		t.Fatal(err)
	}
	expectEval(t, p, [][2]string{{`performance.interactionCount`, "1"}})

	// WebMCP is behind an option
	q := fingerprintPage(t, Options{UserAgent: chromeMacUA, WebMCP: true})
	expectEval(t, q, [][2]string{{`typeof ModelContext + (document.modelContext instanceof ModelContext)`, "functiontrue"}})
}
