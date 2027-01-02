(function (N) {
  'use strict';
  // Service workers (serviceworker.go keeps the registrations and runs the
  // workers). In a document: navigator.serviceWorker and the registration
  // and worker objects, which read the registry's state and hear of its
  // changes (N.swEvent). In a service worker's realm: its global scope's
  // clients, registration and skipWaiting, and the install, activate,
  // fetch and message events (N.swDispatch). Runs after worker.js.
  const G = globalThis;
  const inDocument = typeof N.swAvailable === 'function' && N.swAvailable();
  const inService = typeof N.swSelf === 'function';
  if (!inDocument && !inService) return;
  const define = (obj, name, value) =>
    Object.defineProperty(obj, name, { value, writable: true, configurable: true, enumerable: false });
  const defineGlobal = (name, value) => define(G, name, value);
  const tag = (cls, name) =>
    Object.defineProperty(cls.prototype, Symbol.toStringTag, { value: name, configurable: true });
  const illegal = () => { throw new TypeError('Illegal constructor'); };
  const KEY = Symbol('sw');
  const DOMException_ = G.DOMException, Event_ = G.Event, MessageEvent_ = G.MessageEvent, EventTarget_ = G.EventTarget;
  const members = (proto, obj) => {
    for (const [k, d] of Object.entries(Object.getOwnPropertyDescriptors(obj))) {
      Object.defineProperty(proto, k, d.get ? { get: d.get, set: d.set, enumerable: true, configurable: true } : { value: d.value, writable: true, enumerable: true, configurable: true });
    }
  };
  const handlers = (proto, names) => { if (N.defineEventHandler) for (const n of names) N.defineEventHandler(proto, n); };
  const fire = (target, ev) => (N.dispatchTrusted ? N.dispatchTrusted(target, ev) : target.dispatchEvent(ev));
  // (worker.js: a message's record, and its { value, ports })
  const encode = (v, transfer) => N.encodeMessage(v, N.transferArg(transfer));
  const decode = N.decodeMessage;
  const required = (n, got, method, iface) => {
    if (got < n) throw new TypeError(`Failed to execute '${method}' on '${iface}': ${n} argument${n > 1 ? 's' : ''} required, but only ${got} present.`);
  };

  // ---------------------------------------------------------------- state
  // A document reads any registration of its origin; a worker reads its own.
  // A document keeps its view of the registry, which the registry's
  // messages update in order (N.swEvent); each read or message carries the
  // registry's stamp, so a newer read is not set back by an older message.
  let regInfo, verInfo, liveReg, absorb = (snap) => (snap ? snap.id : null);
  if (inDocument) {
    const regs = new Map(), vers = new Map();
    absorb = (snap) => {
      if (!snap) return null;
      const cur = regs.get(snap.id);
      if (!cur || cur.stamp <= snap.stamp) regs.set(snap.id, snap);
      for (const v of snap.versions) {
        const c = vers.get(v.id);
        if (!c || c.stamp <= snap.stamp) vers.set(v.id, { scriptURL: v.scriptURL, state: v.state, stamp: snap.stamp });
      }
      return snap.id;
    };
    regInfo = (id) => { if (!regs.has(id)) absorb(N.swReg(id)); return regs.get(id) || null; };
    verInfo = (id) => {
      if (!vers.has(id)) { const v = N.swVersion(id); if (v) vers.set(id, v); }
      return vers.get(id) || null;
    };
    verInfo.set = (id, state, stamp) => { const c = vers.get(id); if (c && c.stamp < stamp) { c.state = state; c.stamp = stamp; } };
    liveReg = (id) => N.swReg(id);
  } else {
    const self_ = N.swSelf();
    const seen = new Map(); // versions of the registration, as last read
    regInfo = (id) => {
      if (id !== self_.reg) return null;
      const r = N.swRegInfo();
      const out = { scope: self_.scope, updateViaCache: r.updateViaCache, installing: null, waiting: null, active: null };
      for (const k of ['installing', 'waiting', 'active']) if (r[k]) { seen.set(r[k].id, r[k]); out[k] = r[k].id; }
      return out;
    };
    verInfo = (id) => { regInfo(self_.reg); return seen.get(id) || null; };
    liveReg = regInfo;
  }

  // ---------------------------------------------------------------- ServiceWorker
  const SW = new WeakMap(); // ServiceWorker -> { id, scriptURL, state }
  const workers = new Map(); // version id -> ServiceWorker (one per realm)
  const swOf = (o) => SW.get(o) || (() => { throw new TypeError('Illegal invocation'); })();
  class ServiceWorker extends EventTarget_ {
    constructor(k) { if (k !== KEY) illegal(); super(); }
  }
  members(ServiceWorker.prototype, {
    get scriptURL() { return swOf(this).scriptURL; },
    get state() { return swOf(this).state; },
    postMessage(message, transfer = undefined) {
      const s = swOf(this);
      required(1, arguments.length, 'postMessage', 'ServiceWorker');
      if (typeof N.swDetached === 'function' && N.swDetached()) {
        throw new DOMException_("Failed to execute 'postMessage' on 'ServiceWorker': Failed to post a message: No associated provider is available.", 'InvalidStateError');
      }
      const data = encode(message, transfer);
      if (s.state !== 'redundant') N.swPostToWorker(s.id, data);
    },
  });
  handlers(ServiceWorker.prototype, ['statechange', 'error']);
  tag(ServiceWorker, 'ServiceWorker');
  const workerOf = (id) => {
    if (id === null || id === undefined) return null;
    let w = workers.get(id);
    if (!w) {
      const info = verInfo(id);
      if (!info) return null;
      w = new ServiceWorker(KEY);
      SW.set(w, { id, scriptURL: info.scriptURL, state: info.state, stamp: info.stamp || 0 });
      workers.set(id, w);
    }
    return w;
  };

  // ---------------------------------------------------------------- NavigationPreloadManager
  const NP = new WeakMap(); // manager -> registration id
  class NavigationPreloadManager {
    constructor(k) { if (k !== KEY) illegal(); }
  }
  const npOf = (o) => { const id = NP.get(o); if (id === undefined) throw new TypeError('Illegal invocation'); return id; };
  const preload = (o, op, method, v) => {
    const id = npOf(o);
    if (N.swPreload(id, op, v)) {
      return Promise.reject(new DOMException_(`Failed to execute '${method}' on 'NavigationPreloadManager': The registration does not have an active worker.`, 'InvalidStateError'));
    }
    return Promise.resolve(undefined);
  };
  members(NavigationPreloadManager.prototype, {
    disable() { return preload(this, 'disable', 'disable'); },
    enable() { return preload(this, 'enable', 'enable'); },
    getState() {
      const st = N.swPreloadState(npOf(this));
      return Promise.resolve(st ? { enabled: st.enabled, headerValue: st.headerValue } : { enabled: false, headerValue: 'true' });
    },
    setHeaderValue(value) {
      npOf(this);
      try {
        required(1, arguments.length, 'setHeaderValue', 'NavigationPreloadManager');
        const s = String(value);
        if (/[^\x00-\xff]/.test(s)) throw new TypeError("Failed to execute 'setHeaderValue' on 'NavigationPreloadManager': Value is not a valid ByteString.");
        if (/[\0\r\n]/.test(s)) throw new TypeError("Failed to execute 'setHeaderValue' on 'NavigationPreloadManager': The string provided is not a valid HTTP header field value.");
        return preload(this, 'header', 'setHeaderValue', s);
      } catch (e) {
        return Promise.reject(e);
      }
    },
  });
  tag(NavigationPreloadManager, 'NavigationPreloadManager');

  // ---------------------------------------------------------------- ServiceWorkerRegistration
  const RG = new WeakMap(); // registration -> { id, scope, preload }
  const registrations = new Map();
  const rgOf = (o) => RG.get(o) || (() => { throw new TypeError('Illegal invocation'); })();
  class ServiceWorkerRegistration extends EventTarget_ {
    constructor(k) { if (k !== KEY) illegal(); super(); }
  }
  const slot = (o, k) => { const r = regInfo(rgOf(o).id); return r ? workerOf(r[k]) : null; };
  members(ServiceWorkerRegistration.prototype, {
    get installing() { return slot(this, 'installing'); },
    get waiting() { return slot(this, 'waiting'); },
    get active() { return slot(this, 'active'); },
    get navigationPreload() { return rgOf(this).preload; },
    get scope() { return rgOf(this).scope; },
    get updateViaCache() { const r = liveReg(rgOf(this).id); return r ? r.updateViaCache : 'imports'; },
    unregister() {
      const g = rgOf(this);
      if (typeof N.swUnregister !== 'function') return Promise.resolve(false);
      return N.swUnregister(g.scope);
    },
    update() {
      const g = rgOf(this);
      if (typeof N.swUpdate !== 'function') return Promise.resolve(this);
      return N.swUpdate(g.id).then((snap) => { absorb(snap); return this; });
    },
    getNotifications() { rgOf(this); return Promise.resolve([]); },
    showNotification(title) {
      rgOf(this);
      required(1, arguments.length, 'showNotification', 'ServiceWorkerRegistration');
      return Promise.reject(new TypeError("Failed to execute 'showNotification' on 'ServiceWorkerRegistration': No notification permission has been granted for this origin."));
    },
  });
  handlers(ServiceWorkerRegistration.prototype, ['updatefound']);
  tag(ServiceWorkerRegistration, 'ServiceWorkerRegistration');
  const registrationOf = (id) => {
    if (id === null || id === undefined) return undefined;
    let r = registrations.get(id);
    if (!r) {
      const info = regInfo(id);
      if (!info) return undefined;
      r = new ServiceWorkerRegistration(KEY);
      const m = new NavigationPreloadManager(KEY);
      NP.set(m, id);
      RG.set(r, { id, scope: info.scope, preload: m });
      registrations.set(id, r);
    }
    return r;
  };

  for (const [n, c] of Object.entries({ ServiceWorker, ServiceWorkerRegistration, NavigationPreloadManager })) defineGlobal(n, c);

  // Changes in the registry, for this realm's objects.
  const onStateChange = (id, state, stamp) => {
    if (verInfo.set) verInfo.set(id, state, stamp);
    const w = workers.get(id);
    if (!w) return;
    const s = swOf(w);
    if (stamp !== undefined && s.stamp >= stamp) return; // read after it
    if (stamp !== undefined) s.stamp = stamp;
    s.state = state;
    fire(w, new Event_('statechange'));
  };

  // ================================================================ documents
  if (inDocument) {
    // ---------------------------------------------------------------- ServiceWorkerContainer
    let readyPromise = null, readyResolve = null;
    const checkReady = () => {
      if (!readyResolve) return;
      const id = N.swReadyReg();
      if (id === null) return;
      const r = registrationOf(id);
      if (r && r.active) { readyResolve(r); readyResolve = null; }
    };
    let messagesEnabled = false;
    const queued = [];
    const deliver = (ev) => { if (messagesEnabled) fire(container, ev); else queued.push(ev); };
    const enableMessages = () => {
      if (messagesEnabled) return;
      messagesEnabled = true;
      for (const ev of queued.splice(0)) setTimeout(() => fire(container, ev), 0);
    };
    class ServiceWorkerContainer extends EventTarget_ {
      constructor(k) { if (k !== KEY) illegal(); super(); }
    }
    const own = (o) => { if (o !== container) throw new TypeError('Illegal invocation'); };
    members(ServiceWorkerContainer.prototype, {
      get controller() { own(this); return workerOf(N.swController()); },
      get ready() {
        own(this);
        if (!readyPromise) { readyPromise = new Promise((r) => { readyResolve = r; }); checkReady(); }
        return readyPromise;
      },
      getRegistration(clientURL = '') {
        own(this);
        const raw = String(clientURL);
        const u = N.parseURL(raw, N.documentURL());
        if (!u) {
          return Promise.reject(new TypeError(`Failed to execute 'getRegistration' on 'ServiceWorkerContainer': The provided documentURL ('${raw}') is invalid.`));
        }
        const origin = N.documentOrigin();
        if (u.origin !== origin) {
          return Promise.reject(new DOMException_("Failed to execute 'getRegistration' on 'ServiceWorkerContainer': The origin of the provided documentURL ('" + u.origin + "') does not match the current origin ('" + origin + "').", 'SecurityError'));
        }
        return N.swGetRegistration(u.href).then((snap) => registrationOf(absorb(snap)));
      },
      getRegistrations() { own(this); return N.swGetRegistrations().then((snaps) => snaps.map((s) => registrationOf(absorb(s))).filter(Boolean)); },
      register(scriptURL, options) {
        own(this);
        required(1, arguments.length, 'register', 'ServiceWorkerContainer');
        const o = options === undefined || options === null ? {} : options;
        const type = o.type === undefined ? 'classic' : String(o.type);
        if (type !== 'classic' && type !== 'module') {
          return Promise.reject(new TypeError(`Failed to execute 'register' on 'ServiceWorkerContainer': Failed to read the 'type' property from 'RegistrationOptions': The provided value '${type}' is not a valid enum value of type WorkerType.`));
        }
        const uvc = o.updateViaCache === undefined ? 'imports' : String(o.updateViaCache);
        if (!['imports', 'all', 'none'].includes(uvc)) {
          return Promise.reject(new TypeError(`Failed to execute 'register' on 'ServiceWorkerContainer': Failed to read the 'updateViaCache' property from 'RegistrationOptions': The provided value '${uvc}' is not a valid enum value of type ServiceWorkerUpdateViaCache.`));
        }
        const scope = o.scope === undefined ? undefined : String(o.scope);
        return N.swRegister(String(scriptURL), scope, type, uvc).then((snap) => registrationOf(absorb(snap)));
      },
      startMessages() { own(this); enableMessages(); },
    });
    handlers(ServiceWorkerContainer.prototype, ['controllerchange', 'message', 'messageerror']);
    // Setting onmessage starts the messages, as startMessages() does.
    const om = Object.getOwnPropertyDescriptor(ServiceWorkerContainer.prototype, 'onmessage');
    if (om && om.set) {
      const set = om.set;
      Object.defineProperty(ServiceWorkerContainer.prototype, 'onmessage', {
        get: om.get,
        set: { onmessage(v) { set.call(this, v); enableMessages(); } }.onmessage,
        enumerable: true, configurable: true,
      });
    }
    tag(ServiceWorkerContainer, 'ServiceWorkerContainer');
    defineGlobal('ServiceWorkerContainer', ServiceWorkerContainer);
    const container = new ServiceWorkerContainer(KEY);
    const NavP = G.Navigator && G.Navigator.prototype;
    if (NavP) {
      Object.defineProperty(NavP, 'serviceWorker', {
        get: { get serviceWorker() {
          if (N.implementsInterface && !N.implementsInterface(this, 'Navigator')) throw new TypeError('Illegal invocation');
          return container;
        } }.__lookupGetter__('serviceWorker'),
        enumerable: true, configurable: true,
      });
    }
    // Messages wait for the document to be parsed (or startMessages).
    if (G.document) {
      if (G.document.readyState !== 'loading') enableMessages();
      else G.document.addEventListener('DOMContentLoaded', enableMessages, { once: true });
    }

    N.swEvent = (kind, a, b, c) => {
      switch (kind) {
        case 'statechange': onStateChange(a, b, c); checkReady(); break;
        case 'slots': absorb(a); break;
        case 'updatefound': { const r = registrations.get(a); if (r) fire(r, new Event_('updatefound')); break; }
        case 'controllerchange': fire(container, new Event_('controllerchange')); checkReady(); break;
        case 'ready': checkReady(); break;
        case 'message': {
          let m;
          try { m = decode(a); } catch (e) { deliver(new MessageEvent_('messageerror', { origin: c, source: workerOf(b) })); break; }
          const ev = new MessageEvent_('message', { data: m.value, ports: m.ports, origin: c, source: workerOf(b) });
          if (m.value === undefined && N.setMessageData) N.setMessageData(ev, undefined);
          deliver(ev);
          break;
        }
      }
    };
    return;
  }

  // ================================================================ a service worker
  const self_ = N.swSelf();

  // ---------------------------------------------------------------- events
  const EX = new WeakMap(); // ExtendableEvent -> { promises, dispatching, ... }
  const exOf = (o) => EX.get(o) || (() => { throw new TypeError('Illegal invocation'); })();
  class ExtendableEvent extends Event_ {
    constructor(type, init = undefined) {
      if (arguments.length < 1) throw new TypeError("Failed to construct 'ExtendableEvent': 1 argument required, but only 0 present.");
      super(type, init);
      EX.set(this, { promises: [], dispatching: false, pending: 0 });
    }
  }
  members(ExtendableEvent.prototype, {
    waitUntil(f) {
      const x = exOf(this);
      required(1, arguments.length, 'waitUntil', 'ExtendableEvent');
      if (!this.isTrusted) throw new DOMException_("Failed to execute 'waitUntil' on 'ExtendableEvent': The event handler is already finished.", 'InvalidStateError');
      if (!x.dispatching && x.pending === 0) throw new DOMException_("Failed to execute 'waitUntil' on 'ExtendableEvent': The event handler is already finished and no extend lifetime promises are outstanding.", 'InvalidStateError');
      x.pending++;
      const p = Promise.resolve(f);
      x.promises.push(p);
      p.then(() => { x.pending--; }, () => { x.pending--; });
    },
  });
  tag(ExtendableEvent, 'ExtendableEvent');
  class InstallEvent extends ExtendableEvent {}
  tag(InstallEvent, 'InstallEvent');

  const FE = new WeakMap(); // FetchEvent -> { request, clientId, resultingClientId, handled, respond }
  const feOf = (o) => FE.get(o) || (() => { throw new TypeError('Illegal invocation'); })();
  class FetchEvent extends ExtendableEvent {
    constructor(type, init) {
      if (arguments.length < 2) throw new TypeError(`Failed to construct 'FetchEvent': 2 arguments required, but only ${arguments.length} present.`);
      if (!init || !(init.request instanceof Request)) throw new TypeError("Failed to construct 'FetchEvent': Failed to read the 'request' property from 'FetchEventInit': Required member is undefined.");
      super(type, init);
      let handledResolve;
      const handled = new Promise((r) => { handledResolve = r; });
      FE.set(this, {
        request: init.request, clientId: init.clientId === undefined ? '' : String(init.clientId),
        resultingClientId: init.resultingClientId === undefined ? '' : String(init.resultingClientId),
        preloadResponse: init.preloadResponse === undefined ? Promise.resolve(undefined) : Promise.resolve(init.preloadResponse),
        handled, handledResolve, response: undefined, responded: false,
      });
    }
  }
  members(FetchEvent.prototype, {
    get request() { return feOf(this).request; },
    get clientId() { return feOf(this).clientId; },
    get resultingClientId() { return feOf(this).resultingClientId; },
    get isReload() { feOf(this); return false; },
    get preloadResponse() { return feOf(this).preloadResponse; },
    get handled() { return feOf(this).handled; },
    respondWith(r) {
      const f = feOf(this);
      required(1, arguments.length, 'respondWith', 'FetchEvent');
      if (!exOf(this).dispatching) throw new DOMException_("Failed to execute 'respondWith' on 'FetchEvent': The event handler is already finished.", 'InvalidStateError');
      if (f.responded) throw new DOMException_("Failed to execute 'respondWith' on 'FetchEvent': The event has already been responded to.", 'InvalidStateError');
      f.responded = true;
      this.stopImmediatePropagation();
      f.response = Promise.resolve(r);
      this.waitUntil(f.response);
    },
  });
  tag(FetchEvent, 'FetchEvent');

  const EM = new WeakMap();
  class ExtendableMessageEvent extends ExtendableEvent {
    constructor(type, init = undefined) {
      if (arguments.length < 1) throw new TypeError("Failed to construct 'ExtendableMessageEvent': 1 argument required, but only 0 present.");
      super(type, init);
      const o = init || {};
      EM.set(this, { data: o.data === undefined ? null : o.data, origin: o.origin === undefined ? '' : String(o.origin), lastEventId: o.lastEventId === undefined ? '' : String(o.lastEventId), source: o.source === undefined ? null : o.source, ports: Object.freeze(o.ports ? Array.from(o.ports) : []) });
    }
  }
  const emOf = (o) => EM.get(o) || (() => { throw new TypeError('Illegal invocation'); })();
  members(ExtendableMessageEvent.prototype, {
    get data() { return emOf(this).data; },
    get origin() { return emOf(this).origin; },
    get lastEventId() { return emOf(this).lastEventId; },
    get source() { return emOf(this).source; },
    get ports() { return emOf(this).ports; },
  });
  tag(ExtendableMessageEvent, 'ExtendableMessageEvent');

  // ---------------------------------------------------------------- clients
  const CL = new WeakMap(); // Client -> info
  const clOf = (o) => CL.get(o) || (() => { throw new TypeError('Illegal invocation'); })();
  class Client {
    constructor(k) { if (k !== KEY) illegal(); }
  }
  members(Client.prototype, {
    get url() { return clOf(this).url; },
    get id() { return clOf(this).id; },
    get type() { return clOf(this).type; },
    get frameType() { return clOf(this).frameType; },
    postMessage(message, transfer = undefined) {
      const c = clOf(this);
      required(1, arguments.length, 'postMessage', 'Client');
      N.swClientPost(c.id, encode(message, transfer));
    },
  });
  tag(Client, 'Client');
  class WindowClient extends Client {
    constructor(k) { if (k !== KEY) illegal(); super(k); }
  }
  members(WindowClient.prototype, {
    get visibilityState() { return clOf(this).visibilityState; },
    get focused() { return clOf(this).focused; },
    focus() { clOf(this); return Promise.reject(new DOMException_('Not allowed to focus a window.', 'InvalidAccessError')); },
    navigate(url) {
      clOf(this);
      required(1, arguments.length, 'navigate', 'WindowClient');
      return Promise.reject(new TypeError("Failed to execute 'navigate' on 'WindowClient': Cannot navigate a client from this context."));
    },
  });
  tag(WindowClient, 'WindowClient');
  const clientOf = (info) => {
    if (!info) return undefined;
    const c = new (info.type === 'window' ? WindowClient : Client)(KEY);
    CL.set(c, info);
    return c;
  };
  class Clients {
    constructor(k) { if (k !== KEY) illegal(); }
  }
  members(Clients.prototype, {
    claim() { return N.swClaim(); },
    get(id) {
      required(1, arguments.length, 'get', 'Clients');
      return Promise.resolve(clientOf(N.swClient(String(id))));
    },
    matchAll(options) {
      const o = options || {};
      const type = o.type === undefined ? 'window' : String(o.type);
      const list = N.swClients(!!o.includeUncontrolled).filter((c) => type === 'all' || c.type === type);
      return Promise.resolve(list.map(clientOf));
    },
    openWindow(url) {
      required(1, arguments.length, 'openWindow', 'Clients');
      return Promise.reject(new DOMException_('Not allowed to open a window.', 'InvalidAccessError'));
    },
  });
  tag(Clients, 'Clients');

  for (const [n, c] of Object.entries({ ExtendableEvent, InstallEvent, FetchEvent, ExtendableMessageEvent, Client, WindowClient, Clients })) defineGlobal(n, c);

  // ---------------------------------------------------------------- the global
  const clients = new Clients(KEY);
  Object.defineProperty(G, 'clients', { get: { get clients() { return clients; } }.__lookupGetter__('clients'), enumerable: true, configurable: true });
  Object.defineProperty(G, 'registration', { get: { get registration() { return registrationOf(self_.reg); } }.__lookupGetter__('registration'), enumerable: true, configurable: true });
  Object.defineProperty(G, 'serviceWorker', { get: { get serviceWorker() { return workerOf(self_.version); } }.__lookupGetter__('serviceWorker'), enumerable: true, configurable: true });
  Object.defineProperty(G, 'skipWaiting', { value: { skipWaiting() { return N.swSkipWaiting(); } }.skipWaiting, writable: true, enumerable: true, configurable: true });
  N.defineHandlerProps(G, ['install', 'activate', 'fetch', 'message', 'messageerror', 'push', 'pushsubscriptionchange', 'sync', 'periodicsync',
    'notificationclick', 'notificationclose', 'cookiechange', 'backgroundfetchsuccess', 'backgroundfetchfail', 'backgroundfetchabort',
    'backgroundfetchclick', 'canmakepayment', 'paymentrequest', 'abortpayment']);

  // ---------------------------------------------------------------- dispatch
  // The service worker that sent a message: maybe one of another registration,
  // whose state is as of its last message.
  const senderOf = (w) => {
    const known = workerOf(w.id);
    if (known) return known;
    const s = new ServiceWorker(KEY);
    SW.set(s, { id: w.id, scriptURL: w.scriptURL, state: w.state, stamp: 0 });
    workers.set(w.id, s);
    return s;
  };
  // An event from the browser: the outcome goes back once its lifetime
  // promises settle (N.swDone(id, ok, response)).
  const settle = (x) => Promise.allSettled(x.promises).then(async (rs) => {
    // promises added while the first ones ran
    if (x.promises.length > rs.length) return settle(x);
    return rs.every((r) => r.status === 'fulfilled');
  });
  N.swDispatch = (kind, id, payload, message) => {
    if (kind === 'statechange') { onStateChange(payload.id, payload.state); return; }
    let ev;
    switch (kind) {
      case 'install': ev = new InstallEvent('install'); break;
      case 'activate': ev = new ExtendableEvent('activate'); break;
      case 'fetch': {
        const req = N.requestFromParts(payload, payload.body);
        const init = { request: req, clientId: payload.clientId, resultingClientId: payload.resultingClientId, cancelable: true };
        if (payload.preload) init.preloadResponse = Promise.resolve(N.responseFromParts(payload.preload.parts, new Uint8Array(payload.preload.bytes)));
        ev = new FetchEvent('fetch', init);
        break;
      }
      case 'message': {
        const origin = payload.origin, source = payload.worker ? senderOf(payload.worker) : clientOf(payload.client);
        let m;
        try { m = decode(message); } catch (e) {
          ev = new ExtendableMessageEvent('messageerror', { origin, source });
          break;
        }
        ev = new ExtendableMessageEvent('message', { data: m.value, origin, source, ports: m.ports });
        emOf(ev).data = m.value;
        break;
      }
      default: return;
    }
    const x = exOf(ev);
    x.dispatching = true;
    try { fire(G, ev); } finally { x.dispatching = false; }
    if (kind === 'fetch') {
      const f = feOf(ev);
      if (!f.responded) { f.handledResolve(undefined); N.swDone(id, true, undefined); return; }
      f.response.then(async (r) => {
        if (!(r instanceof Response)) throw new TypeError('The FetchEvent for "' + f.request.url + '" resulted in a network error response: an object that was not a Response was passed to respondWith().');
        if (r.bodyUsed) throw new TypeError('The FetchEvent for "' + f.request.url + '" resulted in a network error response: a Response whose "bodyUsed" is "true" cannot be used to respond to a request.');
        const parts = N.responseParts(r);
        const bytes = r.body === null ? null : await r.arrayBuffer();
        f.handledResolve(undefined);
        N.swDone(id, true, { parts, bytes });
      }).catch((e) => {
        if (G.console) G.console.error(e);
        N.swDone(id, false, undefined);
      });
      return;
    }
    if (id) settle(x).then((ok) => N.swDone(id, ok, undefined));
  };
})
