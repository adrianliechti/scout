package browser

import (
	"strings"
	"testing"
)

// TestUnavailableServices checks Gamepad, Reporting, the performance entry
// types and the services a service worker registration reaches (push,
// background sync, periodic sync, background fetch) and AudioWorklet
// against Chromium 158 with no gamepad, push service or installed app.
func TestUnavailableServices(t *testing.T) {
	site := &swSite{scripts: map[string]string{
		"/sw.js":   `self.addEventListener('activate', (e) => e.waitUntil(clients.claim()));`,
		"/proc.js": "class P extends AudioWorkletProcessor { process() { return true; } }\nregisterProcessor('my-proc', P);",
	}}
	b := New(Options{Transport: site, UserAgent: chromeMacUA})
	defer b.Close()
	p := b.NewPage()
	swNavigate(t, p, "https://a.test/index.html")
	expectEval(t, p, [][2]string{
		{`JSON.stringify(navigator.getGamepads())`, "[null,null,null,null,null,null,null,null]"},
		{`[new GamepadEvent('gamepadconnected').gamepad, typeof Gamepad, typeof GamepadButton, typeof GamepadHapticActuator].join()`, ",function,function,function"},
		{`(() => { try { new GamepadEvent('x', { gamepad: {} }); } catch (e) { return e.message; } })()`, "Failed to construct 'GamepadEvent': Failed to read the 'gamepad' property from 'GamepadEventInit': Failed to convert value to 'Gamepad'."},
		{`(() => { const r = new ReportingObserver(() => {}, { types: ['deprecation'], buffered: true }); r.observe(); const t = r.takeRecords(); r.disconnect(); return JSON.stringify(t); })()`, "[]"},
		{`(() => { try { new ReportingObserver(5); } catch (e) { return e.message; } })()`, "Failed to construct 'ReportingObserver': parameter 1 is not of type 'Function'."},
		{`JSON.stringify(PerformanceObserver.supportedEntryTypes)`, `["element","event","first-input","interaction-contentful-paint","largest-contentful-paint","layout-shift","long-animation-frame","longtask","mark","measure","navigation","paint","resource","soft-navigation","visibility-state"]`},
		{`performance.getEntries().map(e => e.entryType + ':' + e.name).join() + ' ' + JSON.stringify(performance.getEntriesByType('visibility-state')[0]).replace(/("navigationId":)\d+/, '$1N')`,
			`navigation:https://a.test/index.html,visibility-state:visible {"name":"visible","entryType":"visibility-state","startTime":0,"duration":0,"navigationId":N}`},
		{`[typeof LargestContentfulPaint, typeof PerformancePaintTiming, typeof LayoutShift, typeof PerformanceEventTiming, Object.getPrototypeOf(LayoutShift) === PerformanceEntry].join()`, "function,function,function,function,true"},
		{`JSON.stringify(PushManager.supportedContentEncodings)`, `["aes128gcm","aesgcm"]`},
	})
	for _, c := range [][2]string{
		{`(async () => { const reg = await navigator.serviceWorker.register('/sw.js'); await navigator.serviceWorker.ready;
		   const out = [reg.pushManager === reg.pushManager, Object.prototype.toString.call(reg.sync), Object.prototype.toString.call(reg.periodicSync), Object.prototype.toString.call(reg.backgroundFetch)];
		   const r = (p) => p.then((v) => 'ok ' + (typeof v === 'object' && v !== null ? JSON.stringify(v) : v), (e) => e.name + ': ' + e.message);
		   out.push(await r(reg.pushManager.permissionState({ userVisibleOnly: true })), await r(reg.pushManager.permissionState()), await r(reg.pushManager.getSubscription()),
		     await r(reg.pushManager.subscribe({ userVisibleOnly: true })), await r(reg.pushManager.subscribe({ userVisibleOnly: true, applicationServerKey: new Uint8Array(65).fill(4) })),
		     await r(reg.pushManager.subscribe({ userVisibleOnly: true, applicationServerKey: 'abc' })),
		     await r(reg.sync.register('t1')), await r(reg.periodicSync.register('t1', { minInterval: 1000 })), await r(reg.periodicSync.getTags()),
		     await r(reg.backgroundFetch.getIds()), await r(reg.backgroundFetch.get('x')), await r(reg.backgroundFetch.fetch('id2', [])));
		   return out.join(' | '); })()`,
			"true | [object SyncManager] | [object PeriodicSyncManager] | [object BackgroundFetchManager] | ok prompt | " +
				"NotSupportedError: Push subscriptions that don't enable userVisibleOnly are not supported. | ok null | " +
				"AbortError: Registration failed - missing applicationServerKey, and manifest empty or missing | AbortError: Registration failed - permission denied | " +
				"InvalidAccessError: Failed to execute 'subscribe' on 'PushManager': The provided applicationServerKey is not valid. | ok undefined | " +
				"NotAllowedError: Permission denied. | ok [] | ok [] | ok undefined | TypeError: Failed to execute 'fetch' on 'BackgroundFetchManager': At least one request must be given."},
		{`(async () => { const ac = new AudioContext(), out = [Object.prototype.toString.call(ac.audioWorklet), ac.audioWorklet === ac.audioWorklet, Object.getPrototypeOf(AudioWorklet) === Worklet];
		   try { new AudioWorkletNode(ac, 'my-proc'); } catch (e) { out.push(e.message); }
		   await ac.audioWorklet.addModule('/proc.js');
		   const n = new AudioWorkletNode(ac, 'my-proc');
		   out.push([n.numberOfInputs, n.numberOfOutputs, n.channelCount, Object.prototype.toString.call(n.parameters), n.parameters.size, Object.prototype.toString.call(n.port)].join());
		   try { new AudioWorkletNode(ac, 'nope'); } catch (e) { out.push(e.name + ': ' + e.message); }
		   return out.join(' | '); })()`,
			"[object AudioWorklet] | true | true | Failed to construct 'AudioWorkletNode': AudioWorkletNode cannot be created: AudioWorklet does not have a valid AudioWorkletGlobalScope. Load a script via audioWorklet.addModule() first. | " +
				"1,1,2,[object AudioParamMap],0,[object MessagePort] | InvalidStateError: Failed to construct 'AudioWorkletNode': AudioWorkletNode cannot be created: The node name 'nope' is not defined in AudioWorkletGlobalScope."},
	} {
		if g := await(t, p, c[0]); g != c[1] {
			t.Errorf("%s\n got %q\nwant %q", strings.TrimSpace(c[0]), g, c[1])
		}
	}
}

// TestStandInsInWorkers checks which of the stand-ins a dedicated worker
// has, as in Chromium 158: WebGL, WebGPU, RTCDataChannel, push, sync and
// reporting, but no peer connection, media stream, credential, gamepad or
// audio worklet.
func TestStandInsInWorkers(t *testing.T) {
	p := fingerprintPage(t, Options{UserAgent: chromeMacUA})
	got := await(t, p, `new Promise((r) => {
		const names = ['WebGLRenderingContext', 'WebGLContextEvent', 'GPUBuffer', 'GPUBufferUsage', 'RTCDataChannel', 'RTCEncodedVideoFrame', 'PushManager', 'SyncManager',
		  'ReportingObserver', 'ImageBitmapRenderingContext', 'PerformanceServerTiming', 'RTCPeerConnection', 'MediaStream', 'MediaStreamTrack', 'MediaRecorder',
		  'PasswordCredential', 'PublicKeyCredential', 'Gamepad', 'AudioWorkletNode', 'PerformancePaintTiming', 'VisibilityStateEntry'];
		const src = "postMessage(" + JSON.stringify(names) + ".map(n => typeof self[n] === 'undefined' ? '-' : '+').join('') + ' ' + JSON.stringify(PerformanceObserver.supportedEntryTypes))";
		const w = new Worker(URL.createObjectURL(new Blob([src], { type: 'text/javascript' })));
		w.onmessage = (e) => r(e.data);
	})`)
	if want := `+++++++++++---------- ["mark","measure","resource"]`; got != want {
		t.Errorf("worker globals = %q, want %q", got, want)
	}
}
