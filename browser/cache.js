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
  const toRequest = (r, what) => {
    if (r instanceof Request) return r;
    try { return new Request(r); } catch (e) { throw new TypeError(`Failed to execute '${what}' on 'Cache': ${e.message}`); }
  };
  const isHTTP = (u) => /^https?:/i.test(u);
  const options = (o) => (o === undefined || o === null ? {} : {
    ignoreSearch: !!o.ignoreSearch, ignoreMethod: !!o.ignoreMethod, ignoreVary: !!o.ignoreVary,
    cacheName: o.cacheName === undefined ? undefined : String(o.cacheName),
  });
  const respond = (e) => N.responseFromParts(e.parts, e.bytes === null ? null : new Uint8Array(e.bytes));
  const CS = new WeakMap(); // Cache -> its name
  const nameOf = (c) => { const n = CS.get(c); if (n === undefined) throw new TypeError('Illegal invocation'); return n; };

  // Match in the origin's store. Only selected responses need a copy of
  // their body in this realm, and keys and deletions need none.
  function query(name, request, o, mode) {
    if (request === undefined && mode !== 'delete') return N.cacheQuery(name, null, mode);
    const r = toRequest(request, mode === 'delete' ? 'delete' : 'match');
    if (!o.ignoreMethod && r.method !== 'GET') return mode === 'delete' ? false : [];
    return N.cacheQuery(name, { url: stripFragment(r.url), headers: [...r.headers],
      ignoreSearch: o.ignoreSearch, ignoreVary: o.ignoreVary }, mode);
  }
  async function storedOf(request, response, what) {
    if (!(response instanceof Response)) throw new TypeError(`Failed to execute '${what}' on 'Cache': parameter 2 is not of type 'Response'.`);
    const r = toRequest(request, what);
    if (!isHTTP(r.url)) throw new TypeError(`Failed to execute '${what}' on 'Cache': Request scheme '${r.url.split(':')[0]}' is unsupported`);
    if (r.method !== 'GET') throw new TypeError(`Failed to execute '${what}' on 'Cache': Request method '${r.method}' is unsupported`);
    if (response.status === 206) throw new TypeError(`Failed to execute '${what}' on 'Cache': Partial response (status code 206) is unsupported`);
    const parts = N.responseParts(response);
    if (parts.headers.some(([name, value]) => name === 'vary' && value.split(',').some(v => v.trim() === '*'))) {
      throw new TypeError(`Failed to execute '${what}' on 'Cache': Vary header contains *`);
    }
    if (response.bodyUsed || (response.body && response.body.locked)) throw new TypeError(`Failed to execute '${what}' on 'Cache': Response body is already used`);
    const bytes = response.body === null ? null : await response.arrayBuffer();
    return { url: stripFragment(r.url), method: 'GET', headers: [...r.headers], parts, bytes };
  }
  class Cache {
    constructor(k) { if (k !== KEY) illegal(); }
  }
  const cacheMethods = {
    match: promising(function (request, o) {
      const found = query(nameOf(this), request, options(o), 'first');
      return found.length ? respond(found[0]) : undefined;
    }),
    matchAll: promising(function (request, o) {
      return query(nameOf(this), request, options(o), 'all').map(respond);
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
      N.cachePut(name, items);
      return undefined;
    }),
    put: promising(async function (request, response) {
      if (arguments.length < 2) throw new TypeError(`Failed to execute 'put' on 'Cache': 2 arguments required, but only ${arguments.length} present.`);
      const name = nameOf(this);
      const item = await storedOf(request, response, 'put');
      N.cachePut(name, [item]);
      return undefined;
    }),
    delete: promising(function (request, o) {
      return query(nameOf(this), request, options(o), 'delete');
    }),
    keys: promising(function (request, o) {
      return query(nameOf(this), request, options(o), 'keys').map((e) => new Request(e.url, { headers: e.headers }));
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
        return N.cacheHas(opts.cacheName) ? cacheObject(opts.cacheName).match(request, o) : undefined;
      }
      for (const name of N.cacheNames()) {
        const found = query(name, request, opts, 'first');
        if (found.length) return respond(found[0]);
      }
      return undefined;
    }),
    has: promising(function (name) { return N.cacheHas(String(name)); }),
    open: promising(function (name) {
      name = String(name);
      N.cacheOpen(name);
      return cacheObject(name);
    }),
    delete: promising(function (name) {
      name = String(name);
      cacheObjects.delete(name);
      return N.cacheDelete(name);
    }),
    keys: promising(function () { return N.cacheNames(); }),
  };
  for (const [k, fn] of Object.entries(storageMethods)) define(CacheStorage.prototype, k, fn);
  tag(CacheStorage, 'CacheStorage');

  defineGlobal('Cache', Cache);
  defineGlobal('CacheStorage', CacheStorage);
  const caches = new CacheStorage(KEY);
  Object.defineProperty(G, 'caches', { get: N.nativeFn ? N.nativeFn(() => caches) : () => caches, enumerable: true, configurable: true });
})
