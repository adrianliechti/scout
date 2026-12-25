(function (N) {
  'use strict';
  // The origin private file system (File System Standard, as Chrome ships
  // it): navigator.storage.getDirectory() and the handles. Handles name
  // their entry by path, as Chrome's do; the entries live in the browser's
  // storage of the origin (storage.go), shared by its pages for the
  // browser's lifetime. Runs after worker.js, which shapes worker globals:
  // dedicated workers also get FileSystemSyncAccessHandle.
  const G = globalThis;
  if (typeof N.opfsAvailable !== 'function' || typeof WritableStream !== 'function') return;
  const define = (obj, name, value) =>
    Object.defineProperty(obj, name, { value, writable: true, configurable: true, enumerable: false });
  const defineGlobal = (name, value) => define(G, name, value);
  const tag = (cls, name) =>
    Object.defineProperty(cls.prototype, Symbol.toStringTag, { value: name, configurable: true });
  const illegal = () => { throw new TypeError('Illegal constructor'); };
  const KEY = Symbol('fs');
  const DOMException_ = DOMException, Blob_ = Blob, Promise_ = Promise;
  const encoder = new TextEncoder();
  const dedicated = typeof DedicatedWorkerGlobalScope === 'function' && G instanceof DedicatedWorkerGlobalScope;

  // WebIDL members: attributes enumerable accessors, operations enumerable
  // data properties, in order.
  const members = (proto, obj) => {
    for (const [k, d] of Object.entries(Object.getOwnPropertyDescriptors(obj))) {
      Object.defineProperty(proto, k, d.get ? { get: d.get, enumerable: true, configurable: true } : { value: d.value, writable: true, enumerable: true, configurable: true });
    }
  };
  const MESSAGES = {
    NotFoundError: 'A requested file or directory could not be found at the time an operation was processed.',
    TypeMismatchError: 'The path supplied exists, but was not an entry of requested type.',
    InvalidModificationError: 'The object can not be modified in this way.',
    NoModificationAllowedError: 'An attempt was made to modify an object where modifications are not allowed.',
  };
  // A failure from storage.go as Chrome reports it (the lock errors name
  // the operation).
  const failure = (code, method, iface) => {
    if (code === 'AccessHandleLocked') {
      return new DOMException_(`Failed to execute '${method}' on '${iface}': Access Handles cannot be created if there is another open Access Handle or Writable stream associated with the same file.`, 'NoModificationAllowedError');
    }
    if (code === 'NoModificationAllowedError') return new DOMException_(`Failed to execute '${method}' on '${iface}': ${MESSAGES[code]}`, code);
    return new DOMException_(MESSAGES[code] || code, code);
  };
  const failed = (r) => typeof r === 'string' && r !== '';
  // Results arrive asynchronously, as from Chrome's file system backend.
  const later = (f) => new Promise_((resolve, reject) => { Promise_.resolve().then(() => { try { resolve(f()); } catch (e) { reject(e); } }); });
  const argsRequired = (n, got, method, iface) => {
    if (got < n) throw new TypeError(`Failed to execute '${method}' on '${iface}': ${n} argument${n > 1 ? 's' : ''} required, but only ${got} present.`);
  };
  const validName = (name) => name !== '' && name !== '.' && name !== '..' && !/[/\\]/.test(name);

  // ---------------------------------------------------------------- handles
  const H = new WeakMap(); // handle -> { path, dir }
  const st = (o) => { const s = o !== null && typeof o === 'object' ? H.get(o) : undefined; if (!s) throw new TypeError('Illegal invocation'); return s; };
  const handle = (path, dir) => {
    const h = new (dir ? FileSystemDirectoryHandle : FileSystemFileHandle)(KEY);
    H.set(h, { path, dir });
    return h;
  };

  class FileSystemHandle {
    constructor(k) { if (k !== KEY) illegal(); }
  }
  members(FileSystemHandle.prototype, {
    get kind() { return st(this).dir ? 'directory' : 'file'; },
    get name() { const p = st(this).path; return p.length ? p[p.length - 1] : ''; },
    isSameEntry(other) {
      const s = st(this);
      argsRequired(1, arguments.length, 'isSameEntry', 'FileSystemHandle');
      const o = other !== null && typeof other === 'object' ? H.get(other) : undefined;
      if (!o) return Promise_.reject(new TypeError("Failed to execute 'isSameEntry' on 'FileSystemHandle': parameter 1 is not of type 'FileSystemHandle'."));
      return later(() => o.dir === s.dir && o.path.length === s.path.length && o.path.every((n, i) => n === s.path[i]));
    },
    queryPermission() { st(this); return Promise_.resolve('granted'); },
    remove(options) {
      const s = st(this);
      const recursive = !!(options && options.recursive);
      return later(() => {
        const r = N.opfsRemoveSelf(s.path, s.dir, recursive);
        if (failed(r)) throw failure(r, 'remove', 'FileSystemHandle');
      });
    },
    requestPermission() { st(this); return Promise_.resolve('granted'); },
  });
  tag(FileSystemHandle, 'FileSystemHandle');

  // Directory iteration: an async iterator over a listing taken when it
  // first runs.
  const AsyncIteratorPrototype = Object.getPrototypeOf(Object.getPrototypeOf(Object.getPrototypeOf((async function* () {})())));
  const IT = new WeakMap();
  const DirIteratorPrototype = Object.create(AsyncIteratorPrototype);
  members(DirIteratorPrototype, {
    next() {
      const it = IT.get(this);
      if (!it) return Promise_.reject(new TypeError('Illegal invocation'));
      return later(() => {
        if (!it.list) {
          const l = N.opfsList(it.path);
          if (failed(l)) throw failure(l);
          it.list = l;
        }
        if (it.i >= it.list.length) return { value: undefined, done: true };
        const [name, kind] = it.list[it.i++];
        const h = handle(it.path.concat(name), kind === 'directory');
        return { value: it.kind === 'keys' ? name : it.kind === 'values' ? h : [name, h], done: false };
      });
    },
  });
  Object.defineProperty(DirIteratorPrototype, Symbol.toStringTag, { value: 'FileSystemDirectoryHandle AsyncIterator', configurable: true });
  const iterator = (h, kind) => {
    const it = Object.create(DirIteratorPrototype);
    IT.set(it, { path: st(h).path, kind, list: null, i: 0 });
    return it;
  };

  const getEntry = (h, name, options, dir, method) => {
    const s = st(h);
    name = String(name);
    const create = !!(options && options.create);
    if (!validName(name)) return Promise_.reject(new TypeError(`Failed to execute '${method}' on 'FileSystemDirectoryHandle': Name is not allowed.`));
    return later(() => {
      const r = N.opfsGet(s.path, name, dir, create);
      if (failed(r)) throw failure(r, method, 'FileSystemDirectoryHandle');
      return handle(s.path.concat(name), dir);
    });
  };
  class FileSystemDirectoryHandle extends FileSystemHandle {
    constructor(k) { if (k !== KEY) illegal(); super(k); }
  }
  members(FileSystemDirectoryHandle.prototype, {
    getDirectoryHandle(name, options) {
      argsRequired(1, arguments.length, 'getDirectoryHandle', 'FileSystemDirectoryHandle');
      return getEntry(this, name, options, true, 'getDirectoryHandle');
    },
    getFileHandle(name, options) {
      argsRequired(1, arguments.length, 'getFileHandle', 'FileSystemDirectoryHandle');
      return getEntry(this, name, options, false, 'getFileHandle');
    },
    removeEntry(name, options) {
      const s = st(this);
      argsRequired(1, arguments.length, 'removeEntry', 'FileSystemDirectoryHandle');
      name = String(name);
      if (!validName(name)) return Promise_.reject(new TypeError("Failed to execute 'removeEntry' on 'FileSystemDirectoryHandle': Name is not allowed."));
      const recursive = !!(options && options.recursive);
      return later(() => {
        const r = N.opfsRemove(s.path, name, recursive);
        if (failed(r)) throw failure(r, 'removeEntry', 'FileSystemDirectoryHandle');
      });
    },
    resolve(possibleDescendant) {
      const s = st(this);
      argsRequired(1, arguments.length, 'resolve', 'FileSystemDirectoryHandle');
      const o = possibleDescendant !== null && typeof possibleDescendant === 'object' ? H.get(possibleDescendant) : undefined;
      if (!o) return Promise_.reject(new TypeError("Failed to execute 'resolve' on 'FileSystemDirectoryHandle': parameter 1 is not of type 'FileSystemHandle'."));
      return later(() => {
        if (o.path.length < s.path.length || !s.path.every((n, i) => n === o.path[i])) return null;
        return o.path.slice(s.path.length);
      });
    },
    entries() { return iterator(this, 'entries'); },
    keys() { return iterator(this, 'keys'); },
    values() { return iterator(this, 'values'); },
  });
  define(FileSystemDirectoryHandle.prototype, Symbol.asyncIterator, FileSystemDirectoryHandle.prototype.entries);
  tag(FileSystemDirectoryHandle, 'FileSystemDirectoryHandle');

  // ---------------------------------------------------------------- files
  // Bytes of a write's data: a string (UTF-8), a Blob or a BufferSource.
  const bytesOf = async (data) => {
    if (typeof data === 'string') return encoder.encode(data);
    if (Blob_ && data instanceof Blob_) return new Uint8Array(await data.arrayBuffer());
    if (data instanceof ArrayBuffer) return new Uint8Array(data);
    if (ArrayBuffer.isView(data)) return new Uint8Array(data.buffer, data.byteOffset, data.byteLength);
    return encoder.encode(String(data));
  };
  const isParams = (v) => v !== null && typeof v === 'object' && !(v instanceof ArrayBuffer) && !ArrayBuffer.isView(v) && !(Blob_ && v instanceof Blob_);
  const invalidParams = (what) => new DOMException_(`Failed to execute 'write' on 'FileSystemWritableFileStream': Invalid params passed. ${what}`, 'SyntaxError');
  const position = (v, what) => {
    const n = Number(v);
    if (!Number.isFinite(n) || n < 0) throw new TypeError(`Failed to execute 'write' on 'FileSystemWritableFileStream': The provided ${what} is outside the range.`);
    return Math.floor(n);
  };

  const W = new WeakMap(); // writable stream -> { id, mode }
  class FileSystemWritableFileStream extends WritableStream {
    constructor(k, sink, state) {
      if (k !== KEY) illegal();
      super(sink);
      W.set(this, state);
    }
  }
  const writableState = (o) => { const s = o !== null && typeof o === 'object' ? W.get(o) : undefined; if (!s) throw new TypeError('Illegal invocation'); return s; };
  // write, seek and truncate queue their operation in the stream, through a
  // writer released at once (the queued write runs on).
  const enqueue = (stream, chunk) => {
    writableState(stream);
    const w = stream.getWriter();
    const p = w.write(chunk);
    w.releaseLock();
    return p;
  };
  members(FileSystemWritableFileStream.prototype, {
    seek(position) {
      argsRequired(1, arguments.length, 'seek', 'FileSystemWritableFileStream');
      return enqueue(this, { type: 'seek', position });
    },
    truncate(size) {
      argsRequired(1, arguments.length, 'truncate', 'FileSystemWritableFileStream');
      return enqueue(this, { type: 'truncate', size });
    },
    write(data) {
      argsRequired(1, arguments.length, 'write', 'FileSystemWritableFileStream');
      return enqueue(this, data);
    },
    get mode() { return writableState(this).mode; },
  });
  tag(FileSystemWritableFileStream, 'FileSystemWritableFileStream');

  const openWritable = (s, keep, mode) => {
    const r = N.opfsOpenWritable(s.path, keep);
    if (failed(r)) throw failure(r, 'createWritable', 'FileSystemFileHandle');
    const id = r;
    const sink = {
      async write(chunk) {
        let type = 'write', data = chunk, at;
        if (isParams(chunk)) {
          type = chunk.type === undefined ? 'write' : String(chunk.type);
          data = chunk.data;
          if (type === 'write') {
            if (data === undefined || data === null) throw invalidParams('write requires a data argument');
            if (chunk.position !== undefined && chunk.position !== null) at = position(chunk.position, 'position');
          } else if (type === 'seek') {
            if (chunk.position === undefined || chunk.position === null) throw invalidParams('seek requires a position argument');
            const e = N.opfsSeek(id, position(chunk.position, 'position'));
            if (failed(e)) throw failure(e);
            return;
          } else if (type === 'truncate') {
            if (chunk.size === undefined || chunk.size === null) throw invalidParams('truncate requires a size argument');
            const e = N.opfsTruncate(id, position(chunk.size, 'size'));
            if (failed(e)) throw failure(e);
            return;
          } else {
            throw new TypeError(`Failed to execute 'write' on 'FileSystemWritableFileStream': The provided value '${type}' is not a valid enum value of type WriteCommandType.`);
          }
        }
        const bytes = await bytesOf(data);
        const e = N.opfsWrite(id, at === undefined ? -1 : at, bytes);
        if (failed(e)) throw failure(e);
      },
      close() {
        const e = N.opfsCloseWritable(id, true);
        if (failed(e)) throw failure(e);
      },
      abort() { N.opfsCloseWritable(id, false); },
    };
    return new FileSystemWritableFileStream(KEY, sink, { id, mode });
  };

  class FileSystemFileHandle extends FileSystemHandle {
    constructor(k) { if (k !== KEY) illegal(); super(k); }
  }
  members(FileSystemFileHandle.prototype, {
    createWritable(options) {
      const s = st(this);
      const keep = !!(options && options.keepExistingData);
      const mode = options && options.mode !== undefined ? String(options.mode) : 'siloed';
      return later(() => openWritable(s, keep, mode));
    },
    getFile() {
      const s = st(this);
      return later(() => {
        const r = N.opfsFile(s.path);
        if (failed(r)) throw failure(r);
        const name = s.path[s.path.length - 1];
        if (typeof r[0] === 'function') return N.makeDiskFile(r[0], r[3], name, r[2], r[1]);
        return N.makeFile(new Uint8Array(r[0]), name, r[2], r[1], '');
      });
    },
    move(destination, name) {
      const s = st(this);
      argsRequired(1, arguments.length, 'move', 'FileSystemHandle');
      let to = null, newName;
      const d = destination !== null && typeof destination === 'object' ? H.get(destination) : undefined;
      if (d) {
        if (!d.dir) return Promise_.reject(new TypeError("Failed to execute 'move' on 'FileSystemHandle': parameter 1 is not of type 'FileSystemDirectoryHandle'."));
        to = d.path;
        newName = name === undefined ? s.path[s.path.length - 1] : String(name);
      } else {
        newName = String(destination);
      }
      if (!validName(newName)) return Promise_.reject(new TypeError("Failed to execute 'move' on 'FileSystemHandle': Name is not allowed."));
      return later(() => {
        const r = N.opfsMove(s.path, to, newName);
        if (failed(r)) throw failure(r, 'move', 'FileSystemHandle');
        s.path = (to || s.path.slice(0, -1)).concat(newName);
      });
    },
  });
  tag(FileSystemFileHandle, 'FileSystemFileHandle');

  // ---------------------------------------------------------------- sync access handles
  // Dedicated workers only: synchronous reads and writes of a file held
  // exclusively, with a cursor of their own.
  if (dedicated) {
    const A = new WeakMap(); // handle -> { id, pos, closed }
    const ast = (o, method) => {
      const a = o !== null && typeof o === 'object' ? A.get(o) : undefined;
      if (!a) throw new TypeError('Illegal invocation');
      if (a.closed) throw new DOMException_(`Failed to execute '${method}' on 'FileSystemSyncAccessHandle': The file was already closed`, 'InvalidStateError');
      return a;
    };
    const view = (buffer, method) => {
      if (buffer instanceof ArrayBuffer) return new Uint8Array(buffer);
      if (ArrayBuffer.isView(buffer)) return new Uint8Array(buffer.buffer, buffer.byteOffset, buffer.byteLength);
      throw new TypeError(`Failed to execute '${method}' on 'FileSystemSyncAccessHandle': parameter 1 is not of type '(ArrayBuffer or ArrayBufferView)'.`);
    };
    const offset = (options, a) => {
      if (options && options.at !== undefined) {
        const n = Number(options.at);
        if (!Number.isFinite(n) || n < 0) throw new TypeError('Value is outside the range.');
        return Math.floor(n);
      }
      return a.pos;
    };
    class FileSystemSyncAccessHandle {
      constructor(k) { if (k !== KEY) illegal(); }
    }
    members(FileSystemSyncAccessHandle.prototype, {
      close() {
        const a = A.get(this);
        if (!a) throw new TypeError('Illegal invocation');
        if (!a.closed) { a.closed = true; N.opfsSyncClose(a.id); }
      },
      flush() {
        const e = N.opfsSyncFlush(ast(this, 'flush').id);
        if (failed(e)) throw failure(e);
      },
      getSize() {
        const r = N.opfsSyncSize(ast(this, 'getSize').id);
        if (failed(r)) throw failure(r);
        return r;
      },
      read(buffer, options) {
        const a = ast(this, 'read');
        const v = view(buffer, 'read');
        const at = offset(options, a);
        const r = N.opfsSyncRead(a.id, at, v.length);
        if (failed(r)) throw failure(r);
        v.set(new Uint8Array(r));
        a.pos = at + r.byteLength;
        return r.byteLength;
      },
      truncate(newSize) {
        const a = ast(this, 'truncate');
        const n = Number(newSize);
        if (!Number.isFinite(n) || n < 0) throw new TypeError('Value is outside the range.');
        const e = N.opfsSyncTruncate(a.id, Math.floor(n));
        if (failed(e)) throw failure(e);
        if (a.pos > n) a.pos = Math.floor(n);
      },
      write(buffer, options) {
        const a = ast(this, 'write');
        const v = view(buffer, 'write');
        const at = offset(options, a);
        const e = N.opfsSyncWrite(a.id, at, v.slice());
        if (failed(e)) throw failure(e);
        a.pos = at + v.length;
        return v.length;
      },
      get mode() { A.get(this) || (() => { throw new TypeError('Illegal invocation'); })(); return 'readwrite'; },
    });
    tag(FileSystemSyncAccessHandle, 'FileSystemSyncAccessHandle');
    defineGlobal('FileSystemSyncAccessHandle', FileSystemSyncAccessHandle);
    members(FileSystemFileHandle.prototype, {
      createSyncAccessHandle() {
        const s = st(this);
        return later(() => {
          const r = N.opfsOpenSync(s.path);
          if (failed(r)) throw failure(r, 'createSyncAccessHandle', 'FileSystemFileHandle');
          const h = new FileSystemSyncAccessHandle(KEY);
          A.set(h, { id: r, pos: 0, closed: false });
          return h;
        });
      },
    });
  }

  for (const [n, c] of Object.entries({ FileSystemHandle, FileSystemDirectoryHandle, FileSystemFileHandle, FileSystemWritableFileStream })) defineGlobal(n, c);

  // Handles are serializable (structuredClone, postMessage, IndexedDB): the
  // copy names the same path. Another origin's realm cannot take one.
  if (N.cloneSym) define(FileSystemHandle.prototype, N.cloneSym, function () { const s = st(this); return handle(s.path.slice(), s.dir); });
  if (N.realmCloneSym && N.realmDecoders) {
    define(FileSystemHandle.prototype, N.realmCloneSym, function () {
      const s = st(this);
      return { type: 'FileSystemHandle', data: { path: s.path.slice(), dir: s.dir, origin: G.origin } };
    });
    N.realmDecoders.FileSystemHandle = (d) => {
      if (d.origin !== G.origin || G.origin === 'null') throw new DOMException_('Failed to deserialize the FileSystemHandle: it belongs to another origin.', 'DataCloneError');
      return handle(Array.from(d.path, String), !!d.dir);
    };
  }

  // navigator.storage.getDirectory() (navapis.js): a new handle each time
  N.opfsRoot = () => later(() => handle([], true));
})
