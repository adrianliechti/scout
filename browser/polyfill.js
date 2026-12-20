(function (N) {
  'use strict';
  const G = globalThis;
  const define = (obj, name, value) =>
    Object.defineProperty(obj, name, { value, writable: true, configurable: true, enumerable: false });
  const defineGlobal = (name, value) => define(G, name, value);
  const tag = (cls, name) =>
    Object.defineProperty(cls.prototype, Symbol.toStringTag, { value: name, configurable: true });

  // ---------------------------------------------------------------- ES gaps
  if (!Array.prototype.findLast) {
    define(Array.prototype, 'findLast', function (fn, t) {
      for (let i = this.length - 1; i >= 0; i--) if (fn.call(t, this[i], i, this)) return this[i];
    });
    define(Array.prototype, 'findLastIndex', function (fn, t) {
      for (let i = this.length - 1; i >= 0; i--) if (fn.call(t, this[i], i, this)) return i;
      return -1;
    });
  }
  if (!Array.prototype.toSorted) {
    define(Array.prototype, 'toSorted', function (cmp) { return Array.prototype.slice.call(this).sort(cmp); });
    define(Array.prototype, 'toReversed', function () { return Array.prototype.slice.call(this).reverse(); });
    define(Array.prototype, 'toSpliced', function (...a) { const c = Array.prototype.slice.call(this); c.splice(...a); return c; });
    define(Array.prototype, 'with', function (i, v) {
      const c = Array.prototype.slice.call(this); if (i < 0) i += c.length;
      if (i < 0 || i >= c.length) throw new RangeError('Invalid index'); c[i] = v; return c;
    });
  }
  if (!Object.groupBy) {
    define(Object, 'groupBy', function (items, fn) {
      const out = Object.create(null); let i = 0;
      for (const x of items) { const k = fn(x, i++); (out[k] || (out[k] = [])).push(x); }
      return out;
    });
  }
  if (!Map.groupBy) {
    define(Map, 'groupBy', function (items, fn) {
      const out = new Map(); let i = 0;
      for (const x of items) { const k = fn(x, i++); if (!out.has(k)) out.set(k, []); out.get(k).push(x); }
      return out;
    });
  }
  if (!Promise.withResolvers) {
    define(Promise, 'withResolvers', function () {
      let resolve, reject; const promise = new this((a, b) => { resolve = a; reject = b; });
      return { promise, resolve, reject };
    });
  }
  if (!String.prototype.isWellFormed) {
    define(String.prototype, 'isWellFormed', function () { return !/[\uD800-\uDBFF](?![\uDC00-\uDFFF])|(?:^|[^\uD800-\uDBFF])[\uDC00-\uDFFF]/.test(String(this)); });
    define(String.prototype, 'toWellFormed', function () { return String(this).replace(/[\uD800-\uDBFF](?![\uDC00-\uDFFF])|(?:^|[^\uD800-\uDBFF])[\uDC00-\uDFFF]/g, (m) => m.length === 2 ? m[0] + '�' : '�'); });
  }
  if (!Set.prototype.union) {
    define(Set.prototype, 'union', function (o) { const r = new Set(this); for (const x of o.keys()) r.add(x); return r; });
    define(Set.prototype, 'intersection', function (o) { const r = new Set(); for (const x of this) if (o.has(x)) r.add(x); return r; });
    define(Set.prototype, 'difference', function (o) { const r = new Set(); for (const x of this) if (!o.has(x)) r.add(x); return r; });
    define(Set.prototype, 'symmetricDifference', function (o) { const r = new Set(this); for (const x of o.keys()) r.has(x) ? r.delete(x) : r.add(x); return r; });
    define(Set.prototype, 'isSubsetOf', function (o) { for (const x of this) if (!o.has(x)) return false; return true; });
    define(Set.prototype, 'isSupersetOf', function (o) { for (const x of o.keys()) if (!this.has(x)) return false; return true; });
    define(Set.prototype, 'isDisjointFrom', function (o) { for (const x of this) if (o.has(x)) return false; return true; });
  }
  if (typeof G.WeakRef === 'undefined') {
    class WeakRef { #t; constructor(t) { if (Object(t) !== t) throw new TypeError('WeakRef: target must be an object'); this.#t = t; } deref() { return this.#t; } }
    tag(WeakRef, 'WeakRef');
    defineGlobal('WeakRef', WeakRef);
  }
  if (typeof G.FinalizationRegistry === 'undefined') {
    class FinalizationRegistry { constructor(cb) { if (typeof cb !== 'function') throw new TypeError('callback must be a function'); } register() {} unregister() { return false; } }
    tag(FinalizationRegistry, 'FinalizationRegistry');
    defineGlobal('FinalizationRegistry', FinalizationRegistry);
  }
  if (typeof G.AggregateError === 'undefined') {
    class AggregateError extends Error { constructor(errors, msg) { super(msg); this.errors = Array.from(errors); this.name = 'AggregateError'; } }
    defineGlobal('AggregateError', AggregateError);
  }

  // ---------------------------------------------------------------- DOMException
  const cloneSym = N.hiddenSymbol('clone');
  const transferSym = N.hiddenSymbol('transfer');
  const detachedSym = N.hiddenSymbol('detached');
  N.cloneSym = cloneSym; N.transferSym = transferSym; N.detachedSym = detachedSym;
  // Crossing realms (worker.js): [N.realmCloneSym]() returns { type, data }
  // (data structured-cloneable); N.realmDecoders[type](data) rebuilds it.
  N.realmCloneSym = N.hiddenSymbol('realmClone'); N.realmDecoders = {};
  N.realmCloneOf = (v) => (v !== null && typeof v === 'object' && typeof v[N.realmCloneSym] === 'function' ? v[N.realmCloneSym]() : undefined);
  // DOMException is the engine's; serializable through cloneSym.
  const DOMException = globalThis.DOMException;
  Object.defineProperty(DOMException.prototype, cloneSym, {
    value() { return new DOMException(this.message, this.name); }, writable: true, configurable: true,
  });

  // ---------------------------------------------------------------- microtasks, cloning
  const enqueueMicrotask = G.queueMicrotask;
  const queueMicrotask = function queueMicrotask(cb) {
    if (typeof cb !== 'function') throw new TypeError("Failed to execute 'queueMicrotask' on 'Window': The callback provided as parameter 1 is not a function.");
    enqueueMicrotask(cb);
  };
  defineGlobal('queueMicrotask', queueMicrotask);

  // Structured serialization. Platform objects opt in with two hidden methods:
  // [cloneSym](clone) returns a copy (serializable objects), and
  // [transferSym]() moves the object, returning the new one (transferables).
  const cloneError = (what) => new DOMException(`${what} could not be cloned.`, 'DataCloneError');
  const errorCtors = { Error, EvalError, RangeError, ReferenceError, SyntaxError, TypeError, URIError };
  // A copy of another realm's object of class brand, read through the
  // membrane; undefined for its plain objects and arrays (cloned as ours).
  const cloneForeign = (v, brand, clone) => {
    switch (brand) {
      case 'Object': case 'Array': case 'Arguments': return undefined;
      case 'DOMException': return new DOMException(String(v.message), String(v.name));
      case 'Blob': case 'File': {
        const b = makeBlob(brand === 'File' ? File.prototype : Blob.prototype, new Uint8Array(N.foreignBytes(v)), String(v.type));
        if (brand === 'File') fileData.set(b, { name: String(v.name), lastModified: Number(v.lastModified), relativePath: v.webkitRelativePath });
        return b;
      }
      case 'FileList': if (N.makeFileList) return N.makeFileList(Array.from(v, (f) => clone(f))); break;
      case 'ArrayBuffer': return N.foreignBytes(v);
      case 'DataView': return new DataView(N.foreignBytes(v));
      case 'Date': return new Date(v.getTime());
      case 'RegExp': return new RegExp(v.source, v.flags);
      case 'Map': { const m = new Map(); for (const [k, x] of Array.from(v)) m.set(clone(k), clone(x)); return m; }
      case 'Set': { const m = new Set(); for (const x of Array.from(v)) m.add(clone(x)); return m; }
      case 'Boolean': case 'Number': case 'String': return Object(v.valueOf());
      case 'Error': {
        const name = v.name in errorCtors ? v.name : 'Error';
        const e = new errorCtors[name](String(v.message));
        if (typeof v.stack === 'string') Object.defineProperty(e, 'stack', { value: v.stack, writable: true, configurable: true, enumerable: false });
        return e;
      }
      default: {
        if (/^(Big)?(Ui|I)nt(8|16|32|64)(Clamped)?Array$|^Float(32|64)Array$/.test(brand) && typeof globalThis[brand] === 'function') return new globalThis[brand](N.foreignBytes(v));
        // a platform object with realm-crossing hooks: its realm describes
        // it, this realm rebuilds it
        const rc = N.foreignNative(v, 'realmCloneOf');
        if (rc && typeof rc.type === 'string' && typeof N.realmDecoders[rc.type] === 'function') return N.realmDecoders[rc.type](rc.data);
      }
    }
    throw cloneError(brand);
  };
  // serializeWithTransfer(value, transferList) -> { value, transferred: [new objects in list order] }
  function serializeWithTransfer(value, transferList) {
    const list = transferList === undefined || transferList === null ? [] : Array.from(transferList);
    const seenT = new Set();
    const foreignT = new Set(); // another realm's transferables, which that realm moves
    for (const t of list) {
      if (N.proxyKind(t)) throw new DOMException('Value at index of transfer list is not a transferable object.', 'DataCloneError');
      if (!(t instanceof ArrayBuffer) && !(t && typeof t[transferSym] === 'function')) {
        if (t === null || typeof t !== 'object' || N.foreignBrand(t) === undefined || N.foreignNative(t, 'transferState') === undefined) throw new DOMException('Value at index of transfer list is not a transferable object.', 'DataCloneError');
        foreignT.add(t);
      }
      if (seenT.has(t)) throw new DOMException('Duplicate object in the transfer list.', 'DataCloneError');
      if (foreignT.has(t) ? N.foreignNative(t, 'transferState') === 'detached' : t instanceof ArrayBuffer ? t.detached : t[detachedSym]) throw new DOMException('An object in the transfer list is detached and could not be transferred.', 'DataCloneError');
      seenT.add(t);
    }
    // Transfer placeholders: resolved after the value is serialized.
    const placeholders = new Map();
    for (const t of list) placeholders.set(t, { t });
    const seen = new Map();
    const fixups = [];
    const clone = (v) => {
      if (v === null || (typeof v !== 'object' && typeof v !== 'function')) {
        if (typeof v === 'symbol') throw cloneError(String(v));
        return v;
      }
      if (typeof v === 'function') throw cloneError(Function.prototype.toString.call(v).slice(0, 40));
      if (seen.has(v)) return seen.get(v);
      // A proxy is not cloned, and its handler does not hear of it.
      const pk = N.proxyKind(v);
      if (pk) throw cloneError(pk === 'array' ? '[object Object]' : '#<Object>');
      if (placeholders.has(v)) {
        const ph = placeholders.get(v);
        const holder = {};
        fixups.push((m) => m.get(ph));
        seen.set(v, holder);
        holder.__ph = ph;
        return holder;
      }
      let out;
      if (typeof v[cloneSym] === 'function') { out = v[cloneSym](clone); seen.set(v, out); return out; }
      if (Object.getPrototypeOf(v) !== Object.prototype && !Array.isArray(v)) {
        // An object of another realm: platform objects by their class there.
        const brand = N.foreignBrand(v);
        if (brand !== undefined) {
          out = cloneForeign(v, brand, clone);
          if (out !== undefined) { seen.set(v, out); return out; }
        }
      }
      if (v[transferSym]) throw cloneError(Object.prototype.toString.call(v).slice(8, -1));
      if (N.isNode(v)) throw cloneError(Object.prototype.toString.call(v).slice(8, -1));
      if (Array.isArray(v)) {
        out = new Array(v.length); seen.set(v, out);
        for (const k of Object.keys(v)) out[k] = clone(v[k]);
        return out;
      }
      if (v instanceof Date) out = new Date(v.getTime());
      else if (v instanceof RegExp) out = new RegExp(v.source, v.flags);
      else if (v instanceof Map) { out = new Map(); seen.set(v, out); for (const [k, x] of Array.from(v)) out.set(clone(k), clone(x)); return out; }
      else if (v instanceof Set) { out = new Set(); seen.set(v, out); for (const x of Array.from(v)) out.add(clone(x)); return out; }
      else if (v instanceof ArrayBuffer) { if (v.detached) throw cloneError('ArrayBuffer'); out = v.slice(0); }
      else if (ArrayBuffer.isView(v)) {
        const buf = clone(v.buffer);
        const holderFix = buf && buf.__ph;
        if (holderFix) {
          // view over a transferred buffer: rebuild once the buffer moved
          const C = v.constructor, off = v.byteOffset, len = v instanceof DataView ? v.byteLength : v.length;
          out = {};
          fixups.push((m) => new C(m.get(holderFix), off, len));
          seen.set(v, out); out.__view = fixups.length - 1;
          return out;
        }
        out = v instanceof DataView ? new DataView(buf, v.byteOffset, v.byteLength) : new v.constructor(buf, v.byteOffset, v.length);
      }
      else if (v instanceof Error) {
        const name = v.name in errorCtors ? v.name : 'Error';
        out = new errorCtors[name]();
        const d = Object.getOwnPropertyDescriptor(v, 'message');
        if (d && 'value' in d) Object.defineProperty(out, 'message', { value: String(d.value), writable: true, configurable: true, enumerable: false });
        else delete out.message;
        if (typeof v.stack === 'string') Object.defineProperty(out, 'stack', { value: v.stack, writable: true, configurable: true, enumerable: false });
      }
      else if (v instanceof Boolean || v instanceof Number || v instanceof String) out = Object(v.valueOf());
      else if (typeof BigInt !== 'undefined' && Object.prototype.toString.call(v) === '[object BigInt]') out = Object(v.valueOf());
      else if (Object.getPrototypeOf(v) !== Object.prototype && Object.getPrototypeOf(v) !== null && !isPlainish(v)) throw cloneError(Object.prototype.toString.call(v).slice(8, -1) === 'Object' ? '#<' + ((v.constructor && v.constructor.name) || 'Object') + '>' : Object.prototype.toString.call(v).slice(8, -1));
      else {
        out = {}; seen.set(v, out);
        for (const k of Object.keys(v)) out[k] = clone(v[k]);
        return out;
      }
      seen.set(v, out);
      return out;
    };
    const result = clone(value);
    // Transfer: detach the originals, create the moved objects.
    const moved = new Map();
    const transferred = list.map((t) => {
      let n;
      if (foreignT.has(t)) {
        // An ArrayBuffer's bytes come here; other objects stay in their realm.
        const bytes = N.foreignBrand(t) === 'ArrayBuffer' ? N.foreignBytes(t) : null;
        n = N.foreignNative(t, 'transferOut');
        if (bytes) n = bytes;
      } else n = t instanceof ArrayBuffer ? t.transfer() : t[transferSym]();
      moved.set(placeholders.get(t), n);
      return n;
    });
    if (fixups.length) {
      const resolve = (x, seen2) => {
        if (x === null || typeof x !== 'object' || seen2.has(x)) return x;
        seen2.add(x);
        if (x.__ph) return moved.get(x.__ph);
        if (x.__view !== undefined) return fixups[x.__view](moved);
        if (x instanceof Map) { for (const [k, y] of Array.from(x)) { const ny = resolve(y, seen2); if (ny !== y) x.set(k, ny); } return x; }
        if (x instanceof Set) { for (const y of Array.from(x)) { const ny = resolve(y, seen2); if (ny !== y) { x.delete(y); x.add(ny); } } return x; }
        if (Array.isArray(x) || Object.getPrototypeOf(x) === Object.prototype) {
          for (const k of Object.keys(x)) { const y = x[k]; const ny = resolve(y, seen2); if (ny !== y) x[k] = ny; }
        }
        return x;
      };
      return { value: resolve(result, new Set()), transferred };
    }
    return { value: result, transferred };
  }
  // Objects whose prototype chain is ordinary (class instances of user code)
  // serialize like plain objects; platform objects without hooks do not.
  const platformProtos = new Set();
  function isPlainish(v) {
    for (let p = Object.getPrototypeOf(v); p && p !== Object.prototype; p = Object.getPrototypeOf(p)) {
      if (platformProtos.has(p) || Object.prototype.hasOwnProperty.call(p, Symbol.toStringTag)) return false;
      if (p === Promise.prototype || p === WeakMap.prototype || p === WeakSet.prototype || (typeof WeakRef !== 'undefined' && p === WeakRef.prototype)) return false;
    }
    return true;
  }
  N.serializeWithTransfer = serializeWithTransfer;
  // For another realm transferring one of our objects (N.foreignNative):
  // undefined (not transferable), 'detached' or 'ok'; and the move itself.
  N.transferState = (t) => {
    if (t instanceof ArrayBuffer) return t.detached ? 'detached' : 'ok';
    if (t && typeof t[transferSym] === 'function') return t[detachedSym] ? 'detached' : 'ok';
    return undefined;
  };
  N.transferOut = (t) => serializeWithTransfer(undefined, [t]).transferred[0];
  function structuredClone(value, opts) {
    if (arguments.length === 0) throw new TypeError("Failed to execute 'structuredClone' on 'Window': 1 argument required, but only 0 present.");
    const transfer = opts && opts.transfer !== undefined ? opts.transfer : [];
    return serializeWithTransfer(value, transfer).value;
  }
  defineGlobal('structuredClone', structuredClone);

  N.setHelpers({
    queueMicrotask: enqueueMicrotask,
    domException: (msg, name) => new DOMException(msg, name),
    structuredClone,
  });

  // ---------------------------------------------------------------- iteration on DOM lists
  const listIter = (proto, withForEach = true) => {
    define(proto, Symbol.iterator, Array.prototype.values);
    if (withForEach) {
      define(proto, 'forEach', Array.prototype.forEach);
      define(proto, 'entries', Array.prototype.entries);
      define(proto, 'keys', Array.prototype.keys);
      define(proto, 'values', Array.prototype.values);
    }
  };
  listIter(NodeList.prototype);
  listIter(HTMLCollection.prototype, false);
  listIter(DOMTokenList.prototype);
  listIter(NamedNodeMap.prototype, false);
  listIter(CSSStyleDeclaration.prototype, false);
  for (const p of [NodeList.prototype, HTMLCollection.prototype, DOMTokenList.prototype, NamedNodeMap.prototype, CSSStyleDeclaration.prototype]) {
    Object.defineProperty(p, 'length', {
      get() {
        const l = N.listLength ? N.listLength(this) : -1;
        if (l >= 0) return l;
        let n = 0;
        while (Object.prototype.hasOwnProperty.call(this, n)) n++;
        return n;
      },
      configurable: true,
    });
  }

  // ---------------------------------------------------------------- URL, URLSearchParams
  // WebIDL USVString conversion: lone surrogates become U+FFFD.
  const usv = (v) => {
    const s = String(v);
    let out = '', last = 0;
    for (let i = 0; i < s.length; i++) {
      const c = s.charCodeAt(i);
      if (c < 0xd800 || c > 0xdfff) continue;
      if (c <= 0xdbff && i + 1 < s.length) { const d = s.charCodeAt(i + 1); if (d >= 0xdc00 && d <= 0xdfff) { i++; continue; } }
      out += s.slice(last, i) + '�'; last = i + 1;
    }
    return last === 0 ? s : out + s.slice(last);
  };
  // UTF-8 decoding with U+FFFD for each maximal invalid subpart.
  const utf8Decode = (b) => {
    let out = '';
    for (let i = 0; i < b.length;) {
      const c = b[i];
      if (c < 0x80) { out += String.fromCharCode(c); i++; continue; }
      let need = 0, cp = 0, lo = 0x80, hi = 0xbf;
      if (c >= 0xc2 && c <= 0xdf) { need = 1; cp = c & 0x1f; }
      else if (c >= 0xe0 && c <= 0xef) { need = 2; cp = c & 0xf; if (c === 0xe0) lo = 0xa0; if (c === 0xed) hi = 0x9f; }
      else if (c >= 0xf0 && c <= 0xf4) { need = 3; cp = c & 7; if (c === 0xf0) lo = 0x90; if (c === 0xf4) hi = 0x8f; }
      else { out += '�'; i++; continue; }
      let j = i + 1, ok = true;
      for (let k = 0; k < need; k++, j++) {
        const d = b[j];
        if (d === undefined || d < lo || d > hi) { ok = false; break; }
        lo = 0x80; hi = 0xbf; cp = (cp << 6) | (d & 0x3f);
      }
      out += ok ? String.fromCodePoint(cp) : '�';
      i = j;
    }
    return out;
  };
  // application/x-www-form-urlencoded byte serializer and parser.
  const encodeForm = (s) => encodeURIComponent(s).replace(/%20/g, '+').replace(/[!'()~]/g, (c) => '%' + c.charCodeAt(0).toString(16).toUpperCase());
  const decodeForm = (s) => {
    s = s.replace(/\+/g, ' ');
    if (s.indexOf('%') < 0) return s;
    return s.replace(/(?:%[0-9A-Fa-f]{2})+/g, (m) => {
      const bytes = [];
      for (let i = 0; i < m.length; i += 3) bytes.push(parseInt(m.substr(i + 1, 2), 16));
      return utf8Decode(bytes);
    });
  };
  const parseForm = (s, list) => {
    list.length = 0;
    for (const part of s.split('&')) {
      if (!part) continue;
      const i = part.indexOf('=');
      list.push(i < 0 ? [decodeForm(part), ''] : [decodeForm(part.slice(0, i)), decodeForm(part.slice(i + 1))]);
    }
    return list;
  };
  const argsRequired = (n, args, method, iface) => {
    if (args.length < n) throw new TypeError(`Failed to execute '${method}' on '${iface}': ${n} argument${n > 1 ? 's' : ''} required, but only ${args.length} present.`);
  };
  // WebIDL interface members are enumerable (unlike class members).
  const enumerableMembers = (cls) => {
    for (const k of Object.getOwnPropertyNames(cls.prototype)) {
      if (k === 'constructor') continue;
      const d = Object.getOwnPropertyDescriptor(cls.prototype, k);
      d.enumerable = true;
      Object.defineProperty(cls.prototype, k, d);
    }
  };
  const IteratorPrototype = Object.getPrototypeOf(Object.getPrototypeOf([][Symbol.iterator]()));
  // A live iterator over a [name, value] list (kind 0 keys, 1 values, 2 entries).
  class PairListIterator {
    #list; #kind; #i = 0;
    constructor(list, kind) { this.#list = list; this.#kind = kind; }
    next() {
      if (this.#i >= this.#list.length) return { value: undefined, done: true };
      const p = this.#list[this.#i++];
      return { value: this.#kind === 0 ? p[0] : this.#kind === 1 ? p[1] : [p[0], p[1]], done: false };
    }
  }
  Object.setPrototypeOf(PairListIterator.prototype, IteratorPrototype);
  tag(PairListIterator, 'URLSearchParams Iterator');

  let attachParams; // (params, onUpdate(serialized|null), query) for URL objects
  let resetParams; // (params, query) replaces the list in place
  class URLSearchParams {
    #list = [];
    #url = null;
    static {
      attachParams = (p, onUpdate, q) => { p.#url = onUpdate; parseForm(q, p.#list); };
      resetParams = (p, q) => { parseForm(q, p.#list); };
    }
    constructor(init = '') {
      if (init !== null && (typeof init === 'object' || typeof init === 'function')) {
        const iter = init[Symbol.iterator];
        if (iter !== undefined && iter !== null) {
          if (typeof iter !== 'function') throw new TypeError("Failed to construct 'URLSearchParams': The provided value cannot be converted to a sequence.");
          for (const pair of init) {
            if (pair === null || (typeof pair !== 'object' && typeof pair !== 'function') || typeof pair[Symbol.iterator] !== 'function') {
              throw new TypeError("Failed to construct 'URLSearchParams': The provided value cannot be converted to a sequence.");
            }
            const a = Array.from(pair);
            if (a.length !== 2) throw new TypeError("Failed to construct 'URLSearchParams': Sequence initializer must only contain pair elements");
            this.#list.push([usv(a[0]), usv(a[1])]);
          }
        } else {
          for (const k of Object.keys(init)) {
            const name = usv(k), value = usv(init[k]);
            const e = this.#list.find((p) => p[0] === name);
            if (e) e[1] = value; else this.#list.push([name, value]);
          }
        }
        return;
      }
      let s = usv(init);
      if (s.startsWith('?')) s = s.slice(1);
      parseForm(s, this.#list);
    }
    #update() { if (this.#url) { const s = this.toString(); this.#url(s === '' ? null : s); } }
    get size() { return this.#list.length; }
    append(name, value) {
      argsRequired(2, arguments, 'append', 'URLSearchParams');
      this.#list.push([usv(name), usv(value)]); this.#update();
    }
    delete(name, value) {
      argsRequired(1, arguments, 'delete', 'URLSearchParams');
      name = usv(name); if (value !== undefined) value = usv(value);
      const l = this.#list;
      for (let i = l.length - 1; i >= 0; i--) if (l[i][0] === name && (value === undefined || l[i][1] === value)) l.splice(i, 1);
      this.#update();
    }
    get(name) {
      argsRequired(1, arguments, 'get', 'URLSearchParams');
      name = usv(name); const p = this.#list.find((p) => p[0] === name); return p ? p[1] : null;
    }
    getAll(name) {
      argsRequired(1, arguments, 'getAll', 'URLSearchParams');
      name = usv(name); return this.#list.filter((p) => p[0] === name).map((p) => p[1]);
    }
    has(name, value) {
      argsRequired(1, arguments, 'has', 'URLSearchParams');
      name = usv(name); if (value !== undefined) value = usv(value);
      return this.#list.some((p) => p[0] === name && (value === undefined || p[1] === value));
    }
    set(name, value) {
      argsRequired(2, arguments, 'set', 'URLSearchParams');
      name = usv(name); value = usv(value);
      const l = this.#list;
      const i = l.findIndex((p) => p[0] === name);
      if (i < 0) l.push([name, value]);
      else {
        l[i][1] = value;
        for (let j = l.length - 1; j > i; j--) if (l[j][0] === name) l.splice(j, 1);
      }
      this.#update();
    }
    sort() {
      const sorted = this.#list.map((p, i) => [p, i]).sort((a, b) => (a[0][0] < b[0][0] ? -1 : a[0][0] > b[0][0] ? 1 : a[1] - b[1]));
      for (let i = 0; i < sorted.length; i++) this.#list[i] = sorted[i][0];
      this.#update();
    }
    forEach(cb, thisArg) {
      if (typeof cb !== 'function') throw new TypeError("Failed to execute 'forEach' on 'URLSearchParams': The callback provided as parameter 1 is not a function.");
      for (let i = 0; i < this.#list.length; i++) { const p = this.#list[i]; cb.call(thisArg, p[1], p[0], this); }
    }
    keys() { return new PairListIterator(this.#list, 0); }
    values() { return new PairListIterator(this.#list, 1); }
    entries() { return new PairListIterator(this.#list, 2); }
    toString() { return this.#list.map((p) => encodeForm(p[0]) + '=' + encodeForm(p[1])).join('&'); }
  }
  enumerableMembers(URLSearchParams);
  define(URLSearchParams.prototype, Symbol.iterator, URLSearchParams.prototype.entries);
  tag(URLSearchParams, 'URLSearchParams');
  defineGlobal('URLSearchParams', URLSearchParams);

  const blobURLs = new Map();
  N.blobURLs = blobURLs; // fetch.js resolves blob: URLs through this map
  {
    // A blob URL another realm of the browser created (same origin): from
    // the Go blob URL store (blob_urls.go).
    const localGet = blobURLs.get.bind(blobURLs);
    blobURLs.get = (k) => {
      const b = localGet(k);
      if (b !== undefined || !N.blobURLLookup) return b;
      const r = N.blobURLLookup(String(k));
      return r ? new globalThis.Blob([r.bytes], { type: r.type }) : undefined;
    };
  }
  const parseWithBase = (url, base) => (base === undefined ? N.parseURL(usv(url)) : N.parseURL(usv(url), usv(base)));
  class URL {
    #r; #params;
    constructor(url, base) {
      argsRequired(1, arguments, 'constructor', 'URL');
      const r = parseWithBase(url, base);
      if (!r) throw new TypeError("Failed to construct 'URL': Invalid URL");
      this.#r = r;
      this.#params = new URLSearchParams();
      attachParams(this.#params, (q) => { this.#r = N.urlSet(this.#r.href, 'query', q) || this.#r; }, r.query || '');
    }
    static canParse(url, base) { argsRequired(1, arguments, 'canParse', 'URL'); return parseWithBase(url, base) !== null; }
    static parse(url, base) { argsRequired(1, arguments, 'parse', 'URL'); try { return new URL(url, base); } catch (e) { return null; } }
    static createObjectURL(obj) {
      const id = 'blob:' + N.parseURL(N.documentURL()).origin + '/' + crypto.randomUUID();
      blobURLs.set(id, obj);
      if (N.mediaSourceURL(id, obj)) return id; // a MediaSource, for a media element (media_source.go)
      const bytes = N.blobBytes && N.blobBytes(obj);
      if (bytes) N.blobURLRegister(id, bytes, obj.type); // for navigations and loads (blob_urls.go)
      return id;
    }
    static revokeObjectURL(id) { id = usv(id); blobURLs.delete(id); N.blobURLRevoke(id); }
    #apply(component, v) { const r = N.urlSet(this.#r.href, component, usv(v)); if (r) this.#r = r; }
    get href() { return this.#r.href; }
    set href(v) {
      const r = N.parseURL(usv(v));
      if (!r) throw new TypeError("Failed to set the 'href' property on 'URL': Invalid URL");
      this.#r = r;
      resetParams(this.#params, r.query || '');
    }
    get origin() { return this.#r.origin; }
    get protocol() { return this.#r.protocol; }
    set protocol(v) { this.#apply('protocol', v); }
    get username() { return this.#r.username; }
    set username(v) { this.#apply('username', v); }
    get password() { return this.#r.password; }
    set password(v) { this.#apply('password', v); }
    get host() { return this.#r.host; }
    set host(v) { this.#apply('host', v); }
    get hostname() { return this.#r.hostname; }
    set hostname(v) { this.#apply('hostname', v); }
    get port() { return this.#r.port; }
    set port(v) { this.#apply('port', v); }
    get pathname() { return this.#r.pathname; }
    set pathname(v) { this.#apply('pathname', v); }
    get search() { return this.#r.search; }
    set search(v) {
      v = usv(v);
      this.#apply('search', v);
      resetParams(this.#params, v.startsWith('?') ? v.slice(1) : v);
    }
    get searchParams() { return this.#params; }
    get hash() { return this.#r.hash; }
    set hash(v) { this.#apply('hash', v); }
    toString() { return this.#r.href; }
    toJSON() { return this.#r.href; }
  }
  enumerableMembers(URL);
  tag(URL, 'URL');
  defineGlobal('URL', URL);
  defineGlobal('webkitURL', URL);

  // ---------------------------------------------------------------- encoding
  // goja has no SharedArrayBuffer: a stand-in whose instances are ordinary
  // (non-shared) ArrayBuffers, so views and BufferSource checks accept them.
  if (typeof G.SharedArrayBuffer === 'undefined') {
    const SAB = function SharedArrayBuffer(length = 0) {
      if (!new.target) throw new TypeError("Constructor SharedArrayBuffer requires 'new'");
      return Object.setPrototypeOf(new ArrayBuffer(length), new.target.prototype);
    };
    SAB.prototype = Object.create(ArrayBuffer.prototype, {
      constructor: { value: SAB, writable: true, configurable: true },
      [Symbol.toStringTag]: { value: 'SharedArrayBuffer', configurable: true },
      growable: { get() { return false; }, configurable: true },
      maxByteLength: { get() { return this.byteLength; }, configurable: true },
    });
    defineGlobal('SharedArrayBuffer', SAB);
  }
  const isBufferSource = (x) => x instanceof ArrayBuffer || ArrayBuffer.isView(x);
  // The bytes a BufferSource holds now (empty once detached).
  const bufferBytes = (x) => {
    if (ArrayBuffer.isView(x)) return x.buffer.detached ? new Uint8Array(0) : new Uint8Array(x.buffer, x.byteOffset, x.byteLength);
    return x.detached ? new Uint8Array(0) : new Uint8Array(x);
  };
  const isDictLike = (x) => x === undefined || x === null || typeof x === 'object' || typeof x === 'function';

  class TextEncoder {
    get encoding() { return 'utf-8'; }
    encode(input = undefined) { return new Uint8Array(N.utf8Encode(input === undefined ? '' : String(input))); }
    encodeInto(source, destination) {
      if (arguments.length < 2) throw new TypeError(`Failed to execute 'encodeInto' on 'TextEncoder': 2 arguments required, but only ${arguments.length} present.`);
      const s = String(source);
      if (!(destination instanceof Uint8Array)) throw new TypeError("Failed to execute 'encodeInto' on 'TextEncoder': parameter 2 is not of type 'Uint8Array'.");
      if (destination.buffer.detached || destination.byteLength === 0) return { read: 0, written: 0 };
      const [read, written] = N.encodeInto(s, destination);
      return { read, written };
    }
  }
  tag(TextEncoder, 'TextEncoder');
  defineGlobal('TextEncoder', TextEncoder);

  const bomEncodings = new Set(['utf-8', 'utf-16le', 'utf-16be']);
  class TextDecoder {
    #enc; #fatal; #ignoreBOM; #dec; #bomSeen = false; #doNotFlush = false;
    constructor(label = 'utf-8', options = undefined) {
      const enc = N.encodingName(String(label));
      if (!isDictLike(options)) throw new TypeError("Failed to construct 'TextDecoder': The provided value is not of type 'TextDecoderOptions'.");
      const fatal = options ? !!options.fatal : false;
      const ignoreBOM = options ? !!options.ignoreBOM : false;
      if (!enc) throw new RangeError(`Failed to construct 'TextDecoder': The encoding label provided ('${label}') is invalid.`);
      this.#enc = enc; this.#fatal = fatal; this.#ignoreBOM = ignoreBOM;
      this.#dec = N.textDecoder(enc, fatal);
    }
    get encoding() { return this.#enc; }
    get fatal() { return this.#fatal; }
    get ignoreBOM() { return this.#ignoreBOM; }
    decode(input = undefined, options = undefined) {
      if (input !== undefined && !isBufferSource(input)) throw new TypeError("Failed to execute 'decode' on 'TextDecoder': The provided value is not of type '(ArrayBuffer or ArrayBufferView)'.");
      if (!isDictLike(options)) throw new TypeError("Failed to execute 'decode' on 'TextDecoder': The provided value is not of type 'TextDecodeOptions'.");
      const stream = options ? !!options.stream : false;
      if (!this.#doNotFlush) { this.#dec.reset(); this.#bomSeen = false; }
      this.#doNotFlush = stream;
      // The bytes are read after the options were converted.
      let out = this.#dec.decode(input === undefined ? null : bufferBytes(input), stream);
      if (out === null) {
        this.#bomSeen = false;
        throw new TypeError(`Failed to execute 'decode' on 'TextDecoder': The encoded data was not valid for encoding ${this.#enc}`);
      }
      if (!this.#ignoreBOM && !this.#bomSeen && bomEncodings.has(this.#enc) && out.length > 0) {
        this.#bomSeen = true;
        if (out.charCodeAt(0) === 0xFEFF) out = out.slice(1);
      }
      return out;
    }
  }
  tag(TextDecoder, 'TextDecoder');
  defineGlobal('TextDecoder', TextDecoder);

  // ---------------------------------------------------------------- Blob, File, FileReader
  const blobData = new WeakMap(); // Blob -> { bytes: Uint8Array, type }
  const fileData = new WeakMap(); // File -> { name, lastModified }
  const blobInternal = {};
  // The data of a Blob of ours, or a copy of another realm's Blob's.
  const blobDataOf = (b) => {
    const d = blobData.get(b);
    if (d || b === null || typeof b !== 'object' || N.foreignBytes === undefined) return d;
    const brand = N.foreignBrand(b);
    if (brand !== 'Blob' && brand !== 'File') return undefined;
    const bytes = N.foreignBytes(b);
    return bytes ? { bytes: new Uint8Array(bytes), type: String(b.type) } : undefined;
  };
  const blobOf = (b, what) => {
    const d = blobData.get(b);
    if (!d) throw new TypeError(`Failed to execute '${what}' on 'Blob': Illegal invocation`);
    return d;
  };
  // A Blob type is kept verbatim but lowercased, or emptied if it has any
  // character outside U+0020..U+007E.
  const blobType = (t) => (/[^\x20-\x7E]/.test(t) ? '' : t.toLowerCase());
  const blobParts = (parts, iface) => {
    if (parts === undefined) return [];
    if ((typeof parts !== 'object' && typeof parts !== 'function') || parts === null || typeof parts[Symbol.iterator] !== 'function') {
      throw new TypeError(`Failed to construct '${iface}': The provided value cannot be converted to a sequence.`);
    }
    const out = [];
    for (const p of parts) {
      if (blobData.has(p) || isBufferSource(p)) { out.push(p); continue; }
      // Another realm's Blob or buffer source: a copy of its bytes.
      const b = p !== null && typeof p === 'object' && N.foreignBrand(p) !== undefined ? N.foreignBytes(p) : null;
      out.push(b ? new Uint8Array(b) : String(p));
    }
    return out;
  };
  const blobOptions = (o, iface, isFile) => {
    if (!isDictLike(o)) throw new TypeError(`Failed to construct '${iface}': The provided value is not of type '${isFile ? 'FilePropertyBag' : 'BlobPropertyBag'}'.`);
    const r = { endings: 'transparent', type: '', lastModified: undefined };
    if (o === undefined || o === null) return r;
    const endings = o.endings;
    if (endings !== undefined) {
      r.endings = String(endings);
      if (r.endings !== 'transparent' && r.endings !== 'native') throw new TypeError(`Failed to construct '${iface}': Failed to read the 'endings' property from 'BlobPropertyBag': The provided value '${r.endings}' is not a valid enum value of type EndingType.`);
    }
    if (isFile) {
      const lm = o.lastModified;
      if (lm !== undefined) { const n = Number(lm); r.lastModified = Number.isFinite(n) ? Math.trunc(n) : 0; }
    }
    const type = o.type;
    if (type !== undefined) r.type = String(type);
    return r;
  };
  const blobBytesOf = (parts, endings) => {
    const chunks = [];
    let len = 0;
    for (const p of parts) {
      let b;
      if (typeof p === 'string') b = new Uint8Array(N.utf8Encode(endings === 'native' ? p.replace(/\r\n?/g, '\n') : p));
      else if (blobData.has(p)) b = blobData.get(p).bytes;
      else b = bufferBytes(p);
      chunks.push(b);
      len += b.length;
    }
    if (chunks.length === 1 && typeof parts[0] === 'string') return chunks[0];
    const out = new Uint8Array(len);
    let o = 0;
    for (const c of chunks) { out.set(c, o); o += c.length; }
    return out;
  };
  const makeBlob = (proto, bytes, type) => {
    const b = Object.create(proto);
    blobData.set(b, { bytes, type });
    return b;
  };
  class Blob {
    constructor(parts = undefined, options = undefined) {
      if (parts === blobInternal) { blobData.set(this, options); return; }
      const list = blobParts(parts, 'Blob');
      const o = blobOptions(options, 'Blob', false);
      blobData.set(this, { bytes: blobBytesOf(list, o.endings), type: blobType(o.type) });
    }
    get size() { return blobOf(this, 'size').bytes.length; }
    get type() { return blobOf(this, 'type').type; }
    slice(start = undefined, end = undefined, contentType = undefined) {
      const { bytes } = blobOf(this, 'slice');
      const size = bytes.length;
      const rel = (x, def) => {
        if (x === undefined) return def;
        let n = Math.trunc(Number(x)) || 0;
        return n < 0 ? Math.max(size + n, 0) : Math.min(n, size);
      };
      const from = rel(start, 0), to = rel(end, size);
      const type = contentType === undefined ? '' : blobType(String(contentType));
      return makeBlob(Blob.prototype, bytes.slice(from, Math.max(to, from)), type);
    }
    text() {
      try { return Promise.resolve(new TextDecoder().decode(blobOf(this, 'text').bytes)); } catch (e) { return Promise.reject(e); }
    }
    arrayBuffer() {
      try { return Promise.resolve(blobOf(this, 'arrayBuffer').bytes.slice().buffer); } catch (e) { return Promise.reject(e); }
    }
    bytes() {
      try { return Promise.resolve(blobOf(this, 'bytes').bytes.slice()); } catch (e) { return Promise.reject(e); }
    }
    stream() { return N.streamFromBytes(blobOf(this, 'stream').bytes); }
    [cloneSym]() { const d = blobOf(this, 'clone'); return makeBlob(Blob.prototype, d.bytes, d.type); }
  }
  tag(Blob, 'Blob');
  defineGlobal('Blob', Blob);
  N.blobBytes = (b) => { const d = blobData.get(b); return d ? d.bytes : null; };
  // A Blob of these bytes, with this type as it is (Body's blob()).
  N.makeBlob = (bytes, type) => makeBlob(Blob.prototype, bytes, type);

  class File extends Blob {
    constructor(fileBits, fileName, options = undefined) {
      if (arguments.length < 2) throw new TypeError(`Failed to construct 'File': 2 arguments required, but only ${arguments.length} present.`);
      const list = blobParts(fileBits, 'File');
      const name = String(fileName);
      const o = blobOptions(options, 'File', true);
      // Bytes are read once every argument is converted.
      super(blobInternal, { bytes: blobBytesOf(list, o.endings), type: blobType(o.type) });
      fileData.set(this, { name, lastModified: o.lastModified === undefined ? Date.now() : o.lastModified });
    }
    get name() { const f = fileData.get(this); if (!f) throw new TypeError('Illegal invocation'); return f.name; }
    get lastModified() { const f = fileData.get(this); if (!f) throw new TypeError('Illegal invocation'); return f.lastModified; }
    get webkitRelativePath() { const f = fileData.get(this); if (!f) throw new TypeError('Illegal invocation'); return f.relativePath || ''; }
    [cloneSym]() {
      const d = blobOf(this, 'clone'), f = fileData.get(this);
      const c = makeBlob(File.prototype, d.bytes, d.type);
      fileData.set(c, { ...f });
      return c;
    }
  }
  tag(File, 'File');
  defineGlobal('File', File);
  // makeFile makes a File of bytes (a Uint8Array) without the constructor's
  // conversions (a file input's selection, made by automation).
  N.fileName = (f) => fileData.get(f)?.name || '';
  N.makeFile = (bytes, name, type, lastModified, relativePath) => {
    const f = makeBlob(File.prototype, bytes, blobType(type));
    fileData.set(f, { name, lastModified, relativePath });
    return f;
  };

  const frData = new WeakMap();
  const frOf = (r) => { const d = frData.get(r); if (!d) throw new TypeError('Illegal invocation'); return d; };
  const binaryString = (bytes) => {
    let s = '';
    for (let i = 0; i < bytes.length; i += 8192) s += String.fromCharCode.apply(null, bytes.subarray(i, i + 8192));
    return s;
  };
  class FileReader extends EventTarget {
    constructor() { super(); frData.set(this, { state: 0, result: null, error: null, gen: 0 }); }
    get readyState() { return frOf(this).state; }
    get result() { return frOf(this).result; }
    get error() { return frOf(this).error; }
    #fire(type, loaded, total) {
      if (N.realmGone()) return; // its realm is gone: nothing to fire in
      this.dispatchEvent(new ProgressEvent(type, { lengthComputable: true, loaded, total }));
    }
    // The read operation: loadstart, progress, then load (or error) and
    // loadend, each in its own task.
    #read(blob, what, pack) {
      const d = frOf(this);
      // A reader reads from tasks of its realm, which can't run once it's gone.
      if (N.realmGone()) throw new DOMException(`Failed to execute '${what}' on 'FileReader': The document is not fully active.`, 'AbortError');
      const data = blobDataOf(blob);
      if (!data) throw new TypeError(`Failed to execute '${what}' on 'FileReader': parameter 1 is not of type 'Blob'.`);
      if (d.state === 1) throw new DOMException(`Failed to execute '${what}' on 'FileReader': The object is already busy reading Blobs.`, 'InvalidStateError');
      d.state = 1; d.result = null; d.error = null;
      const gen = ++d.gen;
      const bytes = data.bytes, total = bytes.length;
      setTimeout(() => {
        if (d.gen !== gen) return;
        this.#fire('loadstart', 0, total);
        setTimeout(() => {
          if (d.gen !== gen) return;
          if (total > 0) this.#fire('progress', total, total);
          setTimeout(() => {
            if (d.gen !== gen) return;
            d.state = 2;
            try {
              d.result = pack(bytes, data);
            } catch (e) {
              d.error = e;
              this.#fire('error', total, total);
              if (d.state !== 1) this.#fire('loadend', total, total);
              return;
            }
            this.#fire('load', total, total);
            if (d.state !== 1) this.#fire('loadend', total, total);
          });
        });
      });
    }
    readAsArrayBuffer(blob) { this.#read(blob, 'readAsArrayBuffer', (b) => b.slice().buffer); }
    readAsBinaryString(blob) { this.#read(blob, 'readAsBinaryString', binaryString); }
    readAsText(blob, encoding = undefined) {
      const label = encoding === undefined ? undefined : String(encoding);
      this.#read(blob, 'readAsText', (b, data) => {
        let enc = label === undefined ? null : N.encodingName(label);
        if (!enc) { const m = /;\s*charset=("?)([^";]+)\1/i.exec(data.type); if (m) enc = N.encodingName(m[2]); }
        if (b[0] === 0xEF && b[1] === 0xBB && b[2] === 0xBF) enc = 'utf-8';
        else if (b[0] === 0xFE && b[1] === 0xFF) enc = 'utf-16be';
        else if (b[0] === 0xFF && b[1] === 0xFE) enc = 'utf-16le';
        return new TextDecoder(enc || 'utf-8').decode(b);
      });
    }
    readAsDataURL(blob) {
      this.#read(blob, 'readAsDataURL', (b, data) => 'data:' + (data.type || 'application/octet-stream') + ';base64,' + btoa(binaryString(b)));
    }
    abort() {
      const d = frOf(this);
      if (d.state === 0 || d.state === 2) { d.result = null; return; }
      d.state = 2; d.result = null; d.gen++;
      this.#fire('abort', 0, 0);
      if (d.state !== 1) this.#fire('loadend', 0, 0);
    }
  }
  for (const [k, v] of [['EMPTY', 0], ['LOADING', 1], ['DONE', 2]]) {
    Object.defineProperty(FileReader, k, { value: v, enumerable: true });
    Object.defineProperty(FileReader.prototype, k, { value: v, enumerable: true });
  }
  for (const t of ['loadstart', 'progress', 'load', 'abort', 'error', 'loadend']) defineEventHandler(FileReader.prototype, t);
  tag(FileReader, 'FileReader');
  defineGlobal('FileReader', FileReader);

  // Streams: see streams.js.

  // ---------------------------------------------------------------- AbortController
  // DOM Standard: AbortSignal with dependent signals (AbortSignal.any) and the
  // signal-abort algorithm (sources fire before their dependents).
  const ABORT_KEY = {};
  const ABORT_FN = Symbol('abort');
  const abortError = () => new DOMException('signal is aborted without reason', 'AbortError');
  const setTimeoutRef = G.setTimeout;
  class AbortSignal extends EventTarget {
    #aborted = false; #reason = undefined;
    #dependent = false; #sources = []; #dependents = [];
    constructor(key) {
      if (key !== ABORT_KEY) throw new TypeError('Illegal constructor');
      super();
    }
    get aborted() { return this.#aborted; }
    get reason() { return this.#reason; }
    throwIfAborted() { if (this.#aborted) throw this.#reason; }
    static #is(x) { try { x.#aborted; return true; } catch { return false; } }
    static abort(reason) {
      const s = new AbortSignal(ABORT_KEY);
      s.#aborted = true;
      s.#reason = reason === undefined ? abortError() : reason;
      return s;
    }
    static timeout(milliseconds) {
      // [EnforceRange] unsigned long long
      let ms = Number(milliseconds);
      if (!Number.isFinite(ms) || (ms = Math.trunc(ms)) < 0 || ms > Number.MAX_SAFE_INTEGER) {
        throw new TypeError("Failed to execute 'timeout' on 'AbortSignal': Value is outside the 'unsigned long long' value range.");
      }
      const s = new AbortSignal(ABORT_KEY);
      // Timers longer than a signed 32-bit delay are effectively never.
      if (ms <= 0x7fffffff) setTimeoutRef(() => signalAbort(s, new DOMException('signal timed out', 'TimeoutError')), ms);
      return s;
    }
    static any(signals) {
      if (signals === null || (typeof signals !== 'object' && typeof signals !== 'function') || typeof signals[Symbol.iterator] !== 'function') {
        throw new TypeError("Failed to execute 'any' on 'AbortSignal': The provided value cannot be converted to a sequence.");
      }
      const list = [];
      for (const x of signals) {
        if (!AbortSignal.#is(x)) throw new TypeError("Failed to execute 'any' on 'AbortSignal': Failed to convert value to 'AbortSignal'.");
        list.push(x);
      }
      const result = new AbortSignal(ABORT_KEY);
      for (const x of list) {
        if (x.#aborted) { result.#aborted = true; result.#reason = x.#reason; return result; }
      }
      result.#dependent = true;
      const link = (src) => {
        if (result.#sources.includes(src)) return;
        result.#sources.push(src);
        src.#dependents.push(result);
      };
      for (const x of list) {
        if (!x.#dependent) link(x);
        else for (const src of x.#sources) link(src);
      }
      return result;
    }
    static [ABORT_FN](signal, reason) {
      if (signal.#aborted) return;
      signal.#aborted = true;
      signal.#reason = reason === undefined ? abortError() : reason;
      const toAbort = [];
      for (const d of signal.#dependents) {
        if (d.#aborted) continue;
        d.#aborted = true;
        d.#reason = signal.#reason;
        toAbort.push(d);
      }
      signal.#dependents = [];
      const fire = (s) => {
        s.#sources = [];
        const ev = new Event('abort');
        if (typeof N.dispatchTrusted === 'function') N.dispatchTrusted(s, ev);
        else s.dispatchEvent(ev);
      };
      fire(signal);
      for (const d of toAbort) fire(d);
    }
  }
  const signalAbort = AbortSignal[ABORT_FN];
  delete AbortSignal[ABORT_FN];
  defineEventHandler(AbortSignal.prototype, 'abort');
  tag(AbortSignal, 'AbortSignal');
  defineGlobal('AbortSignal', AbortSignal);
  class AbortController {
    #signal = new AbortSignal(ABORT_KEY);
    get signal() { return this.#signal; }
    abort(reason = undefined) { signalAbort(this.#signal, reason); }
  }
  tag(AbortController, 'AbortController');
  defineGlobal('AbortController', AbortController);


  // ---------------------------------------------------------------- observers
  class ResizeObserver {
    #cb; #targets = new Set();
    constructor(cb) { if (typeof cb !== 'function') throw new TypeError("Failed to construct 'ResizeObserver': The callback provided as parameter 1 is not a function."); this.#cb = cb; }
    observe(t) {
      if (this.#targets.has(t)) return;
      this.#targets.add(t);
      requestAnimationFrame(() => {
        if (!this.#targets.has(t)) return;
        const r = t.getBoundingClientRect();
        const size = [{ inlineSize: r.width, blockSize: r.height }];
        this.#cb([{ target: t, contentRect: r, borderBoxSize: size, contentBoxSize: size, devicePixelContentBoxSize: size }], this);
      });
    }
    unobserve(t) { this.#targets.delete(t); }
    disconnect() { this.#targets.clear(); }
  }
  defineGlobal('ResizeObserver', ResizeObserver);

  // ---------------------------------------------------------------- event handler attributes
  // onX accessors for JS-implemented EventTargets: the handler is wrapped in a
  // listener registered when first set (so it runs in registration order).
  const handlerStore = new WeakMap();
  const isProtoOf = Function.prototype.call.bind(Object.prototype.isPrototypeOf);
  function defineEventHandler(proto, name, onSet) {
    // (the receiver must be an instance, not the prototype: TypeError)
    const check = (that) => { if (that === proto || !isProtoOf(proto, that)) throw new TypeError('Illegal invocation'); };
    Object.defineProperty(proto, 'on' + name, {
      get() { check(this); const h = handlerStore.get(this); return (h && h[name] && h[name].fn) || null; },
      set(fn) {
        check(this);
        let h = handlerStore.get(this);
        if (!h) handlerStore.set(this, (h = {}));
        fn = typeof fn === 'function' || (typeof fn === 'object' && fn !== null) ? fn : null;
        if (!h[name]) {
          if (fn !== null) {
            const rec = (h[name] = { fn });
            rec.listener = function (ev) {
              const f = rec.fn;
              if (typeof f !== 'function') return;
              const r = f.call(this, ev);
              if (r === false) ev.preventDefault();
            };
            this.addEventListener(name, rec.listener);
          }
        } else if (fn === null) {
          this.removeEventListener(name, h[name].listener);
          delete h[name];
        } else h[name].fn = fn;
        if (onSet) onSet(this, fn);
      },
      configurable: true, enumerable: true,
    });
  }
  N.defineEventHandler = defineEventHandler;
  // Transfer list from the (sequence or StructuredSerializeOptions) argument.
  const transferArg = (arg) => {
    if (arg === undefined || arg === null) return [];
    if (typeof arg === 'object' && typeof arg[Symbol.iterator] === 'function') return Array.from(arg);
    if (typeof arg === 'object') return arg.transfer === undefined ? [] : Array.from(arg.transfer);
    throw new TypeError("Failed to execute 'postMessage': The provided value cannot be converted to a sequence.");
  };
  N.transferArg = transferArg;
  // window.postMessage(message, targetOrigin | options, transfer): the native
  // calls this to serialize; returns { data, ports }. Unlike a worker's or a
  // port's postMessage, Window's has no overload taking a sequence second:
  // an object there, an array included, is a WindowPostMessageOptions
  // dictionary, so postMessage(msg, [port]) transfers nothing (its
  // 'transfer' member is undefined), as in Chrome.
  N.prepareWindowMessage = function (message, targetOrigin, transfer) {
    const options = targetOrigin !== null && (typeof targetOrigin === 'object' || typeof targetOrigin === 'function');
    const list = options ? transferArg({ transfer: targetOrigin.transfer }) : transferArg(transfer);
    const { value, transferred } = serializeWithTransfer(message, list);
    return { data: value, ports: Object.freeze(transferred.filter((x) => x instanceof MessagePort)) };
  };

  // ---------------------------------------------------------------- messaging
  // MessageEvent.ports is a FrozenArray<MessagePort>: never null, and the same
  // frozen array on every read.
  if (typeof G.MessageEvent === 'function') {
    const d = Object.getOwnPropertyDescriptor(G.MessageEvent.prototype, 'ports');
    if (d && d.get) {
      const nativeGet = d.get;
      const frozen = new WeakMap();
      Object.defineProperty(G.MessageEvent.prototype, 'ports', {
        configurable: true, enumerable: d.enumerable,
        get: Object.getOwnPropertyDescriptor({
          get ports() {
            const v = nativeGet.call(this);
            if (Array.isArray(v) && Object.isFrozen(v)) return v;
            const src = v == null ? null : v;
            let c = frozen.get(this);
            if (!c || c.src !== src) {
              c = { src, out: Object.freeze(src === null ? [] : Array.from(src)) };
              frozen.set(this, c);
            }
            return c.out;
          },
        }, 'ports').get,
      });
    }
  }
  // A port's state lives in a record that moves with the port when it is
  // transferred: { owner, other, queue, enabled, closed }.
  const portRecs = new WeakMap();
  const portToken = Symbol('port');
  const portRec = (p) => { const r = portRecs.get(p); if (!r) throw new TypeError('Illegal invocation'); return r; };
  const deliverOne = (rec) => {
    if (!rec.enabled || !rec.owner || !rec.queue.length) return;
    const msg = rec.queue.shift();
    const ev = new MessageEvent('message', { data: msg.value, ports: Object.freeze(msg.ports.slice()) });
    rec.owner.dispatchEvent(ev);
  };
  const schedulePort = (rec, n) => { for (let i = 0; i < n; i++) setTimeout(() => deliverOne(rec)); };
  class MessagePort extends EventTarget {
    constructor(token) {
      if (token !== portToken) throw new TypeError('Illegal constructor');
      super();
    }
    postMessage(message, transfer) {
      const r = portRec(this);
      const list = transferArg(transfer);
      if (list.includes(this)) throw new DOMException("Failed to execute 'postMessage' on 'MessagePort': Port at index 0 contains the source port.", 'DataCloneError');
      const { value, transferred } = serializeWithTransfer(message, list);
      const target = r.other;
      if (r.closed || !target) return;
      const ports = transferred.filter((x) => x instanceof MessagePort);
      if (target.remote) { target.remote(value, ports); return; } // entangled with another realm's port (worker.js)
      target.queue.push({ value, ports });
      if (target.enabled) schedulePort(target, 1);
    }
    start() {
      const r = portRec(this);
      if (r.enabled || r.detached) return;
      r.enabled = true;
      schedulePort(r, r.queue.length);
    }
    close() {
      const r = portRec(this);
      r.closed = true;
      if (r.other) { r.other.other = null; r.other = null; }
    }
    get [detachedSym]() { const r = portRecs.get(this); return !r || !!r.detached; }
    [transferSym]() {
      const r = portRec(this);
      const np = new MessagePort(portToken);
      portRecs.set(this, { owner: null, other: null, queue: [], enabled: false, closed: true, detached: true });
      r.owner = np; r.enabled = false;
      portRecs.set(np, r);
      return np;
    }
  }
  // Internals for ports entangled across realms (worker.js).
  N.portInternals = { recOf: (p) => portRecs.get(p), setRec: (p, r) => portRecs.set(p, r), make: () => new MessagePort(portToken), schedule: schedulePort };
  defineEventHandler(MessagePort.prototype, 'message', (port, fn) => { if (fn) port.start(); });
  defineEventHandler(MessagePort.prototype, 'messageerror');
  tag(MessagePort, 'MessagePort');
  defineGlobal('MessagePort', MessagePort);
  const newPortPair = () => {
    const a = new MessagePort(portToken), b = new MessagePort(portToken);
    const ra = { owner: a, other: null, queue: [], enabled: false, closed: false };
    const rb = { owner: b, other: ra, queue: [], enabled: false, closed: false };
    ra.other = rb;
    portRecs.set(a, ra); portRecs.set(b, rb);
    return [a, b];
  };
  class MessageChannel {
    #p1; #p2;
    constructor() { [this.#p1, this.#p2] = newPortPair(); }
    get port1() { return this.#p1; }
    get port2() { return this.#p2; }
  }
  tag(MessageChannel, 'MessageChannel');
  defineGlobal('MessageChannel', MessageChannel);

  const channels = new Map();
  const bcState = new WeakMap();
  class BroadcastChannel extends EventTarget {
    constructor(name) {
      if (arguments.length < 1) throw new TypeError("Failed to construct 'BroadcastChannel': 1 argument required, but only 0 present.");
      super();
      const st = { name: String(name), closed: false };
      bcState.set(this, st);
      if (!channels.has(st.name)) channels.set(st.name, new Set());
      channels.get(st.name).add(this);
    }
    get name() { return bcState.get(this).name; }
    postMessage(message) {
      const st = bcState.get(this);
      if (!st) throw new TypeError('Illegal invocation');
      if (st.closed) throw new DOMException("Failed to execute 'postMessage' on 'BroadcastChannel': Channel is closed", 'InvalidStateError');
      if (N.realmGone()) return; // the channel went away with its realm
      const value = serializeWithTransfer(message, []).value;
      const origin = location.origin;
      const dests = Array.from(channels.get(st.name) || []).filter((c) => c !== this && !bcState.get(c).closed);
      for (const d of dests) {
        setTimeout(() => {
          if (bcState.get(d).closed) return;
          d.dispatchEvent(new MessageEvent('message', { data: structuredClone(value), origin }));
        });
      }
      if (N.bcPost) N.bcPost(st.name, value, origin); // other realms of the page (frames.go)
    }
    close() {
      const st = bcState.get(this);
      st.closed = true;
      const set = channels.get(st.name);
      if (set) { set.delete(this); if (!set.size) channels.delete(st.name); }
    }
  }
  // Delivery from another realm of the page (frames.go).
  N.bcDeliver = (name, value, origin) => {
    for (const d of Array.from(channels.get(name) || [])) {
      setTimeout(() => {
        if (bcState.get(d).closed) return;
        d.dispatchEvent(new MessageEvent('message', { data: structuredClone(value), origin }));
      });
    }
  };
  defineEventHandler(BroadcastChannel.prototype, 'message');
  defineEventHandler(BroadcastChannel.prototype, 'messageerror');
  tag(BroadcastChannel, 'BroadcastChannel');
  defineGlobal('BroadcastChannel', BroadcastChannel);
  // Worker: worker.js.

  // crypto, Crypto, SubtleCrypto, CryptoKey: webcrypto.js

  // ---------------------------------------------------------------- navigator extras
  // permissions, storage, plugins, mimeTypes, geolocation, connection,
  // userActivation and mediaDevices: navapis.js; locks: webapis.js.
  {
    // operations are data properties of the prototype, as WebIDL defines them
    const ops = {
      vibrate: () => true,
      share: () => Promise.reject(new DOMException('Share canceled', 'AbortError')),
      canShare: () => false,
      registerProtocolHandler() {},
      // Chrome 158 reports eight empty gamepad slots
      getGamepads: () => [null, null, null, null, null, null, null, null],
    };
    for (const [k, v] of Object.entries(ops)) Object.defineProperty(Navigator.prototype, k, { value: v, writable: true, configurable: true, enumerable: true });
  }
  class Notification extends EventTarget {
    static permission = 'default';
    static requestPermission(cb) { if (cb) cb('default'); return Promise.resolve('default'); }
    constructor(title, opts = {}) { super(); this.title = title; Object.assign(this, opts); }
    close() {}
  }
  defineGlobal('Notification', Notification);

  // ---------------------------------------------------------------- misc globals
  // The visual viewport: the layout viewport (no pinch zoom), less its
  // scrollbars. It fires resize with the window.
  if (!N.isWorker && typeof EventTarget === 'function') {
    const VV = N.hiddenSymbol('visualViewport');
    const prop = (o, k) => { const d = Object.getOwnPropertyDescriptor(o, k); return d && d.get; };
    const scrollX = prop(G, 'scrollX'), scrollY = prop(G, 'scrollY'), innerW = prop(G, 'innerWidth'), innerH = prop(G, 'innerHeight');
    const docEl = prop(Document.prototype, 'documentElement'), clientW = prop(Element.prototype, 'clientWidth'), clientH = prop(Element.prototype, 'clientHeight');
    const size = (inner, client) => { const e = docEl && docEl.call(document); return e && client ? client.call(e) : inner ? inner.call(G) : 0; };
    class VisualViewport extends EventTarget {
      #v;
      constructor(token) { if (token !== VV) throw new TypeError('Illegal constructor'); super(); this.#v = true; }
      static #check(o) { if (!(o !== null && typeof o === 'object' && #v in o)) throw new TypeError('Illegal invocation'); }
      get offsetLeft() { VisualViewport.#check(this); return 0; }
      get offsetTop() { VisualViewport.#check(this); return 0; }
      get pageLeft() { VisualViewport.#check(this); return scrollX ? scrollX.call(G) : 0; }
      get pageTop() { VisualViewport.#check(this); return scrollY ? scrollY.call(G) : 0; }
      get width() { VisualViewport.#check(this); return size(innerW, clientW); }
      get height() { VisualViewport.#check(this); return size(innerH, clientH); }
      get scale() { VisualViewport.#check(this); return 1; }
    }
    if (N.defineEventHandler) for (const t of ['resize', 'scroll', 'scrollend']) N.defineEventHandler(VisualViewport.prototype, t);
    tag(VisualViewport, 'VisualViewport');
    defineGlobal('VisualViewport', VisualViewport);
    const vv = new VisualViewport(VV);
    const { addEventListener: listen, dispatchEvent: dispatch } = EventTarget.prototype, Ev = Event;
    if (listen && dispatch) listen.call(G, 'resize', () => { dispatch.call(vv, new Ev('resize')); });
    Object.defineProperty(G, 'visualViewport', { // [Replaceable]
      get() { return vv; },
      set(v) { Object.defineProperty(G, 'visualViewport', { value: v, writable: true, enumerable: true, configurable: true }); },
      enumerable: true, configurable: true,
    });
  }

  // Trusted Types: policies make TrustedHTML, TrustedScript and
  // TrustedScriptURL values; no CSP here requires them, so sinks take
  // strings too.
  {
    const TT = N.hiddenSymbol('trustedTypes');
    const values = new WeakMap(); // Trusted* -> string
    const illegal = (t) => { if (t !== TT) throw new TypeError('Illegal constructor'); };
    const trusted = (name) => {
      const C = { [name]: class { constructor(t) { illegal(t); } } }[name];
      const str = (o) => { const v = values.get(o); if (v === undefined || !(o instanceof C)) throw new TypeError('Illegal invocation'); return v; };
      Object.defineProperties(C.prototype, Object.getOwnPropertyDescriptors({
        toJSON() { return str(this); },
        toString() { return str(this); },
      }));
      tag(C, name);
      defineGlobal(name, C);
      return C;
    };
    const TrustedHTML = trusted('TrustedHTML'), TrustedScript = trusted('TrustedScript'), TrustedScriptURL = trusted('TrustedScriptURL');
    const make = (C, s) => { const o = new C(TT); values.set(o, s); if (C === TrustedScript) N.codeLike(o); return o; };
    const is = (C, v) => v instanceof C && values.has(v);
    const policies = new WeakMap(); // TrustedTypePolicy -> { name, options }
    const policyOf = (o) => { const p = policies.get(o); if (!p) throw new TypeError('Illegal invocation'); return p; };
    const create = (method, C, member) => function (input) {
      const p = policyOf(this);
      if (arguments.length < 1) throw new TypeError(`Failed to execute '${method}' on 'TrustedTypePolicy': 1 argument required, but only 0 present.`);
      const fn = p.options[member];
      if (typeof fn !== 'function') {
        throw new TypeError(`Failed to execute '${method}' on 'TrustedTypePolicy': Policy ${p.name}'s TrustedTypePolicyOptions did not specify a '${member}' member.`);
      }
      const v = fn(String(input), ...Array.prototype.slice.call(arguments, 1));
      return make(C, v === null || v === undefined ? '' : String(v));
    };
    class TrustedTypePolicy {
      constructor(t) { illegal(t); }
      get name() { return policyOf(this).name; }
    }
    for (const [k, C] of [['createHTML', TrustedHTML], ['createScript', TrustedScript], ['createScriptURL', TrustedScriptURL]]) {
      const f = create(k, C, k);
      Object.defineProperty(f, 'name', { value: k });
      Object.defineProperty(TrustedTypePolicy.prototype, k, { value: f, writable: true, enumerable: true, configurable: true });
    }
    tag(TrustedTypePolicy, 'TrustedTypePolicy');
    defineGlobal('TrustedTypePolicy', TrustedTypePolicy);
    // The sinks of HTML's and DOM's IDL: what getAttributeType and
    // getPropertyType answer.
    const HTML = 'TrustedHTML', SCRIPT = 'TrustedScript', URL_ = 'TrustedScriptURL';
    const ATTRS = { iframe: { srcdoc: HTML }, script: { src: URL_ }, embed: { src: URL_ }, object: { data: URL_, codebase: URL_ } };
    const PROPS = {
      '*': { innerHTML: HTML, outerHTML: HTML },
      iframe: { srcdoc: HTML },
      script: { src: URL_, text: SCRIPT, innerText: SCRIPT, textContent: SCRIPT },
      embed: { src: URL_ },
      object: { data: URL_, codeBase: URL_ },
    };
    const lower = (v) => String(v).toLowerCase();
    let defaultPolicy = null, factory;
    class TrustedTypePolicyFactory {
      constructor(t) { illegal(t); }
      createPolicy(policyName) {
        if (this !== factory) throw new TypeError('Illegal invocation');
        if (arguments.length < 1) throw new TypeError("Failed to execute 'createPolicy' on 'TrustedTypePolicyFactory': 1 argument required, but only 0 present.");
        const name = String(policyName);
        const opts = arguments[1];
        if (opts !== undefined && opts !== null && typeof opts !== 'object' && typeof opts !== 'function') {
          throw new TypeError("Failed to execute 'createPolicy' on 'TrustedTypePolicyFactory': The provided value is not of type 'TrustedTypePolicyOptions'.");
        }
        const options = {};
        for (const k of ['createHTML', 'createScript', 'createScriptURL']) {
          const v = opts === undefined || opts === null ? undefined : opts[k];
          if (v !== undefined && typeof v !== 'function') {
            throw new TypeError(`Failed to execute 'createPolicy' on 'TrustedTypePolicyFactory': Failed to read the '${k}' property from 'TrustedTypePolicyOptions': The given value is not a function.`);
          }
          options[k] = v;
        }
        if (name === 'default' && defaultPolicy) {
          throw new TypeError(`Failed to execute 'createPolicy' on 'TrustedTypePolicyFactory': Policy with name "default" already exists.`);
        }
        const p = new TrustedTypePolicy(TT);
        policies.set(p, { name, options });
        if (name === 'default') defaultPolicy = p;
        return p;
      }
      isHTML(v) { return is(TrustedHTML, v); }
      isScript(v) { return is(TrustedScript, v); }
      isScriptURL(v) { return is(TrustedScriptURL, v); }
      getAttributeType(tagName, attribute) {
        const a = lower(attribute), ns = arguments[2], attrNs = arguments[3];
        if (attrNs !== undefined && attrNs !== null && attrNs !== '') return null;
        if (ns !== undefined && ns !== null && ns !== '' && ns !== 'http://www.w3.org/1999/xhtml') return null;
        if (a.startsWith('on')) return SCRIPT;
        const t = ATTRS[lower(tagName)];
        return (t && t[a]) || null;
      }
      getPropertyType(tagName, property) {
        const p = String(property), t = PROPS[lower(tagName)];
        return (t && t[p]) || PROPS['*'][p] || null;
      }
      getTypeMapping() {
        const m = { '*': { attributes: {}, properties: { innerHTML: HTML, outerHTML: HTML } } };
        for (const t of Object.keys(ATTRS)) m[t] = { attributes: Object.assign({}, ATTRS[t]), properties: Object.assign({}, PROPS[t]) };
        return m;
      }
      get emptyHTML() { return EMPTY_HTML; }
      get emptyScript() { return EMPTY_SCRIPT; }
      get defaultPolicy() { return defaultPolicy; }
    }
    const EMPTY_HTML = make(TrustedHTML, ''), EMPTY_SCRIPT = make(TrustedScript, '');
    tag(TrustedTypePolicyFactory, 'TrustedTypePolicyFactory');
    defineGlobal('TrustedTypePolicyFactory', TrustedTypePolicyFactory);
    factory = new TrustedTypePolicyFactory(TT);
    Object.defineProperty(G, 'trustedTypes', { get() { return factory; }, enumerable: true, configurable: true });
  }
  defineGlobal('caches', undefined);
  delete G.caches;
  if (!G.Audio) defineGlobal('Audio', function Audio(src) { const a = document.createElement('audio'); if (src !== undefined) a.src = src; return a; });
  if (!G.Touch) defineGlobal('Touch', class Touch { constructor(i = {}) { Object.assign(this, i); } });
  if (!G.ElementInternals) defineGlobal('ElementInternals', class ElementInternals {});
  if (typeof G.Event === 'function') {
    for (const k of ['NONE', 'CAPTURING_PHASE', 'AT_TARGET', 'BUBBLING_PHASE']) void k;
  }
})
