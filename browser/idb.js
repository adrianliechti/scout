(function (N) {
  'use strict';
  // IndexedDB (W3C Indexed Database API 3.0). The databases of an origin live
  // in the browser's storage of the origin (storage.go), for the browser's
  // lifetime: a realm loads a database when it opens it and sends the
  // changes of each committed transaction back, so the data outlives the
  // document and the browser's other pages see it. Without that storage (an
  // opaque origin) databases live in the realm. Requests run in order inside their
  // transaction, one per task; a transaction stays active until the task that
  // created it (or that delivered one of its events) has finished, including
  // its microtasks, and commits once it is inactive with nothing left to run.
  const G = globalThis;
  const define = (obj, name, value) =>
    Object.defineProperty(obj, name, { value, writable: true, configurable: true, enumerable: false });
  const tag = (cls, name) =>
    Object.defineProperty(cls.prototype, Symbol.toStringTag, { value: name, configurable: true });
  const hasOwn = (o, k) => Object.prototype.hasOwnProperty.call(o, k);
  const setTimer = setTimeout;
  const task = (fn) => { setTimer.call(G, fn, 0); };
  const ETP = EventTarget.prototype;
  const addListener = ETP.addEventListener;
  const removeListener = ETP.removeEventListener;
  const dispatchEvent = ETP.dispatchEvent;
  const setParent = (child, parent) => N.setEventParent(child, parent);
  const err = (name, msg) => new DOMException(msg, name);
  const KEY = Symbol('IndexedDB');
  const MAX_SAFE = 2 ** 53;

  // Internal state of every IndexedDB object, with a brand for this checks.
  const S = new WeakMap();
  const st = (o, kind) => {
    const s = o !== null && typeof o === 'object' ? S.get(o) : undefined;
    if (!s || (kind && s.kind !== kind && !(kind === 'request' && s.kind === 'open') && !(kind === 'cursor' && s.kind === 'cursorv'))) {
      throw new TypeError('Illegal invocation');
    }
    return s;
  };
  const construct = (token) => { if (token !== KEY) throw new TypeError('Illegal constructor'); };

  // ------------------------------------------------------------ DOMStringList
  const stringLists = new WeakMap();
  const listOf = (o) => { const l = stringLists.get(o); if (!l) throw new TypeError('Illegal invocation'); return l; };
  class DOMStringList {
    constructor(token, list) {
      construct(token);
      list = Array.from(list || [], String);
      stringLists.set(this, list);
      list.forEach((s, i) => Object.defineProperty(this, i, { value: s, enumerable: true }));
    }
    get length() { return listOf(this).length; }
    item(i) { const l = listOf(this); i = Number(i) >>> 0; return i < l.length ? l[i] : null; }
    contains(s) { return listOf(this).includes(String(s)); }
    [Symbol.iterator]() { return listOf(this).values(); }
  }
  tag(DOMStringList, 'DOMStringList');
  const stringList = (names) => new DOMStringList(KEY, names);
  N.stringList = stringList; // location.ancestorOrigins

  // ------------------------------------------------------------ events
  // Event handler attributes, registered as listeners when first set.
  const handlers = new WeakMap();
  function defineHandlers(proto, types) {
    for (const type of types) {
      Object.defineProperty(proto, 'on' + type, {
        get() { const m = handlers.get(this); return (m && m[type] && m[type].fn) || null; },
        set(fn) {
          let m = handlers.get(this);
          if (!m) handlers.set(this, (m = {}));
          const val = typeof fn === 'function' || (fn !== null && typeof fn === 'object') ? fn : null;
          let h = m[type];
          if (h) { h.fn = val; return; }
          if (val === null) return;
          h = m[type] = { fn: val };
          addListener.call(this, type, function (ev) {
            if (typeof h.fn !== 'function') return;
            const r = h.fn.call(this, ev);
            if (r === false) ev.preventDefault();
          });
        },
        configurable: true, enumerable: true,
      });
    }
  }

  // Dispatches ev at target and reports whether a listener threw (the
  // engine reports listener exceptions to the window as error events).
  function fire(target, ev) {
    let threw = false;
    const onError = (e) => { if (e instanceof ErrorEvent) threw = true; };
    addListener.call(G, 'error', onError, true);
    let notCanceled;
    try { notCanceled = dispatchEvent.call(target, ev); } finally { removeListener.call(G, 'error', onError, true); }
    return { notCanceled, threw };
  }

  class IDBVersionChangeEvent extends Event {
    #oldVersion; #newVersion;
    constructor(type, init) {
      if (arguments.length < 1) throw new TypeError("Failed to construct 'IDBVersionChangeEvent': 1 argument required, but only 0 present.");
      init = init === undefined || init === null ? {} : init;
      super(type, init);
      this.#oldVersion = init.oldVersion === undefined ? 0 : enforceRange(init.oldVersion, MAX_SAFE - 1, 'oldVersion');
      this.#newVersion = init.newVersion === undefined || init.newVersion === null ? null : enforceRange(init.newVersion, MAX_SAFE - 1, 'newVersion');
    }
    get oldVersion() { return this.#oldVersion; }
    get newVersion() { return this.#newVersion; }
  }
  tag(IDBVersionChangeEvent, 'IDBVersionChangeEvent');
  const versionEvent = (type, oldVersion, newVersion) => new IDBVersionChangeEvent(type, { oldVersion, newVersion });

  // ------------------------------------------------------------ conversions
  function enforceRange(v, max, what) {
    const x = Number(v);
    if (!Number.isFinite(x)) throw new TypeError(`Value of '${what}' is not a finite number.`);
    const t = Math.trunc(x);
    if (t < 0 || t > max) throw new TypeError(`Value of '${what}' is outside the valid range.`);
    return t;
  }
  const DIRECTIONS = ['next', 'nextunique', 'prev', 'prevunique'];
  function direction(d) {
    if (d === undefined) return 'next';
    d = String(d);
    if (!DIRECTIONS.includes(d)) throw new TypeError(`The provided value '${d}' is not a valid enum value of type IDBCursorDirection.`);
    return d;
  }

  // ------------------------------------------------------------ keys
  // Keys are {t, v}: t orders the types (number < date < string < binary <
  // array); v is the number, time value, string, Uint8Array or key array.
  const NUM = 1, DATE = 2, STR = 3, BIN = 4, ARR = 5;
  function toKey(input, seen) {
    switch (typeof input) {
      case 'number': return Number.isNaN(input) ? null : { t: NUM, v: input };
      case 'string': return { t: STR, v: input };
      case 'object': break;
      default: return null;
    }
    if (input === null) return null;
    if (input instanceof Date) { const ms = input.getTime(); return Number.isNaN(ms) ? null : { t: DATE, v: ms }; }
    if (input instanceof ArrayBuffer) return detached(input) ? null : { t: BIN, v: new Uint8Array(input.slice(0)) };
    if (ArrayBuffer.isView(input)) {
      if (detached(input.buffer)) return null;
      return { t: BIN, v: new Uint8Array(input.buffer.slice(input.byteOffset, input.byteOffset + input.byteLength)) };
    }
    if (Array.isArray(input)) {
      seen = seen || new Set();
      if (seen.has(input)) return null;
      seen.add(input);
      const out = [];
      const len = input.length;
      for (let i = 0; i < len; i++) {
        if (!hasOwn(input, i)) return null;
        const k = toKey(input[i], seen);
        if (!k) return null;
        out.push(k);
      }
      return { t: ARR, v: out };
    }
    return null;
  }
  function detached(buf) {
    if (typeof buf.detached === 'boolean') return buf.detached;
    try { new Uint8Array(buf); return false; } catch (e) { return true; }
  }
  // "Potentially valid key range": a key range or a value of a key type,
  // valid or not (an invalid one is then a DataError, not a dictionary).
  function keyTyped(v) {
    return v instanceof IDBKeyRange || typeof v === 'number' || typeof v === 'string' || v instanceof Date ||
      v instanceof ArrayBuffer || ArrayBuffer.isView(v) || Array.isArray(v);
  }
  function mustKey(v) {
    const k = toKey(v);
    if (!k) throw err('DataError', 'The parameter is not a valid key.');
    return k;
  }
  function cmp(a, b) {
    if (a.t !== b.t) return a.t < b.t ? -1 : 1;
    switch (a.t) {
      case BIN: {
        const x = a.v, y = b.v, n = Math.min(x.length, y.length);
        for (let i = 0; i < n; i++) if (x[i] !== y[i]) return x[i] < y[i] ? -1 : 1;
        return x.length === y.length ? 0 : x.length < y.length ? -1 : 1;
      }
      case ARR: {
        const x = a.v, y = b.v, n = Math.min(x.length, y.length);
        for (let i = 0; i < n; i++) { const c = cmp(x[i], y[i]); if (c) return c; }
        return x.length === y.length ? 0 : x.length < y.length ? -1 : 1;
      }
      default:
        return a.v === b.v ? 0 : a.v < b.v ? -1 : 1;
    }
  }
  function keyValue(k) {
    switch (k.t) {
      case NUM: case STR: return k.v;
      case DATE: return new Date(k.v);
      case BIN: return k.v.slice().buffer;
      default: return k.v.map(keyValue);
    }
  }

  // ------------------------------------------------------------ key paths
  const FAIL = Symbol('failure');
  const identRe = /^[A-Za-z_$ª-￿][\w$ª-￿]*$/;
  function validKeyPath(kp) {
    if (typeof kp === 'string') return kp === '' || kp.split('.').every((p) => identRe.test(p));
    if (Array.isArray(kp)) return kp.length > 0 && kp.every((p) => typeof p === 'string' && validKeyPath(p));
    return false;
  }
  function normalizeKeyPath(kp) {
    if (kp === null || kp === undefined) return null;
    if (typeof kp === 'object' && typeof kp[Symbol.iterator] === 'function') return Array.from(kp, String);
    return String(kp);
  }
  function evalKeyPath(value, kp) {
    if (Array.isArray(kp)) {
      const out = [];
      for (const p of kp) { const v = evalKeyPath(value, p); if (v === FAIL) return FAIL; out.push(v); }
      return out;
    }
    if (kp === '') return value;
    for (const id of kp.split('.')) {
      if (typeof value === 'string' && id === 'length') value = value.length;
      else if (typeof Blob === 'function' && value instanceof Blob && (id === 'size' || id === 'type')) value = value[id];
      else if (typeof File === 'function' && value instanceof File && (id === 'name' || id === 'lastModified')) value = value[id];
      else if (value === null || typeof value !== 'object') return FAIL;
      else if (!hasOwn(value, id)) return FAIL;
      else value = value[id];
    }
    return value;
  }
  // Extracts a key: a key, FAIL (no value at the path) or null (invalid key).
  function extractKey(value, kp) {
    const r = evalKeyPath(value, kp);
    return r === FAIL ? FAIL : toKey(r);
  }
  function canInject(value, kp) {
    const ids = kp.split('.');
    ids.pop();
    for (const id of ids) {
      if (value === null || typeof value !== 'object') return false;
      if (!hasOwn(value, id)) return true;
      value = value[id];
    }
    return value !== null && typeof value === 'object';
  }
  function inject(value, kp, key) {
    const ids = kp.split('.');
    const last = ids.pop();
    for (const id of ids) {
      if (!hasOwn(value, id)) Object.defineProperty(value, id, { value: {}, writable: true, enumerable: true, configurable: true });
      value = value[id];
    }
    Object.defineProperty(value, last, { value: key, writable: true, enumerable: true, configurable: true });
  }
  // Keys an index holds for a stored value.
  function indexKeys(idx, value) {
    let r;
    try { r = evalKeyPath(value, idx.keyPath); } catch (e) { return []; }
    if (r === FAIL) return [];
    if (idx.multiEntry && Array.isArray(r)) {
      const out = [];
      for (let i = 0; i < r.length; i++) {
        const k = hasOwn(r, i) ? toKey(r[i]) : null;
        if (k && !out.some((x) => cmp(x, k) === 0)) out.push(k);
      }
      return out;
    }
    const k = toKey(r);
    return k ? [k] : [];
  }

  // ------------------------------------------------------------ key ranges
  const UNBOUNDED = { lower: undefined, upper: undefined, lowerOpen: false, upperOpen: false };
  const ranges = new WeakMap();
  class IDBKeyRange {
    constructor(token, r) { construct(token); ranges.set(this, r); }
    get lower() { const r = rangeOf(this); return r.lower === undefined ? undefined : keyValue(r.lower); }
    get upper() { const r = rangeOf(this); return r.upper === undefined ? undefined : keyValue(r.upper); }
    get lowerOpen() { return rangeOf(this).lowerOpen; }
    get upperOpen() { return rangeOf(this).upperOpen; }
    includes(key) {
      const r = rangeOf(this);
      if (arguments.length < 1) throw new TypeError("Failed to execute 'includes' on 'IDBKeyRange': 1 argument required, but only 0 present.");
      return inRange(r, mustKey(key));
    }
    static only(value) { const k = mustKey(value); return new IDBKeyRange(KEY, { lower: k, upper: k, lowerOpen: false, upperOpen: false }); }
    static lowerBound(lower, open = false) {
      return new IDBKeyRange(KEY, { lower: mustKey(lower), upper: undefined, lowerOpen: !!open, upperOpen: true });
    }
    static upperBound(upper, open = false) {
      return new IDBKeyRange(KEY, { lower: undefined, upper: mustKey(upper), lowerOpen: true, upperOpen: !!open });
    }
    static bound(lower, upper, lowerOpen = false, upperOpen = false) {
      const l = mustKey(lower), u = mustKey(upper);
      const c = cmp(l, u);
      if (c > 0 || (c === 0 && (lowerOpen || upperOpen))) throw err('DataError', 'The lower key is greater than the upper key.');
      return new IDBKeyRange(KEY, { lower: l, upper: u, lowerOpen: !!lowerOpen, upperOpen: !!upperOpen });
    }
  }
  tag(IDBKeyRange, 'IDBKeyRange');
  function rangeOf(o) { const r = ranges.get(o); if (!r) throw new TypeError('Illegal invocation'); return r; }
  function inRange(r, k) {
    if (r.lower !== undefined) { const c = cmp(r.lower, k); if (c > 0 || (c === 0 && r.lowerOpen)) return false; }
    if (r.upper !== undefined) { const c = cmp(r.upper, k); if (c < 0 || (c === 0 && r.upperOpen)) return false; }
    return true;
  }
  function toRange(query, nullDisallowed) {
    if (query instanceof IDBKeyRange) return rangeOf(query);
    if (query === undefined || query === null) {
      if (nullDisallowed) throw err('DataError', 'No key or key range specified.');
      return UNBOUNDED;
    }
    const k = mustKey(query);
    return { lower: k, upper: k, lowerOpen: false, upperOpen: false };
  }

  // ------------------------------------------------------------ sorted lists
  // First index whose element satisfies pred (pred is false, then true).
  function firstIdx(arr, pred) {
    let lo = 0, hi = arr.length;
    while (lo < hi) { const m = (lo + hi) >> 1; if (pred(arr[m])) hi = m; else lo = m + 1; }
    return lo;
  }
  // Last index whose element satisfies pred (pred is true, then false), or -1.
  function lastIdx(arr, pred) { return firstIdx(arr, (x) => !pred(x)) - 1; }
  const entryCmp = (a, b) => cmp(a.key, b.key) || cmp(a.pk, b.pk);
  function recordIdx(store, key) {
    const recs = store.records;
    const i = firstIdx(recs, (r) => cmp(r.key, key) >= 0);
    return i < recs.length && cmp(recs[i].key, key) === 0 ? i : -1;
  }
  function insertEntry(idx, key, pk) {
    const e = { key, pk };
    const i = firstIdx(idx.entries, (x) => entryCmp(x, e) >= 0);
    idx.entries.splice(i, 0, e);
  }
  function removeEntry(idx, key, pk) {
    const e = { key, pk };
    const i = firstIdx(idx.entries, (x) => entryCmp(x, e) >= 0);
    if (i < idx.entries.length && entryCmp(idx.entries[i], e) === 0) idx.entries.splice(i, 1);
  }
  // Index range [start, end) of the elements of a list sorted by keyOf that
  // fall in range r.
  function rangeBounds(arr, r, keyOf) {
    let start = 0, end = arr.length;
    if (r.lower !== undefined) {
      start = r.lowerOpen ? firstIdx(arr, (x) => cmp(keyOf(x), r.lower) > 0) : firstIdx(arr, (x) => cmp(keyOf(x), r.lower) >= 0);
    }
    if (r.upper !== undefined) {
      end = r.upperOpen ? firstIdx(arr, (x) => cmp(keyOf(x), r.upper) >= 0) : firstIdx(arr, (x) => cmp(keyOf(x), r.upper) > 0);
    }
    return [start, Math.max(start, end)];
  }
  const recKey = (r) => r.key;

  // Selects the elements of a sorted list in range r, in direction dir
  // (unique directions keep the first element of each run of equal keys),
  // at most count of them (0: all).
  function select(arr, r, dir, count, keyOf) {
    const [start, end] = rangeBounds(arr, r, keyOf);
    const out = [];
    const unique = dir === 'nextunique' || dir === 'prevunique';
    if (dir === 'next' || dir === 'nextunique') {
      for (let i = start; i < end && (!count || out.length < count); i++) {
        if (unique && i > start && cmp(keyOf(arr[i]), keyOf(arr[i - 1])) === 0) continue;
        out.push(arr[i]);
      }
    } else {
      for (let i = end - 1; i >= start && (!count || out.length < count); i--) {
        if (unique) {
          // the first element of the run of equal keys
          let j = i;
          while (j > start && cmp(keyOf(arr[j - 1]), keyOf(arr[i])) === 0) j--;
          out.push(arr[j]);
          i = j;
        } else out.push(arr[i]);
      }
    }
    return out;
  }

  // ------------------------------------------------------------ data model
  const databases = new Map(); // name -> database
  const connectionQueues = new Map(); // name -> pending open/delete operations

  // gen is the backend generation the realm's copy matches (-1: none there
  // yet, null: stale); sid identifies a store across renames.
  const newDatabase = (name) => ({ name, version: 0, stores: new Map(), connections: new Set(), waiters: [], txs: [], gen: -1, nextSid: 1 });
  const newStore = (name, keyPath, autoIncrement, sid) =>
    ({ name, keyPath, autoIncrement, current: 1, records: [], indexes: new Map(), deleted: false, sid });
  const newIndex = (store, name, keyPath, unique, multiEntry) =>
    ({ store, name, keyPath, unique, multiEntry, entries: [], ready: false, deleted: false });

  // ------------------------------------------------------------ backend
  const hasBackend = () => typeof N.idbGen === 'function' && typeof N.storableEncode === 'function' && N.idbGen('') !== undefined;
  // Keys travel as [type, value] (binary as an ArrayBuffer); records are
  // named by a canonical string of the key (equal keys, equal strings).
  const keyEnc = (k) => (k.t === BIN ? [BIN, k.v.slice().buffer] : k.t === ARR ? [ARR, k.v.map(keyEnc)] : [k.t, k.v]);
  const keyDec = (e) => (e[0] === BIN ? { t: BIN, v: new Uint8Array(e[1]) } : e[0] === ARR ? { t: ARR, v: e[1].map(keyDec) } : { t: e[0], v: e[1] });
  const hex = (u) => { let s = ''; for (let i = 0; i < u.length; i++) s += (u[i] < 16 ? '0' : '') + u[i].toString(16); return s; };
  const keyJ = (k) => (k.t === BIN ? [BIN, hex(k.v)] : k.t === ARR ? [ARR, k.v.map(keyJ)] : [k.t, k.t === STR ? k.v : String(k.v)]);
  const keyStr = (k) => JSON.stringify(keyJ(k));
  const schemaOf = (db) => [...db.stores.values()].filter((s) => !s.deleted).map((s) => ({
    sid: s.sid, name: s.name, keyPath: s.keyPath, autoIncrement: s.autoIncrement,
    indexes: [...s.indexes.values()].filter((i) => !i.deleted).map((i) => ({ name: i.name, keyPath: i.keyPath, unique: i.unique, multiEntry: i.multiEntry })),
  }));
  // Replaces db's data with the backend's, keeping the store and index
  // objects that remain (handles of transactions not started hold them).
  function applyLoad(db, data) {
    const bySid = new Map();
    for (const s of db.stores.values()) bySid.set(s.sid, s);
    const stores = new Map();
    for (const s of data.stores) {
      const sp = s.spec;
      let store = bySid.get(sp.sid);
      bySid.delete(sp.sid);
      if (!store) store = newStore(sp.name, sp.keyPath, sp.autoIncrement, sp.sid);
      store.name = sp.name;
      store.deleted = false;
      store.current = s.current;
      const recs = s.records.map((r) => ({ key: keyDec(r[0]), value: N.storableDecode(r[1]) }));
      recs.sort((a, b) => cmp(a.key, b.key));
      store.records = recs;
      const indexes = new Map();
      for (const ix of sp.indexes) {
        const idx = store.indexes.get(ix.name) || newIndex(store, ix.name, ix.keyPath, ix.unique, ix.multiEntry);
        const entries = [];
        for (const r of recs) for (const k of indexKeys(idx, r.value)) entries.push({ key: k, pk: r.key });
        entries.sort(entryCmp);
        idx.entries = entries;
        idx.ready = true;
        idx.deleted = false;
        indexes.set(ix.name, idx);
      }
      for (const [n, i] of store.indexes) if (!indexes.has(n)) i.deleted = true;
      store.indexes = indexes;
      stores.set(sp.name, store);
    }
    for (const s of bySid.values()) { s.deleted = true; for (const i of s.indexes.values()) i.deleted = true; }
    db.stores = stores;
    db.version = data.version;
    db.nextSid = data.nextSid;
    db.gen = data.gen;
  }
  // The realm's copy of database name, made current with the backend
  // unless a transaction of the realm is using it.
  function syncDatabase(name) {
    let db = databases.get(name);
    if (!hasBackend()) return db;
    const gen = N.idbGen(name);
    if (db && (db.gen === gen || db.txs.length)) return db;
    if (gen < 0) {
      // gone from the backend (deleted by another page): a copy still open
      // here stays until its connections close
      if (db && db.version > 0 && !db.connections.size) { databases.delete(name); db = undefined; }
      return db;
    }
    if (!db) { db = newDatabase(name); databases.set(name, db); }
    applyLoad(db, N.idbLoad(name));
    return db;
  }
  // Sends what a committing transaction changed to the backend: its stores'
  // new and removed records (the records are sorted by key, so the old and
  // new lists are walked together), and the schema after an upgrade.
  function persist(tx) {
    if (!hasBackend() || (tx.mode === 'readonly' && !tx.upgrade)) return;
    const db = tx.db;
    const stores = [];
    for (const [store, snap] of tx.snaps) {
      if (store.deleted) continue;
      const puts = [], dels = [], a = snap.records, b = store.records;
      const put = (r) => puts.push([keyStr(r.key), keyEnc(r.key), N.storableEncode(r.value)]);
      let i = 0, j = 0;
      while (i < a.length || j < b.length) {
        const c = i >= a.length ? 1 : j >= b.length ? -1 : cmp(a[i].key, b[j].key);
        if (c < 0) dels.push(keyStr(a[i++].key));
        else if (c > 0) put(b[j++]);
        else { if (a[i] !== b[j]) put(b[j]); i++; j++; }
      }
      stores.push({ sid: store.sid, current: store.current, puts, dels });
    }
    if (!stores.length && !tx.upgrade) return;
    const before = N.idbGen(db.name);
    const gen = N.idbCommit(db.name, { version: db.version, nextSid: db.nextSid, schema: tx.upgrade ? schemaOf(db) : null, stores });
    // another page's commit in between: this copy misses it, reload later
    db.gen = before === db.gen ? gen : null;
  }

  // Saves a store's data before a transaction first changes it.
  function touch(tx, store) {
    if (tx.snaps.has(store)) return;
    const indexes = new Map();
    for (const idx of store.indexes.values()) indexes.set(idx, { entries: idx.entries.slice(), ready: idx.ready });
    tx.snaps.set(store, { records: store.records.slice(), current: store.current, indexes });
  }
  function revertData(tx) {
    for (const [store, snap] of tx.snaps) {
      store.records = snap.records;
      store.current = snap.current;
      for (const [idx, s] of snap.indexes) { idx.entries = s.entries; idx.ready = s.ready; }
    }
    tx.snaps = new Map();
  }
  function snapshotSchema(db) {
    const stores = new Map();
    for (const s of db.stores.values()) {
      const inames = new Map();
      for (const i of s.indexes.values()) inames.set(i, i.name);
      stores.set(s, { name: s.name, indexes: new Map(s.indexes), inames });
    }
    return { version: db.version, stores: new Map(db.stores), info: stores };
  }
  function revertSchema(tx) {
    const db = tx.db, snap = tx.upgrade;
    for (const s of db.stores.values()) {
      if (!snap.info.has(s)) { s.deleted = true; for (const i of s.indexes.values()) i.deleted = true; }
    }
    for (const [s, info] of snap.info) {
      for (const i of s.indexes.values()) if (!info.inames.has(i)) i.deleted = true;
      s.name = info.name;
      s.deleted = false;
      s.indexes = info.indexes;
      for (const [i, n] of info.inames) { i.name = n; i.deleted = false; }
    }
    db.stores = snap.stores;
    db.version = snap.version;
    tx.conn.version = snap.version;
    if (db.version === 0 && databases.get(db.name) === db) databases.delete(db.name);
  }

  // Stores a record (the "store a record into an object store" operation).
  function storeRecord(tx, store, value, key, noOverwrite) {
    touch(tx, store);
    if (store.autoIncrement) {
      if (key === undefined) {
        if (store.current > MAX_SAFE) throw err('ConstraintError', 'The key generator has reached its maximum value.');
        key = { t: NUM, v: store.current };
        store.current++;
        if (store.keyPath !== null) inject(value, store.keyPath, key.v);
      } else if (key.t === NUM) {
        const v = Math.min(Math.floor(key.v), MAX_SAFE);
        // 2^53 + 1 isn't a double: past the maximum the generator is spent.
        if (v >= store.current) store.current = v >= MAX_SAFE ? Infinity : v + 1;
      }
    }
    const i = firstIdx(store.records, (r) => cmp(r.key, key) >= 0);
    const exists = i < store.records.length && cmp(store.records[i].key, key) === 0;
    if (exists && noOverwrite) throw err('ConstraintError', 'Key already exists in the object store.');
    const updates = [];
    for (const idx of store.indexes.values()) {
      if (!idx.ready) continue;
      const keys = indexKeys(idx, value);
      if (idx.unique) {
        for (const k of keys) {
          const j = firstIdx(idx.entries, (e) => cmp(e.key, k) >= 0);
          for (let x = j; x < idx.entries.length && cmp(idx.entries[x].key, k) === 0; x++) {
            if (cmp(idx.entries[x].pk, key) !== 0) {
              throw err('ConstraintError', `Unable to add key to index '${idx.name}': at least one key does not satisfy the uniqueness requirements.`);
            }
          }
        }
      }
      updates.push([idx, keys]);
    }
    if (exists) {
      removeIndexEntries(store, store.records[i]);
      store.records[i] = { key, value };
    } else {
      store.records.splice(i, 0, { key, value });
    }
    for (const [idx, keys] of updates) for (const k of keys) insertEntry(idx, k, key);
    return keyValue(key);
  }
  function removeIndexEntries(store, rec) {
    for (const idx of store.indexes.values()) {
      if (!idx.ready) continue;
      for (const k of indexKeys(idx, rec.value)) removeEntry(idx, k, rec.key);
    }
  }
  function deleteRecords(tx, store, range) {
    touch(tx, store);
    const [start, end] = rangeBounds(store.records, range, recKey);
    for (let i = start; i < end; i++) removeIndexEntries(store, store.records[i]);
    store.records.splice(start, end - start);
  }
  function clearStore(tx, store) {
    touch(tx, store);
    store.records = [];
    for (const idx of store.indexes.values()) idx.entries = [];
  }
  function populateIndex(tx, idx) {
    const store = idx.store;
    if (idx.deleted || store.deleted || tx.state === 'finished') return;
    touch(tx, store);
    const entries = [];
    for (const r of store.records) for (const k of indexKeys(idx, r.value)) entries.push({ key: k, pk: r.key });
    entries.sort(entryCmp);
    if (idx.unique) {
      for (let i = 1; i < entries.length; i++) {
        if (cmp(entries[i].key, entries[i - 1].key) === 0) {
          abortTransaction(tx, err('ConstraintError', `Unable to create index '${idx.name}': the existing records violate its uniqueness constraint.`));
          return;
        }
      }
    }
    idx.entries = entries;
    idx.ready = true;
  }
  const recordValue = (store, pk) => {
    const i = recordIdx(store, pk);
    return i < 0 ? undefined : structuredClone(store.records[i].value);
  };

  // ------------------------------------------------------------ transactions
  function newTransaction(conn, names, mode, durability) {
    const obj = new IDBTransaction(KEY);
    const tx = {
      kind: 'transaction', obj, conn, db: conn.db, names, mode, durability, state: 'active',
      started: false, queue: [], requests: [], handles: new Map(), snaps: new Map(), error: null,
      pumpScheduled: false, deactivateScheduled: false, finishScheduled: false, upgrade: null, onFinish: null,
    };
    S.set(obj, tx);
    setParent(obj, conn.obj);
    conn.txs.add(tx);
    conn.db.txs.push(tx);
    scheduleDeactivate(tx);
    return tx;
  }
  const overlaps = (a, b) => a.upgrade || b.upgrade || [...a.names].some((n) => b.names.has(n));
  function startTransactions(db) {
    const live = db.txs;
    for (let i = 0; i < live.length; i++) {
      const tx = live[i];
      if (tx.started || tx.state === 'finished') continue;
      let blocked = false;
      for (let j = 0; j < i && !blocked; j++) {
        const o = live[j];
        if (o.state !== 'finished' && overlaps(o, tx) && (o.mode !== 'readonly' || tx.mode !== 'readonly')) blocked = true;
      }
      if (!blocked) {
        tx.started = true;
        kick(tx);
      }
    }
  }
  function scheduleDeactivate(tx) {
    if (tx.deactivateScheduled) return;
    tx.deactivateScheduled = true;
    task(() => {
      tx.deactivateScheduled = false;
      if (tx.state === 'active') tx.state = 'inactive';
      kick(tx);
    });
  }
  // Runs what an inactive (or committing) transaction has queued, or commits
  // it. Requests made while it is active wait until the current task is over,
  // like results coming back from a database backend.
  function kick(tx) {
    if (tx.state === 'active' || tx.state === 'finished') return;
    if (tx.queue.length) schedulePump(tx);
    else maybeFinish(tx);
  }
  function schedulePump(tx) {
    if (tx.pumpScheduled || !tx.started || tx.state === 'finished') return;
    tx.pumpScheduled = true;
    task(() => pump(tx));
  }
  // Commits a transaction that is inactive (or committing) with nothing
  // left to run.
  function maybeFinish(tx) {
    if (!tx.started || tx.queue.length || tx.pumpScheduled || tx.state === 'finished') return;
    if (tx.state === 'inactive') tx.state = 'committing';
    if (tx.state !== 'committing' || tx.finishScheduled) return;
    tx.finishScheduled = true;
    task(() => {
      if (tx.state !== 'committing') return;
      tx.state = 'finished';
      persist(tx);
      tx.snaps = new Map();
      if (tx.upgrade) tx.conn.upgradeTx = null;
      fire(tx.obj, new Event('complete'));
      transactionFinished(tx, false);
    });
  }
  function transactionFinished(tx, aborted) {
    const db = tx.db;
    const i = db.txs.indexOf(tx);
    if (i >= 0) db.txs.splice(i, 1);
    tx.conn.txs.delete(tx);
    for (const r of tx.requests) setParent(r, null);
    tx.requests = [];
    if (tx.onFinish) tx.onFinish(aborted);
    startTransactions(db);
    checkClosed(tx.conn);
  }
  // Runs the next operation of a transaction and delivers its result.
  function pump(tx) {
    tx.pumpScheduled = false;
    if (tx.state === 'finished' || !tx.started) return;
    const item = tx.queue.shift();
    if (item) {
      if (!item.req) item.op();
      else {
        const rs = S.get(item.req);
        let result, error = null;
        try { result = item.op(); } catch (e) {
          if (!(e instanceof DOMException)) throw e;
          error = e;
        }
        rs.done = true;
        rs.result = error ? undefined : result;
        rs.error = error;
        if (error) fireError(tx, item.req, rs);
        else fireSuccess(tx, item.req);
      }
    }
    kick(tx);
  }
  function fireSuccess(tx, req) {
    if (tx.state === 'inactive') tx.state = 'active';
    scheduleDeactivate(tx);
    const { threw } = fire(req, new Event('success'));
    if (threw && tx.state !== 'finished' && tx.state !== 'committing') {
      abortTransaction(tx, err('AbortError', 'An exception was thrown in an event handler.'));
    }
  }
  function fireError(tx, req, rs) {
    if (tx.state === 'inactive') tx.state = 'active';
    scheduleDeactivate(tx);
    const { notCanceled, threw } = fire(req, new Event('error', { bubbles: true, cancelable: true }));
    if (tx.state === 'finished' || tx.state === 'committing') return;
    if (threw) abortTransaction(tx, err('AbortError', 'An exception was thrown in an event handler.'));
    else if (notCanceled) abortTransaction(tx, rs.error);
  }
  function abortTransaction(tx, error) {
    if (tx.state === 'finished') return;
    revertData(tx);
    if (tx.upgrade) revertSchema(tx);
    tx.state = 'finished';
    if (error) tx.error = error;
    const pending = tx.queue.filter((it) => it.req);
    tx.queue = [];
    for (const it of pending) {
      const rs = S.get(it.req);
      rs.done = true;
      rs.result = undefined;
      rs.error = err('AbortError', 'The transaction was aborted, so the request cannot be fulfilled.');
    }
    for (const it of pending) task(() => fire(it.req, new Event('error', { bubbles: true, cancelable: true })));
    task(() => {
      if (tx.upgrade) tx.conn.upgradeTx = null;
      fire(tx.obj, new Event('abort', { bubbles: true }));
      transactionFinished(tx, true);
    });
  }
  // Queues an operation as a request of tx.
  function request(source, tx, op) {
    const obj = new IDBRequest(KEY);
    const rs = { kind: 'request', obj, result: undefined, error: null, done: false, source, tx };
    S.set(obj, rs);
    setParent(obj, tx.obj);
    tx.requests.push(obj);
    tx.queue.push({ req: obj, op });
    kick(tx);
    return obj;
  }
  function requeue(req, tx, op) {
    const rs = S.get(req);
    rs.done = false;
    rs.result = undefined;
    tx.queue.push({ req, op });
    kick(tx);
  }
  const inactive = () => err('TransactionInactiveError', 'The transaction is not active.');

  // ------------------------------------------------------------ connections
  function checkClosed(conn) {
    if (!conn.closePending || conn.closed || conn.txs.size) return;
    conn.closed = true;
    conn.db.connections.delete(conn);
    const waiters = conn.db.waiters.splice(0);
    for (const w of waiters) w();
  }
  // The origin's databases are gone (Clear-Site-Data). Connections close,
  // whether or not their transactions have finished.
  N.idbCleared = () => {
    for (const db of [...databases.values()]) {
      for (const conn of [...db.connections]) {
        const open = !conn.closePending;
        conn.closePending = true;
        for (const tx of [...conn.txs]) abortTransaction(tx, err('AbortError', 'The connection was closed.'));
        task(() => { checkClosed(conn); if (open) fire(conn.obj, new Event('close')); });
      }
    }
  };
  // Fires versionchange at the other connections, blocked at req if they
  // stay open, then runs cont once they are all closed.
  function waitForOthers(db, conn, req, newVersion, cont) {
    const others = [...db.connections].filter((c) => c !== conn && !c.closed);
    for (const o of others) if (!o.closePending) fire(o.obj, versionEvent('versionchange', db.version, newVersion));
    if (others.some((o) => !o.closePending)) fire(req, versionEvent('blocked', db.version, newVersion));
    const check = () => {
      if (others.every((o) => o.closed)) cont();
      else db.waiters.push(check);
    };
    check();
  }
  function enqueueConnectionOp(name, op) {
    let q = connectionQueues.get(name);
    if (!q) connectionQueues.set(name, (q = []));
    q.push(op);
    if (q.length === 1) task(() => runConnectionOp(name));
  }
  function runConnectionOp(name) {
    const q = connectionQueues.get(name);
    q[0](() => {
      q.shift();
      if (q.length) task(() => runConnectionOp(name));
      else connectionQueues.delete(name);
    });
  }
  function openDatabase(req, name, version, done) {
    const rs = S.get(req);
    let db = syncDatabase(name);
    if (db && db.version === 0) db = undefined;
    if (version === undefined) version = db ? db.version : 1;
    if (db && db.version > version) {
      rs.done = true;
      rs.error = err('VersionError', `The requested version (${version}) is less than the existing version (${db.version}).`);
      fire(req, new Event('error', { bubbles: true, cancelable: true }));
      done();
      return;
    }
    if (!db) { db = newDatabase(name); databases.set(name, db); }
    const conn = newConnection(db);
    if (db.version === version) {
      rs.done = true;
      rs.result = conn.obj;
      fire(req, new Event('success'));
      done();
      return;
    }
    waitForOthers(db, conn, req, version, () => upgradeDatabase(req, db, conn, version, done));
  }
  function upgradeDatabase(req, db, conn, version, done) {
    const rs = S.get(req);
    const oldVersion = db.version;
    const snap = snapshotSchema(db);
    db.version = version;
    conn.version = version;
    const tx = newTransaction(conn, new Set(), 'versionchange', 'default');
    tx.upgrade = snap;
    conn.upgradeTx = tx;
    tx.onFinish = (aborted) => task(() => {
      rs.tx = null;
      if (aborted || conn.closePending) {
        if (aborted) { conn.closePending = true; checkClosed(conn); }
        rs.result = undefined;
        rs.error = err('AbortError', 'Version change transaction was aborted in upgradeneeded event handler.');
        fire(req, new Event('error', { bubbles: true, cancelable: true }));
      } else {
        fire(req, new Event('success'));
      }
      done();
    });
    tx.started = true;
    rs.done = true;
    rs.result = conn.obj;
    rs.tx = tx;
    const { threw } = fire(req, versionEvent('upgradeneeded', oldVersion, version));
    if (threw && tx.state !== 'finished' && tx.state !== 'committing') {
      abortTransaction(tx, err('AbortError', 'An exception was thrown in the upgradeneeded handler.'));
      return;
    }
    kick(tx);
  }
  function deleteDatabase(req, name, done) {
    const rs = S.get(req);
    const db = syncDatabase(name);
    const finish = (oldVersion) => {
      rs.done = true;
      rs.result = undefined;
      fire(req, versionEvent('success', oldVersion, null));
      done();
    };
    if (!db) { finish(0); return; }
    waitForOthers(db, null, req, null, () => {
      if (databases.get(name) === db) databases.delete(name);
      if (hasBackend()) N.idbDelete(name);
      finish(db.version);
    });
  }
  function newConnection(db) {
    const obj = new IDBDatabase(KEY);
    const conn = { kind: 'database', obj, db, version: db.version, closePending: false, closed: false, upgradeTx: null, txs: new Set() };
    S.set(obj, conn);
    db.connections.add(conn);
    return conn;
  }

  // ------------------------------------------------------------ IDBFactory
  class IDBFactory {
    constructor(token) { construct(token); }
    open(name, version) {
      if (arguments.length < 1) throw new TypeError("Failed to execute 'open' on 'IDBFactory': 1 argument required, but only 0 present.");
      name = String(name);
      if (version !== undefined) {
        version = enforceRange(version, MAX_SAFE - 1, 'version');
        if (version === 0) throw new TypeError("Failed to execute 'open' on 'IDBFactory': The version provided must not be 0.");
      }
      const obj = new IDBOpenDBRequest(KEY);
      S.set(obj, { kind: 'open', obj, result: undefined, error: null, done: false, source: null, tx: null });
      enqueueConnectionOp(name, (done) => openDatabase(obj, name, version, done));
      return obj;
    }
    deleteDatabase(name) {
      if (arguments.length < 1) throw new TypeError("Failed to execute 'deleteDatabase' on 'IDBFactory': 1 argument required, but only 0 present.");
      name = String(name);
      const obj = new IDBOpenDBRequest(KEY);
      S.set(obj, { kind: 'open', obj, result: undefined, error: null, done: false, source: null, tx: null });
      enqueueConnectionOp(name, (done) => deleteDatabase(obj, name, done));
      return obj;
    }
    databases() {
      if (hasBackend()) return Promise.resolve(N.idbList());
      const out = [];
      for (const db of databases.values()) if (db.version > 0) out.push({ name: db.name, version: db.version });
      return Promise.resolve(out);
    }
    cmp(first, second) {
      if (arguments.length < 2) throw new TypeError("Failed to execute 'cmp' on 'IDBFactory': 2 arguments required.");
      return cmp(mustKey(first), mustKey(second));
    }
  }
  tag(IDBFactory, 'IDBFactory');

  // ------------------------------------------------------------ IDBRequest
  class IDBRequest extends EventTarget {
    constructor(token) { construct(token); super(); }
    get result() {
      const s = st(this, 'request');
      if (!s.done) throw err('InvalidStateError', 'The request has not finished.');
      return s.result;
    }
    get error() {
      const s = st(this, 'request');
      if (!s.done) throw err('InvalidStateError', 'The request has not finished.');
      return s.error;
    }
    get source() { return st(this, 'request').source; }
    get transaction() { const t = st(this, 'request').tx; return t ? t.obj : null; }
    get readyState() { return st(this, 'request').done ? 'done' : 'pending'; }
  }
  defineHandlers(IDBRequest.prototype, ['success', 'error']);
  tag(IDBRequest, 'IDBRequest');
  class IDBOpenDBRequest extends IDBRequest {}
  defineHandlers(IDBOpenDBRequest.prototype, ['blocked', 'upgradeneeded']);
  tag(IDBOpenDBRequest, 'IDBOpenDBRequest');

  // ------------------------------------------------------------ IDBDatabase
  class IDBDatabase extends EventTarget {
    constructor(token) { construct(token); super(); }
    get name() { return st(this, 'database').db.name; }
    get version() { return st(this, 'database').version; }
    get objectStoreNames() { return stringList([...st(this, 'database').db.stores.keys()].sort()); }
    close() {
      const c = st(this, 'database');
      c.closePending = true;
      checkClosed(c);
    }
    createObjectStore(name, options) {
      const c = st(this, 'database');
      if (arguments.length < 1) throw new TypeError("Failed to execute 'createObjectStore' on 'IDBDatabase': 1 argument required, but only 0 present.");
      name = String(name);
      options = options === undefined || options === null ? {} : options;
      const keyPath = normalizeKeyPath(options.keyPath);
      const autoIncrement = !!options.autoIncrement;
      const tx = c.upgradeTx;
      if (!tx) throw err('InvalidStateError', 'The database is not running a version change transaction.');
      if (tx.state !== 'active') throw inactive();
      if (keyPath !== null && !validKeyPath(keyPath)) throw err('SyntaxError', 'The keyPath option is not a valid key path.');
      if (c.db.stores.has(name)) throw err('ConstraintError', `An object store with the specified name ('${name}') already exists.`);
      if (autoIncrement && (keyPath === '' || Array.isArray(keyPath))) {
        throw err('InvalidAccessError', 'The autoIncrement option was set but the keyPath option was empty or an array.');
      }
      const store = newStore(name, keyPath, autoIncrement, c.db.nextSid++);
      c.db.stores.set(name, store);
      return storeHandle(tx, store);
    }
    deleteObjectStore(name) {
      const c = st(this, 'database');
      if (arguments.length < 1) throw new TypeError("Failed to execute 'deleteObjectStore' on 'IDBDatabase': 1 argument required, but only 0 present.");
      name = String(name);
      const tx = c.upgradeTx;
      if (!tx) throw err('InvalidStateError', 'The database is not running a version change transaction.');
      if (tx.state !== 'active') throw inactive();
      const store = c.db.stores.get(name);
      if (!store) throw err('NotFoundError', 'The specified object store was not found.');
      c.db.stores.delete(name);
      store.deleted = true;
      for (const i of store.indexes.values()) i.deleted = true;
    }
    transaction(storeNames, mode, options) {
      const c = st(this, 'database');
      if (arguments.length < 1) throw new TypeError("Failed to execute 'transaction' on 'IDBDatabase': 1 argument required, but only 0 present.");
      const names = storeNames !== null && typeof storeNames === 'object' && typeof storeNames[Symbol.iterator] === 'function'
        ? Array.from(storeNames, String) : [String(storeNames)];
      mode = mode === undefined ? 'readonly' : String(mode);
      if (mode !== 'readonly' && mode !== 'readwrite') {
        throw new TypeError(`Failed to execute 'transaction' on 'IDBDatabase': The provided value '${mode}' is not a valid enum value of type IDBTransactionMode.`);
      }
      let durability = options && options.durability !== undefined ? String(options.durability) : 'default';
      if (!['default', 'strict', 'relaxed'].includes(durability)) {
        throw new TypeError(`The provided value '${durability}' is not a valid enum value of type IDBTransactionDurability.`);
      }
      if (c.upgradeTx) throw err('InvalidStateError', 'A version change transaction is running.');
      if (c.closePending) throw err('InvalidStateError', 'The database connection is closing.');
      // another page's commits since this copy was loaded (none of this
      // realm's transactions is using it)
      if (!c.db.txs.length) syncDatabase(c.db.name);
      for (const n of names) if (!c.db.stores.has(n)) throw err('NotFoundError', 'One of the specified object stores was not found.');
      if (!names.length) throw err('InvalidAccessError', 'The storeNames parameter was empty.');
      const tx = newTransaction(c, new Set(names), mode, durability);
      startTransactions(c.db);
      return tx.obj;
    }
  }
  defineHandlers(IDBDatabase.prototype, ['abort', 'close', 'error', 'versionchange']);
  tag(IDBDatabase, 'IDBDatabase');

  // ------------------------------------------------------------ IDBTransaction
  class IDBTransaction extends EventTarget {
    constructor(token) { construct(token); super(); }
    get objectStoreNames() {
      const t = st(this, 'transaction');
      return stringList(t.upgrade ? [...t.db.stores.keys()].sort() : [...t.names].sort());
    }
    get mode() { return st(this, 'transaction').mode; }
    get durability() { return st(this, 'transaction').durability; }
    get db() { return st(this, 'transaction').conn.obj; }
    get error() { return st(this, 'transaction').error; }
    objectStore(name) {
      const t = st(this, 'transaction');
      if (arguments.length < 1) throw new TypeError("Failed to execute 'objectStore' on 'IDBTransaction': 1 argument required, but only 0 present.");
      name = String(name);
      if (t.state === 'finished') throw err('InvalidStateError', 'The transaction has finished.');
      const store = t.upgrade || t.names.has(name) ? t.db.stores.get(name) : undefined;
      if (!store) throw err('NotFoundError', 'The specified object store was not found.');
      return storeHandle(t, store);
    }
    commit() {
      const t = st(this, 'transaction');
      if (t.state !== 'active') throw err('InvalidStateError', 'The transaction is not active.');
      t.state = 'committing';
      kick(t);
    }
    abort() {
      const t = st(this, 'transaction');
      if (t.state === 'committing' || t.state === 'finished') throw err('InvalidStateError', 'The transaction has already been committed or aborted.');
      t.state = 'inactive';
      abortTransaction(t, null);
    }
  }
  defineHandlers(IDBTransaction.prototype, ['abort', 'complete', 'error']);
  tag(IDBTransaction, 'IDBTransaction');

  // ------------------------------------------------------------ IDBObjectStore
  function storeHandle(tx, store) {
    let h = tx.handles.get(store);
    if (h) return h.obj;
    const obj = new IDBObjectStore(KEY);
    h = { kind: 'store', obj, tx, store, indexes: new Map(), keyPath: undefined };
    S.set(obj, h);
    tx.handles.set(store, h);
    return obj;
  }
  const cachedKeyPath = (h, kp) => {
    if (!Array.isArray(kp)) return kp;
    if (!h.keyPath) h.keyPath = kp.slice();
    return h.keyPath;
  };
  function checkStore(h, write) {
    if (h.store.deleted) throw err('InvalidStateError', 'The object store has been deleted.');
    if (h.tx.state !== 'active') throw inactive();
    if (write && h.tx.mode === 'readonly') throw err('ReadOnlyError', 'The transaction is read-only.');
  }
  // Arguments of getAll()/getAllKeys()/getAllRecords(): a query and count,
  // or an IDBGetAllOptions dictionary.
  function getAllArgs(queryOrOptions, count, dictOnly) {
    if (count !== undefined) count = enforceRange(count, 0xffffffff, 'count');
    if (!dictOnly && (queryOrOptions === undefined || queryOrOptions === null || keyTyped(queryOrOptions))) {
      return { query: queryOrOptions, count: count || 0, dir: 'next' };
    }
    if (queryOrOptions !== undefined && queryOrOptions !== null && typeof queryOrOptions !== 'object') {
      throw err('DataError', 'The parameter is not a valid key.');
    }
    const o = queryOrOptions || {};
    const c = o.count === undefined ? 0 : enforceRange(o.count, 0xffffffff, 'count');
    return { query: o.query, count: c, dir: direction(o.direction) };
  }
  // Selects store records (or index entries) for getAll-style requests.
  function storeRecords(store, range, dir, count) { return select(store.records, range, dir, count, recKey); }
  function addOrPut(h, value, key, noOverwrite) {
    checkStore(h, true);
    const store = h.store, tx = h.tx;
    const inline = store.keyPath !== null;
    if (inline && key !== undefined) {
      throw err('DataError', 'The object store uses in-line keys and the key parameter was provided.');
    }
    if (!inline && !store.autoIncrement && key === undefined) {
      throw err('DataError', 'The object store uses out-of-line keys and has no key generator and the key parameter was not provided.');
    }
    let k;
    if (key !== undefined) k = mustKey(key);
    const clone = cloneDuring(tx, value);
    if (inline) {
      const r = extractKey(clone, store.keyPath);
      if (r === FAIL) {
        if (!store.autoIncrement) throw err('DataError', 'Evaluating the object store\'s key path did not yield a value.');
        if (!canInject(clone, store.keyPath)) throw err('DataError', 'A generated key could not be inserted into the value.');
      } else if (!r) {
        throw err('DataError', 'Evaluating the object store\'s key path yielded a value that is not a valid key.');
      } else k = r;
    }
    return request(h.obj, tx, () => storeRecord(tx, store, clone, k, noOverwrite));
  }
  // Clones a value with the transaction inactive (getters may run script).
  function cloneDuring(tx, value) {
    const prev = tx.state;
    tx.state = 'inactive';
    try { return N.cloneForStorage(value); } finally { if (tx.state === 'inactive') tx.state = prev; }
  }
  class IDBObjectStore {
    constructor(token) { construct(token); }
    get name() { return st(this, 'store').store.name; }
    set name(v) {
      const h = st(this, 'store');
      const name = String(v);
      const tx = h.tx, store = h.store;
      if (store.deleted) throw err('InvalidStateError', 'The object store has been deleted.');
      if (!tx.upgrade) throw err('InvalidStateError', 'The object store can only be renamed in a version change transaction.');
      if (tx.state !== 'active') throw inactive();
      if (store.name === name) return;
      if (tx.db.stores.has(name)) throw err('ConstraintError', `An object store with the specified name ('${name}') already exists.`);
      tx.db.stores.delete(store.name);
      store.name = name;
      tx.db.stores.set(name, store);
    }
    get keyPath() { const h = st(this, 'store'); return cachedKeyPath(h, h.store.keyPath); }
    get indexNames() {
      const h = st(this, 'store');
      return stringList([...h.store.indexes.keys()].sort());
    }
    get transaction() { return st(this, 'store').tx.obj; }
    get autoIncrement() { return st(this, 'store').store.autoIncrement; }
    put(value, key) { return addOrPut(st(this, 'store'), value, key, false); }
    add(value, key) { return addOrPut(st(this, 'store'), value, key, true); }
    delete(query) {
      const h = st(this, 'store');
      checkStore(h, true);
      const range = toRange(query, true);
      return request(this, h.tx, () => { deleteRecords(h.tx, h.store, range); return undefined; });
    }
    clear() {
      const h = st(this, 'store');
      checkStore(h, true);
      return request(this, h.tx, () => { clearStore(h.tx, h.store); return undefined; });
    }
    get(query) {
      const h = st(this, 'store');
      checkStore(h);
      const range = toRange(query, true);
      return request(this, h.tx, () => {
        const r = storeRecords(h.store, range, 'next', 1)[0];
        return r ? structuredClone(r.value) : undefined;
      });
    }
    getKey(query) {
      const h = st(this, 'store');
      checkStore(h);
      const range = toRange(query, true);
      return request(this, h.tx, () => {
        const r = storeRecords(h.store, range, 'next', 1)[0];
        return r ? keyValue(r.key) : undefined;
      });
    }
    getAll(queryOrOptions, count) { return storeGetAll(this, queryOrOptions, count, false, 'value'); }
    getAllKeys(queryOrOptions, count) { return storeGetAll(this, queryOrOptions, count, false, 'key'); }
    getAllRecords(options) { return storeGetAll(this, options, undefined, true, 'record'); }
    count(query) {
      const h = st(this, 'store');
      checkStore(h);
      const range = toRange(query, false);
      return request(this, h.tx, () => { const [a, b] = rangeBounds(h.store.records, range, recKey); return b - a; });
    }
    openCursor(query, dir) { return openCursor(this, st(this, 'store'), null, query, dir, false); }
    openKeyCursor(query, dir) { return openCursor(this, st(this, 'store'), null, query, dir, true); }
    index(name) {
      const h = st(this, 'store');
      if (arguments.length < 1) throw new TypeError("Failed to execute 'index' on 'IDBObjectStore': 1 argument required, but only 0 present.");
      name = String(name);
      if (h.store.deleted) throw err('InvalidStateError', 'The object store has been deleted.');
      if (h.tx.state === 'finished') throw err('InvalidStateError', 'The transaction has finished.');
      const idx = h.store.indexes.get(name);
      if (!idx) throw err('NotFoundError', 'The specified index was not found.');
      return indexHandle(h, idx);
    }
    createIndex(name, keyPath, options) {
      const h = st(this, 'store');
      if (arguments.length < 2) throw new TypeError("Failed to execute 'createIndex' on 'IDBObjectStore': 2 arguments required.");
      name = String(name);
      keyPath = normalizeKeyPath(keyPath);
      options = options === undefined || options === null ? {} : options;
      const unique = !!options.unique, multiEntry = !!options.multiEntry;
      const tx = h.tx, store = h.store;
      if (!tx.upgrade) throw err('InvalidStateError', 'Indexes can only be created in a version change transaction.');
      if (store.deleted) throw err('InvalidStateError', 'The object store has been deleted.');
      if (tx.state !== 'active') throw inactive();
      if (store.indexes.has(name)) throw err('ConstraintError', `An index with the specified name ('${name}') already exists.`);
      if (keyPath === null || !validKeyPath(keyPath)) throw err('SyntaxError', 'The keyPath argument contains an invalid key path.');
      if (Array.isArray(keyPath) && multiEntry) throw err('InvalidAccessError', 'The keyPath argument was an array and the multiEntry option is true.');
      const idx = newIndex(store, name, keyPath, unique, multiEntry);
      store.indexes.set(name, idx);
      tx.queue.push({ req: null, op: () => populateIndex(tx, idx) });
      kick(tx);
      return indexHandle(h, idx);
    }
    deleteIndex(name) {
      const h = st(this, 'store');
      if (arguments.length < 1) throw new TypeError("Failed to execute 'deleteIndex' on 'IDBObjectStore': 1 argument required, but only 0 present.");
      name = String(name);
      const tx = h.tx, store = h.store;
      if (!tx.upgrade) throw err('InvalidStateError', 'Indexes can only be deleted in a version change transaction.');
      if (store.deleted) throw err('InvalidStateError', 'The object store has been deleted.');
      if (tx.state !== 'active') throw inactive();
      const idx = store.indexes.get(name);
      if (!idx) throw err('NotFoundError', 'The specified index was not found.');
      store.indexes.delete(name);
      idx.deleted = true;
    }
  }
  tag(IDBObjectStore, 'IDBObjectStore');
  function storeGetAll(obj, queryOrOptions, count, dictOnly, what) {
    const h = st(obj, 'store');
    const args = getAllArgs(queryOrOptions, count, dictOnly);
    checkStore(h);
    const range = toRange(args.query, false);
    return request(obj, h.tx, () => storeRecords(h.store, range, args.dir, args.count).map((r) =>
      what === 'key' ? keyValue(r.key)
        : what === 'value' ? structuredClone(r.value)
          : newRecord(keyValue(r.key), keyValue(r.key), structuredClone(r.value))));
  }

  // ------------------------------------------------------------ IDBRecord
  class IDBRecord {
    constructor(token) { construct(token); }
    get key() { return st(this, 'record').key; }
    get primaryKey() { return st(this, 'record').primaryKey; }
    get value() { return st(this, 'record').value; }
  }
  tag(IDBRecord, 'IDBRecord');
  function newRecord(key, primaryKey, value) {
    const obj = new IDBRecord(KEY);
    S.set(obj, { kind: 'record', key, primaryKey, value });
    return obj;
  }

  // ------------------------------------------------------------ IDBIndex
  function indexHandle(sh, idx) {
    let h = sh.indexes.get(idx);
    if (h) return h.obj;
    const obj = new IDBIndex(KEY);
    h = { kind: 'index', obj, storeHandle: sh, tx: sh.tx, store: sh.store, index: idx, keyPath: undefined };
    S.set(obj, h);
    sh.indexes.set(idx, h);
    return obj;
  }
  function checkIndex(h) {
    if (h.index.deleted || h.store.deleted) throw err('InvalidStateError', 'The index or its object store has been deleted.');
    if (h.tx.state !== 'active') throw inactive();
  }
  const entryKey = (e) => e.key;
  class IDBIndex {
    constructor(token) { construct(token); }
    get name() { return st(this, 'index').index.name; }
    set name(v) {
      const h = st(this, 'index');
      const name = String(v);
      const tx = h.tx, idx = h.index, store = h.store;
      if (!tx.upgrade) throw err('InvalidStateError', 'The index can only be renamed in a version change transaction.');
      if (tx.state !== 'active') throw inactive();
      if (idx.deleted || store.deleted) throw err('InvalidStateError', 'The index or its object store has been deleted.');
      if (idx.name === name) return;
      if (store.indexes.has(name)) throw err('ConstraintError', `An index with the specified name ('${name}') already exists.`);
      store.indexes.delete(idx.name);
      idx.name = name;
      store.indexes.set(name, idx);
    }
    get objectStore() { return st(this, 'index').storeHandle.obj; }
    get keyPath() { const h = st(this, 'index'); return cachedKeyPath(h, h.index.keyPath); }
    get multiEntry() { return st(this, 'index').index.multiEntry; }
    get unique() { return st(this, 'index').index.unique; }
    get(query) {
      const h = st(this, 'index');
      checkIndex(h);
      const range = toRange(query, true);
      return request(this, h.tx, () => {
        const e = select(h.index.entries, range, 'next', 1, entryKey)[0];
        return e ? recordValue(h.store, e.pk) : undefined;
      });
    }
    getKey(query) {
      const h = st(this, 'index');
      checkIndex(h);
      const range = toRange(query, true);
      return request(this, h.tx, () => {
        const e = select(h.index.entries, range, 'next', 1, entryKey)[0];
        return e ? keyValue(e.pk) : undefined;
      });
    }
    getAll(queryOrOptions, count) { return indexGetAll(this, queryOrOptions, count, false, 'value'); }
    getAllKeys(queryOrOptions, count) { return indexGetAll(this, queryOrOptions, count, false, 'key'); }
    getAllRecords(options) { return indexGetAll(this, options, undefined, true, 'record'); }
    count(query) {
      const h = st(this, 'index');
      checkIndex(h);
      const range = toRange(query, false);
      return request(this, h.tx, () => { const [a, b] = rangeBounds(h.index.entries, range, entryKey); return b - a; });
    }
    openCursor(query, dir) { const h = st(this, 'index'); return openCursor(this, h.storeHandle, h, query, dir, false); }
    openKeyCursor(query, dir) { const h = st(this, 'index'); return openCursor(this, h.storeHandle, h, query, dir, true); }
  }
  tag(IDBIndex, 'IDBIndex');
  function indexGetAll(obj, queryOrOptions, count, dictOnly, what) {
    const h = st(obj, 'index');
    const args = getAllArgs(queryOrOptions, count, dictOnly);
    checkIndex(h);
    const range = toRange(args.query, false);
    return request(obj, h.tx, () => select(h.index.entries, range, args.dir, args.count, entryKey).map((e) =>
      what === 'key' ? keyValue(e.pk)
        : what === 'value' ? recordValue(h.store, e.pk)
          : newRecord(keyValue(e.key), keyValue(e.pk), recordValue(h.store, e.pk))));
  }

  // ------------------------------------------------------------ cursors
  function openCursor(source, sh, ih, query, dir, keyOnly) {
    dir = direction(dir);
    if (ih) checkIndex(ih);
    else checkStore(sh);
    const range = toRange(query, false);
    const obj = keyOnly ? new IDBCursor(KEY) : new IDBCursorWithValue(KEY);
    const c = {
      kind: keyOnly ? 'cursor' : 'cursorv', obj, source, tx: sh.tx, store: sh.store, index: ih ? ih.index : null,
      dir, range, keyOnly, position: undefined, osPosition: undefined, key: undefined, pk: undefined,
      value: undefined, gotValue: false, request: null, keyCache: undefined, pkCache: undefined,
    };
    S.set(obj, c);
    c.request = request(source, sh.tx, () => iterate(c, undefined, undefined, 1));
    return c.request;
  }
  // Moves a cursor (the "iterate a cursor" operation); returns the cursor or
  // null once it has run past the end.
  function iterate(c, key, pk, count) {
    let pos = c.position, opos = c.osPosition, found;
    for (let n = 0; n < count; n++) {
      found = c.index ? nextEntry(c, key, pk, pos, opos) : nextRecord(c, key, pos);
      if (!found) {
        c.key = c.pk = c.value = undefined;
        c.keyCache = c.pkCache = undefined;
        c.gotValue = false;
        if (c.index) c.osPosition = undefined;
        return null;
      }
      pos = found.key;
      opos = c.index ? found.pk : undefined;
      key = pk = undefined;
    }
    c.position = pos;
    c.osPosition = opos;
    c.key = found.key;
    c.pk = c.index ? found.pk : found.key;
    c.keyCache = c.pkCache = undefined;
    if (!c.keyOnly) c.value = c.index ? recordValue(c.store, found.pk) : structuredClone(found.value);
    c.gotValue = true;
    return c.obj;
  }
  function nextRecord(c, key, pos) {
    const arr = c.store.records;
    const [start, end] = rangeBounds(arr, c.range, recKey);
    if (c.dir === 'next' || c.dir === 'nextunique') {
      let i = start;
      if (key !== undefined) i = Math.max(i, firstIdx(arr, (r) => cmp(r.key, key) >= 0));
      if (pos !== undefined) i = Math.max(i, firstIdx(arr, (r) => cmp(r.key, pos) > 0));
      return i < end ? arr[i] : undefined;
    }
    let i = end - 1;
    if (key !== undefined) i = Math.min(i, lastIdx(arr, (r) => cmp(r.key, key) <= 0));
    if (pos !== undefined) i = Math.min(i, lastIdx(arr, (r) => cmp(r.key, pos) < 0));
    return i >= start ? arr[i] : undefined;
  }
  function nextEntry(c, key, pk, pos, opos) {
    const arr = c.index.entries;
    const [start, end] = rangeBounds(arr, c.range, entryKey);
    const dir = c.dir;
    if (dir === 'next' || dir === 'nextunique') {
      let i = start;
      if (key !== undefined) {
        i = Math.max(i, pk !== undefined
          ? firstIdx(arr, (e) => { const d = cmp(e.key, key); return d > 0 || (d === 0 && cmp(e.pk, pk) >= 0); })
          : firstIdx(arr, (e) => cmp(e.key, key) >= 0));
      }
      if (pos !== undefined) {
        i = Math.max(i, dir === 'nextunique'
          ? firstIdx(arr, (e) => cmp(e.key, pos) > 0)
          : firstIdx(arr, (e) => { const d = cmp(e.key, pos); return d > 0 || (d === 0 && cmp(e.pk, opos) > 0); }));
      }
      return i < end ? arr[i] : undefined;
    }
    let i = end - 1;
    if (key !== undefined) {
      i = Math.min(i, pk !== undefined
        ? lastIdx(arr, (e) => { const d = cmp(e.key, key); return d < 0 || (d === 0 && cmp(e.pk, pk) <= 0); })
        : lastIdx(arr, (e) => cmp(e.key, key) <= 0));
    }
    if (pos !== undefined) {
      i = Math.min(i, dir === 'prevunique'
        ? lastIdx(arr, (e) => cmp(e.key, pos) < 0)
        : lastIdx(arr, (e) => { const d = cmp(e.key, pos); return d < 0 || (d === 0 && cmp(e.pk, opos) < 0); }));
    }
    if (i < start) return undefined;
    if (dir === 'prevunique') {
      const k = arr[i].key;
      i = Math.max(start, firstIdx(arr, (e) => cmp(e.key, k) >= 0));
    }
    return arr[i];
  }
  function checkCursor(c) {
    if (c.tx.state !== 'active') throw inactive();
    if (c.store.deleted || (c.index && c.index.deleted)) throw err('InvalidStateError', 'The cursor\'s source or effective object store has been deleted.');
  }
  const notGotValue = () => err('InvalidStateError', 'The cursor is being iterated or has iterated past its end.');
  class IDBCursor {
    constructor(token) { construct(token); }
    get source() { return st(this, 'cursor').source; }
    get direction() { return st(this, 'cursor').dir; }
    get key() {
      const c = st(this, 'cursor');
      if (c.key === undefined) return undefined;
      if (c.keyCache === undefined) c.keyCache = keyValue(c.key);
      return c.keyCache;
    }
    get primaryKey() {
      const c = st(this, 'cursor');
      if (c.pk === undefined) return undefined;
      if (c.pkCache === undefined) c.pkCache = keyValue(c.pk);
      return c.pkCache;
    }
    get request() { return st(this, 'cursor').request; }
    advance(count) {
      const c = st(this, 'cursor');
      count = enforceRange(count, 0xffffffff, 'count');
      if (count === 0) throw new TypeError("Failed to execute 'advance' on 'IDBCursor': A count argument with value 0 (zero) was supplied, must be greater than 0.");
      checkCursor(c);
      if (!c.gotValue) throw notGotValue();
      c.gotValue = false;
      requeue(c.request, c.tx, () => iterate(c, undefined, undefined, count));
    }
    continue(key) {
      const c = st(this, 'cursor');
      checkCursor(c);
      if (!c.gotValue) throw notGotValue();
      let k;
      if (key !== undefined) {
        k = mustKey(key);
        const d = cmp(k, c.position);
        if ((c.dir === 'next' || c.dir === 'nextunique') && d <= 0) throw err('DataError', 'The parameter is less than or equal to this cursor\'s position.');
        if ((c.dir === 'prev' || c.dir === 'prevunique') && d >= 0) throw err('DataError', 'The parameter is greater than or equal to this cursor\'s position.');
      }
      c.gotValue = false;
      requeue(c.request, c.tx, () => iterate(c, k, undefined, 1));
    }
    continuePrimaryKey(key, primaryKey) {
      const c = st(this, 'cursor');
      if (arguments.length < 2) throw new TypeError("Failed to execute 'continuePrimaryKey' on 'IDBCursor': 2 arguments required.");
      checkCursor(c);
      if (!c.index) throw err('InvalidAccessError', 'The cursor\'s source is not an index.');
      if (c.dir !== 'next' && c.dir !== 'prev') throw err('InvalidAccessError', 'The cursor\'s direction is not \'next\' or \'prev\'.');
      if (!c.gotValue) throw notGotValue();
      const k = mustKey(key), p = mustKey(primaryKey);
      const d = cmp(k, c.position);
      if (c.dir === 'next' && (d < 0 || (d === 0 && cmp(p, c.osPosition) <= 0))) {
        throw err('DataError', 'The key and primary key are less than or equal to this cursor\'s position.');
      }
      if (c.dir === 'prev' && (d > 0 || (d === 0 && cmp(p, c.osPosition) >= 0))) {
        throw err('DataError', 'The key and primary key are greater than or equal to this cursor\'s position.');
      }
      c.gotValue = false;
      requeue(c.request, c.tx, () => iterate(c, k, p, 1));
    }
    update(value) {
      const c = st(this, 'cursor');
      if (arguments.length < 1) throw new TypeError("Failed to execute 'update' on 'IDBCursor': 1 argument required, but only 0 present.");
      if (c.tx.state !== 'active') throw inactive();
      if (c.tx.mode === 'readonly') throw err('ReadOnlyError', 'The record may not be updated inside a read-only transaction.');
      if (c.store.deleted || (c.index && c.index.deleted)) throw err('InvalidStateError', 'The cursor\'s source or effective object store has been deleted.');
      if (!c.gotValue || c.keyOnly) throw notGotValue();
      const clone = cloneDuring(c.tx, value);
      if (c.store.keyPath !== null) {
        const k = extractKey(clone, c.store.keyPath);
        if (k === FAIL || !k || cmp(k, c.pk) !== 0) throw err('DataError', 'The effective object store of this cursor uses in-line keys and evaluating the key path of the value parameter results in a different value than the cursor\'s effective key.');
      }
      const tx = c.tx, store = c.store, pk = c.pk;
      return request(this, tx, () => storeRecord(tx, store, clone, pk, false));
    }
    delete() {
      const c = st(this, 'cursor');
      if (c.tx.state !== 'active') throw inactive();
      if (c.tx.mode === 'readonly') throw err('ReadOnlyError', 'The record may not be deleted inside a read-only transaction.');
      if (c.store.deleted || (c.index && c.index.deleted)) throw err('InvalidStateError', 'The cursor\'s source or effective object store has been deleted.');
      if (!c.gotValue || c.keyOnly) throw notGotValue();
      const tx = c.tx, store = c.store, pk = c.pk;
      return request(this, tx, () => { deleteRecords(tx, store, { lower: pk, upper: pk, lowerOpen: false, upperOpen: false }); return undefined; });
    }
  }
  tag(IDBCursor, 'IDBCursor');
  class IDBCursorWithValue extends IDBCursor {
    get value() { return st(this, 'cursorv').value; }
  }
  tag(IDBCursorWithValue, 'IDBCursorWithValue');

  // ------------------------------------------------------------ globals
  const globals = {
    IDBFactory, IDBRequest, IDBOpenDBRequest, IDBDatabase, IDBTransaction, IDBObjectStore, IDBIndex,
    IDBCursor, IDBCursorWithValue, IDBKeyRange, IDBVersionChangeEvent, IDBRecord,
  };
  for (const [k, v] of Object.entries(globals)) define(G, k, v);
  if (typeof G.DOMStringList === 'undefined') define(G, 'DOMStringList', DOMStringList);
  const factory = new IDBFactory(KEY);
  Object.defineProperty(G, 'indexedDB', { get() { return factory; }, configurable: true, enumerable: true });
})
