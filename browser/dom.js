(function (N) {
  'use strict';
  const G = globalThis;
  const define = (obj, name, value) =>
    Object.defineProperty(obj, name, { value, writable: true, configurable: true, enumerable: false });
  const defineGlobal = (name, value) => define(G, name, value);
  const tag = (cls, name) =>
    Object.defineProperty(cls.prototype, Symbol.toStringTag, { value: name, configurable: true });
  // ---------------------------------------------------------------- traversal
  // NodeFilter is a callback interface's interface object: a function that
  // holds the constants, read-only.
  const NodeFilter = N.callbackInterface('NodeFilter');
  for (const [k, v] of Object.entries({
    FILTER_ACCEPT: 1, FILTER_REJECT: 2, FILTER_SKIP: 3,
    SHOW_ALL: 0xFFFFFFFF, SHOW_ELEMENT: 0x1, SHOW_ATTRIBUTE: 0x2, SHOW_TEXT: 0x4, SHOW_CDATA_SECTION: 0x8,
    SHOW_ENTITY_REFERENCE: 0x10, SHOW_ENTITY: 0x20, SHOW_PROCESSING_INSTRUCTION: 0x40, SHOW_COMMENT: 0x80,
    SHOW_DOCUMENT: 0x100, SHOW_DOCUMENT_TYPE: 0x200, SHOW_DOCUMENT_FRAGMENT: 0x400, SHOW_NOTATION: 0x800,
  })) Object.defineProperty(NodeFilter, k, { value: v, enumerable: true });
  defineGlobal('NodeFilter', NodeFilter);
  // TreeWalker and NodeIterator keep their state in a record (#s) that
  // filtering shares: root, whatToShow, filter and the active flag.
  const TOKEN = N.hiddenSymbol('traversal');
  const acceptNode = (s, node) => {
    if (s.active) throw new DOMException('Recursive filter invocation', 'InvalidStateError');
    const bit = 1 << (node.nodeType - 1);
    if (!(s.whatToShow & bit)) return NodeFilter.FILTER_SKIP;
    const f = s.filter;
    if (!f) return NodeFilter.FILTER_ACCEPT;
    s.active = true;
    try { return (+(typeof f === 'function' ? f(node) : f.acceptNode(node))) & 0xFFFF; } finally { s.active = false; }
  };
  const traversalState = (token, root, whatToShow, filter) => {
    if (token !== TOKEN) throw new TypeError('Illegal constructor');
    return { root, whatToShow: whatToShow === undefined ? 0xFFFFFFFF : whatToShow >>> 0, filter: filter === undefined ? null : filter, active: false };
  };
  class TreeWalker {
    #s; #cur;
    constructor() { this.#s = traversalState(...arguments); this.#cur = this.#s.root; }
    get root() { return this.#s.root; }
    get whatToShow() { return this.#s.whatToShow; }
    get filter() { return this.#s.filter; }
    get currentNode() { return this.#cur; }
    set currentNode(n) {
      if (!(n instanceof Node)) throw new TypeError("Failed to set the 'currentNode' property on 'TreeWalker': The provided value is not of type 'Node'.");
      this.#cur = n;
    }
    parentNode() { let n = this.#cur; while (n && n !== this.#s.root) { n = n.parentNode; if (n && acceptNode(this.#s, n) === 1) return (this.#cur = n); } return null; }
    #child(first) {
      let n = first ? this.#cur.firstChild : this.#cur.lastChild;
      while (n) {
        const r = acceptNode(this.#s, n);
        if (r === 1) return (this.#cur = n);
        if (r === 3) { const c = first ? n.firstChild : n.lastChild; if (c) { n = c; continue; } }
        while (n) {
          const s = first ? n.nextSibling : n.previousSibling;
          if (s) { n = s; break; }
          const p = n.parentNode;
          if (!p || p === this.#s.root || p === this.#cur) return null;
          n = p;
        }
      }
      return null;
    }
    firstChild() { return this.#child(true); }
    lastChild() { return this.#child(false); }
    #sibling(next) {
      let n = this.#cur;
      if (n === this.#s.root) return null;
      for (;;) {
        let s = next ? n.nextSibling : n.previousSibling;
        while (s) {
          n = s;
          const r = acceptNode(this.#s, n);
          if (r === 1) return (this.#cur = n);
          s = next ? n.firstChild : n.lastChild;
          if (r === 2 || !s) s = next ? n.nextSibling : n.previousSibling;
        }
        n = n.parentNode;
        if (!n || n === this.#s.root) return null;
        if (acceptNode(this.#s, n) === 1) return null;
      }
    }
    nextSibling() { return this.#sibling(true); }
    previousSibling() { return this.#sibling(false); }
    previousNode() {
      let n = this.#cur;
      while (n !== this.#s.root) {
        let s = n.previousSibling;
        while (s) {
          n = s;
          let r = acceptNode(this.#s, n);
          while (r !== 2 && n.lastChild) { n = n.lastChild; r = acceptNode(this.#s, n); }
          if (r === 1) return (this.#cur = n);
          s = n.previousSibling;
        }
        if (n === this.#s.root || !n.parentNode) return null;
        n = n.parentNode;
        if (acceptNode(this.#s, n) === 1) return (this.#cur = n);
      }
      return null;
    }
    nextNode() {
      let n = this.#cur, r = 1;
      for (;;) {
        while (r !== 2 && n.firstChild) { n = n.firstChild; r = acceptNode(this.#s, n); if (r === 1) return (this.#cur = n); }
        let s = null, t = n;
        while (t) {
          if (t === this.#s.root) return null;
          s = t.nextSibling;
          if (s) break;
          t = t.parentNode;
        }
        if (!s) return null;
        n = s; r = acceptNode(this.#s, n);
        if (r === 1) return (this.#cur = n);
      }
    }
  }
  tag(TreeWalker, 'TreeWalker');
  defineGlobal('TreeWalker', TreeWalker);
  class NodeIterator {
    #s; #ref; #before = true;
    constructor() { this.#s = traversalState(...arguments); this.#ref = this.#s.root; }
    get root() { return this.#s.root; }
    get referenceNode() { return this.#ref; }
    get pointerBeforeReferenceNode() { return this.#before; }
    get whatToShow() { return this.#s.whatToShow; }
    get filter() { return this.#s.filter; }
    #following(n) { if (n.firstChild) return n.firstChild; while (n && n !== this.#s.root) { if (n.nextSibling) return n.nextSibling; n = n.parentNode; } return null; }
    #preceding(n) { if (n === this.#s.root) return null; let p = n.previousSibling; if (!p) return n.parentNode; while (p.lastChild) p = p.lastChild; return p; }
    nextNode() {
      let n = this.#ref, before = this.#before;
      for (;;) {
        if (!before) { n = this.#following(n); if (!n) return null; } else before = false;
        if (acceptNode(this.#s, n) === 1) { this.#ref = n; this.#before = false; return n; }
      }
    }
    previousNode() {
      let n = this.#ref, before = this.#before;
      for (;;) {
        if (before) { n = this.#preceding(n); if (!n) return null; } else before = true;
        if (acceptNode(this.#s, n) === 1) { this.#ref = n; this.#before = true; return n; }
      }
    }
    detach() {}
  }
  tag(NodeIterator, 'NodeIterator');
  defineGlobal('NodeIterator', NodeIterator);
  define(Document.prototype, 'createTreeWalker', function (root, what, filter) { if (!(root instanceof Node)) throw new TypeError("Failed to execute 'createTreeWalker' on 'Document': parameter 1 is not of type 'Node'."); return new TreeWalker(TOKEN, root, what, filter); });
  define(Document.prototype, 'createNodeIterator', function (root, what, filter) { if (!(root instanceof Node)) throw new TypeError("Failed to execute 'createNodeIterator' on 'Document': parameter 1 is not of type 'Node'."); return new NodeIterator(TOKEN, root, what, filter); });

  // ---------------------------------------------------------------- DOMParser, XMLSerializer, DOMImplementation
  class DOMParser {
    parseFromString(s, type) {
      // A parser of another realm parses there (its document URL is that realm's).
      if (!(this instanceof DOMParser) && N.foreignBrand(this) !== undefined) return N.forwardMethod(this, 'parseFromString', arguments);
      // A realm that is gone makes no new documents.
      if (N.realmGone()) throw new DOMException("Failed to execute 'parseFromString' on 'DOMParser': The document is not fully active.", 'InvalidStateError');
      s = String(s);
      switch (type) {
        // The document's URL is that of the parser's realm's document.
        case 'text/html': return N.parseHTMLDocument(s, true);
        case 'text/xml': case 'application/xml': case 'application/xhtml+xml': case 'image/svg+xml': return N.parseXMLDocument(s, type, true);
      }
      throw new TypeError(`Failed to execute 'parseFromString' on 'DOMParser': The provided value '${type}' is not a valid enum value of type DOMParserSupportedType.`);
    }
  }
  tag(DOMParser, 'DOMParser');
  defineGlobal('DOMParser', DOMParser);
  class XMLSerializer {
    serializeToString(n) {
      if (arguments.length < 1) throw new TypeError("Failed to execute 'serializeToString' on 'XMLSerializer': 1 argument required, but only 0 present.");
      if (n instanceof Attr) return ''; // an Attr serializes to the empty string
      return N.serialize(n);
    }
  }
  tag(XMLSerializer, 'XMLSerializer');
  defineGlobal('XMLSerializer', XMLSerializer);
  define(DOMImplementation.prototype, 'createHTMLDocument', function (title) {
    const d = N.parseHTMLDocument('<!DOCTYPE html><html><head></head><body></body></html>');
    if (title !== undefined) { const t = d.createElement('title'); t.textContent = String(title); d.head.appendChild(t); }
    return d;
  });
  define(DOMImplementation.prototype, 'createDocument', function (ns, qname, doctype = null) {
    if (arguments.length < 2) throw new TypeError(`Failed to execute 'createDocument' on 'DOMImplementation': 2 arguments required, but only ${arguments.length} present.`);
    ns = ns == null ? null : String(ns);
    qname = qname === null ? '' : String(qname);
    // The content type follows the namespace (DOM "createDocument" step 7).
    const type = ns === 'http://www.w3.org/1999/xhtml' ? 'application/xhtml+xml'
      : ns === 'http://www.w3.org/2000/svg' ? 'image/svg+xml' : 'application/xml';
    const d = N.createDocument(true, type);
    const el = qname !== '' ? d.createElementNS(ns, qname) : null;
    if (doctype) d.appendChild(doctype);
    if (el) d.appendChild(el);
    return d;
  });
  define(DOMImplementation.prototype, 'hasFeature', function () { return true; });

  // ---------------------------------------------------------------- CustomStateSet
  // ElementInternals.states: a setlike of strings (no Set: its members
  // stand for one kept out of sight). N.customStateHas answers :state()
  // without the page's code.
  {
    const TOKEN = N.hiddenSymbol('customStateSet');
    const sets = new WeakMap();
    const setOf = (o) => { const s = sets.get(o); if (!s) throw new TypeError('Illegal invocation'); return s; };
    const S = Set.prototype;
    const { add, clear, delete: del, entries, forEach, has, keys, values } = S;
    const size = Object.getOwnPropertyDescriptor(S, 'size').get;
    class CustomStateSet {
      constructor(t) { if (t !== TOKEN) throw new TypeError('Illegal constructor'); sets.set(this, new Set()); }
      get size() { return size.call(setOf(this)); }
      // a change restyles (:state() reads the set)
      add(value) { const s = setOf(this), v = String(value); if (!has.call(s, v)) { add.call(s, v); N.customStatesChanged(); } }
      clear() { const s = setOf(this); if (size.call(s)) { clear.call(s); N.customStatesChanged(); } }
      delete(value) { const r = del.call(setOf(this), String(value)); if (r) N.customStatesChanged(); return r; }
      entries() { return entries.call(setOf(this)); }
      forEach(callback) {
        const s = setOf(this), thisArg = arguments[1];
        if (typeof callback !== 'function') throw new TypeError("Failed to execute 'forEach' on 'CustomStateSet': The callback provided as parameter 1 is not a function.");
        forEach.call(s, (v) => { callback.call(thisArg, v, v, this); });
      }
      has(value) { return has.call(setOf(this), String(value)); }
      keys() { return keys.call(setOf(this)); }
      values() { return values.call(setOf(this)); }
    }
    tag(CustomStateSet, 'CustomStateSet');
    defineGlobal('CustomStateSet', CustomStateSet);
    N.newCustomStateSet = () => new CustomStateSet(TOKEN);
    N.customStateHas = (o, name) => { const s = sets.get(o); return !!s && has.call(s, name); };
  }
})
