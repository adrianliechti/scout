(function (N) {
  'use strict';
  // Cache API (Service Workers spec: CacheStorage and Cache). The caches are
  // the origin's, in the browser's storage (storage.go), so its pages and
  // service workers share them for the browser's lifetime; an opaque
  // origin's live in the realm.
  const G = globalThis;
  if (typeof Request !== 'function' || typeof Response !== 'function' || !N.responseParts) return;
  const define = (obj, name, value) =>
    Object.defineProperty(obj, name, { value, writable: true, configurable: true, enumerable: false });
  const defineGlobal = (name, value) => define(G, name, value);
  const tag = (cls, name) =>
    Object.defineProperty(cls.prototype, Symbol.toStringTag, { value: name, configurable: true });
  const illegal = () => { throw new TypeError('Illegal constructor'); };
  const KEY = Symbol('key');
  const fetch_ = fetch;
  const promising = (fn) => function (...args) {
    try { return Promise.resolve(fn.apply(this, args)); } catch (e) { return Promise.reject(e); }
  };
  const stripFragment = (u) => u.replace(/#.*$/, '');
  const stripSearch = (u) => u.replace(/\?.*$/, '');
  const toRequest = (r, what) => {
    if (r instanceof Request) return r;
    try { return new Request(r); } catch (e) { throw new TypeError(`Failed to execute '${what}' on 'Cache': ${e.message}`); }
  };
  const isHTTP = (u) => /^https?:/i.test(u);
  const varyNames = (headers) => {
    const v = headers.find((h) => h[0] === 'vary');
    return v ? v[1].split(',').map((s) => s.trim().toLowerCase()).filter(Boolean) : [];
  };
  const headerOf = (list, name) => {
    const vs = list.filter((h) => h[0] === name).map((h) => h[1]);
    return vs.length ? vs.join(', ') : null;
  };

  // https://w3c.github.io/ServiceWorker/#request-matches-cached-item-algorithm
  function matches(query, entry, o) {
    let q = stripFragment(query.url), c = entry.url;
    if (o.ignoreSearch) { q = stripSearch(q); c = stripSearch(c); }
    if (q !== c) return false;
    if (o.ignoreVary) return true;
    for (const name of varyNames(entry.parts.headers)) {
      if (name === '*') return false;
      if (headerOf(query.headers, name) !== headerOf(entry.headers, name)) return false;
    }
    return true;
  }
  const queryOf = (r) => ({ url: r.url, method: r.method, headers: [...r.headers] });
  const options = (o) => (o === undefined || o === null ? {} : {
    ignoreSearch: !!o.ignoreSearch, ignoreMethod: !!o.ignoreMethod, ignoreVary: !!o.ignoreVary,
    cacheName: o.cacheName === undefined ? undefined : String(o.cacheName),
  });
  const respond = (e) => N.responseFromParts(e.parts, e.bytes);

  // Entries are { url, method, headers, parts, bytes }.
  const backed = typeof N.cacheNames === 'function' && N.cacheNames() !== undefined;
  const local = new Map(); // name -> entries, without the browser's storage
  const toStored = (e) => ({ url: e.url, method: e.method, headers: e.headers, parts: e.parts, bytes: e.bytes === null ? null : e.bytes.slice().buffer });
  const fromStored = (s) => ({ url: s.url, method: s.method, headers: s.headers, parts: s.parts, bytes: s.bytes === null ? null : new Uint8Array(s.bytes) });
  const loadCache = (name) => (backed ? (N.cacheGet(name) || []).map(fromStored) : local.get(name) || []);
  const saveCache = (name, list) => { if (backed) N.cacheSet(name, list.map(toStored)); else if (local.has(name)) local.set(name, list); };
  const cacheNames = () => (backed ? N.cacheNames() : [...local.keys()]);
  const cacheHas = (name) => (backed ? N.cacheHas(name) : local.has(name));
  const cacheOpen = (name) => { if (backed) N.cacheOpen(name); else if (!local.has(name)) local.set(name, []); };
  const cacheDelete = (name) => (backed ? N.cacheDelete(name) : local.delete(name));
  const CS = new WeakMap(); // Cache -> its name
  const nameOf = (c) => { const n = CS.get(c); if (n === undefined) throw new TypeError('Illegal invocation'); return n; };
  const entries = (c) => loadCache(nameOf(c));
  function query(list, request, o) {
    if (request === undefined) return list.slice();
    const r = toRequest(request, 'match');
    if (!o.ignoreMethod && r.method !== 'GET') return [];
    const q = queryOf(r);
    return list.filter((e) => matches(q, e, o));
  }
  async function storedOf(request, response, what) {
    if (!(response instanceof Response)) throw new TypeError(`Failed to execute '${what}' on 'Cache': parameter 2 is not of type 'Response'.`);
    const r = toRequest(request, what);
    if (!isHTTP(r.url)) throw new TypeError(`Failed to execute '${what}' on 'Cache': Request scheme '${r.url.split(':')[0]}' is unsupported`);
    if (r.method !== 'GET') throw new TypeError(`Failed to execute '${what}' on 'Cache': Request method '${r.method}' is unsupported`);
    if (response.status === 206) throw new TypeError(`Failed to execute '${what}' on 'Cache': Partial response (status code 206) is unsupported`);
    const parts = N.responseParts(response);
    if (varyNames(parts.headers).includes('*')) throw new TypeError(`Failed to execute '${what}' on 'Cache': Vary header contains *`);
    if (response.bodyUsed || (response.body && response.body.locked)) throw new TypeError(`Failed to execute '${what}' on 'Cache': Response body is already used`);
    const bytes = response.body === null ? null : new Uint8Array(await response.arrayBuffer());
    return { url: stripFragment(r.url), method: 'GET', headers: [...r.headers], parts, bytes };
  }
  function store(list, items) {
    for (const e of items) {
      const q = { url: e.url, method: 'GET', headers: e.headers };
      for (let i = list.length - 1; i >= 0; i--) if (matches(q, list[i], {})) list.splice(i, 1);
      list.push(e);
    }
  }

  class Cache {
    constructor(k) { if (k !== KEY) illegal(); }
  }
  const cacheMethods = {
    match: promising(function (request, o) {
      const found = query(entries(this), request, options(o));
      return found.length ? respond(found[0]) : undefined;
    }),
    matchAll: promising(function (request, o) {
      return query(entries(this), request, options(o)).map(respond);
    }),
    add: promising(function (request) {
      if (arguments.length < 1) throw new TypeError("Failed to execute 'add' on 'Cache': 1 argument required, but only 0 present.");
      return this.addAll([request]);
    }),
    addAll: promising(async function (requests) {
      const name = nameOf(this);
      const reqs = Array.from(requests, (r) => toRequest(r, 'addAll'));
      for (const r of reqs) {
        if (!isHTTP(r.url)) throw new TypeError(`Failed to execute 'addAll' on 'Cache': Request scheme '${r.url.split(':')[0]}' is unsupported`);
        if (r.method !== 'GET') throw new TypeError(`Failed to execute 'addAll' on 'Cache': Request method '${r.method}' is unsupported`);
      }
      const responses = await Promise.all(reqs.map((r) => fetch_.call(G, r)));
      const items = [];
      for (let i = 0; i < reqs.length; i++) {
        const res = responses[i];
        if (res.type === 'error' || !res.ok || res.status === 206) throw new TypeError("Failed to execute 'addAll' on 'Cache': Request failed");
        items.push(await storedOf(reqs[i], res, 'addAll'));
      }
      const list = loadCache(name);
      store(list, items);
      saveCache(name, list);
      return undefined;
    }),
    put: promising(async function (request, response) {
      if (arguments.length < 2) throw new TypeError(`Failed to execute 'put' on 'Cache': 2 arguments required, but only ${arguments.length} present.`);
      const name = nameOf(this);
      const item = await storedOf(request, response, 'put');
      const list = loadCache(name);
      store(list, [item]);
      saveCache(name, list);
      return undefined;
    }),
    delete: promising(function (request, o) {
      const name = nameOf(this);
      const list = loadCache(name);
      const opts = options(o);
      const r = toRequest(request, 'delete');
      if (!opts.ignoreMethod && r.method !== 'GET') return false;
      const q = queryOf(r);
      let removed = false;
      for (let i = list.length - 1; i >= 0; i--) if (matches(q, list[i], opts)) { list.splice(i, 1); removed = true; }
      if (removed) saveCache(name, list);
      return removed;
    }),
    keys: promising(function (request, o) {
      return query(entries(this), request, options(o)).map((e) => new Request(e.url, { headers: e.headers }));
    }),
  };
  for (const [k, fn] of Object.entries(cacheMethods)) define(Cache.prototype, k, fn);
  tag(Cache, 'Cache');

  const cacheObjects = new Map(); // name -> this realm's Cache
  const cacheObject = (name) => {
    let c = cacheObjects.get(name);
    if (!c) { c = new Cache(KEY); CS.set(c, name); cacheObjects.set(name, c); }
    return c;
  };
  class CacheStorage {
    constructor(k) { if (k !== KEY) illegal(); }
  }
  const storageMethods = {
    match: promising(function (request, o) {
      const opts = options(o);
      if (opts.cacheName !== undefined) {
        return cacheHas(opts.cacheName) ? cacheObject(opts.cacheName).match(request, o) : undefined;
      }
      for (const name of cacheNames()) {
        const found = query(loadCache(name), request, opts);
        if (found.length) return respond(found[0]);
      }
      return undefined;
    }),
    has: promising(function (name) { return cacheHas(String(name)); }),
    open: promising(function (name) {
      name = String(name);
      cacheOpen(name);
      return cacheObject(name);
    }),
    delete: promising(function (name) {
      name = String(name);
      cacheObjects.delete(name);
      return cacheDelete(name);
    }),
    keys: promising(function () { return cacheNames(); }),
  };
  for (const [k, fn] of Object.entries(storageMethods)) define(CacheStorage.prototype, k, fn);
  tag(CacheStorage, 'CacheStorage');

  defineGlobal('Cache', Cache);
  defineGlobal('CacheStorage', CacheStorage);
  const caches = new CacheStorage(KEY);
  Object.defineProperty(G, 'caches', { get: N.nativeFn ? N.nativeFn(() => caches) : () => caches, enumerable: true, configurable: true });
})
