(function (N) {
  'use strict';
  // The services a service worker registration reaches, as Chrome has them
  // with no push service, no installed app and nothing granted: push
  // subscriptions fail (no applicationServerKey, or the notification
  // prompt is denied), one-off background sync registers (and, online,
  // fires at once, so no tag stays), periodic sync is not allowed, and
  // background fetches start but make no progress. Runs after
  // serviceworker.js.
  const G = globalThis;
  const SWR = typeof ServiceWorkerRegistration === 'function' ? ServiceWorkerRegistration : null;
  if (typeof SWR !== 'function' || !G.isSecureContext) return;
  const define = (obj, name, value) =>
    Object.defineProperty(obj, name, { value, writable: true, configurable: true, enumerable: false });
  const tag = (cls, name) =>
    Object.defineProperty(cls.prototype, Symbol.toStringTag, { value: name, configurable: true });
  const KEY = {};
  const illegal = () => { throw new TypeError('Illegal constructor'); };
  const invalid = () => { throw new TypeError('Illegal invocation'); };
  const isObject = (v) => v !== null && (typeof v === 'object' || typeof v === 'function');
  const apply = Reflect.apply;
  const promise = (fn) => { try { return Promise.resolve(fn()); } catch (e) { return Promise.reject(e); } };
  const execMsg = (method, iface, msg) => `Failed to execute '${method}' on '${iface}': ${msg}`;
  const need = (a, n, method, iface) => { if (a.length < n) throw new TypeError(execMsg(method, iface, `${n} argument${n > 1 ? 's' : ''} required, but only ${a.length} present.`)); };
  const domError = (msg, name) => new DOMException(msg, name);
  const members = (proto, obj) => {
    for (const [k, d] of Object.entries(Object.getOwnPropertyDescriptors(obj))) {
      Object.defineProperty(proto, k, d.get || d.set
        ? { get: d.get, set: d.set, enumerable: true, configurable: true }
        : { value: d.value, writable: true, enumerable: true, configurable: true });
    }
  };
  const iface = (cls, name) => { tag(cls, name); define(G, name, cls); return cls; };
  // a registration's scope getter checks that the receiver is one
  const scopeDesc = Object.getOwnPropertyDescriptor(SWR.prototype, 'scope');
  const scopeGet = scopeDesc && scopeDesc.get;
  const registration = (o) => { if (!scopeGet) invalid(); apply(scopeGet, o, []); return o; };
  const STATE = new WeakMap(); // registration -> its managers
  const stateOf = (reg) => {
    let s = STATE.get(reg);
    if (!s) STATE.set(reg, (s = { fetches: new Map() }));
    return s;
  };
  const OWNER = new WeakMap(); // manager -> registration
  const ownerOf = (o) => OWNER.get(o) || invalid();
  const manager = (cls, key) => function () {
    const reg = registration(this);
    const s = stateOf(reg);
    if (!s[key]) { s[key] = new cls(KEY); OWNER.set(s[key], reg); }
    return s[key];
  };

  // ---------------------------------------------------------------- Push
  const ENCODINGS = Object.freeze(['aes128gcm', 'aesgcm']);
  const notificationState = () => (typeof N.stateOfPermission === 'function' ? N.stateOfPermission('notifications') : 'prompt');
  const keyBytes = (k) => {
    if (typeof k === 'string') {
      if (!/^[A-Za-z0-9_-]*={0,2}$/.test(k)) return null;
      try {
        const s = k.replace(/=+$/, '').replace(/-/g, '+').replace(/_/g, '/');
        return Uint8Array.from(atob(s + '='.repeat((4 - (s.length % 4)) % 4)), (c) => c.charCodeAt(0));
      } catch (e) { return null; }
    }
    if (k instanceof ArrayBuffer) return new Uint8Array(k);
    if (ArrayBuffer.isView(k)) return new Uint8Array(k.buffer, k.byteOffset, k.byteLength);
    return null;
  };
  class PushManager { constructor(k) { if (k !== KEY) illegal(); } }
  members(PushManager.prototype, {
    getSubscription() { return promise(() => { ownerOf(this); return null; }); },
    permissionState(options = undefined) {
      return promise(() => {
        ownerOf(this);
        if (options !== undefined && options !== null && !isObject(options)) throw new TypeError(execMsg('permissionState', 'PushManager', "The provided value is not of type 'PushSubscriptionOptionsInit'."));
        if (!options || !options.userVisibleOnly) throw domError("Push subscriptions that don't enable userVisibleOnly are not supported.", 'NotSupportedError');
        return notificationState();
      });
    },
    subscribe(options = undefined) {
      return promise(() => {
        const reg = ownerOf(this);
        if (options !== undefined && options !== null && !isObject(options)) throw new TypeError(execMsg('subscribe', 'PushManager', "The provided value is not of type 'PushSubscriptionOptionsInit'."));
        const key = options && options.applicationServerKey;
        if (key !== undefined && key !== null) {
          const b = keyBytes(key);
          if (!b || b.length !== 65 || b[0] !== 4) throw domError(execMsg('subscribe', 'PushManager', 'The provided applicationServerKey is not valid.'), 'InvalidAccessError');
        }
        if (!reg.active) throw domError('Subscription failed - no active Service Worker', 'AbortError');
        if (key === undefined || key === null) throw domError('Registration failed - missing applicationServerKey, and manifest empty or missing', 'AbortError');
        // the notification prompt is not granted
        throw domError('Registration failed - permission denied', 'AbortError');
      });
    },
  });
  Object.defineProperty(PushManager, 'supportedContentEncodings', { get: { get supportedContentEncodings() { return ENCODINGS; } }.__lookupGetter__('supportedContentEncodings'), enumerable: true, configurable: true });
  iface(PushManager, 'PushManager');
  for (const [name, keys, ops] of [
    ['PushSubscription', ['endpoint', 'expirationTime', 'options'], ['getKey', 'toJSON', 'unsubscribe']],
    ['PushSubscriptionOptions', ['userVisibleOnly', 'applicationServerKey'], []],
  ]) {
    const cls = { [name]: class { constructor() { illegal(); } } }[name];
    const m = {};
    for (const k of keys) Object.defineProperty(m, k, { get: { get [k]() { return invalid(); } }.__lookupGetter__(k), enumerable: true, configurable: true });
    for (const k of ops) m[k] = k === 'unsubscribe' ? { [k]() { return Promise.reject(new TypeError('Illegal invocation')); } }[k] : { [k]() { invalid(); } }[k];
    members(cls.prototype, m);
    iface(cls, name);
  }

  // ---------------------------------------------------------------- Background Sync
  const activeOrFail = (reg) => { if (!reg.active) throw domError('Registration failed - no active Service Worker', 'InvalidStateError'); };
  class SyncManager { constructor(k) { if (k !== KEY) illegal(); } }
  members(SyncManager.prototype, {
    getTags() { return promise(() => { ownerOf(this); return []; }); },
    register(tag) {
      return promise(() => {
        const reg = ownerOf(this);
        need(arguments, 1, 'register', 'SyncManager');
        String(tag);
        activeOrFail(reg);
      });
    },
  });
  iface(SyncManager, 'SyncManager');
  class PeriodicSyncManager { constructor(k) { if (k !== KEY) illegal(); } }
  members(PeriodicSyncManager.prototype, {
    getTags() { return promise(() => { ownerOf(this); return []; }); },
    register(tag, options = undefined) {
      return promise(() => {
        const reg = ownerOf(this);
        need(arguments, 1, 'register', 'PeriodicSyncManager');
        String(tag);
        activeOrFail(reg);
        throw domError('Permission denied.', 'NotAllowedError');
      });
    },
    unregister(tag) {
      return promise(() => { ownerOf(this); need(arguments, 1, 'unregister', 'PeriodicSyncManager'); String(tag); });
    },
  });
  iface(PeriodicSyncManager, 'PeriodicSyncManager');

  // ---------------------------------------------------------------- Background Fetch
  const FETCHES = new WeakMap();
  const fs = (o) => FETCHES.get(o) || invalid();
  const RECORDS = new WeakMap();
  class BackgroundFetchRecord { constructor(k, s) { if (k !== KEY) illegal(); RECORDS.set(this, s); } }
  members(BackgroundFetchRecord.prototype, {
    get request() { return (RECORDS.get(this) || invalid()).request; },
    get responseReady() { return (RECORDS.get(this) || invalid()).ready; },
  });
  iface(BackgroundFetchRecord, 'BackgroundFetchRecord');
  class BackgroundFetchRegistration extends EventTarget { constructor(k, s) { if (k !== KEY) illegal(); super(); FETCHES.set(this, s); } }
  const field = (k) => ({ [k]: { get [k]() { return fs(this)[k]; } }.__lookupGetter__(k) })[k];
  const regMembers = {};
  for (const k of ['id', 'uploadTotal', 'uploaded', 'downloadTotal', 'downloaded', 'result', 'failureReason', 'recordsAvailable']) Object.defineProperty(regMembers, k, { get: field(k), enumerable: true, configurable: true });
  Object.assign(regMembers, {
    abort() {
      return promise(() => {
        const s = fs(this);
        if (s.result !== '') return false;
        s.result = 'failure'; s.failureReason = 'aborted'; s.recordsAvailable = false;
        s.owner.fetches.delete(s.id);
        for (const r of s.records) RECORDS.get(r).rejectReady(domError('The fetch was aborted.', 'AbortError'));
        return true;
      });
    },
    match(request, options = undefined) {
      return promise(() => {
        const s = fs(this);
        need(arguments, 1, 'match', 'BackgroundFetchRegistration');
        const url = new Request(request).url;
        return s.records.find((r) => RECORDS.get(r).request.url === url);
      });
    },
    matchAll(request = undefined, options = undefined) {
      return promise(() => {
        const s = fs(this);
        if (request === undefined) return s.records.slice();
        const url = new Request(request).url;
        return s.records.filter((r) => RECORDS.get(r).request.url === url);
      });
    },
  });
  members(BackgroundFetchRegistration.prototype, regMembers);
  if (N.defineEventHandler) N.defineEventHandler(BackgroundFetchRegistration.prototype, 'progress');
  iface(BackgroundFetchRegistration, 'BackgroundFetchRegistration');
  class BackgroundFetchManager { constructor(k) { if (k !== KEY) illegal(); } }
  members(BackgroundFetchManager.prototype, {
    fetch(id, requests, options = undefined) {
      return promise(() => {
        const reg = ownerOf(this);
        need(arguments, 2, 'fetch', 'BackgroundFetchManager');
        const key = String(id);
        const list = isObject(requests) && typeof requests[Symbol.iterator] === 'function' && !(requests instanceof Request) ? Array.from(requests) : [requests];
        if (!list.length) throw new TypeError(execMsg('fetch', 'BackgroundFetchManager', 'At least one request must be given.'));
        const reqs = list.map((r) => new Request(r));
        activeOrFail(reg);
        const s = stateOf(reg);
        if (s.fetches.has(key)) throw new TypeError(execMsg('fetch', 'BackgroundFetchManager', 'There already is a registration for the given id.'));
        const o = isObject(options) ? options : {};
        // the downloads never progress: no network path
        const st = {
          id: key, uploadTotal: 0, uploaded: 0, downloadTotal: o.downloadTotal === undefined ? 0 : Number(o.downloadTotal) || 0, downloaded: 0,
          result: '', failureReason: '', recordsAvailable: true, owner: s, records: [],
        };
        st.records = reqs.map((request) => {
          let rejectReady;
          const ready = new Promise((res, rej) => { rejectReady = rej; });
          ready.catch(() => {});
          return new BackgroundFetchRecord(KEY, { request, ready, rejectReady });
        });
        const out = new BackgroundFetchRegistration(KEY, st);
        st.self = out;
        s.fetches.set(key, out);
        return out;
      });
    },
    get(id) {
      return promise(() => {
        const reg = ownerOf(this);
        need(arguments, 1, 'get', 'BackgroundFetchManager');
        return stateOf(reg).fetches.get(String(id));
      });
    },
    getIds() { return promise(() => [...stateOf(ownerOf(this)).fetches.keys()]); },
  });
  iface(BackgroundFetchManager, 'BackgroundFetchManager');

  // the registration's managers, one each
  for (const [k, cls] of [['pushManager', PushManager], ['sync', SyncManager], ['periodicSync', PeriodicSyncManager], ['backgroundFetch', BackgroundFetchManager]]) {
    const get = manager(cls, k);
    Object.defineProperty(SWR.prototype, k, { get: { get [k]() { return apply(get, this, []); } }.__lookupGetter__(k), enumerable: true, configurable: true });
  }
})
