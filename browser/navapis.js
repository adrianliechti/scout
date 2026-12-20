(function (N) {
  'use strict';
  // Navigator extensions (Permissions, StorageManager, User-Agent Client
  // Hints, plugins/mimeTypes, Geolocation), Notification, and the console
  // namespace's class string.
  const G = globalThis;
  const define = (obj, name, value) =>
    Object.defineProperty(obj, name, { value, writable: true, configurable: true, enumerable: false });
  const defineGlobal = (name, value) => define(G, name, value);
  const tag = (cls, name) =>
    Object.defineProperty(cls.prototype, Symbol.toStringTag, { value: name, configurable: true });
  const illegal = () => { throw new TypeError('Illegal constructor'); };
  const isObject = (v) => v !== null && (typeof v === 'object' || typeof v === 'function');
  const native = (fn) => (N.nativeFn ? N.nativeFn(fn) : fn);
  const KEY = Symbol('key');
  const setTimeout_ = G.setTimeout;

  if (G.console && typeof G.console === 'object') {
    Object.defineProperty(G.console, Symbol.toStringTag, { value: 'console', configurable: true });
  }

  // ---------------------------------------------------------------- Notification
  {
    const NS = new WeakMap();
    const dirs = ['auto', 'ltr', 'rtl'];
    class Notification extends EventTarget {
      constructor(title, options = undefined) {
        if (arguments.length < 1) throw new TypeError("Failed to construct 'Notification': 1 argument required, but only 0 present.");
        super();
        if (options !== undefined && options !== null && !isObject(options)) throw new TypeError("Failed to construct 'Notification': The provided value is not of type 'NotificationOptions'.");
        const o = options || {};
        const dir = o.dir === undefined ? 'auto' : String(o.dir);
        if (!dirs.includes(dir)) throw new TypeError(`Failed to construct 'Notification': The provided value '${dir}' is not a valid enum value of type NotificationDirection.`);
        if (o.actions !== undefined && [...o.actions].length) throw new TypeError("Failed to construct 'Notification': Actions are only supported for persistent notifications shown using ServiceWorkerRegistration.showNotification().");
        const silent = o.silent === undefined || o.silent === null ? null : !!o.silent;
        const vibrate = o.vibrate === undefined ? [] : (isObject(o.vibrate) ? Array.from(o.vibrate, (v) => Number(v) >>> 0) : [Number(o.vibrate) >>> 0]);
        if (silent === true && vibrate.length) throw new TypeError("Failed to construct 'Notification': Silent notifications must not specify vibration patterns.");
        const str = (k) => (o[k] === undefined ? '' : String(o[k]));
        NS.set(this, {
          title: String(title), dir, lang: str('lang'), body: str('body'), tag: str('tag'), image: str('image'),
          icon: str('icon'), badge: str('badge'), vibrate: Object.freeze(vibrate),
          timestamp: o.timestamp === undefined ? Date.now() : Number(o.timestamp),
          renotify: !!o.renotify, silent: silent === null ? false : silent, requireInteraction: !!o.requireInteraction,
          data: o.data === undefined ? null : structuredClone(o.data), actions: Object.freeze([]),
        });
        // Permission is never granted: the notification can't be shown.
        setTimeout_(() => this.dispatchEvent(new Event('error')), 0);
      }
      close() { NS.get(this) || illegal(); }
      static get permission() { return 'default'; }
      static get maxActions() { return 2; }
      static requestPermission(cb) {
        if (typeof cb === 'function') setTimeout_(() => cb('default'), 0);
        return Promise.resolve('default');
      }
    }
    for (const k of ['title', 'dir', 'lang', 'body', 'tag', 'image', 'icon', 'badge', 'vibrate', 'timestamp',
      'renotify', 'silent', 'requireInteraction', 'data', 'actions']) {
      Object.defineProperty(Notification.prototype, k, {
        get() { const r = NS.get(this); if (!r) throw new TypeError('Illegal invocation'); return r[k]; },
        enumerable: true, configurable: true,
      });
    }
    if (N.defineEventHandler) for (const e of ['click', 'show', 'error', 'close']) N.defineEventHandler(Notification.prototype, e);
    tag(Notification, 'Notification');
    defineGlobal('Notification', Notification);
  }

  if (typeof G.Navigator !== 'function' || !G.navigator) return;
  const NP = G.Navigator.prototype;
  const isNavigator = (o) => (typeof N.implementsInterface === 'function' ? N.implementsInterface(o, 'Navigator') : o === G.navigator);
  const accessor = (name, get) => Object.defineProperty(NP, name, {
    get: native(function () {
      if (!isNavigator(this)) throw new TypeError('Illegal invocation');
      return get.call(this);
    }),
    set: undefined, enumerable: true, configurable: true,
  });
  const ua = String(G.navigator.userAgent || '');
  const chrome = /Chrome\/(\d+)/.exec(ua);

  // ---------------------------------------------------------------- basic attributes
  // For real browser user agents (Mozilla/...), vendor and hardwareConcurrency
  // come from the device profile (browser/automation_profile.go).
  if (!ua.startsWith('Mozilla/')) {
    accessor('hardwareConcurrency', function () { return 4; });
    accessor('vendor', function () { return chrome ? 'Google Inc.' : ''; });
  }
  if (!ua.startsWith('Mozilla/')) {
    const platformName = /Mac/.test(G.navigator.platform) ? 'Macintosh' : /Win/.test(G.navigator.platform) ? 'Windows' : 'X11';
    accessor('appVersion', function () { return `5.0 (${platformName})`; });
  }
  accessor('globalPrivacyControl', function () { return false; });

  // ---------------------------------------------------------------- plugins and MIME types
  // HTML's "PDF viewer plugins": a browser with a built-in PDF viewer lists
  // these five plugins, each with the two PDF MIME types, and reports
  // pdfViewerEnabled; phones have no PDF viewer and empty lists.
  {
    const mobile = /Android|iPhone|iPad|Mobile/.test(ua);
    const PS = new WeakMap(); // Plugin -> {name, mimes}
    const MS = new WeakMap(); // MimeType -> {type, plugin}
    const readonly = (o, k, v, enumerable) => Object.defineProperty(o, k, { value: v, writable: false, enumerable, configurable: true });
    const state = (map, o) => { const r = map.get(o); if (!r) throw new TypeError('Illegal invocation'); return r; };
    class Plugin {
      constructor(k) { if (k !== KEY) illegal(); }
      get name() { return state(PS, this).name; }
      get filename() { state(PS, this); return 'internal-pdf-viewer'; }
      get description() { state(PS, this); return 'Portable Document Format'; }
      get length() { return state(PS, this).mimes.length; }
      item(i) { return state(PS, this).mimes[i >>> 0] || null; }
      namedItem(n) { return state(PS, this).mimes.find((m) => MS.get(m).type === String(n)) || null; }
      *[Symbol.iterator]() { yield* state(PS, this).mimes; }
    }
    class MimeType {
      constructor(k) { if (k !== KEY) illegal(); }
      get type() { return state(MS, this).type; }
      get suffixes() { state(MS, this); return 'pdf'; }
      get description() { state(MS, this); return 'Portable Document Format'; }
      get enabledPlugin() { return state(MS, this).plugin; }
    }
    const LS = new WeakMap(); // PluginArray / MimeTypeArray -> items
    class PluginArray {
      constructor(k) { if (k !== KEY) illegal(); }
      get length() { return state(LS, this).length; }
      item(i) { return state(LS, this)[i >>> 0] || null; }
      namedItem(n) { return state(LS, this).find((p) => PS.get(p).name === String(n)) || null; }
      refresh() {}
      *[Symbol.iterator]() { yield* state(LS, this); }
    }
    class MimeTypeArray {
      constructor(k) { if (k !== KEY) illegal(); }
      get length() { return state(LS, this).length; }
      item(i) { return state(LS, this)[i >>> 0] || null; }
      namedItem(n) { return state(LS, this).find((m) => MS.get(m).type === String(n)) || null; }
      *[Symbol.iterator]() { yield* state(LS, this); }
    }
    for (const [cls, name] of [[Plugin, 'Plugin'], [MimeType, 'MimeType'], [PluginArray, 'PluginArray'], [MimeTypeArray, 'MimeTypeArray']]) {
      tag(cls, name);
      defineGlobal(name, cls);
    }
    const plugins = new PluginArray(KEY), mimeTypes = new MimeTypeArray(KEY);
    const pluginList = [], mimeList = [];
    if (!mobile) {
      for (const type of ['application/pdf', 'text/pdf']) {
        const m = new MimeType(KEY);
        MS.set(m, { type, plugin: null });
        mimeList.push(m);
      }
      for (const name of ['PDF Viewer', 'Chrome PDF Viewer', 'Chromium PDF Viewer', 'Microsoft Edge PDF Viewer', 'WebKit built-in PDF']) {
        const p = new Plugin(KEY);
        PS.set(p, { name, mimes: mimeList });
        mimeList.forEach((m, i) => readonly(p, i, m, true));
        mimeList.forEach((m) => readonly(p, MS.get(m).type, m, false));
        pluginList.push(p);
      }
      // every MIME type is handled by the first plugin
      for (const m of mimeList) MS.get(m).plugin = pluginList[0];
    }
    LS.set(plugins, pluginList);
    LS.set(mimeTypes, mimeList);
    pluginList.forEach((p, i) => readonly(plugins, i, p, true));
    pluginList.forEach((p) => readonly(plugins, PS.get(p).name, p, false));
    mimeList.forEach((m, i) => readonly(mimeTypes, i, m, true));
    mimeList.forEach((m) => readonly(mimeTypes, MS.get(m).type, m, false));
    accessor('plugins', function () { return plugins; });
    accessor('mimeTypes', function () { return mimeTypes; });
    accessor('pdfViewerEnabled', function () { return pluginList.length > 0; });
  }

  // ---------------------------------------------------------------- window.chrome
  // Chrome gives every page a chrome object with the legacy app, csi and
  // loadTimes members (the extension APIs appear only for extensions).
  if (chrome && typeof G.document === 'object' && !('chrome' in G)) {
    const mobile = /Android|Mobile/.test(ua);
    const timing = () => (G.performance && G.performance.timing) || {};
    const secs = (ms) => (ms ? ms / 1000 : 0);
    const obj = {};
    if (!mobile) {
      obj.app = {
        isInstalled: false,
        InstallState: { DISABLED: 'disabled', INSTALLED: 'installed', NOT_INSTALLED: 'not_installed' },
        RunningState: { CANNOT_RUN: 'cannot_run', READY_TO_RUN: 'ready_to_run', RUNNING: 'running' },
        getDetails: function () { return null; },
        getIsInstalled: function () { return false; },
        installState: function (cb) { if (typeof cb === 'function') setTimeout_(() => cb('not_installed'), 0); },
        runningState: function () { return 'cannot_run'; },
      };
    }
    obj.csi = function () {
      const t = timing();
      return { startE: t.navigationStart || 0, onloadT: t.loadEventEnd || 0, pageT: G.performance ? G.performance.now() : 0, tran: 15 };
    };
    obj.loadTimes = function () {
      const t = timing();
      const proto = (G.performance && G.performance.getEntriesByType && (G.performance.getEntriesByType('navigation')[0] || {}).nextHopProtocol) || 'http/1.1';
      return {
        requestTime: secs(t.requestStart || t.navigationStart), startLoadTime: secs(t.navigationStart),
        commitLoadTime: secs(t.responseStart), finishDocumentLoadTime: secs(t.domContentLoadedEventEnd),
        finishLoadTime: secs(t.loadEventEnd), firstPaintTime: secs(t.domContentLoadedEventEnd), firstPaintAfterLoadTime: 0,
        navigationType: 'Other', wasFetchedViaSpdy: proto === 'h2', wasNpnNegotiated: proto === 'h2',
        npnNegotiatedProtocol: proto === 'h2' ? 'h2' : 'unknown', wasAlternateProtocolAvailable: false, connectionInfo: proto,
      };
    };
    Object.defineProperty(G, 'chrome', { value: obj, writable: true, enumerable: true, configurable: true });
  }
  if ('getBattery' in NP) delete NP.getBattery;

  // ---------------------------------------------------------------- Chrome's window extras
  // Members of Chrome's Window and Navigator that pages, and scripts that
  // fingerprint the browser, look for. Attributes are enumerable getters
  // as in WebIDL; window members become enumerable own properties of the
  // global (window_surface.go).
  if (typeof G.document === 'object') {
    const attrs = (proto, getters) => {
      for (const k of Object.keys(getters)) {
        Object.defineProperty(proto, k, { get: getters[k], configurable: true, enumerable: true });
      }
    };
    const ops = (proto, fns) => {
      for (const k of Object.keys(fns)) {
        Object.defineProperty(proto, k, { value: fns[k], writable: true, configurable: true, enumerable: true });
      }
    };
    const iface = (C, name, expose = true) => { tag(C, name); if (expose) defineGlobal(name, C); return C; };
    // [Replaceable] readonly attributes of the window.
    const replaceable = (name, get) => Object.defineProperty(G, name, {
      get, configurable: true, enumerable: true,
      set(v) { Object.defineProperty(G, name, { value: v, writable: true, configurable: true, enumerable: true }); },
    });
    const later = (fn) => setTimeout_(fn, 0);
    const handlers = (proto, names) => { if (N.defineHandlerProps) N.defineHandlerProps(proto, names); };

    class BarProp { constructor() { illegal(); } }
    attrs(BarProp.prototype, { visible() { return true; } });
    iface(BarProp, 'BarProp');
    for (const name of ['locationbar', 'menubar', 'personalbar', 'scrollbars', 'statusbar', 'toolbar']) {
      const bar = Object.create(BarProp.prototype);
      replaceable(name, () => bar);
    }

    class External { constructor() { illegal(); } }
    ops(External.prototype, { AddSearchProvider() {}, IsSearchProviderInstalled() {} });
    iface(External, 'External');
    const external = Object.create(External.prototype);
    replaceable('external', () => external);

    class StyleMedia { constructor() { illegal(); } }
    attrs(StyleMedia.prototype, { type() { return 'screen'; } });
    ops(StyleMedia.prototype, { matchMedium(q = '') { return G.matchMedia(String(q)).matches; } });
    iface(StyleMedia, 'StyleMedia', false);
    const styleMedia = Object.create(StyleMedia.prototype);
    Object.defineProperty(G, 'styleMedia', { get: () => styleMedia, configurable: true, enumerable: true });

    Object.defineProperty(G, 'originAgentCluster', { get: () => false, configurable: true, enumerable: true });
    Object.defineProperty(G, 'credentialless', { get: () => false, configurable: true, enumerable: true });
    ops(G, {
      webkitRequestAnimationFrame: function webkitRequestAnimationFrame(cb) { return G.requestAnimationFrame(cb); },
      webkitCancelAnimationFrame: function webkitCancelAnimationFrame(id) { return G.cancelAnimationFrame(id); },
      // find(string, caseSensitive, backwards, wrapAround, wholeWord, searchInFrames, showDialog)
      find: function find(str = '', caseSensitive = false) {
        str = String(str);
        const body = G.document.body;
        if (!str || !body) return false;
        const has = (t) => caseSensitive ? t.includes(str) : t.toLowerCase().includes(str.toLowerCase());
        if (has(body.innerText || '')) return true;
        // find-in-page also finds the contents content-visibility: auto
        // skips (innerText leaves them out)
        for (const el of body.querySelectorAll('*')) {
          if (G.getComputedStyle(el).contentVisibility === 'auto' && has(el.textContent || '')) return true;
        }
        return false;
      },
    });
    for (const k of ['webkitRequestAnimationFrame', 'webkitCancelAnimationFrame', 'find']) Object.defineProperty(G[k], 'length', { value: k === 'find' ? 0 : 1 });

    // Speech synthesis, without voices: utterances fail as on a system
    // with no speech engine.
    class SpeechSynthesisVoice { constructor() { illegal(); } }
    iface(SpeechSynthesisVoice, 'SpeechSynthesisVoice');
    const UT = new WeakMap();
    class SpeechSynthesisUtterance extends EventTarget {
      constructor(text = '') {
        super();
        UT.set(this, { text: String(text), lang: '', voice: null, volume: 1, rate: 1, pitch: 1 });
      }
    }
    for (const k of ['text', 'lang', 'voice', 'volume', 'rate', 'pitch']) {
      Object.defineProperty(SpeechSynthesisUtterance.prototype, k, {
        get() { const u = UT.get(this); if (!u) throw new TypeError('Illegal invocation'); return u[k]; },
        set(v) { const u = UT.get(this); if (!u) throw new TypeError('Illegal invocation'); u[k] = (k === 'text' || k === 'lang') ? String(v) : (k === 'voice' ? v : +v); },
        configurable: true, enumerable: true,
      });
    }
    handlers(SpeechSynthesisUtterance.prototype, ['start', 'end', 'error', 'pause', 'resume', 'mark', 'boundary']);
    iface(SpeechSynthesisUtterance, 'SpeechSynthesisUtterance');
    class SpeechSynthesisEvent extends Event {
      constructor(type, init) {
        if (arguments.length < 2) throw new TypeError("Failed to construct 'SpeechSynthesisEvent': 2 arguments required, but only " + arguments.length + ' present.');
        super(type, init);
        const d = { utterance: init.utterance, charIndex: init.charIndex >>> 0, charLength: init.charLength >>> 0, elapsedTime: +init.elapsedTime || 0, name: String(init.name || '') };
        UT.set(this, d);
      }
    }
    attrs(SpeechSynthesisEvent.prototype, Object.fromEntries(['utterance', 'charIndex', 'charLength', 'elapsedTime', 'name'].map((k) => [k, function () { return UT.get(this)[k]; }])));
    iface(SpeechSynthesisEvent, 'SpeechSynthesisEvent');
    class SpeechSynthesisErrorEvent extends SpeechSynthesisEvent {
      constructor(type, init) { super(type, init); UT.get(this).error = String(init.error); }
    }
    attrs(SpeechSynthesisErrorEvent.prototype, { error() { return UT.get(this).error; } });
    iface(SpeechSynthesisErrorEvent, 'SpeechSynthesisErrorEvent');
    class SpeechSynthesis extends EventTarget { constructor() { illegal(); super(); } }
    attrs(SpeechSynthesis.prototype, { pending() { return false; }, speaking() { return false; }, paused() { return false; } });
    ops(SpeechSynthesis.prototype, {
      speak(u) {
        if (!(u instanceof SpeechSynthesisUtterance)) throw new TypeError("Failed to execute 'speak' on 'SpeechSynthesis': parameter 1 is not of type 'SpeechSynthesisUtterance'.");
        later(() => u.dispatchEvent(new SpeechSynthesisErrorEvent('error', { utterance: u, error: 'synthesis-unavailable' })));
      },
      cancel() {}, pause() {}, resume() {},
      getVoices() { return []; },
    });
    handlers(SpeechSynthesis.prototype, ['voiceschanged']);
    iface(SpeechSynthesis, 'SpeechSynthesis');
    const synth = Reflect.construct(EventTarget, [], SpeechSynthesis);
    Object.defineProperty(G, 'speechSynthesis', { get: () => synth, configurable: true, enumerable: true });

    if (chrome) {
      // Battery Status (secure contexts): a desktop on mains power.
      if (G.isSecureContext) {
        class BatteryManager extends EventTarget { constructor() { illegal(); super(); } }
        attrs(BatteryManager.prototype, {
          charging() { return true; }, chargingTime() { return 0; },
          dischargingTime() { return Infinity; }, level() { return 1; },
        });
        handlers(BatteryManager.prototype, ['chargingchange', 'chargingtimechange', 'dischargingtimechange', 'levelchange']);
        iface(BatteryManager, 'BatteryManager');
        let battery = null;
        ops(NP, { getBattery() { return battery || (battery = Promise.resolve(Reflect.construct(EventTarget, [], BatteryManager))); } });
      }
      // Desktop window APIs that need the user: pickers end as if
      // dismissed, permissions as if refused.
      if (G.isSecureContext && !/Android|Mobile/.test(ua)) {
        const reject = (name, type, msg) => function () {
          return Promise.reject(new DOMException("Failed to execute '" + name + "' on 'Window': " + msg, type));
        };
        ops(G, {
          showOpenFilePicker: reject('showOpenFilePicker', 'AbortError', 'The user aborted a request.'),
          showSaveFilePicker: reject('showSaveFilePicker', 'AbortError', 'The user aborted a request.'),
          showDirectoryPicker: reject('showDirectoryPicker', 'AbortError', 'The user aborted a request.'),
          queryLocalFonts: reject('queryLocalFonts', 'NotAllowedError', 'Permission not granted.'),
          getScreenDetails: reject('getScreenDetails', 'NotAllowedError', 'Permission denied.'),
        });
        for (const k of ['showOpenFilePicker', 'showSaveFilePicker', 'showDirectoryPicker', 'queryLocalFonts', 'getScreenDetails']) {
          Object.defineProperty(G[k], 'name', { value: k });
          Object.defineProperty(G[k], 'length', { value: 0 });
        }
      }
      // The deprecated quota API (navigator.webkitTemporaryStorage).
      class DeprecatedStorageQuota { constructor() { illegal(); } }
      const QUOTA = 1024 * 1024 * 1024;
      ops(DeprecatedStorageQuota.prototype, {
        queryUsageAndQuota(ok, err = undefined) { if (typeof ok === 'function') later(() => ok(0, QUOTA)); },
        requestQuota(size, ok = undefined, err = undefined) { if (typeof ok === 'function') later(() => ok(Math.min(+size || 0, QUOTA))); },
      });
      iface(DeprecatedStorageQuota, 'DeprecatedStorageQuota', false);
      for (const name of ['webkitTemporaryStorage', 'webkitPersistentStorage']) {
        const q = Object.create(DeprecatedStorageQuota.prototype);
        Object.defineProperty(NP, name, { get() { return q; }, configurable: true, enumerable: true });
      }
    }
  }

  // ---------------------------------------------------------------- sendBeacon
  {
    const LIMIT = 64 * 1024; // keepalive body quota per document
    let inflight = 0;
    const fail = (msg) => new TypeError("Failed to execute 'sendBeacon' on 'Navigator': " + msg);
    const SAFE_TYPES = ['application/x-www-form-urlencoded', 'multipart/form-data', 'text/plain'];
    // CORS check of a preflight for a credentialed POST with a Content-Type.
    const preflightOK = (r, origin) => {
      if (!r || !(r.status >= 200 && r.status < 300)) return false;
      const h = (name) => { const e = (r.headers || []).find((p) => p[0] === name); return e ? e[1].trim() : null; };
      if (h('access-control-allow-origin') !== origin || h('access-control-allow-credentials') !== 'true') return false;
      const allowed = (h('access-control-allow-headers') || '').split(',').map((x) => x.trim().toLowerCase());
      return allowed.includes('content-type');
    };
    const sendBeacon = function sendBeacon(url, data) {
      if (arguments.length < 1) throw fail('1 argument required, but only 0 present.');
      let u;
      try { u = new URL(String(url), document.baseURI); } catch (e) { throw fail(`The URL '${url}' is invalid.`); }
      if (u.protocol !== 'http:' && u.protocol !== 'https:') throw fail('Beacons are only supported over HTTP(S).');
      let bytes = new Uint8Array(0), type = null;
      if (data !== undefined && data !== null) {
        if (typeof ReadableStream === 'function' && data instanceof ReadableStream) throw fail('A ReadableStream cannot be sent as a beacon.');
        const r = N.extractBody ? N.extractBody(data) : { bytes: new TextEncoder().encode(String(data)), type: 'text/plain;charset=UTF-8' };
        if (r.stream) throw fail('A ReadableStream cannot be sent as a beacon.');
        bytes = r.bytes || bytes;
        type = r.type;
      }
      const n = bytes.byteLength;
      if (inflight + n > LIMIT) return false;
      if (typeof N.fetch !== 'function') return true;
      inflight += n;
      const done = () => { inflight -= n; };
      // A Content-Type that isn't CORS-safelisted makes the beacon a "cors"
      // request: cross-origin, it is only sent after a successful preflight.
      const essence = type ? type.split(';')[0].trim().toLowerCase() : '';
      const safelisted = !type || SAFE_TYPES.includes(essence);
      const origin = G.location ? G.location.origin : 'null';
      const headers = type ? [['content-type', type]] : [];
      const post = () => N.fetch('POST', u.href, safelisted ? headers : headers.concat([['origin', origin]]), bytes, 'follow', 'Ping', 'include');
      try {
        let p;
        if (!safelisted && u.origin !== origin) {
          const pre = [['origin', origin], ['access-control-request-method', 'POST'], ['access-control-request-headers', 'content-type']];
          p = Promise.resolve(N.fetch('OPTIONS', u.href, pre, null, 'manual', 'Ping', 'omit')).then((r) => (preflightOK(r, origin) ? post() : undefined));
        } else {
          p = Promise.resolve(post());
        }
        p.then(done, done);
      } catch (e) { done(); }
      return true;
    };
    define(NP, 'sendBeacon', native(sendBeacon));
  }

  // ---------------------------------------------------------------- Permissions
  // Chrome's answers for a page with nothing granted: each permission's
  // default state, and the name its PermissionStatus reports (Chrome's
  // internal one); names Chrome knows but has turned off throw.
  {
    const TABLE = {
      accelerometer: ['sensors', 'granted'], 'background-fetch': ['background_fetch', 'granted'], 'background-sync': ['background_sync', 'granted'],
      camera: ['video_capture', 'prompt'], 'captured-surface-control': ['captured-surface-control', 'prompt'], 'clipboard-read': ['clipboard_read', 'prompt'],
      'clipboard-write': ['clipboard_write', 'granted'], 'display-capture': ['display_capture', 'prompt'], fullscreen: ['fullscreen', 'denied'],
      geolocation: ['geolocation', 'prompt'], gyroscope: ['sensors', 'granted'], 'idle-detection': ['idle_detection', 'prompt'],
      'keyboard-lock': ['keyboard-lock', 'granted'], 'local-fonts': ['local_fonts', 'prompt'], magnetometer: ['sensors', 'granted'],
      microphone: ['audio_capture', 'prompt'], midi: ['midi', 'prompt'], notifications: ['notifications', 'prompt'],
      'payment-handler': ['payment_handler', 'granted'], 'periodic-background-sync': ['periodic_background_sync', 'denied'],
      'persistent-storage': ['durable_storage', 'prompt'], 'pointer-lock': ['pointer-lock', 'granted'], push: ['notifications', 'prompt'],
      'screen-wake-lock': ['screen_wake_lock', 'granted'], 'storage-access': ['storage-access', 'granted'],
      'web-app-installation': ['web-app-installation', 'prompt'], 'window-management': ['window-management', 'prompt'],
    };
    const DISABLED = {
      'ambient-light-sensor': 'GenericSensorExtraClasses flag is not enabled.', nfc: 'Web NFC is not enabled.',
      'speaker-selection': 'The Speaker Selection API is not enabled.', 'system-wake-lock': 'System Wake Lock is not enabled.',
    };
    const PS = new WeakMap();
    class PermissionStatus extends EventTarget {
      constructor(k) { if (k !== KEY) illegal(); super(); }
      get name() { return (PS.get(this) || illegal()).name; }
      get state() { return (PS.get(this) || illegal()).state(); }
    }
    if (N.defineEventHandler) N.defineEventHandler(PermissionStatus.prototype, 'change');
    tag(PermissionStatus, 'PermissionStatus');
    // N.permissionState(name) may be provided by other parts of the platform
    // (e.g. a CDP grant); without one, a permission has Chrome's default.
    const stateOf = (name) => {
      const s = typeof N.permissionState === 'function' ? N.permissionState(name) : undefined;
      return s === 'granted' || s === 'denied' ? s : TABLE[name] ? TABLE[name][1] : 'prompt';
    };
    N.stateOfPermission = stateOf;
    class Permissions {
      constructor(k) { if (k !== KEY) illegal(); }
      query(descriptor) {
        try {
          const fail = (m) => `Failed to execute 'query' on 'Permissions': ${m}`;
          if (!arguments.length) throw new TypeError(fail('1 argument required, but only 0 present.'));
          if (!isObject(descriptor)) throw new TypeError(fail("parameter 1 is not of type 'object'."));
          if (descriptor.name === undefined) throw new TypeError(fail("Failed to read the 'name' property from 'PermissionDescriptor': Required member is undefined."));
          const name = String(descriptor.name);
          if (DISABLED[name]) throw new TypeError(fail(DISABLED[name]));
          if (!TABLE[name]) throw new TypeError(fail(`Failed to read the 'name' property from 'PermissionDescriptor': The provided value '${name}' is not a valid enum value of type PermissionName.`));
          if (name === 'push' && !descriptor.userVisibleOnly) throw new DOMException(fail("Push Permission without userVisibleOnly:true isn't supported yet."), 'NotSupportedError');
          if (name === 'fullscreen' && !descriptor.allowWithoutGesture) throw new TypeError(fail('Fullscreen Permission only supports allowWithoutGesture:true.'));
          const status = new PermissionStatus(KEY);
          PS.set(status, { name: TABLE[name][0], state: () => stateOf(name) });
          return Promise.resolve(status);
        } catch (e) { return Promise.reject(e); }
      }
    }
    tag(Permissions, 'Permissions');
    defineGlobal('Permissions', Permissions);
    defineGlobal('PermissionStatus', PermissionStatus);
    const permissions = new Permissions(KEY);
    accessor('permissions', function () { return permissions; });
  }

  // ---------------------------------------------------------------- StorageManager
  {
    class StorageManager {
      constructor(k) { if (k !== KEY) illegal(); }
      estimate() { return Promise.resolve({ quota: 1024 * 1024 * 1024, usage: 0, usageDetails: {} }); }
      persist() { return Promise.resolve(false); }
      persisted() { return Promise.resolve(false); }
      getDirectory() { return Promise.reject(new DOMException('The operation is not supported.', 'SecurityError')); }
    }
    tag(StorageManager, 'StorageManager');
    defineGlobal('StorageManager', StorageManager);
    const storage = new StorageManager(KEY);
    accessor('storage', function () { return storage; });
  }

  // ---------------------------------------------------------------- User-Agent Client Hints
  // Real browser user agents (Mozilla/...) get navigator.userAgentData from the
  // Go device profile (browser/automation_profile.go): Chromium only, secure
  // contexts only, brands matching the Sec-CH-UA header.
  if (!ua.startsWith('Mozilla/')) {
    const plat = String(G.navigator.platform || '');
    const platform = /Mac/.test(plat) ? 'macOS' : /Win/.test(plat) ? 'Windows' : /Linux/.test(plat) ? 'Linux' : /FreeBSD/.test(plat) ? 'FreeBSD' : 'Unknown';
    const lp = /^Lightpanda\/([\w.]+)/.exec(ua);
    let brands, fullVersions;
    if (chrome) {
      const v = chrome[1];
      const full = (/Chrome\/([\d.]+)/.exec(ua) || [])[1] || v + '.0.0.0';
      brands = [{ brand: 'Chromium', version: v }, { brand: 'Not_A Brand', version: '24' }, { brand: 'Google Chrome', version: v }];
      fullVersions = [{ brand: 'Chromium', version: full }, { brand: 'Not_A Brand', version: '24.0.0.0' }, { brand: 'Google Chrome', version: full }];
    } else if (lp) {
      brands = [{ brand: 'Lightpanda', version: '1.1.0-scout' }];
      fullVersions = brands;
    } else {
      brands = [];
      fullVersions = [];
    }
    const copy = (list) => list.map((b) => ({ brand: b.brand, version: b.version }));
    const UD = new WeakMap();
    class NavigatorUAData {
      constructor(k) { if (k !== KEY) illegal(); UD.set(this, Object.freeze(copy(brands))); }
      get brands() { return UD.get(this) || illegal(); }
      get mobile() { UD.get(this) || illegal(); return false; }
      get platform() { UD.get(this) || illegal(); return platform; }
      getHighEntropyValues(hints) {
        try {
          UD.get(this) || illegal();
          const list = Array.from(hints, String);
          const out = { brands: copy(brands), mobile: false, platform };
          const values = {
            architecture: /arm|aarch64/i.test(plat) ? 'arm' : 'x86', bitness: '64', formFactors: ['Desktop'],
            fullVersionList: copy(fullVersions), model: '', platformVersion: platform === 'macOS' ? '14.0.0' : platform === 'Windows' ? '15.0.0' : '6.0.0',
            uaFullVersion: fullVersions.length ? fullVersions[fullVersions.length - 1].version : '', wow64: false,
          };
          for (const h of list) if (h in values) out[h] = values[h];
          return Promise.resolve(out);
        } catch (e) { return Promise.reject(e); }
      }
      toJSON() { return { brands: copy(brands), mobile: false, platform }; }
    }
    tag(NavigatorUAData, 'NavigatorUAData');
    defineGlobal('NavigatorUAData', NavigatorUAData);
    const uaData = new NavigatorUAData(KEY);
    accessor('userAgentData', function () { return uaData; });
  }

  // ---------------------------------------------------------------- Geolocation
  {
    const GE = new WeakMap();
    const ge = (o) => GE.get(o) || (() => { throw new TypeError('Illegal invocation'); })();
    class GeolocationPositionError {
      constructor(k, code, message) { if (k !== KEY) illegal(); GE.set(this, { code, message }); }
      get code() { return ge(this).code; }
      get message() { return ge(this).message; }
    }
    for (const [k, v] of [['PERMISSION_DENIED', 1], ['POSITION_UNAVAILABLE', 2], ['TIMEOUT', 3]]) {
      Object.defineProperty(GeolocationPositionError, k, { value: v, enumerable: true });
      Object.defineProperty(GeolocationPositionError.prototype, k, { value: v, enumerable: true });
    }
    tag(GeolocationPositionError, 'GeolocationPositionError');
    class GeolocationCoordinates { constructor() { illegal(); } }
    class GeolocationPosition { constructor() { illegal(); } }
    tag(GeolocationCoordinates, 'GeolocationCoordinates');
    tag(GeolocationPosition, 'GeolocationPosition');
    const watches = new Map();
    let watchSeq = 0;
    // Without a grant (which only an automation client can give) every
    // request fails with PERMISSION_DENIED, from a task.
    const deny = (id, error) => {
      setTimeout_(() => {
        if (id !== 0 && !watches.has(id)) return;
        watches.delete(id);
        if (typeof error === 'function') error(new GeolocationPositionError(KEY, 1, 'User denied Geolocation'));
      }, 0);
    };
    const check = (fn, what) => {
      if (typeof fn !== 'function') throw new TypeError(`Failed to execute '${what}' on 'Geolocation': parameter 1 is not of type 'Function'.`);
    };
    class Geolocation {
      constructor(k) { if (k !== KEY) illegal(); }
      getCurrentPosition(success, error = null, options = undefined) {
        check(success, 'getCurrentPosition');
        deny(0, error);
      }
      watchPosition(success, error = null, options = undefined) {
        check(success, 'watchPosition');
        const id = ++watchSeq;
        watches.set(id, true);
        deny(id, error);
        return id;
      }
      clearWatch(id) { watches.delete(Number(id) | 0); }
    }
    tag(Geolocation, 'Geolocation');
    for (const [n, c] of Object.entries({ Geolocation, GeolocationPositionError, GeolocationCoordinates, GeolocationPosition })) defineGlobal(n, c);
    const geolocation = new Geolocation(KEY);
    accessor('geolocation', function () { return geolocation; });
  }

  // WebIDL members as Chrome defines them: attributes are enumerable
  // accessors, operations enumerable data properties, in the given order.
  const attributes = (proto, members) => {
    for (const [k, d] of Object.entries(Object.getOwnPropertyDescriptors(members))) {
      Object.defineProperty(proto, k, d.get ? { get: native(d.get), set: d.set && native(d.set), enumerable: true, configurable: true } : { value: native(d.value), writable: true, enumerable: true, configurable: true });
    }
  };
  const illegalInvocation = () => { throw new TypeError('Illegal invocation'); };

  // ---------------------------------------------------------------- NetworkInformation
  // navigator.connection of desktop Chrome on a fast network: no `type`
  // (Android and ChromeOS only), Chrome's rounded estimates.
  {
    const own = new WeakSet();
    const check = (o) => own.has(o) || illegalInvocation();
    class NetworkInformation extends EventTarget {
      constructor(k) { if (k !== KEY) illegal(); super(); own.add(this); }
    }
    if (N.defineEventHandler) N.defineEventHandler(NetworkInformation.prototype, 'change');
    attributes(NetworkInformation.prototype, {
      get effectiveType() { check(this); return '4g'; },
      get rtt() { check(this); return 50; },
      get downlink() { check(this); return 10; },
      get saveData() { check(this); return false; },
    });
    tag(NetworkInformation, 'NetworkInformation');
    defineGlobal('NetworkInformation', NetworkInformation);
    const connection = new NetworkInformation(KEY);
    accessor('connection', function () { return connection; });
  }

  // ---------------------------------------------------------------- UserActivation
  // Sticky and transient activation from trusted input (activation.go).
  {
    const own = new WeakSet();
    const check = (o) => own.has(o) || illegalInvocation();
    const state = () => (typeof N.userActivation === 'function' ? N.userActivation() : 0);
    class UserActivation {
      constructor(k) { if (k !== KEY) illegal(); own.add(this); }
    }
    attributes(UserActivation.prototype, {
      get hasBeenActive() { check(this); return (state() & 1) !== 0; },
      get isActive() { check(this); return (state() & 2) !== 0; },
    });
    tag(UserActivation, 'UserActivation');
    defineGlobal('UserActivation', UserActivation);
    const userActivation = new UserActivation(KEY);
    accessor('userActivation', function () { return userActivation; });
  }

  // ---------------------------------------------------------------- MediaDevices
  // The devices of a machine with no camera, microphone or speakers
  // attached, as Chrome lists them on one: none. Capture finds no device,
  // so the camera and microphone permissions stay "prompt". MediaDevices,
  // MediaDeviceInfo and navigator.mediaDevices are secure-context only;
  // InputDeviceInfo is exposed everywhere, as in Chrome.
  {
    const secure = !!G.isSecureContext;
    const own = new WeakSet();
    const check = (o) => own.has(o) || illegalInvocation();
    const info = new WeakMap();
    const fields = (o) => info.get(o) || illegalInvocation();
    class MediaDeviceInfo {
      constructor(k, kind) { if (k !== KEY) illegal(); info.set(this, { kind }); }
    }
    attributes(MediaDeviceInfo.prototype, {
      get deviceId() { fields(this); return ''; },
      get kind() { return fields(this).kind; },
      get label() { fields(this); return ''; },
      get groupId() { fields(this); return ''; },
      toJSON() { const f = fields(this); return { deviceId: '', kind: f.kind, label: '', groupId: '' }; },
    });
    tag(MediaDeviceInfo, 'MediaDeviceInfo');
    class InputDeviceInfo extends MediaDeviceInfo {
      constructor(k, kind) { if (k !== KEY) illegal(); super(k, kind); }
    }
    attributes(InputDeviceInfo.prototype, {
      getCapabilities() { fields(this); return {}; },
    });
    tag(InputDeviceInfo, 'InputDeviceInfo');
    const notAllowed = (msg) => Promise.reject(new DOMException(msg, 'NotAllowedError'));
    const constraints = ['aspectRatio', 'autoGainControl', 'brightness', 'channelCount', 'colorTemperature', 'contrast', 'deviceId',
      'displaySurface', 'echoCancellation', 'exposureCompensation', 'exposureMode', 'exposureTime', 'facingMode', 'focusDistance',
      'focusMode', 'frameRate', 'groupId', 'height', 'iso', 'latency', 'noiseSuppression', 'pan', 'pointsOfInterest', 'resizeMode',
      'restrictOwnAudio', 'sampleRate', 'sampleSize', 'saturation', 'sharpness', 'suppressLocalAudioPlayback', 'tilt', 'torch',
      'voiceIsolation', 'whiteBalanceMode', 'width', 'zoom'];
    class MediaDevices extends EventTarget {
      constructor(k) { if (k !== KEY) illegal(); super(); own.add(this); }
    }
    if (N.defineEventHandler) N.defineEventHandler(MediaDevices.prototype, 'devicechange');
    attributes(MediaDevices.prototype, {
      enumerateDevices() {
        if (!own.has(this)) return Promise.reject(new TypeError('Illegal invocation'));
        return Promise.resolve([]);
      },
      getSupportedConstraints() {
        check(this);
        const o = {};
        for (const c of constraints) o[c] = true;
        return o;
      },
      getUserMedia() {
        if (!own.has(this)) return Promise.reject(new TypeError('Illegal invocation'));
        const c = arguments[0];
        if (c === undefined || c === null || typeof c !== 'object' || (!c.audio && !c.video)) {
          return Promise.reject(new TypeError("Failed to execute 'getUserMedia' on 'MediaDevices': At least one of audio and video must be requested"));
        }
        return Promise.reject(new DOMException('Requested device not found', 'NotFoundError'));
      },
      getDisplayMedia() {
        if (!own.has(this)) return Promise.reject(new TypeError('Illegal invocation'));
        return notAllowed('Permission denied');
      },
      setCaptureHandleConfig() { check(this); },
    });
    tag(MediaDevices, 'MediaDevices');
    defineGlobal('InputDeviceInfo', InputDeviceInfo);
    if (secure) {
      defineGlobal('MediaDevices', MediaDevices);
      defineGlobal('MediaDeviceInfo', MediaDeviceInfo);
      const mediaDevices = new MediaDevices(KEY);
      accessor('mediaDevices', function () { return mediaDevices; });
    }
  }

  // ---------------------------------------------------------------- Chrome's other navigator members
  // The devices, sessions and system integrations of a desktop Chrome with
  // nothing attached and nothing granted: no GPU adapter, no HID, serial or
  // USB devices, no XR session, no key systems, no MIDI; [SecureContext]
  // ones only in secure contexts.
  {
    const secure = !!G.isSecureContext;
    const reject = (e) => Promise.reject(e);
    const typeError = (m) => new TypeError(m);
    const domError = (m, name) => new DOMException(m, name);
    const fail = (method, iface, m) => `Failed to execute '${method}' on '${iface}': ${m}`;
    const required = (n, args, method, iface) => {
      if (args.length < n) throw typeError(fail(method, iface, `${n} argument${n > 1 ? 's' : ''} required, but only ${args.length} present.`));
    };
    const enumValue = (v, values, method, iface, type) => {
      const s = String(v);
      if (!values.includes(s)) throw typeError(fail(method, iface, `The provided value '${s}' is not a valid enum value of type ${type}.`));
      return s;
    };
    // promise operations: their exceptions are rejections
    const async = (fn) => function () { try { return Promise.resolve(fn.apply(this, arguments)); } catch (e) { return reject(e); } };
    const sized = (fn, n) => Object.defineProperty(fn, 'length', { value: n });
    // iface makes an interface whose objects only the browser makes; members
    // get the receiver check; handlers adds onX attributes.
    const iface = (name, parent, members, handlers = []) => {
      const own = new WeakSet();
      const cls = parent
        ? { [name]: class extends parent { constructor(k) { if (k !== KEY) throw typeError(`Failed to construct '${name}': Illegal constructor`); super(); own.add(this); } } }[name]
        : { [name]: class { constructor(k) { if (k !== KEY) throw typeError(`Failed to construct '${name}': Illegal constructor`); own.add(this); } } }[name];
      const check = (o) => own.has(o) || illegalInvocation();
      const wrapped = {};
      for (const [k, d] of Object.entries(Object.getOwnPropertyDescriptors(members))) {
        if (d.get) {
          const g = d.get, s = d.set;
          Object.defineProperty(wrapped, k, {
            get: { get [k]() { check(this); return g.call(this); } }.__lookupGetter__(k),
            set: s && { set [k](v) { check(this); s.call(this, v); } }.__lookupSetter__(k),
            enumerable: true, configurable: true,
          });
        } else {
          const f = d.value, isAsync = f.async;
          const m = { [k]() { if (!own.has(this)) { if (isAsync) return reject(typeError('Illegal invocation')); illegalInvocation(); } return f.apply(this, arguments); } }[k];
          wrapped[k] = sized(m, f.len === undefined ? f.length : f.len);
        }
      }
      if (N.defineEventHandler) for (const h of handlers) N.defineEventHandler(cls.prototype, h);
      attributes(cls.prototype, wrapped);
      tag(cls, name);
      defineGlobal(name, cls);
      return cls;
    };
    // op marks a promise operation of length n
    const op = (n, fn) => Object.assign(async(fn), { async: true, len: n });
    const navMethod = (name, n, fn, promise) => {
      const m = { [name]() {
        if (!isNavigator(this)) { if (promise) return reject(typeError('Illegal invocation')); illegalInvocation(); }
        return fn.apply(this, arguments);
      } }[name];
      Object.defineProperty(NP, name, { value: native(sized(m, n)), writable: true, enumerable: true, configurable: true });
    };
    const navPromise = (name, n, fn) => navMethod(name, n, async(fn), true);
    const one = (cls, ...args) => { let o; return () => o || (o = new cls(KEY, ...args)); };
    const rect = () => new DOMRect(0, 0, 0, 0);

    accessor('cpuPerformance', function () { return 2; });
    const scheduling = one(iface('Scheduling', null, { isInputPending() { return false; } }));
    accessor('scheduling', function () { return scheduling(); });

    // Media Session
    const MM = new WeakMap();
    const mmOf = (o) => MM.get(o) || illegalInvocation();
    const artwork = (list) => Object.freeze(Array.from(list || [], (a) => {
      if (!isObject(a) || a.src === undefined) throw typeError("Failed to construct 'MediaMetadata': Failed to read the 'src' property from 'MediaImage': Required member is undefined.");
      return { src: new URL(String(a.src), document.baseURI).href, sizes: a.sizes === undefined ? '' : String(a.sizes), type: a.type === undefined ? '' : String(a.type) };
    }));
    class MediaMetadata {
      constructor(init = undefined) {
        const o = init === undefined || init === null ? {} : init;
        const str = (k) => (o[k] === undefined ? '' : String(o[k]));
        MM.set(this, { title: str('title'), artist: str('artist'), album: str('album'), artwork: artwork(o.artwork), chapterInfo: Object.freeze([]) });
      }
    }
    attributes(MediaMetadata.prototype, {
      get title() { return mmOf(this).title; }, set title(v) { mmOf(this).title = String(v); },
      get artist() { return mmOf(this).artist; }, set artist(v) { mmOf(this).artist = String(v); },
      get album() { return mmOf(this).album; }, set album(v) { mmOf(this).album = String(v); },
      get artwork() { return mmOf(this).artwork; }, set artwork(v) { mmOf(this).artwork = artwork(v); },
      get chapterInfo() { return mmOf(this).chapterInfo; },
    });
    tag(MediaMetadata, 'MediaMetadata');
    defineGlobal('MediaMetadata', MediaMetadata);
    const sessionState = { metadata: null, playbackState: 'none', handlers: new Map() };
    const ACTIONS = ['play', 'pause', 'seekbackward', 'seekforward', 'previoustrack', 'nexttrack', 'skipad', 'stop', 'seekto',
      'togglemicrophone', 'togglecamera', 'hangup', 'previousslide', 'nextslide', 'enterpictureinpicture', 'voiceactivity'];
    const mediaSession = one(iface('MediaSession', null, {
      get metadata() { return sessionState.metadata; },
      set metadata(v) {
        if (v !== null && v !== undefined && !MM.has(v)) throw typeError("Failed to set the 'metadata' property on 'MediaSession': Failed to convert value to 'MediaMetadata'.");
        sessionState.metadata = v === undefined ? null : v;
      },
      get playbackState() { return sessionState.playbackState; },
      set playbackState(v) { const s = String(v); if (['none', 'paused', 'playing'].includes(s)) sessionState.playbackState = s; },
      setActionHandler(action, handler) {
        required(2, arguments, 'setActionHandler', 'MediaSession');
        const a = enumValue(action, ACTIONS, 'setActionHandler', 'MediaSession', 'MediaSessionAction');
        if (handler !== null && typeof handler !== 'function') throw typeError(fail('setActionHandler', 'MediaSession', 'The callback provided as parameter 2 is not a function.'));
        if (handler === null) sessionState.handlers.delete(a); else sessionState.handlers.set(a, handler);
      },
      setCameraActive: op(1, (active) => {}),
      setMicrophoneActive: op(1, (active) => {}),
      setPositionState(state = undefined) {},
    }));
    accessor('mediaSession', function () { return mediaSession(); });

    // Media Capabilities: what the media elements play (canPlayType)
    const canPlay = (type) => { try { return document.createElement('video').canPlayType(type) !== ''; } catch (e) { return false; } };
    const WEBRTC = /^(video\/(vp8|vp9|h264|av1)|audio\/(opus|pcmu|pcma|g722|isac|ilbc))$/i;
    const mediaInfo = (method, dict, types, c, keySystem) => {
      if (!isObject(c) || c.type === undefined) throw typeError(fail(method, 'MediaCapabilities', `Failed to read the 'type' property from '${dict}': Required member is undefined.`));
      const type = enumValue(c.type, types, method, 'MediaCapabilities', dict === 'MediaDecodingConfiguration' ? 'MediaDecodingType' : 'MediaEncodingType');
      if (c.video === undefined && c.audio === undefined) throw typeError(fail(method, 'MediaCapabilities', 'The configuration dictionary has neither |video| nor |audio| specified.'));
      for (const [k, cfg] of [['video', 'VideoConfiguration'], ['audio', 'AudioConfiguration']]) {
        if (c[k] !== undefined && (!isObject(c[k]) || c[k].contentType === undefined)) {
          throw typeError(fail(method, 'MediaCapabilities', `Failed to read the 'contentType' property from '${cfg}': Required member is undefined.`));
        }
      }
      const ok = (cfg) => cfg === undefined || (type === 'webrtc' ? WEBRTC.test(String(cfg.contentType).split(';')[0].trim()) : canPlay(String(cfg.contentType)));
      const supported = ok(c.video) && ok(c.audio);
      const r = { powerEfficient: supported && c.video === undefined, smooth: supported, supported };
      if (keySystem) r.keySystemAccess = null;
      return r;
    };
    const mediaCapabilities = one(iface('MediaCapabilities', null, {
      decodingInfo: op(1, function (config) { required(1, arguments, 'decodingInfo', 'MediaCapabilities'); return mediaInfo('decodingInfo', 'MediaDecodingConfiguration', ['file', 'media-source', 'webrtc'], config, true); }),
      encodingInfo: op(1, function (config) { required(1, arguments, 'encodingInfo', 'MediaCapabilities'); return mediaInfo('encodingInfo', 'MediaEncodingConfiguration', ['webrtc'], config, false); }),
    }));
    accessor('mediaCapabilities', function () { return mediaCapabilities(); });

    // the legacy callback getUserMedia (secure contexts): mediaDevices' answer
    for (const name of secure ? ['getUserMedia', 'webkitGetUserMedia'] : []) {
      navMethod(name, 3, function (constraints, success, error) {
        required(3, arguments, name, 'Navigator');
        for (const [i, f] of [[2, success], [3, error]]) {
          if (typeof f !== 'function') throw typeError(fail(name, 'Navigator', `The callback provided as parameter ${i} is not a function.`));
        }
        const md = this.mediaDevices;
        (md ? md.getUserMedia(constraints) : reject(domError('Requested device not found', 'NotFoundError'))).then(success, error);
      });
    }

    if (secure) {
      navPromise('clearAppBadge', 0, () => {});
      navPromise('setAppBadge', 0, function (contents = undefined) {
        if (contents !== undefined) {
          const n = Number(contents);
          if (!Number.isFinite(n) || n < 0 || n > Number.MAX_SAFE_INTEGER) throw typeError(fail('setAppBadge', 'Navigator', "Value is outside the 'unsigned long long' value range."));
        }
      });
      navPromise('getInstalledRelatedApps', 0, () => []);
      navPromise('install', 0, function () {
        if (arguments.length && arguments[0] !== undefined && arguments[0] !== null && !isObject(arguments[0])) throw typeError(fail('install', 'Navigator', "The provided value is not of type 'InstallParams'."));
        throw domError('The data provided does not meet requirements.', 'DataError');
      });
      navPromise('requestMIDIAccess', 0, () => { throw domError('Permission to use Web MIDI API was not granted.', 'NotAllowedError'); });
      navPromise('requestMediaKeySystemAccess', 2, function (keySystem, configs) {
        required(2, arguments, 'requestMediaKeySystemAccess', 'Navigator');
        if (String(keySystem) === '') throw typeError(fail('requestMediaKeySystemAccess', 'Navigator', 'The keySystem parameter is empty.'));
        if (!isObject(configs) || Array.from(configs).length === 0) throw typeError(fail('requestMediaKeySystemAccess', 'Navigator', 'The supportedConfigurations parameter is empty.'));
        throw domError('Unsupported keySystem or supportedConfigurations.', 'NotSupportedError');
      });
      navMethod('unregisterProtocolHandler', 2, function (scheme, url) { required(2, arguments, 'unregisterProtocolHandler', 'Navigator'); });

      // navigator.credentials: credentials.js

      const devicePosture = one(iface('DevicePosture', EventTarget, { get type() { return 'continuous'; } }, ['change']));
      accessor('devicePosture', function () { return devicePosture(); });

      // WebGPU without an adapter
      const WGSL = ['packed_4x8_integer_dot_product', 'subgroup_uniformity', 'immediate_address_space', 'linear_indexing', 'subgroup_id',
        'readonly_and_readwrite_storage_textures', 'swizzle_assignment', 'unrestricted_pointer_parameters', 'buffer_view',
        'texture_formats_tier1', 'pointer_composite_access', 'texture_and_sampler_let', 'uniform_buffer_standard_layout'];
      const features = new Set(WGSL);
      const WGSLLanguageFeatures = iface('WGSLLanguageFeatures', null, {
        get size() { return features.size; },
        entries() { return features.entries(); },
        forEach(callback, thisArg = undefined) { features.forEach((v) => callback.call(thisArg, v, v, this)); },
        has(name) { return features.has(String(name)); },
        keys() { return features.keys(); },
        values() { return features.values(); },
      });
      Object.defineProperty(WGSLLanguageFeatures.prototype, Symbol.iterator, { value: WGSLLanguageFeatures.prototype.values, writable: true, configurable: true });
      const wgsl = one(WGSLLanguageFeatures);
      const canvasFormat = /Macintosh|Windows/.test(ua) ? 'bgra8unorm' : 'rgba8unorm';
      const gpu = one(iface('GPU', null, {
        get wgslLanguageFeatures() { return wgsl(); },
        getPreferredCanvasFormat() { return canvasFormat; },
        // no adapter
        requestAdapter: op(0, (options = undefined) => {
          if (options === undefined || options === null) return null;
          if (!isObject(options)) throw typeError(fail('requestAdapter', 'GPU', "The provided value is not of type 'GPURequestAdapterOptions'."));
          if (options.powerPreference !== undefined && !['low-power', 'high-performance'].includes(String(options.powerPreference))) {
            throw typeError(fail('requestAdapter', 'GPU', `Failed to read the 'powerPreference' property from 'GPURequestAdapterOptions': The provided value '${options.powerPreference}' is not a valid enum value of type GPUPowerPreference.`));
          }
          return null;
        }),
      }));
      accessor('gpu', function () { return gpu(); });

      // device APIs with no device (a chooser the user dismisses)
      const devices = (name, list, request, n, requestBody) => one(iface(name, EventTarget, {
        [list]: op(0, () => []),
        [request]: op(n, function () { if (n) required(n, arguments, request, name); return requestBody(); }),
      }, ['connect', 'disconnect']));
      const hid = devices('HID', 'getDevices', 'requestDevice', 1, () => []);
      const serial = devices('Serial', 'getPorts', 'requestPort', 0, () => { throw domError("Failed to execute 'requestPort' on 'Serial': No port selected by the user.", 'NotFoundError'); });
      const usb = devices('USB', 'getDevices', 'requestDevice', 1, () => { throw domError("Failed to execute 'requestDevice' on 'USB': No device selected.", 'NotFoundError'); });
      accessor('hid', function () { return hid(); });
      accessor('serial', function () { return serial(); });
      accessor('usb', function () { return usb(); });

      const presenter = iface('DelegatedInkTrailPresenter', null, {
        get presentationArea() { return null; },
        updateInkTrailStartPoint(event, style) { required(2, arguments, 'updateInkTrailStartPoint', 'DelegatedInkTrailPresenter'); },
      });
      const ink = one(iface('Ink', null, { requestPresenter: op(0, (param = undefined) => new presenter(KEY)) }));
      accessor('ink', function () { return ink(); });

      // a US keyboard
      const LAYOUT = [['IntlYen', '¥'], ['KeyK', 'k'], ['KeyG', 'g'], ['Digit2', '2'], ['Digit0', '0'], ['KeyV', 'v'], ['KeyA', 'a'],
        ['Backquote', '`'], ['KeyL', 'l'], ['IntlBackslash', '<'], ['Quote', "'"], ['KeyW', 'w'], ['Digit8', '8'], ['KeyM', 'm'],
        ['KeyH', 'h'], ['Period', '.'], ['Digit7', '7'], ['Digit1', '1'], ['KeyP', 'p'], ['KeyD', 'd'], ['KeyF', 'f'], ['KeyO', 'o'],
        ['KeyQ', 'q'], ['KeyC', 'c'], ['KeyN', 'n'], ['BracketLeft', '['], ['KeyZ', 'z'], ['KeyY', 'y'], ['Digit3', '3'],
        ['Digit6', '6'], ['Digit5', '5'], ['KeyX', 'x'], ['Slash', '/'], ['Backslash', '\\'], ['Comma', ','], ['Minus', '-'],
        ['Digit4', '4'], ['KeyB', 'b'], ['KeyT', 't'], ['Digit9', '9'], ['KeyS', 's'], ['KeyI', 'i'], ['KeyU', 'u'], ['Equal', '='],
        ['KeyJ', 'j'], ['Semicolon', ';'], ['KeyR', 'r'], ['BracketRight', ']'], ['KeyE', 'e']];
      const layout = new Map(LAYOUT);
      const KeyboardLayoutMap = iface('KeyboardLayoutMap', null, {
        get size() { return layout.size; },
        entries() { return layout.entries(); },
        forEach(callback, thisArg = undefined) { layout.forEach((v, k) => callback.call(thisArg, v, k, this)); },
        get(key) { return layout.get(String(key)); },
        has(key) { return layout.has(String(key)); },
        keys() { return layout.keys(); },
        values() { return layout.values(); },
      });
      Object.defineProperty(KeyboardLayoutMap.prototype, Symbol.iterator, { value: KeyboardLayoutMap.prototype.entries, writable: true, configurable: true });
      const layoutMap = one(KeyboardLayoutMap);
      const keyboard = one(iface('Keyboard', null, {
        getLayoutMap: op(0, () => layoutMap()),
        lock: op(0, (keyCodes = undefined) => {}),
        unlock() {},
      }));
      accessor('keyboard', function () { return keyboard(); });

      const login = one(iface('NavigatorLogin', null, {
        setStatus: op(1, function (status) {
          required(1, arguments, 'setStatus', 'NavigatorLogin');
          enumValue(status, ['logged-in', 'logged-out'], 'setStatus', 'NavigatorLogin', 'LoginStatus');
        }),
      }));
      accessor('login', function () { return login(); });

      const managed = one(iface('NavigatorManagedData', EventTarget, {
        getManagedConfiguration: op(1, function (keys) {
          required(1, arguments, 'getManagedConfiguration', 'NavigatorManagedData');
          throw domError('Service connection error. This API is available only for managed apps.', 'NotAllowedError');
        }),
      }, ['managedconfigurationchange']));
      accessor('managed', function () { return managed(); });

      let defaultRequest = null;
      const presentation = one(iface('Presentation', null, {
        get defaultRequest() { return defaultRequest; },
        set defaultRequest(v) { defaultRequest = v === undefined ? null : v; },
        get receiver() { return null; },
      }));
      accessor('presentation', function () { return presentation(); });

      let overlaysContent = false;
      const virtualKeyboard = one(iface('VirtualKeyboard', EventTarget, {
        get boundingRect() { return rect(); },
        get overlaysContent() { return overlaysContent; },
        set overlaysContent(v) { overlaysContent = !!v; },
        hide() {},
        show() {},
      }, ['geometrychange']));
      accessor('virtualKeyboard', function () { return virtualKeyboard(); });

      // Screen Wake Lock: granted, released by release()
      const WS = new WeakMap();
      const WakeLockSentinel = iface('WakeLockSentinel', EventTarget, {
        get released() { return WS.get(this).released; },
        get type() { return 'screen'; },
        release: op(0, function () {
          const s = WS.get(this);
          if (!s.released) {
            s.released = true;
            const ev = new Event('release');
            if (N.dispatchTrusted) N.dispatchTrusted(this, ev); else this.dispatchEvent(ev);
          }
        }),
      }, ['release']);
      const wakeLock = one(iface('WakeLock', null, {
        request: op(0, function (type = 'screen') {
          enumValue(type, ['screen'], 'request', 'WakeLock', 'WakeLockType');
          const s = new WakeLockSentinel(KEY);
          WS.set(s, { released: false });
          return s;
        }),
      }));
      accessor('wakeLock', function () { return wakeLock(); });

      const windowControlsOverlay = one(iface('WindowControlsOverlay', EventTarget, {
        get visible() { return false; },
        getTitlebarAreaRect() { return rect(); },
      }, ['geometrychange']));
      accessor('windowControlsOverlay', function () { return windowControlsOverlay(); });

      const MODES = ['inline', 'immersive-vr', 'immersive-ar'];
      const xr = one(iface('XRSystem', EventTarget, {
        isSessionSupported: op(1, function (mode) {
          required(1, arguments, 'isSessionSupported', 'XRSystem');
          return enumValue(mode, MODES, 'isSessionSupported', 'XRSystem', 'XRSessionMode') === 'inline';
        }),
        requestSession: op(1, function (mode, options = undefined) {
          required(1, arguments, 'requestSession', 'XRSystem');
          enumValue(mode, MODES, 'requestSession', 'XRSystem', 'XRSessionMode');
          throw domError('The specified session configuration is not supported.', 'NotSupportedError');
        }),
      }, ['devicechange']));
      accessor('xr', function () { return xr(); });
    }
  }

  // ---------------------------------------------------------------- Gamepad
  // No gamepad is connected: the interfaces exist, no object of them does
  // (navigator.getGamepads() gives empty slots).
  {
    const none = (name, keys, ops = []) => {
      const cls = { [name]: class { constructor() { illegal(); } } }[name];
      for (const k of keys) Object.defineProperty(cls.prototype, k, { get: { get [k]() { return illegalInvocation(); } }.__lookupGetter__(k), enumerable: true, configurable: true });
      for (const k of ops) Object.defineProperty(cls.prototype, k, { value: { [k]() { return Promise.reject(new TypeError('Illegal invocation')); } }[k], writable: true, enumerable: true, configurable: true });
      tag(cls, name);
      defineGlobal(name, cls);
      return cls;
    };
    const Gamepad = none('Gamepad', ['id', 'index', 'connected', 'timestamp', 'mapping', 'axes', 'buttons', 'vibrationActuator']);
    none('GamepadButton', ['pressed', 'touched', 'value']);
    none('GamepadHapticActuator', ['effects', 'type'], ['playEffect', 'reset']);
    const GE = new WeakMap();
    class GamepadEvent extends Event {
      constructor(type, eventInitDict = undefined) {
        if (!arguments.length) throw new TypeError("Failed to construct 'GamepadEvent': 1 argument required, but only 0 present.");
        if (eventInitDict !== undefined && eventInitDict !== null && !isObject(eventInitDict)) throw new TypeError("Failed to construct 'GamepadEvent': The provided value is not of type 'GamepadEventInit'.");
        const g = eventInitDict ? eventInitDict.gamepad : undefined;
        if (g !== undefined && g !== null && !(g instanceof Gamepad)) throw new TypeError("Failed to construct 'GamepadEvent': Failed to read the 'gamepad' property from 'GamepadEventInit': Failed to convert value to 'Gamepad'.");
        super(type, eventInitDict);
        GE.set(this, g === undefined ? null : g);
      }
    }
    Object.defineProperty(GamepadEvent.prototype, 'gamepad', { get: native(function () { if (!GE.has(this)) illegalInvocation(); return GE.get(this); }), enumerable: true, configurable: true });
    tag(GamepadEvent, 'GamepadEvent');
    defineGlobal('GamepadEvent', GamepadEvent);
  }

  // ---------------------------------------------------------------- Reporting
  // ReportingObserver: scout makes no deprecation, intervention or other
  // report, so observers see none.
  {
    const RO = new WeakMap();
    const ro = (o) => RO.get(o) || illegalInvocation();
    class ReportingObserver {
      constructor(callback, options = undefined) {
        const what = "Failed to construct 'ReportingObserver': ";
        if (!arguments.length) throw new TypeError(what + '1 argument required, but only 0 present.');
        if (typeof callback !== 'function') throw new TypeError(what + "parameter 1 is not of type 'Function'.");
        if (options !== undefined && options !== null && !isObject(options)) throw new TypeError(what + "The provided value is not of type 'ReportingObserverOptions'.");
        const types = options && options.types !== undefined ? Array.from(options.types, String) : null;
        RO.set(this, { callback, types, buffered: !!(options && options.buffered), observing: false });
      }
    }
    attributes(ReportingObserver.prototype, {
      disconnect() { ro(this).observing = false; },
      observe() { ro(this).observing = true; },
      takeRecords() { ro(this); return []; },
    });
    tag(ReportingObserver, 'ReportingObserver');
    defineGlobal('ReportingObserver', ReportingObserver);
    class ReportBody { constructor() { illegal(); } }
    attributes(ReportBody.prototype, { toJSON() { illegalInvocation(); } });
    tag(ReportBody, 'ReportBody');
    defineGlobal('ReportBody', ReportBody);
  }

  // ---------------------------------------------------------------- Service Worker interfaces
  // A secure document that is no service worker client (serviceworker.js:
  // one not in a tab) still has the interfaces, as Chrome exposes them in
  // every secure context.
  for (const name of ['ServiceWorker', 'ServiceWorkerContainer', 'ServiceWorkerRegistration']) {
    if (name in G || !G.isSecureContext) continue;
    const cls = { [name]: class extends EventTarget { constructor() { illegal(); super(); } } }[name];
    tag(cls, name);
    defineGlobal(name, cls);
  }
})
