package bench

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/adrianliechti/scout/js"
)

// End-to-end page startup: a new runtime, ~600 native members on DOM-named
// classes, a stub native helper object N, then running every browser/*.js
// polyfill function in the order browser/polyfill.go uses. The stubs make
// natives no-ops, so this measures engine work (runtime creation, binding
// installation, executing the polyfills' top-level code), not browser work.

var polyfillOrder = []string{"polyfill.js", "idb.js", "urlpattern.js", "streams.js", "geometry.js",
	"fetch.js", "xhr.js", "net.js", "perf.js", "observers.js", "navapis.js", "cache.js", "media.js",
	"canvas.js", "clipboard.js", "webapis.js", "dom.js", "cssom.js", "svg.js", "worker.js"}

// pageClasses lists DOM interfaces installed as native classes (parent
// first). Each gets 4 methods, 4 getters and 2 accessors.
var pageClasses = [][2]string{
	{"EventTarget", ""}, {"Node", "EventTarget"}, {"Element", "Node"}, {"HTMLElement", "Element"},
	{"Document", "Node"}, {"Window", "EventTarget"}, {"Event", ""}, {"CustomEvent", "Event"},
	{"MessageEvent", "Event"}, {"ErrorEvent", "Event"}, {"UIEvent", "Event"}, {"MouseEvent", "UIEvent"},
	{"KeyboardEvent", "UIEvent"}, {"FocusEvent", "UIEvent"}, {"PointerEvent", "MouseEvent"},
	{"TrackEvent", "Event"}, {"ProgressEvent", "Event"}, {"CharacterData", "Node"}, {"Text", "CharacterData"},
	{"Comment", "CharacterData"}, {"DocumentFragment", "Node"}, {"ShadowRoot", "DocumentFragment"},
	{"Attr", "Node"}, {"DocumentType", "Node"}, {"HTMLCanvasElement", "HTMLElement"},
	{"HTMLMediaElement", "HTMLElement"}, {"HTMLVideoElement", "HTMLMediaElement"},
	{"HTMLAudioElement", "HTMLMediaElement"}, {"HTMLImageElement", "HTMLElement"},
	{"HTMLTrackElement", "HTMLElement"}, {"HTMLInputElement", "HTMLElement"}, {"HTMLFormElement", "HTMLElement"},
	{"HTMLAnchorElement", "HTMLElement"}, {"HTMLDivElement", "HTMLElement"}, {"HTMLIFrameElement", "HTMLElement"},
	{"SVGElement", "Element"}, {"SVGGraphicsElement", "SVGElement"}, {"SVGSVGElement", "SVGGraphicsElement"},
	{"SVGGradientElement", "SVGElement"}, {"SVGMarkerElement", "SVGElement"}, {"SVGImageElement", "SVGGraphicsElement"},
	{"SVGTextContentElement", "SVGGraphicsElement"}, {"SVGTextPathElement", "SVGTextContentElement"},
	{"Navigator", ""}, {"Location", ""}, {"History", ""}, {"Screen", ""}, {"Storage", ""},
	{"AbstractRange", ""}, {"Range", "AbstractRange"}, {"Selection", ""}, {"NodeList", ""},
	{"HTMLCollection", ""}, {"HTMLAllCollection", ""}, {"DOMTokenList", ""}, {"NamedNodeMap", ""}, {"CSSStyleDeclaration", ""},
	{"MutationObserver", ""}, {"MutationRecord", ""}, {"ElementInternals", ""}, {"DOMStringList", ""},
}

const pageMembers = 4 + 4 + 2

var pageScoutClasses = func() map[string]*js.Class {
	noop := func(c *js.Call) (js.Value, error) { return js.Undefined, nil }
	out := map[string]*js.Class{}
	for _, pc := range pageClasses {
		spec := js.ClassSpec{Name: pc[0], Parent: out[pc[1]],
			Construct: func(c *js.Call) (js.Value, error) { return js.ObjectValue(c.NewInstance(nil)), nil }}
		for j := 0; j < 4; j++ {
			spec.Methods = append(spec.Methods, js.Method{Name: fmt.Sprintf("%sM%d", pc[0], j), Length: 1, Fn: noop})
			spec.Accessors = append(spec.Accessors, js.Accessor{Name: fmt.Sprintf("%sG%d", pc[0], j), Get: noop})
		}
		for j := 0; j < 2; j++ {
			spec.Accessors = append(spec.Accessors, js.Accessor{Name: fmt.Sprintf("%sA%d", pc[0], j), Get: noop, Set: noop})
		}
		out[pc[0]] = js.NewClass(spec)
	}
	return out
}()

func loadPolyfills(tb testing.TB) [][2]string {
	var out [][2]string
	for _, name := range polyfillOrder {
		src, err := os.ReadFile(filepath.Join("../../browser", name))
		if err != nil {
			tb.Skipf("browser/%s: %v", name, err)
		}
		out = append(out, [2]string{name, string(src)})
	}
	return out
}

var scoutPolyfillScripts []*js.Script

func scoutScripts(tb testing.TB) []*js.Script {
	if scoutPolyfillScripts == nil {
		for _, f := range loadPolyfills(tb) {
			s, err := js.Compile("scout:"+f[0], f[1])
			if err != nil {
				tb.Fatalf("%s: %v", f[0], err)
			}
			scoutPolyfillScripts = append(scoutPolyfillScripts, s)
		}
	}
	return scoutPolyfillScripts
}

var nativeNames = []string{"bcDeliver", "bcPost", "blobBytes", "blobLookup", "blobURLs", "callbackInterface", "canvasColor", "clipboardData", "clipboardRead", "clipboardWrite", "cloneSym", "codeLike", "compressor", "countEvent", "createDocument", "decode", "decompressor", "defineEventHandler", "defineHandlerProps", "detachDataTransfer", "detachedSym", "dispatchTrusted", "documentContentType", "documentURL", "domExceptionClass", "encodeInto", "encodingName", "extractBody", "fetch", "formData", "formDataEntries", "globalConnect", "globalMessage", "hiddenSymbol", "importScript", "indexedList", "isForbiddenRequestHeader", "isIdentCodePoint", "isNode", "isWorker", "makeFileList", "makeRectList", "nativeFn", "newCustomStateSet", "newMediaError", "ownerBlob", "parseHTMLDocument", "parseMime", "parseURL", "parseXMLDocument", "permissionState", "policyAllows", "portBridgeAttach", "portBridgeNew", "portBridgeSend", "portInternals", "prepareWindowMessage", "proxyKind", "realmCloneSym", "realmDecoders", "request", "requestAbort", "requestStream", "resourceTimingsReady", "responseFromParts", "responseParts", "serialize", "serializeWithTransfer", "setEventParent", "setHelpers", "setWorkerLocation", "sharedWorkerConnect", "stateOfPermission", "streamFromBytes", "streamIsDisturbed", "streamReadAllBytesCb", "takeResourceTimings", "textDecoder", "trackInserted", "transferArg", "transferSym", "urlCanon", "urlSet", "utf8Encode", "viewRange", "visible", "wc", "wcAesCbc", "wcAesCtr", "wcAesGcm", "wcAesKw", "wcB64Decode", "wcB64Encode", "wcDerive", "wcDeserialize", "wcDigest", "wcEcGenerate", "wcEcSign", "wcEcVerify", "wcEdGenerate", "wcEdSign", "wcEdVerify", "wcExport", "wcHkdf", "wcHmac", "wcHmacVerify", "wcImportEcJwk", "wcImportEcRaw", "wcImportOkpJwk", "wcImportOkpRaw", "wcImportPkcs8", "wcImportRsaJwk", "wcImportSpki", "wcPbkdf2", "wcRandom", "wcRsaGenerate", "wcRsaInfo", "wcRsaOaep", "wcRsaPkcs1Sign", "wcRsaPkcs1Verify", "wcRsaPssSign", "wcRsaPssVerify", "wcSerialize", "wcXGenerate", "workerClose", "workerGlobalPost", "workerInfo", "workerMessage", "workerNew", "workerPost", "workerTerminate", "workerURL", "wsAbort", "wsClose", "wsConnect", "wsSend"}

// pagePrelude defines the remaining globals the polyfills read at startup.
var pagePrelude = `var innerWidth = 1024, innerHeight = 768;
for (const name of ['setTimeout', 'clearTimeout', 'getComputedStyle', 'atob', 'btoa', 'requestAnimationFrame',
  'cancelAnimationFrame', 'matchMedia']) globalThis[name] = function () {};
globalThis.Prop = function Prop() {};
globalThis.Props = function Props() {};
globalThis.SVGAElement = function SVGAElement() {};
globalThis.SVGAngle = function SVGAngle() {};
globalThis.SVGAnimatedEnumeration = function SVGAnimatedEnumeration() {};
globalThis.SVGAnimatedLength = function SVGAnimatedLength() {};
globalThis.SVGAnimatedLengthList = function SVGAnimatedLengthList() {};
globalThis.SVGAnimatedNumber = function SVGAnimatedNumber() {};
globalThis.SVGAnimatedNumberList = function SVGAnimatedNumberList() {};
globalThis.SVGAnimatedPreserveAspectRatio = function SVGAnimatedPreserveAspectRatio() {};
globalThis.SVGAnimatedRect = function SVGAnimatedRect() {};
globalThis.SVGAnimatedString = function SVGAnimatedString() {};
globalThis.SVGAnimatedTransformList = function SVGAnimatedTransformList() {};
globalThis.SVGCircleElement = function SVGCircleElement() {};
globalThis.SVGClipPathElement = function SVGClipPathElement() {};
globalThis.SVGEllipseElement = function SVGEllipseElement() {};
globalThis.SVGForeignObjectElement = function SVGForeignObjectElement() {};
globalThis.SVGGeometryElement = function SVGGeometryElement() {};
globalThis.SVGLength = function SVGLength() {};
globalThis.SVGLengthList = function SVGLengthList() {};
globalThis.SVGLinearGradientElement = function SVGLinearGradientElement() {};
globalThis.SVGLineElement = function SVGLineElement() {};
globalThis.SVGMaskElement = function SVGMaskElement() {};
globalThis.SVGMatrix = function SVGMatrix() {};
globalThis.SVGNumber = function SVGNumber() {};
globalThis.SVGNumberList = function SVGNumberList() {};
globalThis.SVGPatternElement = function SVGPatternElement() {};
globalThis.SVGPoint = function SVGPoint() {};
globalThis.SVGPointList = function SVGPointList() {};
globalThis.SVGPolygonElement = function SVGPolygonElement() {};
globalThis.SVGPolylineElement = function SVGPolylineElement() {};
globalThis.SVGPreserveAspectRatio = function SVGPreserveAspectRatio() {};
globalThis.SVGRadialGradientElement = function SVGRadialGradientElement() {};
globalThis.SVGRect = function SVGRect() {};
globalThis.SVGRectElement = function SVGRectElement() {};
globalThis.SVGStopElement = function SVGStopElement() {};
globalThis.SVGStringList = function SVGStringList() {};
globalThis.SVGSymbolElement = function SVGSymbolElement() {};
globalThis.SVGTextPositioningElement = function SVGTextPositioningElement() {};
globalThis.SVGTransform = function SVGTransform() {};
globalThis.SVGTransformList = function SVGTransformList() {};
globalThis.SVGUseElement = function SVGUseElement() {};
globalThis.SVGViewElement = function SVGViewElement() {};
globalThis.DOMImplementation = function DOMImplementation() {};
var crypto = { randomUUID() { return '00000000-0000-4000-8000-000000000000' }, getRandomValues(a) { return a }, subtle: {} };
`

// scoutPage builds one page; it returns the first polyfill error.
func scoutPageStartup(scripts []*js.Script) error {
	rt := js.New()
	re := rt.Realm()
	for _, pc := range pageClasses {
		re.Install(pageScoutClasses[pc[0]])
	}
	g := re.Global()
	g.Set("window", js.ObjectValue(g))
	g.Set("self", js.ObjectValue(g))
	g.Set("document", js.ObjectValue(re.NewInstance(pageScoutClasses["Document"], nil)))
	g.Set("navigator", js.ObjectValue(re.NewInstance(pageScoutClasses["Navigator"], nil)))
	g.Set("location", js.ObjectValue(re.NewInstance(pageScoutClasses["Location"], nil)))
	if _, err := re.RunScript("prelude.js", pagePrelude); err != nil {
		return err
	}
	n := re.NewObject()
	for _, name := range nativeNames {
		n.DefineFunc(name, 0, func(c *js.Call) (js.Value, error) { return js.Undefined, nil }, js.Writable|js.Configurable|js.Enumerable)
	}
	n.Set("isWorker", js.False)
	n.Set("userAgent", js.Str("Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/159.0.0.0 Safari/537.36"))
	n.DefineFunc("callbackInterface", 1, func(c *js.Call) (js.Value, error) {
		return js.ObjectValue(re.NewFunction(c.Arg(0).String(), 0, func(*js.Call) (js.Value, error) { return js.Undefined, nil })), nil
	}, js.Writable|js.Configurable|js.Enumerable)
	n.DefineFunc("hiddenSymbol", 1, func(c *js.Call) (js.Value, error) { return re.NewHiddenSymbol(c.Arg(0).String()), nil }, js.Writable|js.Configurable|js.Enumerable)
	for _, s := range scripts {
		fn, err := re.Run(s)
		if err != nil {
			return fmt.Errorf("%s: %w", s.Name(), err)
		}
		if _, err := fn.Object().Call(js.Undefined, js.ObjectValue(n)); err != nil {
			return fmt.Errorf("%s: %w", s.Name(), err)
		}
	}
	return nil
}

// TestPageStartup checks that scout runs all polyfills against the stub
// environment.
func TestPageStartup(t *testing.T) {
	if err := scoutPageStartup(scoutScripts(t)); err != nil {
		t.Errorf("scout: %v", err)
	}
}

func BenchmarkPageStartupScout(b *testing.B) {
	scripts := scoutScripts(b)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := scoutPageStartup(scripts); err != nil {
			b.Fatal(err)
		}
	}
}
