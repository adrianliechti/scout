(function (N) {
  'use strict';
  // Clipboard API (https://w3c.github.io/clipboard-apis/), the HTML drag data
  // store (DataTransfer, DataTransferItemList, DataTransferItem), FileList,
  // and the copy/cut/paste commands of document.execCommand.
  const G = globalThis;
  const define = (obj, name, value) =>
    Object.defineProperty(obj, name, { value, writable: true, configurable: true, enumerable: false });
  const defineGlobal = (name, value) => define(G, name, value);
  const tag = (cls, name) =>
    Object.defineProperty(cls.prototype, Symbol.toStringTag, { value: name, configurable: true });
  const isObject = (v) => v !== null && (typeof v === 'object' || typeof v === 'function');
  const illegalInvocation = () => { throw new TypeError('Illegal invocation'); };
  const KEY = Symbol('internal');
  const setTimeout_ = G.setTimeout;
  const cloneSym = N.cloneSym;

  // ---------------------------------------------------------------- FileList
  const FL = new WeakMap(); // FileList -> File[]
  function setFiles(list, files) {
    const old = FL.get(list);
    for (let i = files.length; i < old.length; i++) delete list[i];
    for (let i = 0; i < files.length; i++) {
      Object.defineProperty(list, i, { value: files[i], enumerable: true, configurable: true, writable: false });
    }
    FL.set(list, files.slice());
  }
  let FileListClass = G.FileList;
  if (typeof FileListClass !== 'function') {
    FileListClass = class FileList {
      constructor(k) { if (k !== KEY) throw new TypeError('Illegal constructor'); FL.set(this, []); }
      get length() { return (FL.get(this) || illegalInvocation()).length; }
      item(index) { const l = FL.get(this) || illegalInvocation(); return l[index >>> 0] || null; }
    };
    define(FileListClass.prototype, Symbol.iterator, Array.prototype.values);
    tag(FileListClass, 'FileList');
    if (cloneSym) {
      define(FileListClass.prototype, cloneSym, function (clone) {
        return makeFileList((FL.get(this) || []).map((f) => clone(f)));
      });
    }
    defineGlobal('FileList', FileListClass);
  }
  function makeFileList(files) {
    const l = new FileListClass(KEY);
    if (FL.has(l)) setFiles(l, files || []);
    return l;
  }
  N.makeFileList = makeFileList;

  // ---------------------------------------------------------------- drag data store
  // store: { mode: 'readwrite' | 'readonly' | 'protected', items: [entry] }
  // entry: { kind: 'string' | 'file', type, data }
  const DT = new WeakMap();   // DataTransfer -> state
  const DTL = new WeakMap();  // DataTransferItemList -> DataTransfer state
  const DTI = new WeakMap();  // DataTransferItem -> { st, entry }
  const dts = (o) => DT.get(o) || illegalInvocation();
  const dropEffects = ['none', 'copy', 'link', 'move'];
  const allowedEffects = ['none', 'copy', 'copyLink', 'copyMove', 'link', 'linkMove', 'move', 'all', 'uninitialized'];
  // A format is matched after stripping whitespace, ASCII
  // case-insensitively; "text" and text/plain with parameters are
  // text/plain, "url" (which converts to a URL) and text/uri-list with
  // parameters are text/uri-list.
  const normalizeFormat = (f) => {
    f = String(f).replace(/^[\t\n\f\r ]+|[\t\n\f\r ]+$/g, '').replace(/[A-Z]+/g, (x) => x.toLowerCase());
    if (f === 'text' || f.startsWith('text/plain;')) return ['text/plain', false];
    if (f === 'url' || f.startsWith('text/uri-list')) return ['text/uri-list', f === 'url'];
    return [f, false];
  };
  const items = (st) => (st.store ? st.store.items : []);
  function itemFor(st, entry) {
    if (!entry.item) {
      const it = Object.create(DataTransferItem.prototype);
      DTI.set(it, { st, entry });
      entry.item = it;
    }
    return entry.item;
  }
  // Reflects the store in the item list's indices and in files.
  function sync(st) {
    const list = st.list;
    const entries = items(st);
    const old = st.synced || 0;
    for (let i = entries.length; i < old; i++) delete list[i];
    entries.forEach((e, i) => {
      Object.defineProperty(list, i, { value: itemFor(st, e), enumerable: true, configurable: true, writable: false });
    });
    st.synced = entries.length;
    const files = st.store && st.store.mode !== 'protected' ? entries.filter((e) => e.kind === 'file').map((e) => e.data) : [];
    setFiles(st.files, files);
    st.types = null;
  }
  function newState(mode) {
    const st = { store: { mode, items: [] }, dropEffect: 'none', effectAllowed: 'none', list: null, files: makeFileList([]), types: null, synced: 0 };
    return st;
  }

  class DataTransfer {
    constructor() {
      const st = newState('readwrite');
      const list = Object.create(DataTransferItemList.prototype);
      DTL.set(list, st);
      st.list = list;
      DT.set(this, st);
    }
    get dropEffect() { return dts(this).dropEffect; }
    set dropEffect(v) { const st = dts(this); v = String(v); if (dropEffects.includes(v)) st.dropEffect = v; }
    get effectAllowed() { return dts(this).effectAllowed; }
    set effectAllowed(v) {
      const st = dts(this);
      v = String(v);
      if (st.store && st.store.mode === 'readwrite' && allowedEffects.includes(v)) st.effectAllowed = v;
    }
    get items() { return dts(this).list; }
    setDragImage(image, x, y) {
      if (arguments.length < 3) throw new TypeError(`Failed to execute 'setDragImage' on 'DataTransfer': 3 arguments required, but only ${arguments.length} present.`);
      if (!(image instanceof Element)) throw new TypeError("Failed to execute 'setDragImage' on 'DataTransfer': parameter 1 is not of type 'Element'.");
    }
    get types() {
      const st = dts(this);
      if (!st.types) {
        const out = [];
        let files = false;
        for (const e of items(st)) {
          if (e.kind === 'string') out.push(e.type);
          else files = true;
        }
        if (files) out.push('Files');
        st.types = Object.freeze(out);
      }
      return st.types;
    }
    getData(format) {
      if (arguments.length < 1) throw new TypeError("Failed to execute 'getData' on 'DataTransfer': 1 argument required, but only 0 present.");
      const st = dts(this);
      if (!st.store || st.store.mode === 'protected') return '';
      const [f, toURL] = normalizeFormat(format);
      const e = st.store.items.find((x) => x.kind === 'string' && x.type === f);
      if (!e) return '';
      if (!toURL) return e.data;
      for (const line of e.data.split(/\r\n|\r|\n/)) if (line && line[0] !== '#') return line;
      return '';
    }
    setData(format, data) {
      if (arguments.length < 2) throw new TypeError(`Failed to execute 'setData' on 'DataTransfer': 2 arguments required, but only ${arguments.length} present.`);
      const st = dts(this);
      const [f] = normalizeFormat(format);
      data = String(data);
      if (!st.store || st.store.mode !== 'readwrite') return;
      const list = st.store.items;
      const i = list.findIndex((x) => x.kind === 'string' && x.type === f);
      if (i >= 0) list.splice(i, 1);
      list.push({ kind: 'string', type: f, data });
      sync(st);
    }
    clearData(format) {
      const st = dts(this);
      if (!st.store || st.store.mode !== 'readwrite') return;
      const before = st.store.items.length;
      if (format === undefined) st.store.items = st.store.items.filter((x) => x.kind !== 'string');
      else {
        const [f] = normalizeFormat(format);
        st.store.items = st.store.items.filter((x) => !(x.kind === 'string' && x.type === f));
      }
      // types stays the same object while the item list is unchanged
      if (st.store.items.length !== before) sync(st);
    }
    get files() { return dts(this).files; }
  }
  tag(DataTransfer, 'DataTransfer');

  const dtl = (o) => DTL.get(o) || illegalInvocation();
  class DataTransferItemList {
    constructor() { throw new TypeError('Illegal constructor'); }
    get length() { return items(dtl(this)).length; }
    add(data, type) {
      const st = dtl(this);
      if (arguments.length < 1) throw new TypeError("Failed to execute 'add' on 'DataTransferItemList': 1 argument required, but only 0 present.");
      let entry;
      if (arguments.length < 2) {
        if (!(data instanceof File)) throw new TypeError("Failed to execute 'add' on 'DataTransferItemList': parameter 1 is not of type 'File'.");
        entry = { kind: 'file', type: String(data.type).toLowerCase(), data };
      } else {
        data = String(data);
        type = String(type).toLowerCase();
        entry = { kind: 'string', type, data };
      }
      if (!st.store || st.store.mode !== 'readwrite') return null;
      if (entry.kind === 'string' && st.store.items.some((x) => x.kind === 'string' && x.type === entry.type)) {
        throw new DOMException(`Failed to execute 'add' on 'DataTransferItemList': An item already exists for type '${entry.type}'.`, 'NotSupportedError');
      }
      st.store.items.push(entry);
      sync(st);
      return itemFor(st, entry);
    }
    remove(index) {
      const st = dtl(this);
      if (arguments.length < 1) throw new TypeError("Failed to execute 'remove' on 'DataTransferItemList': 1 argument required, but only 0 present.");
      if (!st.store || st.store.mode !== 'readwrite') throw new DOMException("Failed to execute 'remove' on 'DataTransferItemList': The list is not in read/write mode.", 'InvalidStateError');
      const i = Number(index) >>> 0;
      if (i >= st.store.items.length) return;
      st.store.items.splice(i, 1);
      sync(st);
    }
    clear() {
      const st = dtl(this);
      if (!st.store || st.store.mode !== 'readwrite' || !st.store.items.length) return;
      st.store.items = [];
      sync(st);
    }
  }
  define(DataTransferItemList.prototype, Symbol.iterator, Array.prototype.values);
  tag(DataTransferItemList, 'DataTransferItemList');

  // An item whose entry left its store (or whose store is gone) is disabled.
  const live = (it) => {
    const r = DTI.get(it) || illegalInvocation();
    return r.st.store && r.st.store.items.includes(r.entry) ? r : null;
  };
  class DataTransferItem {
    constructor() { throw new TypeError('Illegal constructor'); }
    get kind() { const r = live(this); return r ? r.entry.kind : ''; }
    get type() { const r = live(this); return r ? r.entry.type : ''; }
    getAsString(callback) {
      if (arguments.length < 1) throw new TypeError("Failed to execute 'getAsString' on 'DataTransferItem': 1 argument required, but only 0 present.");
      if (callback === null || callback === undefined) return;
      if (typeof callback !== 'function') throw new TypeError("Failed to execute 'getAsString' on 'DataTransferItem': The callback provided as parameter 1 is not a function.");
      const r = live(this);
      if (!r || r.st.store.mode === 'protected' || r.entry.kind !== 'string') return;
      const data = r.entry.data;
      setTimeout_(() => callback(data), 0);
    }
    getAsFile() {
      const r = live(this);
      if (!r || r.st.store.mode === 'protected' || r.entry.kind !== 'file') return null;
      return r.entry.data;
    }
    webkitGetAsEntry() { live(this); return null; }
  }
  tag(DataTransferItem, 'DataTransferItem');

  defineGlobal('DataTransfer', DataTransfer);
  defineGlobal('DataTransferItemList', DataTransferItemList);
  defineGlobal('DataTransferItem', DataTransferItem);

  // A DataTransfer for a clipboard event, and its end: once dispatched, the
  // object no longer has a store.
  function clipboardData(mode, entries) {
    const dt = new DataTransfer();
    const st = DT.get(dt);
    st.store.mode = mode;
    if (entries) {
      for (const [type, bytes] of entries) {
        // Custom formats may hold arbitrary bytes. Expose binary data as
        // a File instead of silently introducing replacement characters.
        let text;
        if (type.startsWith('text/')) {
          text = new TextDecoder().decode(bytes);
        } else if (!type.startsWith('image/') && type !== 'application/octet-stream' && !bytes.includes(0)) {
          try { text = new TextDecoder('utf-8', { fatal: true, ignoreBOM: true }).decode(bytes); } catch {}
        }
        if (text !== undefined) {
          st.store.items.push({ kind: 'string', type, data: text });
        } else {
          const name = type === 'image/png' ? 'image.png' : 'clipboard.bin';
          st.store.items.push({ kind: 'file', type, data: N.makeFile(bytes, name, type, Date.now(), '') });
        }
      }
      sync(st);
    }
    st.effectAllowed = 'uninitialized';
    return dt;
  }
  function detach(dt) {
    const st = DT.get(dt);
    const store = st.store;
    st.store = null;
    sync(st);
    return store;
  }
  N.clipboardData = clipboardData;
  N.detachDataTransfer = detach;

  // The DataTransfer of a drag-and-drop event (dnd.go): a new object per
  // event, over a copy of the drag data store's items, in the store mode
  // the event gets. dragTransferDone ends the association and returns the
  // store's items (which only dragstart can change) and effects.
  N.dragTransfer = (mode, entries, allowed, dropEffect) => {
    const dt = new DataTransfer();
    const st = DT.get(dt);
    st.store = { mode, items: Array.from(entries, (e) => ({ kind: e.kind, type: e.type, data: e.data })) };
    st.effectAllowed = allowed;
    st.dropEffect = dropEffect;
    sync(st);
    return dt;
  };
  N.dragTransferDone = (dt) => {
    const st = DT.get(dt);
    const out = { items: st.store ? st.store.items.map((e) => ({ kind: e.kind, type: e.type, data: e.data })) : [],
      allowed: st.effectAllowed, dropEffect: st.dropEffect };
    st.store = null;
    sync(st);
    return out;
  };

  // ---------------------------------------------------------------- Clipboard
  const permission = (name) => (N.permissionState ? N.permissionState(name) : 'prompt');
  const readText = () => (N.clipboardRead ? N.clipboardRead() : '');
  const writeText = (s) => { if (N.clipboardWrite) N.clipboardWrite(s); };
  const notAllowed = () => new DOMException('Read permission denied.', 'NotAllowedError');

  const CI = new WeakMap();
  const ci = (o) => CI.get(o) || illegalInvocation();
  class ClipboardItem {
    constructor(items, options = undefined) {
      if (arguments.length < 1) throw new TypeError("Failed to construct 'ClipboardItem': 1 argument required, but only 0 present.");
      if (!isObject(items)) throw new TypeError("Failed to construct 'ClipboardItem': The provided value is not of type 'record<DOMString, (DOMString or Blob or Promise<(DOMString or Blob)>)>'.");
      const map = new Map();
      for (const k of Object.keys(items)) map.set(String(k), items[k]);
      if (!map.size) throw new TypeError("Failed to construct 'ClipboardItem': Empty dictionary argument");
      let style = 'unspecified';
      if (options !== undefined && options !== null) {
        if (!isObject(options)) throw new TypeError("Failed to construct 'ClipboardItem': The provided value is not of type 'ClipboardItemOptions'.");
        if (options.presentationStyle !== undefined) {
          style = String(options.presentationStyle);
          if (!['unspecified', 'inline', 'attachment'].includes(style)) throw new TypeError(`Failed to construct 'ClipboardItem': The provided value '${style}' is not a valid enum value of type PresentationStyle.`);
        }
      }
      CI.set(this, { map, style, types: Object.freeze([...map.keys()]) });
    }
    get types() { return ci(this).types; }
    getType(type) {
      let st;
      try { st = ci(this); } catch (e) { return Promise.reject(e); }
      if (arguments.length < 1) return Promise.reject(new TypeError("Failed to execute 'getType' on 'ClipboardItem': 1 argument required, but only 0 present."));
      type = String(type);
      if (!st.map.has(type)) return Promise.reject(new DOMException(`Failed to execute 'getType' on 'ClipboardItem': The type '${type}' was not found`, 'NotFoundError'));
      return Promise.resolve(st.map.get(type)).then((v) => (v instanceof Blob ? v : new Blob([String(v)], { type })));
    }
    static supports(type) {
      type = String(type);
      return ['text/plain', 'text/html', 'image/png'].includes(type) || (type.startsWith('web ') && type.length > 4);
    }
  }
  tag(ClipboardItem, 'ClipboardItem');
  defineGlobal('ClipboardItem', ClipboardItem);

  class Clipboard extends EventTarget {
    constructor(k) {
      if (k !== KEY) throw new TypeError('Illegal constructor');
      super();
    }
    read(formats = undefined) {
      if (!(this instanceof Clipboard)) return Promise.reject(new TypeError('Illegal invocation'));
      if (permission('clipboard-read') !== 'granted') return Promise.reject(notAllowed());
      const entries = N.clipboardReadItem();
      if (!entries.length) return Promise.resolve([]);
      const values = Object.create(null);
      for (const [type, bytes] of entries) values[type] = new Blob([bytes], { type });
      return Promise.resolve([new ClipboardItem(values)]);
    }
    readText() {
      if (!(this instanceof Clipboard)) return Promise.reject(new TypeError('Illegal invocation'));
      if (permission('clipboard-read') !== 'granted') return Promise.reject(notAllowed());
      return Promise.resolve(readText());
    }
    write(data) {
      if (!(this instanceof Clipboard)) return Promise.reject(new TypeError('Illegal invocation'));
      if (arguments.length < 1) return Promise.reject(new TypeError("Failed to execute 'write' on 'Clipboard': 1 argument required, but only 0 present."));
      let list;
      try {
        if (!isObject(data) || typeof data[Symbol.iterator] !== 'function') throw new TypeError("Failed to execute 'write' on 'Clipboard': The provided value cannot be converted to a sequence.");
        list = Array.from(data);
        for (const it of list) if (!(it instanceof ClipboardItem)) throw new TypeError("Failed to execute 'write' on 'Clipboard': Failed to convert value to 'ClipboardItem'.");
      } catch (e) { return Promise.reject(e); }
      if (!list.length) return Promise.resolve(undefined);
      const item = list[0];
      return Promise.all(item.types.map(type =>
        item.getType(type).then(blob => [type, N.blobBytes(blob)])
      )).then(entries => { N.clipboardWriteItem(entries); });
    }
    writeText(data) {
      if (!(this instanceof Clipboard)) return Promise.reject(new TypeError('Illegal invocation'));
      if (arguments.length < 1) return Promise.reject(new TypeError("Failed to execute 'writeText' on 'Clipboard': 1 argument required, but only 0 present."));
      writeText(String(data));
      return Promise.resolve(undefined);
    }
  }
  tag(Clipboard, 'Clipboard');
  defineGlobal('Clipboard', Clipboard);
  if (typeof G.Navigator === 'function') {
    let clipboard = null;
    Object.defineProperty(G.Navigator.prototype, 'clipboard', {
      get() {
        if (typeof N.implementsInterface === 'function' && !N.implementsInterface(this, 'Navigator')) throw new TypeError('Illegal invocation');
        return clipboard || (clipboard = new Clipboard(KEY));
      },
      enumerable: true, configurable: true,
    });
  }

  // ---------------------------------------------------------------- execCommand copy / cut / paste
  if (typeof G.Document !== 'function' || !G.document) return;
  const D = G.Document.prototype;
  const origExec = D.execCommand, origSupported = D.queryCommandSupported, origEnabled = D.queryCommandEnabled;
  const selectable = new Set(['text', 'search', 'url', 'tel', 'password']);
  const textControl = (el) => {
    if (typeof HTMLTextAreaElement === 'function' && el instanceof HTMLTextAreaElement) return el;
    if (typeof HTMLInputElement === 'function' && el instanceof HTMLInputElement && selectable.has(el.type)) return el;
    return null;
  };
  // The editing host of n's contenteditable region, if any.
  const editingHost = (n) => {
    let host = null;
    for (let e = n; e && e.nodeType === 1; e = e.parentElement) {
      const v = e.getAttribute('contenteditable');
      if (v === null) continue;
      const lv = v.toLowerCase();
      if (lv === 'false') break;
      if (lv === '' || lv === 'true' || lv === 'plaintext-only') host = e;
    }
    if (!host && n && n.ownerDocument && String(n.ownerDocument.designMode).toLowerCase() === 'on') host = n.ownerDocument.body;
    return host;
  };
  // What a copy or cut acts on: a focused text control's selection, else the
  // document's selection.
  function currentSelection(doc) {
    const active = doc.activeElement;
    const ctl = active && textControl(active);
    if (ctl) {
      const s = ctl.selectionStart, e = ctl.selectionEnd;
      return {
        control: ctl, target: ctl, start: s, end: e, collapsed: s === e, text: String(ctl.value).slice(s, e),
        password: ctl.type === 'password', editable: !ctl.readOnly && !ctl.disabled,
      };
    }
    const sel = typeof doc.getSelection === 'function' ? doc.getSelection() : null;
    if (sel && sel.rangeCount) {
      const range = sel.getRangeAt(0);
      let n = range.startContainer;
      if (n && n.nodeType !== 1) n = n.parentElement;
      const host = n ? editingHost(n) : null;
      const endHost = range.endContainer ? editingHost(range.endContainer.nodeType === 1 ? range.endContainer : range.endContainer.parentElement) : null;
      return {
        range, target: n || doc.body, collapsed: range.collapsed, text: range.collapsed ? '' : rangesText(sel),
        host, editable: !!host && host === endHost,
      };
    }
    return { target: doc.body || doc.documentElement, collapsed: true, text: '', editable: false };
  }
  // The selected text: the data of the Text nodes in the ranges (not the
  // rendered text), like Range.prototype.toString.
  const FOLLOWING = 4, PRECEDING = 2;
  const isText = (n) => n.nodeType === 3;
  function afterStart(t, sc, so) {
    if (sc.nodeType !== 1 && sc.nodeType !== 9 && sc.nodeType !== 11) return t !== sc && (sc.compareDocumentPosition(t) & FOLLOWING) !== 0;
    const child = sc.childNodes[so];
    if (child) return t === child || child.contains(t) || (child.compareDocumentPosition(t) & FOLLOWING) !== 0;
    return !sc.contains(t) && (sc.compareDocumentPosition(t) & FOLLOWING) !== 0;
  }
  function beforeEnd(t, ec, eo) {
    if (ec.nodeType !== 1 && ec.nodeType !== 9 && ec.nodeType !== 11) return t !== ec && (ec.compareDocumentPosition(t) & PRECEDING) !== 0;
    const child = ec.childNodes[eo];
    if (child) return t !== child && !child.contains(t) && (child.compareDocumentPosition(t) & PRECEDING) !== 0;
    return ec.contains(t) || (ec.compareDocumentPosition(t) & PRECEDING) !== 0;
  }
  function rangeText(r) {
    const sc = r.startContainer, so = r.startOffset, ec = r.endContainer, eo = r.endOffset;
    if (sc === ec && isText(sc)) return sc.data.slice(so, eo);
    let out = '';
    const root = r.commonAncestorContainer;
    const w = document.createTreeWalker(root, 4 /* SHOW_TEXT */);
    for (let n = isText(root) ? root : w.nextNode(); n; n = w.nextNode()) {
      if (n === sc) { out += n.data.slice(so); continue; }
      if (n === ec) { out += n.data.slice(0, eo); continue; }
      if (afterStart(n, sc, so) && beforeEnd(n, ec, eo)) out += n.data;
    }
    return out;
  }
  const rangesText = (sel) => {
    let out = '';
    for (let i = 0; i < sel.rangeCount; i++) out += rangeText(sel.getRangeAt(i));
    return out;
  };
  const fire = (target, ev) => (N.dispatchTrusted ? N.dispatchTrusted(target, ev) : target.dispatchEvent(ev));
  // Keeps the spaces around a deletion point in a text node visible.
  function keepSpaces(range) {
    const n = range.startContainer;
    if (!n || n.nodeType !== 3) return;
    const o = range.startOffset;
    let d = n.data;
    if (d[o] === ' ' && (o === 0 || d[o - 1] === ' ')) d = d.slice(0, o) + ' ' + d.slice(o + 1);
    if (o > 0 && d[o - 1] === ' ' && (o === d.length || d[o] === ' ')) d = d.slice(0, o - 1) + ' ' + d.slice(o);
    if (d !== n.data) n.data = d;
  }
  let running = false;
  // User actions and execCommand share event dispatch. Return true for the
  // default action, false for cancellation, or replacement MIME entries.
  function fireClipboard(target, cmd, entries) {
    if (running) return false;
    const data = cmd === 'paste' ? clipboardData('readonly', entries) : clipboardData('readwrite');
    const ev = new ClipboardEvent(cmd, { bubbles: true, cancelable: true, composed: true, clipboardData: data });
    let notCanceled, store;
    running = true;
    try { notCanceled = fire(target, ev); } finally { running = false; store = detach(data); }
    if (notCanceled) return true;
    if (cmd === 'paste' || !store.items.length) return false;
    return store.items.map(entry => [entry.type, entry.kind === 'string'
      ? new TextEncoder().encode(entry.data) : N.blobBytes(entry.data)]);
  }
  N.fireClipboard = fireClipboard;
  function clipboardCommand(doc, cmd) {
    if (running) return false;
    const s = currentSelection(doc);
    if (s.password) return true;
    const result = fireClipboard(s.target, cmd);
    if (result !== true) {
      if (result) N.clipboardWriteItem(result);
      return true;
    }
    if (s.collapsed) return true;
    if (cmd === 'copy') { writeText(s.text); return true; }
    if (!s.editable) return true;
    writeText(s.text);
    let inputTarget;
    if (s.control) {
      const v = String(s.control.value);
      s.control.value = v.slice(0, s.start) + v.slice(s.end);
      s.control.setSelectionRange(s.start, s.start);
      inputTarget = s.control;
    } else {
      s.range.deleteContents();
      keepSpaces(s.range);
      inputTarget = s.host;
    }
    fire(inputTarget, new InputEvent('input', { bubbles: true, cancelable: false, composed: true, inputType: 'deleteByCut' }));
    return true;
  }
  const clipboardCommands = { copy: true, cut: true, paste: false };
  define(D, 'execCommand', function execCommand(commandId) {
    if (arguments.length < 1) throw new TypeError("Failed to execute 'execCommand' on 'Document': 1 argument required, but only 0 present.");
    const cmd = String(commandId).toLowerCase();
    if (cmd === 'copy' || cmd === 'cut') return this === G.document ? clipboardCommand(this, cmd) : false;
    if (cmd === 'paste') return false;
    return origExec.apply(this, arguments);
  });
  define(D, 'queryCommandSupported', function queryCommandSupported(commandId) {
    if (arguments.length < 1) throw new TypeError("Failed to execute 'queryCommandSupported' on 'Document': 1 argument required, but only 0 present.");
    const cmd = String(commandId).toLowerCase();
    if (cmd in clipboardCommands) return clipboardCommands[cmd];
    return origSupported.apply(this, arguments);
  });
  define(D, 'queryCommandEnabled', function queryCommandEnabled(commandId) {
    if (arguments.length < 1) throw new TypeError("Failed to execute 'queryCommandEnabled' on 'Document': 1 argument required, but only 0 present.");
    const cmd = String(commandId).toLowerCase();
    if (cmd === 'paste') return false;
    if (cmd === 'copy' || cmd === 'cut') {
      if (this !== G.document) return false;
      const s = currentSelection(this);
      if (s.password || s.collapsed) return false;
      return cmd === 'copy' || s.editable;
    }
    return origEnabled.apply(this, arguments);
  });
})
