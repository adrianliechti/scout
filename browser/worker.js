(function (N) {
  'use strict';
  // Dedicated workers (worker.go): the Worker interface, messages and
  // MessagePorts across realms, and in a worker realm the
  // DedicatedWorkerGlobalScope global (WorkerLocation, WorkerNavigator,
  // importScripts, postMessage, close).
  const G = globalThis;
  const define = (obj, name, value) =>
    Object.defineProperty(obj, name, { value, writable: true, configurable: true, enumerable: false });
  const tag = (cls, name) =>
    Object.defineProperty(cls.prototype, Symbol.toStringTag, { value: name, configurable: true });
  const serialize = N.serializeWithTransfer;
  const transferArg = N.transferArg;
  const PI = N.portInternals;
  const MessagePort_ = G.MessagePort;
  const MessageEvent_ = G.MessageEvent;
  const Blob_ = G.Blob, File_ = G.File, DOMException_ = G.DOMException;
  const doc = G.document;
  if (typeof serialize !== 'function' || !PI || typeof N.workerNew !== 'function') return;

  // ---------------------------------------------------------------- serialization
  // A message crosses realms as a record tree of plain objects, arrays,
  // primitives and ArrayBuffers: { root, objs, ports }. A value in it is a
  // primitive, { n: string } (a BigInt) or { r: i } (the object objs[i],
  // a record [kind, ...]).
  const errorCtors = { Error, EvalError, RangeError, ReferenceError, SyntaxError, TypeError, URIError };
  const viewCtors = {};
  for (const name of ['Int8Array', 'Uint8Array', 'Uint8ClampedArray', 'Int16Array', 'Uint16Array', 'Int32Array', 'Uint32Array',
    'Float32Array', 'Float64Array', 'BigInt64Array', 'BigUint64Array', 'Float16Array', 'DataView']) {
    if (typeof G[name] === 'function') viewCtors[name] = G[name];
  }
  const toStr = (v) => Object.prototype.toString.call(v).slice(8, -1);
  const blobBuffer = (b) => {
    const u = N.blobBytes(b);
    return u.buffer.slice(u.byteOffset, u.byteOffset + u.byteLength);
  };
  const geometry = {
    DOMPoint: 'fromPoint', DOMPointReadOnly: 'fromPoint', DOMRect: 'fromRect', DOMRectReadOnly: 'fromRect',
    DOMQuad: 'fromQuad', DOMMatrix: 'fromMatrix', DOMMatrixReadOnly: 'fromMatrix',
  };
  const geometryInit = (t, v) => {
    if (t === 'DOMPoint' || t === 'DOMPointReadOnly') return { x: v.x, y: v.y, z: v.z, w: v.w };
    if (t === 'DOMRect' || t === 'DOMRectReadOnly') return { x: v.x, y: v.y, width: v.width, height: v.height };
    if (t === 'DOMQuad') return { p1: geometryInit('DOMPoint', v.p1), p2: geometryInit('DOMPoint', v.p2), p3: geometryInit('DOMPoint', v.p3), p4: geometryInit('DOMPoint', v.p4) };
    const m = { is2D: v.is2D };
    for (const k of v.is2D ? ['a', 'b', 'c', 'd', 'e', 'f'] : ['m11', 'm12', 'm13', 'm14', 'm21', 'm22', 'm23', 'm24', 'm31', 'm32', 'm33', 'm34', 'm41', 'm42', 'm43', 'm44']) m[k] = v[k];
    return m;
  };

  // A message for a port entangled with a port of this realm.
  const deliverTo = (t, m) => {
    if (!t) return;
    if (t.remote) { t.remote(m.value, m.ports); return; }
    t.queue.push(m);
    if (t.enabled) PI.schedule(t, 1);
  };

  // encodeCloned(value, ports): value is already a structured clone made in
  // this realm (serializeWithTransfer), ports the MessagePorts it moved.
  function encodeCloned(value, ports) {
    const objs = [];
    const ids = new Map();
    const enc = (v) => {
      if (typeof v === 'bigint') return { n: String(v) };
      if (v === undefined) return { u: 1 }; // the browser's storage has no undefined
      if (v === null || (typeof v !== 'object' && typeof v !== 'function')) return v;
      if (ids.has(v)) return { r: ids.get(v) };
      const i = objs.length;
      ids.set(v, i);
      objs.push(null);
      objs[i] = record(v);
      return { r: i };
    };
    const record = (v) => {
      if (MessagePort_ && v instanceof MessagePort_) return portRecord(v);
      if (N.realmCloneSym && typeof v[N.realmCloneSym] === 'function') {
        const h = v[N.realmCloneSym]();
        return ['H', String(h.type), enc(h.data)];
      }
      if (Array.isArray(v)) { const keys = Object.keys(v); return ['A', v.length, keys, keys.map((k) => enc(v[k]))]; }
      if (v instanceof Date) return ['D', v.getTime()];
      if (v instanceof RegExp) return ['R', v.source, v.flags];
      if (v instanceof Map) { const e = Array.from(v); return ['M', e.map((x) => enc(x[0])), e.map((x) => enc(x[1]))]; }
      if (v instanceof Set) return ['S', Array.from(v).map(enc)];
      if (v instanceof ArrayBuffer) return ['B', v.slice(0)];
      if (ArrayBuffer.isView(v)) {
        const name = v instanceof DataView ? 'DataView' : toStr(v);
        return ['V', name, enc(v.buffer), v.byteOffset, v instanceof DataView ? v.byteLength : v.length];
      }
      if (DOMException_ && v instanceof DOMException_) return ['X', v.message, v.name];
      if (v instanceof Error) {
        const d = Object.getOwnPropertyDescriptor(v, 'message');
        return ['E', v.name in errorCtors ? v.name : 'Error', d && 'value' in d ? String(d.value) : undefined, typeof v.stack === 'string' ? v.stack : undefined];
      }
      if (File_ && v instanceof File_) return ['F', blobBuffer(v), v.type, v.name, v.lastModified];
      if (Blob_ && v instanceof Blob_) return ['b', blobBuffer(v), v.type];
      if (N.hasRun('geometry.js') && v instanceof N.global('ImageData')) return ['I', v.data.slice().buffer, v.width, v.height, v.colorSpace];
      const t = toStr(v);
      if (v instanceof Boolean || v instanceof Number || v instanceof String || t === 'BigInt') return ['W', enc(v.valueOf())];
      if (geometry[t] && typeof G[t] === 'function') return ['G', t, geometryInit(t, v)];
      const keys = Object.keys(v);
      return ['O', keys, keys.map((k) => enc(v[k]))];
    };
    // A port moving to another realm: this realm keeps its record as a stub
    // forwarding to the bridge; queued messages move with the port.
    const portRecord = (p) => {
      const r = PI.recOf(p);
      const id = N.portBridgeNew();
      const queued = r ? r.queue.map((m) => encodeCloned(m.value, m.ports)) : [];
      if (r) {
        r.queue = [];
        r.owner = null;
        r.enabled = false;
        r.remote = (value, ps) => N.portBridgeSend(id, 0, encodeCloned(value, ps));
        N.portBridgeAttach(id, 0, (data) => deliverTo(r.other, decode(data)));
      }
      return ['P', id, queued];
    };
    const root = enc(value);
    return { root, objs, ports: ports.map(enc) };
  }

  // Values IndexedDB keeps in the browser's storage (idb.js).
  N.storableEncode = (value) => encodeCloned(value, []);
  N.storableDecode = (data) => decode(data).value;

  function decode(data) {
    const objs = data.objs;
    const made = new Array(objs.length);
    const dec = (e) => {
      if (e === null || typeof e !== 'object') return e;
      if ('n' in e) return BigInt(e.n);
      if ('u' in e) return undefined;
      return obj(e.r);
    };
    const obj = (i) => {
      if (made[i] !== undefined) return made[i];
      const rec = objs[i];
      switch (rec[0]) {
        case 'O': { const o = (made[i] = {}); rec[1].forEach((k, j) => { o[k] = dec(rec[2][j]); }); return o; }
        case 'A': { const a = (made[i] = new Array(rec[1])); rec[2].forEach((k, j) => { a[k] = dec(rec[3][j]); }); return a; }
        case 'D': return (made[i] = new Date(rec[1]));
        case 'R': return (made[i] = new RegExp(rec[1], rec[2]));
        case 'M': { const m = (made[i] = new Map()); rec[1].forEach((k, j) => m.set(dec(k), dec(rec[2][j]))); return m; }
        case 'S': { const s = (made[i] = new Set()); rec[1].forEach((x) => s.add(dec(x))); return s; }
        case 'B': return (made[i] = rec[1]);
        case 'V': {
          const C = viewCtors[rec[1]];
          if (!C) break;
          return (made[i] = new C(dec(rec[2]), rec[3], rec[4]));
        }
        case 'X': return (made[i] = new DOMException_(rec[1], rec[2]));
        case 'E': {
          const e = (made[i] = new (errorCtors[rec[1]] || Error)());
          if (rec[2] !== undefined) define(e, 'message', rec[2]);
          if (rec[3] !== undefined) define(e, 'stack', rec[3]);
          return e;
        }
        case 'F': return (made[i] = new File_([rec[1]], rec[3], { type: rec[2], lastModified: rec[4] }));
        case 'b': return (made[i] = new Blob_([rec[1]], { type: rec[2] }));
        case 'I': return (made[i] = new (N.global('ImageData'))(new Uint8ClampedArray(rec[1]), rec[2], rec[3], { colorSpace: rec[4] }));
        case 'W': return (made[i] = Object(dec(rec[1])));
        case 'G': if (typeof G[rec[1]] === 'function') return (made[i] = G[rec[1]][geometry[rec[1]]](rec[2])); break;
        case 'P': return (made[i] = makePort(rec[1], rec[2]));
        case 'H': {
          const f = N.realmDecoders && N.realmDecoders[rec[1]];
          if (typeof f === 'function') return (made[i] = f(dec(rec[2])));
          break;
        }
      }
      throw new DOMException_('Unable to deserialize cloned data.', 'DataCloneError');
    };
    return { value: dec(data.root), ports: data.ports.map(dec) };
  }

  // The receiving end of a port moved here from another realm.
  function makePort(id, queued) {
    const np = PI.make();
    const rec = { owner: np, other: null, queue: [], enabled: false, closed: false };
    rec.other = { remote: (value, ports) => N.portBridgeSend(id, 1, encodeCloned(value, ports)), other: rec, queue: [] };
    PI.setRec(np, rec);
    for (const q of queued) rec.queue.push(decode(q));
    N.portBridgeAttach(id, 1, (data) => deliverTo(rec, decode(data)));
    return np;
  }

  const encodeMessage = (message, list) => {
    const { value, transferred } = serialize(message, list);
    return encodeCloned(value, transferred.filter((x) => MessagePort_ && x instanceof MessagePort_));
  };
  // Delivery (worker.go): a message event, or messageerror when the data
  // can't be deserialized here.
  const fire = (target, data) => {
    let m;
    try { m = decode(data); } catch (e) {
      N.dispatchTrusted(target, new MessageEvent_('messageerror', { data: null }));
      return;
    }
    const ev = new MessageEvent_('message', { data: m.value, ports: m.ports });
    if (m.value === undefined && N.setMessageData) N.setMessageData(ev, undefined);
    N.dispatchTrusted(target, ev);
  };
  N.workerMessage = (obj, data) => fire(obj, data);
  N.globalMessage = (data) => fire(G, data);
  // A SharedWorker connection: a connect event carrying its port.
  N.globalConnect = (data) => {
    const m = decode(data);
    const port = m.ports[0];
    N.dispatchTrusted(G, new MessageEvent_('connect', { data: '', ports: [port], source: port }));
  };

  // A blob URL of this realm, for a worker's script or importScripts().
  N.blobLookup = (u) => {
    const b = N.blobURLs && N.blobURLs.get(String(u).replace(/#.*$/, ''));
    if (!b || !(b instanceof Blob_)) return null;
    return { bytes: blobBuffer(b), type: b.type };
  };

  // ---------------------------------------------------------------- Worker
  const workerIds = new WeakMap();
  const idOf = (w) => {
    const id = workerIds.get(w);
    if (id === undefined) throw new TypeError('Illegal invocation');
    return id;
  };
  const ownOrigin = () => { try { return new URL(N.documentURL()).origin; } catch (e) { return 'null'; } };
  // The constructor arguments of Worker and SharedWorker.
  const workerArgs = (what, scriptURL, options) => {
    const base = doc ? doc.baseURI : N.documentURL();
    let u;
    try { u = new URL(String(scriptURL), base); } catch (e) {
      throw new DOMException_(`Failed to construct '${what}': The URL '${scriptURL}' is invalid.`, 'SyntaxError');
    }
    if (options !== undefined && options !== null && typeof options !== 'object' && typeof options !== 'function') {
      throw new TypeError(`Failed to construct '${what}': The provided value is not of type 'WorkerOptions'.`);
    }
    const o = options || {};
    const type = o.type === undefined ? 'classic' : String(o.type);
    if (type !== 'classic' && type !== 'module') {
      throw new TypeError(`Failed to construct '${what}': The provided value '${type}' is not a valid enum value of type WorkerType.`);
    }
    const name = o.name === undefined ? '' : String(o.name);
    if (u.protocol !== 'data:' && u.protocol !== 'blob:' && u.origin !== ownOrigin()) {
      throw new DOMException_(`Failed to construct '${what}': Script at '${u.href}' cannot be accessed from origin '${ownOrigin()}'.`, 'SecurityError');
    }
    // A blob URL resolves now: revoking it right after is fine.
    const blob = u.protocol === 'blob:' ? N.blobLookup(u.href) : undefined;
    return { href: u.href, type, name, blob };
  };
  class Worker extends EventTarget {
    constructor(scriptURL, options = undefined) {
      if (arguments.length < 1) throw new TypeError("Failed to construct 'Worker': 1 argument required, but only 0 present.");
      super();
      const a = workerArgs('Worker', scriptURL, options);
      workerIds.set(this, N.workerNew(this, a.href, a.type, a.name, a.blob));
    }
    postMessage(message, transfer = undefined) {
      const id = idOf(this);
      if (arguments.length < 1) throw new TypeError("Failed to execute 'postMessage' on 'Worker': 1 argument required, but only 0 present.");
      N.workerPost(id, encodeMessage(message, transferArg(transfer)));
    }
    terminate() { N.workerTerminate(idOf(this)); }
  }
  N.defineEventHandler(Worker.prototype, 'message');
  N.defineEventHandler(Worker.prototype, 'error'); // Chrome has no onmessageerror here
  tag(Worker, 'Worker');
  define(G, 'Worker', Worker);

  // SharedWorker: one worker per (url, name) of the page; each object
  // talks to it through its own MessagePort.
  const sharedPorts = new WeakMap();
  class SharedWorker extends EventTarget {
    constructor(scriptURL, options = undefined) {
      if (arguments.length < 1) throw new TypeError("Failed to construct 'SharedWorker': 1 argument required, but only 0 present.");
      super();
      const a = workerArgs('SharedWorker', scriptURL, typeof options === 'string' ? { name: options } : options);
      const ch = new G.MessageChannel();
      const { transferred } = serialize(ch.port2, [ch.port2]);
      sharedPorts.set(this, ch.port1);
      N.sharedWorkerConnect(this, a.href, a.type, a.name, a.blob, encodeCloned(transferred[0], transferred));
    }
    get port() {
      const p = sharedPorts.get(this);
      if (!p) throw new TypeError('Illegal invocation');
      return p;
    }
  }
  N.defineEventHandler(SharedWorker.prototype, 'error');
  tag(SharedWorker, 'SharedWorker');
  define(G, 'SharedWorker', SharedWorker);
  // The timer handler is a required argument.
  for (const k of ['setTimeout', 'setInterval']) {
    if (typeof G[k] === 'function') try { Object.defineProperty(G[k], 'length', { value: 1, configurable: true }); } catch (e) { /* keep */ }
  }

  if (!N.isWorker) return;

  // ---------------------------------------------------------------- worker global
  const info = N.workerInfo();
  const W = G.Window ? G.Window.prototype : null;

  class WorkerGlobalScope extends EventTarget {
    constructor() { throw new TypeError('Illegal constructor'); }
  }
  class DedicatedWorkerGlobalScope extends WorkerGlobalScope {
    constructor() { throw new TypeError('Illegal constructor'); }
  }
  class SharedWorkerGlobalScope extends WorkerGlobalScope {
    constructor() { throw new TypeError('Illegal constructor'); }
  }
  class ServiceWorkerGlobalScope extends WorkerGlobalScope {
    constructor() { throw new TypeError('Illegal constructor'); }
  }
  tag(WorkerGlobalScope, 'WorkerGlobalScope');
  tag(DedicatedWorkerGlobalScope, 'DedicatedWorkerGlobalScope');
  tag(SharedWorkerGlobalScope, 'SharedWorkerGlobalScope');
  tag(ServiceWorkerGlobalScope, 'ServiceWorkerGlobalScope');
  const WGS = WorkerGlobalScope.prototype;
  // DWGS: the global's own interface (dedicated, shared or service; a
  // service worker's members are serviceworker.js's).
  const DWGS = info.service ? ServiceWorkerGlobalScope.prototype : info.shared ? SharedWorkerGlobalScope.prototype : DedicatedWorkerGlobalScope.prototype;

  // Members a window has and a worker doesn't.
  const windowOnly = new Set(('window top parent frames document frameElement opener closed length innerWidth innerHeight ' +
    'outerWidth outerHeight devicePixelRatio scrollX scrollY pageXOffset pageYOffset screenX screenY screenLeft screenTop ' +
    'name status history clientInformation screen customElements localStorage sessionStorage matchMedia alert confirm ' +
    'prompt print open close stop focus blur moveTo moveBy resizeTo resizeBy scroll scrollTo scrollBy getComputedStyle ' +
    'getSelection postMessage captureEvents releaseEvents external visualViewport event find locationbar menubar ' +
    'personalbar scrollbars statusbar toolbar navigation styleMedia speechSynthesis requestIdleCallback cancelIdleCallback ' +
    'originAgentCluster credentialless getScreenDetails showOpenFilePicker showSaveFilePicker showDirectoryPicker ' +
    'queryLocalFonts documentPictureInPicture launchQueue cookieStore').split(' '));
  const windowOnlyInterfaces = new Set(('Window Navigator Location History Screen ScreenOrientation BarProp External ' +
    'Document XMLDocument DocumentFragment DocumentType DOMImplementation Node Element Attr CharacterData Text Comment ' +
    'CDATASection ProcessingInstruction ShadowRoot Range StaticRange AbstractRange Selection TreeWalker NodeIterator ' +
    'NodeFilter NodeList NamedNodeMap DOMTokenList DOMStringMap RadioNodeList MutationObserver MutationRecord ' +
    'CustomElementRegistry DOMParser XMLSerializer XPathEvaluator XPathExpression XPathResult XSLTProcessor ' +
    'IntersectionObserver IntersectionObserverEntry ResizeObserver ResizeObserverEntry ResizeObserverSize Image Audio ' +
    'Option MediaQueryList MediaQueryListEvent VisualViewport Storage StorageEvent DataTransfer DataTransferItem ' +
    'DataTransferItemList UIEvent MouseEvent KeyboardEvent FocusEvent InputEvent WheelEvent PointerEvent TouchEvent Touch ' +
    'TouchList CompositionEvent DragEvent ClipboardEvent HashChangeEvent PopStateEvent PageTransitionEvent ' +
    'BeforeUnloadEvent SubmitEvent FormDataEvent ToggleEvent AnimationEvent TransitionEvent Clipboard ClipboardItem ' +
    'Plugin PluginArray MimeType MimeTypeArray Geolocation GeolocationPosition GeolocationPositionError ' +
    'GeolocationCoordinates StyleSheet StyleSheetList MediaList ElementInternals ValidityState TimeRanges TextTrack ' +
    'TextTrackCue TextTrackCueList TextTrackList VTTCue AudioTrack AudioTrackList VideoTrack VideoTrackList ' +
    'Highlight HighlightRegistry IdleDeadline EventCounts PerformanceTiming PerformanceNavigation ' +
    'PerformanceNavigationTiming ' +
    // media streams, WebRTC, credentials, gamepads and worklets (rtc.js,
    // webrtc.js, credentials.js, navapis.js, media.js)
    'MediaStream webkitMediaStream MediaStreamTrack CanvasCaptureMediaStreamTrack BrowserCaptureMediaStreamTrack ' +
    'MediaStreamTrackGenerator MediaStreamTrackProcessor MediaStreamTrackAudioStats MediaStreamTrackVideoStats ' +
    'MediaStreamEvent MediaStreamTrackEvent OverconstrainedError MediaRecorder BlobEvent ImageCapture CaptureController ' +
    'RTCPeerConnection webkitRTCPeerConnection RTCSessionDescription RTCIceCandidate RTCPeerConnectionIceEvent ' +
    'RTCPeerConnectionIceErrorEvent RTCDataChannelEvent RTCTrackEvent RTCDTMFToneChangeEvent RTCError RTCErrorEvent ' +
    'RTCCertificate RTCStatsReport RTCIceTransport RTCDtlsTransport RTCSctpTransport RTCDTMFSender RTCRtpSender ' +
    'RTCRtpReceiver RTCRtpTransceiver RTCRtpScriptTransform MediaStreamAudioSourceNode MediaStreamAudioDestinationNode ' +
    'Credential PasswordCredential FederatedCredential PublicKeyCredential AuthenticatorResponse ' +
    'AuthenticatorAttestationResponse AuthenticatorAssertionResponse IdentityCredential IdentityCredentialError ' +
    'IdentityProvider Gamepad GamepadButton GamepadEvent GamepadHapticActuator Worklet AudioWorklet AudioWorkletNode ' +
    'AudioParamMap').split(' '));
  const isWindowInterface = (k) => windowOnlyInterfaces.has(k) || /^(HTML|SVG|CSS)[A-Z]/.test(k) || k === 'CSS';

  // Window.prototype members that workers share move to WorkerGlobalScope.
  if (W) {
    for (const k of Object.getOwnPropertyNames(W)) {
      if (k === 'constructor' || /^on/.test(k) || windowOnly.has(k)) continue;
      Object.defineProperty(WGS, k, Object.getOwnPropertyDescriptor(W, k));
    }
  }
  N.defineHandlerProps(WGS, ['error', 'languagechange', 'offline', 'online', 'rejectionhandled', 'unhandledrejection']);
  if (!info.service) N.defineHandlerProps(DWGS, info.shared ? ['connect'] : ['message', 'messageerror']);
  Object.setPrototypeOf(G, DWGS);

  // WorkerNavigator: the navigator object, with the members workers have.
  const nav = G.navigator;
  class WorkerNavigator {
    constructor() { throw new TypeError('Illegal constructor'); }
  }
  tag(WorkerNavigator, 'WorkerNavigator');
  const NavP = G.Navigator ? G.Navigator.prototype : null;
  for (const k of ['appCodeName', 'appName', 'appVersion', 'platform', 'product', 'userAgent', 'language', 'languages',
    'onLine', 'hardwareConcurrency', 'deviceMemory', 'connection', 'permissions', 'storage', 'locks', 'userAgentData',
    'mediaCapabilities', 'serviceWorker', 'gpu', 'globalPrivacyControl']) {
    const d = NavP && Object.getOwnPropertyDescriptor(NavP, k);
    if (d) Object.defineProperty(WorkerNavigator.prototype, k, d);
  }
  if (nav) Object.setPrototypeOf(nav, WorkerNavigator.prototype);

  // WorkerLocation.
  const locURL = new URL(info.url);
  class WorkerLocation {
    constructor() { throw new TypeError('Illegal constructor'); }
    toString() { return locURL.href; }
  }
  for (const k of ['href', 'origin', 'protocol', 'host', 'hostname', 'port', 'pathname', 'search', 'hash']) {
    Object.defineProperty(WorkerLocation.prototype, k, {
      get() { return locURL[k]; }, enumerable: true, configurable: true,
    });
  }
  tag(WorkerLocation, 'WorkerLocation');
  const loc = Object.create(WorkerLocation.prototype);
  N.setWorkerLocation(loc);

  const origin = info.origin; // a blob URL worker has its creator's

  // Own members of the window global a worker doesn't have.
  for (const k of Object.getOwnPropertyNames(G)) {
    if (windowOnly.has(k) || isWindowInterface(k)) {
      try { delete G[k]; } catch (e) { /* non-configurable */ }
    }
  }
  // self is not [Replaceable] in a worker.
  try { delete G.self; } catch (e) { /* keep */ }
  Object.defineProperty(WGS, 'self', { get() { return G; }, enumerable: true, configurable: true });
  if (Object.prototype.hasOwnProperty.call(G, Symbol.toStringTag)) delete G[Symbol.toStringTag];
  Object.defineProperty(G, 'origin', {
    get() { return origin; },
    set(v) { Object.defineProperty(G, 'origin', { value: v, writable: true, configurable: true, enumerable: true }); },
    enumerable: true, configurable: true,
  });

  // importScripts(...urls): fetch all, then run each in order.
  const blobOf = (u) => { const b = N.blobLookup(u); return b ? new TextDecoder().decode(b.bytes) : null; };
  Object.defineProperty(WGS, 'importScripts', {
    value: function importScripts(...urls) {
      if (info.type === 'module') throw new TypeError("Failed to execute 'importScripts' on 'WorkerGlobalScope': Module scripts don't support importScripts().");
      const list = urls.map((x) => {
        try { return new URL(String(x), locURL.href).href; } catch (e) {
          throw new DOMException_(`Failed to execute 'importScripts' on 'WorkerGlobalScope': The URL '${x}' is invalid.`, 'SyntaxError');
        }
      });
      for (const u of list) {
        let src = u.startsWith('blob:') ? blobOf(u) : null;
        if (src === null) {
          if (u.startsWith('blob:')) throw new DOMException_(`Failed to execute 'importScripts' on 'WorkerGlobalScope': The script at '${u}' failed to load.`, 'NetworkError');
          src = N.importScriptFetch(u);
        }
        N.workerRunScript(src, u);
      }
    },
    writable: true, configurable: true, enumerable: true,
  });
  if (!info.service) Object.defineProperty(DWGS, 'name', { get() { return info.name; }, enumerable: true, configurable: true });
  if (!info.shared && !info.service) Object.defineProperty(DWGS, 'postMessage', {
    value: function postMessage(message, transfer = undefined) {
      if (arguments.length < 1) throw new TypeError("Failed to execute 'postMessage' on 'DedicatedWorkerGlobalScope': 1 argument required, but only 0 present.");
      N.workerGlobalPost(encodeMessage(message, transferArg(transfer)));
    },
    writable: true, configurable: true, enumerable: true,
  });
  if (!info.service) Object.defineProperty(DWGS, 'close', {
    value: function close() { N.workerClose(); },
    writable: true, configurable: true, enumerable: true,
  });
  // A service worker has no XMLHttpRequest and starts no workers.
  if (info.service) {
    for (const k of ['XMLHttpRequest', 'XMLHttpRequestEventTarget', 'XMLHttpRequestUpload', 'Worker', 'SharedWorker', 'requestAnimationFrame',
      'cancelAnimationFrame', 'webkitRequestAnimationFrame', 'webkitCancelAnimationFrame', 'chrome', 'webkitURL']) {
      try { delete G[k]; } catch (e) { /* keep */ }
    }
  }

  // Blob URLs of the worker's owner are fetchable here too.
  const blobs = N.blobURLs;
  if (blobs && typeof N.ownerBlob === 'function') {
    const get = blobs.get.bind(blobs), has = blobs.has.bind(blobs);
    const fromOwner = (k) => {
      const b = N.ownerBlob(String(k));
      return b ? new Blob_([b.bytes], { type: b.type }) : undefined;
    };
    blobs.get = (k) => (has(k) ? get(k) : fromOwner(k));
    blobs.has = (k) => has(k) || fromOwner(k) !== undefined;
  }

  // XMLHttpRequest: a worker has no documents, responseType 'document' is ignored.
  if (typeof G.XMLHttpRequest === 'function') {
    const d = Object.getOwnPropertyDescriptor(G.XMLHttpRequest.prototype, 'responseType');
    if (d && d.set) {
      const set = d.set;
      Object.defineProperty(G.XMLHttpRequest.prototype, 'responseType', {
        get: d.get,
        set(v) { if (String(v) !== 'document') set.call(this, v); },
        enumerable: d.enumerable, configurable: true,
      });
    }
  }

  define(G, 'WorkerGlobalScope', WorkerGlobalScope);
  if (info.service) define(G, 'ServiceWorkerGlobalScope', ServiceWorkerGlobalScope);
  else if (info.shared) define(G, 'SharedWorkerGlobalScope', SharedWorkerGlobalScope);
  else define(G, 'DedicatedWorkerGlobalScope', DedicatedWorkerGlobalScope);
  define(G, 'WorkerNavigator', WorkerNavigator);
  define(G, 'WorkerLocation', WorkerLocation);
})
