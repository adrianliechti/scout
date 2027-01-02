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
  if (typeof serialize !== 'function' || !PI || typeof N.workerNew !== 'function') return;

  // ---------------------------------------------------------------- serialization
  // A message crosses realms as a record tree of plain objects, arrays,
  // primitives, ArrayBuffers and SharedArrayBuffers: { root, objs, ports }. A value in it is a
  // primitive, { n: string } (a BigInt) or { r: i } (the object objs[i],
  // a record [kind, ...]).
  const errorCtors = { __proto__: null, Error, EvalError, RangeError, ReferenceError, SyntaxError, TypeError, URIError };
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

  // A port moving to another realm: this realm keeps its record as a stub
  // forwarding to the bridge; queued messages move with the port. One that
  // has a bridge to another realm takes its side of that along.
  const portRecord = (N.portRecord = (p) => {
    const r = PI.recOf(p);
    const queued = r ? r.queue.map((m) => encodeCloned(m.value, m.ports)) : [];
    const has = r && r.other && r.other.bridge;
    if (r) { r.queue = []; r.owner = null; r.enabled = false; }
    if (has) {
      r.other.other = null;
      r.other = null;
      N.portBridgeDetach(has.id, has.side);
      return ['P', has.id, has.side, queued];
    }
    const id = N.portBridgeNew();
    if (r) {
      r.bridge = { id, side: 0 };
      r.remote = (value, ps) => bridgeSend(id, 0, value, ps);
      N.portBridgeAttach(id, 0, (data) => deliverTo(r.other, received(data)));
    }
    return ['P', id, 1, queued];
  });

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
      if (N.hasRun('canvas.js')) {
        const surface = N.offscreenSurface(v);
        if (surface) return ['C', surface, v.width, v.height];
      }
      if (N.realmCloneSym && typeof v[N.realmCloneSym] === 'function') {
        const h = v[N.realmCloneSym]();
        // The video resource is a native handle. Only the metadata needs encoding.
        if (h.type === 'VideoFrame') return ['H', h.type, enc(h.data), h.handle];
        return ['H', String(h.type), enc(h.data)];
      }
      if (Array.isArray(v)) { const keys = Object.keys(v); return ['A', v.length, keys, keys.map((k) => enc(v[k]))]; }
      if (v instanceof Date) return ['D', v.getTime()];
      if (v instanceof RegExp) return ['R', v.source, v.flags];
      if (v instanceof Map) { const e = Array.from(v); return ['M', e.map((x) => enc(x[0])), e.map((x) => enc(x[1]))]; }
      if (v instanceof Set) return ['S', Array.from(v).map(enc)];
      if (v instanceof ArrayBuffer) return v.resizable ? ['B', v.slice(0), v.maxByteLength] : ['B', v.slice(0)];
      if (N.isSharedMemory(v)) return ['Z', v]; // (not cloned: shared_memory.go)
      if (ArrayBuffer.isView(v)) {
        const name = v instanceof DataView ? 'DataView' : toStr(v);
        const range = N.viewRange(v) || [0, 0, false];
        return ['V', name, enc(v.buffer), range[0], range[2] ? -1 : range[1]]; // (-1: as long as the buffer)
      }
      if (DOMException_ && v instanceof DOMException_) {
        const r = ['X', v.message, v.name, typeof v.stack === 'string' ? v.stack : undefined];
        if (v.quota !== undefined) r.push(v.quota, v.requested);
        return r;
      }
      if (v instanceof Error) {
        const d = Object.getOwnPropertyDescriptor(v, 'message'), cause = Object.getOwnPropertyDescriptor(v, 'cause');
        const r = ['E', v.name in errorCtors ? v.name : 'Error', d && 'value' in d ? String(d.value) : undefined, typeof v.stack === 'string' ? v.stack : undefined];
        if (cause && 'value' in cause) r.push(enc(cause.value));
        return r;
      }
      if (N.hasRun('clipboard.js') && v instanceof N.global('FileList')) return ['L', Array.from(v).map(enc)];
      if (File_ && v instanceof File_) return ['F', blobBuffer(v), v.type, v.name, v.lastModified];
      if (Blob_ && v instanceof Blob_) return ['b', blobBuffer(v), v.type];
      if (N.hasRun('geometry.js') && v instanceof N.global('ImageData')) return ['I', v.data.slice().buffer, v.width, v.height, v.colorSpace];
      const t = toStr(v);
      if (t === 'MessagePort') return N.foreignNative(v, 'portRecord'); // another window's, which has its messages
      if (v instanceof Boolean || v instanceof Number || v instanceof String || t === 'BigInt') return ['W', enc(v.valueOf())];
      if (geometry[t] && typeof G[t] === 'function') return ['G', t, geometryInit(t, v)];
      const keys = Object.keys(v);
      return ['O', keys, keys.map((k) => enc(v[k]))];
    };
    const root = enc(value);
    return { root, objs, ports: ports.map(enc) };
  }

  // Values IndexedDB keeps in the browser's storage (idb.js).
  N.storableEncode = (value) => encodeCloned(value, []);
  N.storableDecode = (data) => decode(data).value;

  function decode(data) {
    const objs = data.objs;
    if (objs === undefined) return data; // plain data (importNeutral in worker.go)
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
        case 'O': { const o = (made[i] = {}); rec[1].forEach((k, j) => N.cloneProperty(o, k, dec(rec[2][j]))); return o; }
        case 'A': { const a = (made[i] = new Array(rec[1])); rec[2].forEach((k, j) => N.cloneProperty(a, k, dec(rec[3][j]))); return a; }
        case 'D': return (made[i] = new Date(rec[1]));
        case 'R': return (made[i] = new RegExp(rec[1], rec[2]));
        case 'M': { const m = (made[i] = new Map()); rec[1].forEach((k, j) => m.set(dec(k), dec(rec[2][j]))); return m; }
        case 'S': { const s = (made[i] = new Set()); rec[1].forEach((x) => s.add(dec(x))); return s; }
        case 'B': {
          if (rec[2] === undefined) return (made[i] = rec[1]);
          const b = (made[i] = new ArrayBuffer(rec[1].byteLength, { maxByteLength: rec[2] }));
          new Uint8Array(b).set(new Uint8Array(rec[1]));
          return b;
        }
        case 'Z': if (rec[1] !== undefined) return (made[i] = rec[1]); break; // of another agent cluster
        case 'C':
          N.global('OffscreenCanvas'); // load the local canvas implementation
          return (made[i] = N.offscreenFromSurface(rec[1], rec[2], rec[3]));
        case 'V': {
          const C = viewCtors[rec[1]];
          if (!C) break;
          return (made[i] = rec[4] === -1 ? new C(dec(rec[2]), rec[3]) : new C(dec(rec[2]), rec[3], rec[4]));
        }
        case 'X': return (made[i] = N.domException(rec[1], rec[2], { stack: rec[3], quota: rec[4], requested: rec[5] }));
        case 'E': {
          const e = (made[i] = new (errorCtors[rec[1]] || Error)());
          if (rec[2] !== undefined) define(e, 'message', rec[2]);
          if (rec[3] !== undefined) define(e, 'stack', rec[3]);
          if (rec.length > 4) define(e, 'cause', dec(rec[4]));
          return e;
        }
        case 'L': N.global('FileList'); return (made[i] = N.makeFileList(rec[1].map(dec)));
        case 'F': return (made[i] = new File_([rec[1]], rec[3], { type: rec[2], lastModified: rec[4] }));
        case 'b': return (made[i] = new Blob_([rec[1]], { type: rec[2] }));
        case 'I': return (made[i] = new (N.global('ImageData'))(new Uint8ClampedArray(rec[1]), rec[2], rec[3], { colorSpace: rec[4] }));
        case 'W': return (made[i] = Object(dec(rec[1])));
        case 'G': if (typeof G[rec[1]] === 'function') return (made[i] = G[rec[1]][geometry[rec[1]]](rec[2])); break;
        case 'P': return (made[i] = makePort(rec[1], rec[2], rec[3]));
        case 'H': {
          const f = N.realmDecoders && N.realmDecoders[rec[1]];
          if (typeof f === 'function') return (made[i] = f(dec(rec[2]), rec[3]));
          break;
        }
      }
      throw new DOMException_('Unable to deserialize cloned data.', 'DataCloneError');
    };
    return { value: dec(data.root), ports: data.ports.map(dec) };
  }

  // What a port gets, if only that it can't be deserialized here.
  const received = (data) => { try { return decode(data); } catch (e) { return { value: null, ports: [], failed: true }; } };
  const bridgeSend = (id, side, value, ports) => {
    if (ports.length || !N.portBridgePlain(id, side, value)) N.portBridgeSend(id, side, encodeCloned(value, ports));
  };
  // The receiving end of a port moved here from another realm.
  function makePort(id, side, queued) {
    const np = PI.make();
    const rec = { owner: np, other: null, queue: [], enabled: false, closed: false };
    rec.other = { remote: (value, ports) => bridgeSend(id, side, value, ports), bridge: { id, side }, other: rec, queue: [] };
    PI.setRec(np, rec);
    for (const q of queued) rec.queue.push(received(q));
    N.portBridgeAttach(id, side, (data) => deliverTo(rec, received(data)));
    return np;
  }
  // A message of a BroadcastChannel in another realm (ports.go).
  N.bcReceive = (name, data, origin) => {
    const m = received(data);
    N.bcDeliver(name, m.value, origin, m.failed === true);
  };

  const encodeMessage = (message, list) => {
    const { value, transferred } = serialize(message, list);
    return encodeCloned(value, transferred.filter((x) => x instanceof MessagePort_ || N.foreignBrand(x) === 'MessagePort'));
  };
  N.encodeMessage = encodeMessage; // (serviceworker.js)
  N.decodeMessage = decode;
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

  // ---------------------------------------------------------------- Worker
  const workerIds = new WeakMap();
  const idOf = (w) => {
    const id = workerIds.get(w);
    if (id === undefined) throw new TypeError('Illegal invocation');
    return id;
  };
  // The constructor arguments of Worker and SharedWorker.
  const workerArgs = (what, scriptURL, options) => {
    // Use the internal base URL, even when a page wraps document.baseURI
    // or URL.prototype. A <base> changes resolution, never the owner origin.
    const raw = String(scriptURL);
    if (options !== undefined && options !== null && typeof options !== 'object' && typeof options !== 'function') {
      throw new TypeError(`Failed to construct '${what}': The provided value is not of type 'WorkerOptions'.`);
    }
    const o = options || {};
    const member = (key, type, values) => {
      const v = o[key];
      if (v === undefined) return values ? values[0] : '';
      const s = String(v);
      if (values && !values.includes(s)) {
        throw new TypeError(`Failed to construct '${what}': Failed to read the '${key}' property from 'WorkerOptions': The provided value '${s}' is not a valid enum value of type ${type}.`);
      }
      return s;
    };
    const credentials = member('credentials', 'RequestCredentials', ['same-origin', 'omit', 'include']);
    const name = member('name');
    const type = member('type', 'WorkerType', ['classic', 'module']);
    const extended = what === 'SharedWorker' && Boolean(o.extendedLifetime);
    const u = N.workerURL(raw);
    if (!u) {
      throw new DOMException_(`Failed to construct '${what}': The URL '${raw}' is invalid.`, 'SyntaxError');
    }
    // A URL of another origin fails right here, as in Chrome, and not with an
    // event: pages catch it to start the worker from a Blob instead.
    const owner = N.documentOrigin();
    const origin = u.protocol === 'file:' ? 'file://' : u.origin;
    if (u.protocol !== 'data:' && u.protocol !== 'blob:' && (origin === 'null' || origin !== owner)) {
      throw new DOMException_(`Failed to construct '${what}': Script at '${u.href}' cannot be accessed from origin '${owner}'.`, 'SecurityError');
    }
    return { href: u.href, type, name, credentials, extended };
  };
  class Worker extends EventTarget {
    constructor(scriptURL, options = undefined) {
      if (arguments.length < 1) throw new TypeError("Failed to construct 'Worker': 1 argument required, but only 0 present.");
      super();
      const a = workerArgs('Worker', scriptURL, options);
      workerIds.set(this, N.workerNew(this, a.href, a.type, a.name, a.credentials));
    }
    postMessage(message, transfer = undefined) {
      const id = idOf(this);
      if (arguments.length < 1) throw new TypeError("Failed to execute 'postMessage' on 'Worker': 1 argument required, but only 0 present.");
      const list = transferArg(transfer);
      if (!N.workerPostPlain(id, message, list)) N.workerPost(id, encodeMessage(message, list));
    }
    terminate() { N.workerTerminate(idOf(this)); }
  }
  N.defineEventHandler(Worker.prototype, 'message');
  N.defineEventHandler(Worker.prototype, 'error'); // Chrome has no onmessageerror here
  tag(Worker, 'Worker');
  define(G, 'Worker', Worker);

  // SharedWorker: one worker per (url, name) of a site, in all its tabs; each
  // object talks to it through its own MessagePort.
  const sharedPorts = new WeakMap();
  class SharedWorker extends EventTarget {
    constructor(scriptURL, options = undefined) {
      if (arguments.length < 1) throw new TypeError("Failed to construct 'SharedWorker': 1 argument required, but only 0 present.");
      super();
      // (DOMString or WorkerOptions)
      if (options !== null && options !== undefined && typeof options !== 'object' && typeof options !== 'function') options = { name: String(options) };
      const a = workerArgs('SharedWorker', scriptURL, options);
      const ch = new G.MessageChannel();
      const { transferred } = serialize(ch.port2, [ch.port2]);
      sharedPorts.set(this, ch.port1);
      N.sharedWorkerConnect(this, a.href, a.type, a.name, a.credentials, a.extended, encodeCloned(transferred[0], transferred));
    }
    get port() {
      const p = sharedPorts.get(this);
      if (!p) throw new TypeError('Illegal invocation');
      return p;
    }
  }
  N.defineEventHandler(SharedWorker.prototype, 'error');
  tag(SharedWorker, 'SharedWorker');
  if (!N.isWorker) define(G, 'SharedWorker', SharedWorker);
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
    'queryLocalFonts documentPictureInPicture launchQueue cookieStore chrome webkitRequestAnimationFrame ' +
    'webkitCancelAnimationFrame').split(' '));
  const windowOnlyInterfaces = new Set(('Window Navigator Location History Screen ScreenOrientation BarProp External CanvasRenderingContext2D ' +
    'Document XMLDocument DocumentFragment DocumentType DOMImplementation Node Element Attr CharacterData Text Comment ' +
    'CDATASection ProcessingInstruction ShadowRoot Range StaticRange AbstractRange Selection TreeWalker NodeIterator ' +
    'NodeFilter NodeList NamedNodeMap DOMTokenList DOMStringMap RadioNodeList MutationObserver WebKitMutationObserver MutationRecord ' +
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
    'IdentityProvider CredentialsContainer CropTarget RestrictionTarget BatteryManager SpeechSynthesis SpeechSynthesisEvent ' +
    'SpeechSynthesisErrorEvent SpeechSynthesisUtterance SpeechSynthesisVoice Gamepad GamepadButton GamepadEvent GamepadHapticActuator Worklet AudioWorklet AudioWorkletNode ' +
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
    if (NavP) N.shareAccessor(WorkerNavigator.prototype, NavP, k);
  }
  if (nav) Object.setPrototypeOf(nav, WorkerNavigator.prototype);

  // WorkerLocation.
  const locURL = N.parseURL(info.url);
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

  // Own members of the window global a worker doesn't have.
  for (const k of Object.getOwnPropertyNames(G)) {
    if (windowOnly.has(k) || isWindowInterface(k)) {
      N.keepGlobal(k);
      try { delete G[k]; } catch (e) { /* non-configurable */ }
    }
  }
  // These members are inherited in workers. In particular, wrapping
  // WorkerGlobalScope.prototype.fetch must also intercept bare fetch().
  for (const k of ['self', 'location', 'origin', 'navigator', 'fetch', 'isSecureContext', 'crossOriginIsolated']) {
    const desc = Object.getOwnPropertyDescriptor(G, k);
    if (!desc) continue;
    if (k === 'location' || k === 'self') desc.set = undefined;
    desc.enumerable = true;
    N.keepGlobal(k);
    delete G[k];
    Object.defineProperty(WGS, k, desc);
  }
  if (Object.prototype.hasOwnProperty.call(G, Symbol.toStringTag)) delete G[Symbol.toStringTag];

  // importScripts(...urls) fetches and runs each in order.
  Object.defineProperty(WGS, 'importScripts', {
    value: function importScripts(...urls) {
      if (info.type === 'module') throw new TypeError("Failed to execute 'importScripts' on 'WorkerGlobalScope': Module scripts don't support importScripts().");
      const scripts = urls.map((x) => {
        const u = N.parseURL(String(x), locURL.href);
        if (!u) {
          throw new DOMException_(`Failed to execute 'importScripts' on 'WorkerGlobalScope': The URL '${x}' is invalid.`, 'SyntaxError');
        }
        return N.importScript(u.href);
      });
      for (const run of scripts) run();
    },
    writable: true, configurable: true, enumerable: true,
  });
  // The name is the global's own, and replaceable: many a script has a
  // variable of that name.
  if (!info.service) Object.defineProperty(G, 'name', {
    get() { return info.name; },
    set(value) { Object.defineProperty(G, 'name', { value, writable: true, enumerable: true, configurable: true }); },
    enumerable: true, configurable: true,
  });
  if (!info.shared && !info.service) Object.defineProperty(DWGS, 'postMessage', {
    value: function postMessage(message, transfer = undefined) {
      if (arguments.length < 1) throw new TypeError("Failed to execute 'postMessage' on 'DedicatedWorkerGlobalScope': 1 argument required, but only 0 present.");
      const list = transferArg(transfer);
      if (!N.workerGlobalPlain(message, list)) N.workerGlobalPost(encodeMessage(message, list));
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
      'cancelAnimationFrame', 'webkitURL', 'FileReaderSync']) {
      try { delete G[k]; } catch (e) { /* keep */ }
    }
  }

  define(G, 'WorkerGlobalScope', WorkerGlobalScope);
  if (info.service) define(G, 'ServiceWorkerGlobalScope', ServiceWorkerGlobalScope);
  else if (info.shared) define(G, 'SharedWorkerGlobalScope', SharedWorkerGlobalScope);
  else define(G, 'DedicatedWorkerGlobalScope', DedicatedWorkerGlobalScope);
  define(G, 'WorkerNavigator', WorkerNavigator);
  define(G, 'WorkerLocation', WorkerLocation);
})
