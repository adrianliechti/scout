(function (N) {
  'use strict';
  // XMLHttpRequest (XHR Standard) on top of the N.request network primitive.
  const G = globalThis;
  if (!N.request) return;
  const define = (obj, name, value) =>
    Object.defineProperty(obj, name, { value, writable: true, configurable: true, enumerable: false });
  const defineGlobal = (name, value) => define(G, name, value);
  const tag = (cls, name) =>
    Object.defineProperty(cls.prototype, Symbol.toStringTag, { value: name, configurable: true });
  const KEY = Symbol('xhr');
  const illegal = () => { throw new TypeError('Illegal constructor'); };
  const tokenRe = /^[!#$%&'*+\-.^_`|~0-9A-Za-z]+$/;
  const empty = new Uint8Array(0);
  const parseMime = (s) => (N.parseMime ? N.parseMime(s) : null);
  const setTimeout_ = G.setTimeout, clearTimeout_ = G.clearTimeout, now_ = Date.now;

  // Once the realm's document is gone (its frame navigated away), requests
  // can't be opened or sent anymore and no event fires.
  const realmGone = typeof N.realmGone === 'function' ? N.realmGone : () => false;
  const dispatch = (target, ev) => {
    if (realmGone()) return true;
    return N.dispatchTrusted ? N.dispatchTrusted(target, ev) : target.dispatchEvent(ev);
  };
  const fire = (target, type, loaded, total) =>
    dispatch(target, new ProgressEvent(type, { loaded, total, lengthComputable: total !== 0 }));
  const fireRSC = (x) => dispatch(x, new Event('readystatechange'));

  // ---------------------------------------------------------------- MIME / charset helpers
  const serializeMime = (m) => m.essence + [...m.params].map(([k, v]) =>
    ';' + k + '=' + (v !== '' && tokenRe.test(v) ? v : '"' + v.replace(/(["\\])/g, '\\$1') + '"')).join('');
  // https://fetch.spec.whatwg.org/#concept-header-extract-mime-type
  function extractMime(headers) {
    let mime = null, charset = null, essence = null;
    const values = headers.filter((h) => h[0] === 'content-type').map((h) => h[1]);
    if (!values.length) return null;
    for (const value of values.join(',').split(/,(?=(?:[^"]*"[^"]*")*[^"]*$)/)) {
      const m = parseMime(value);
      if (!m || m.essence === '*/*') continue;
      mime = m;
      if (m.essence !== essence) {
        charset = null;
        if (m.params.has('charset')) charset = m.params.get('charset');
        essence = m.essence;
      } else if (!m.params.has('charset') && charset !== null) {
        m.params.set('charset', charset);
      }
    }
    return mime;
  }
  const isXMLMime = (m) => m.essence === 'text/xml' || m.essence === 'application/xml' || m.essence.endsWith('+xml');
  const encodingOf = (label) => {
    if (label === null || label === undefined) return null;
    try { return new TextDecoder(label).encoding; } catch (e) { return null; }
  };
  const bomOf = (b) => {
    if (b.length >= 3 && b[0] === 0xef && b[1] === 0xbb && b[2] === 0xbf) return ['utf-8', 3];
    if (b.length >= 2 && b[0] === 0xfe && b[1] === 0xff) return ['utf-16be', 2];
    if (b.length >= 2 && b[0] === 0xff && b[1] === 0xfe) return ['utf-16le', 2];
    return null;
  };
  // https://encoding.spec.whatwg.org/#decode: a BOM wins over the encoding.
  const decode = (bytes, enc) => {
    const bom = bomOf(bytes);
    if (bom) { enc = bom[0]; bytes = bytes.subarray(bom[1]); }
    try { return new TextDecoder(enc || 'utf-8', { ignoreBOM: true }).decode(bytes); } catch (e) {
      return new TextDecoder('utf-8', { ignoreBOM: true }).decode(bytes);
    }
  };
  const asciiHead = (bytes, n) => { let s = ''; for (let i = 0; i < Math.min(n, bytes.length); i++) s += String.fromCharCode(bytes[i]); return s; };
  const xmlDeclEncoding = (bytes) => {
    const m = /^<\?xml[^>]*?\bencoding\s*=\s*["']([A-Za-z0-9._:-]+)["']/.exec(asciiHead(bytes, 1024));
    return m ? encodingOf(m[1]) : null;
  };
  const metaCharset = (bytes) => {
    const head = asciiHead(bytes, 1024);
    const re = /<meta\b([^>]*)>/gi;
    let m;
    while ((m = re.exec(head))) {
      const attrs = m[1];
      let c = /\bcharset\s*=\s*["']?\s*([^\s"'>;\/]+)/i.exec(attrs);
      if (c) { const e = encodingOf(c[1]); if (e) return e === 'utf-16le' || e === 'utf-16be' ? 'utf-8' : e; }
    }
    return null;
  };
  const canonicalNames = {
    'utf-8': 'UTF-8', 'utf-16le': 'UTF-16LE', 'utf-16be': 'UTF-16BE', 'shift_jis': 'Shift_JIS', 'euc-jp': 'EUC-JP',
    'iso-2022-jp': 'ISO-2022-JP', 'euc-kr': 'EUC-KR', 'big5': 'Big5', 'gbk': 'GBK', 'koi8-r': 'KOI8-R', 'koi8-u': 'KOI8-U',
  };
  const canonicalCharset = (e) => canonicalNames[e] || (/^iso-8859-/.test(e) ? e.toUpperCase() : e);

  // ---------------------------------------------------------------- response helpers
  const safelisted = new Set(['cache-control', 'content-language', 'content-length', 'content-type', 'expires', 'last-modified', 'pragma']);
  const originOf = (u) => { try { return new URL(u).origin; } catch (e) { return 'null'; } };
  const pageOrigin = () => (G.location ? G.location.origin : originOf(N.documentURL()));
  const local = (u) => u.startsWith('data:') || u.startsWith('blob:') || u.startsWith('about:');
  // Builds the response the XHR keeps from a native result, applying the
  // CORS check and header filtering. Returns null for a network error.
  function toResponse(res, credentials) {
    if (!res || res.error || res.bodyError) return null;
    const origin = pageOrigin();
    const list = res.urlList && res.urlList.length ? res.urlList : [res.url];
    let headers = res.headers.filter((h) => h[0] !== 'set-cookie' && h[0] !== 'set-cookie2');
    const tainted = list.some((u) => !local(u) && originOf(u) !== origin);
    let type = 'basic';
    if (tainted) {
      // a cross-origin hop before the last one serializes the origin as "null"
      const reqOrigin = list.slice(0, -1).some((u) => !local(u) && originOf(u) !== origin) ? 'null' : origin;
      const acao = res.headers.filter((h) => h[0] === 'access-control-allow-origin').map((h) => h[1].trim());
      if (origin === 'null') { /* opaque document origin: no CORS check */ } else if (acao.length !== 1) return null;
      else if (credentials) {
        if (acao[0] !== reqOrigin) return null;
        const acac = res.headers.find((h) => h[0] === 'access-control-allow-credentials');
        if (!acac || acac[1].trim() !== 'true') return null;
      } else if (acao[0] !== '*' && acao[0] !== reqOrigin) return null;
      type = 'cors';
      const expose = new Set(res.headers.filter((h) => h[0] === 'access-control-expose-headers')
        .flatMap((h) => h[1].split(',')).map((x) => x.trim().toLowerCase()).filter(Boolean));
      const all = expose.has('*') && !credentials;
      headers = headers.filter((h) => safelisted.has(h[0]) || all || expose.has(h[0]));
    }
    const body = new Uint8Array(res.body || new ArrayBuffer(0));
    let length = 0;
    const cl = res.headers.find((h) => h[0] === 'content-length');
    // (the length of an encoded body is not that of what the page gets)
    const coded = res.headers.some((h) => h[0] === 'content-encoding' && h[1].trim().toLowerCase() !== 'identity');
    if (cl && !coded && /^\d+$/.test(cl[1].trim())) length = Number(cl[1].trim());
    return { type, status: res.status, statusText: res.statusText, url: res.url, headers, body, length };
  }
  function blobResult(url, method) {
    const blob = N.blobURLs && N.blobURLs.get(url.replace(/#.*$/, ''));
    if (!blob || method !== 'GET') return { error: 'network' };
    const bytes = N.blobBytes ? N.blobBytes(blob) : new Uint8Array(0);
    const headers = [['content-length', String(blob.size)]];
    if (blob.type) headers.push(['content-type', blob.type]);
    return { status: 200, statusText: 'OK', url, urlList: [url], headers, body: bytes.slice().buffer };
  }

  // ---------------------------------------------------------------- classes
  class XMLHttpRequestEventTarget extends EventTarget {
    constructor(k) { if (k !== KEY) illegal(); super(); }
  }
  for (const t of ['loadstart', 'progress', 'abort', 'error', 'load', 'timeout', 'loadend']) {
    N.defineEventHandler(XMLHttpRequestEventTarget.prototype, t);
  }
  tag(XMLHttpRequestEventTarget, 'XMLHttpRequestEventTarget');

  class XMLHttpRequestUpload extends XMLHttpRequestEventTarget {
    constructor(k) { if (k !== KEY) illegal(); super(KEY); }
  }
  tag(XMLHttpRequestUpload, 'XMLHttpRequestUpload');

  const X = new WeakMap();
  const st = (x) => X.get(x) || (() => { throw new TypeError('Illegal invocation'); })();
  const invalidState = (what, msg) => new DOMException(`Failed to execute '${what}' on 'XMLHttpRequest': ${msg}`, 'InvalidStateError');

  function terminate(s) {
    s.gen++;
    if (s.reqId !== null) { N.requestAbort(s.reqId); s.reqId = null; }
    if (s.timer !== null) { clearTimeout_(s.timer); s.timer = null; }
  }
  function resetResponse(s) {
    s.response = null;
    s.received = empty;
    s.parts = [];
    s.loaded = 0;
    s.responseObject = undefined;
    s.textCache = null;
  }
  // The body so far, which comes in parts.
  function received(s) {
    if (s.parts.length) {
      const all = new Uint8Array(s.loaded);
      all.set(s.received);
      let at = s.received.length;
      for (const p of s.parts) { all.set(p, at); at += p.length; }
      s.received = all;
      s.parts = [];
    }
    return s.received;
  }
  function gotBody(s, bytes) {
    if (s.loaded) s.parts.push(bytes); else s.received = bytes;
    s.loaded += bytes.length;
    s.textCache = null;
  }
  // https://xhr.spec.whatwg.org/#request-error-steps
  function requestError(x, s, event, exception) {
    s.state = 4;
    s.send = false;
    resetResponse(s);
    if (s.sync) throw new DOMException(`Failed to execute 'send' on 'XMLHttpRequest': Failed to load '${s.url}'.`, exception);
    fireRSC(x);
    if (!s.uploadComplete) {
      s.uploadComplete = true;
      if (s.uploadListener) { fire(s.upload, event, 0, 0); fire(s.upload, 'loadend', 0, 0); }
    }
    fire(x, event, 0, 0);
    fire(x, 'loadend', 0, 0);
  }
  // https://xhr.spec.whatwg.org/#handle-response-end-of-body
  function endOfBody(x, s) {
    const transmitted = s.loaded, length = s.response.length;
    if (!s.sync && s.progressed !== transmitted) fire(x, 'progress', transmitted, length);
    s.state = 4;
    s.send = false;
    fireRSC(x);
    fire(x, 'load', transmitted, length);
    fire(x, 'loadend', transmitted, length);
  }
  function uploadDone(s) {
    if (s.uploadComplete) return;
    s.uploadComplete = true;
    if (!s.uploadListener) return;
    const len = s.body.length;
    fire(s.upload, 'progress', len, len);
    fire(s.upload, 'load', len, len);
    fire(s.upload, 'loadend', len, len);
  }
  // The response, once it is there: its head at least. Then its body, whole
  // or in parts, then its end.
  function processResult(x, s, gen, res) {
    if (res.error) {
      if (res.error === 'timeout') { s.timedOut = true; requestError(x, s, 'timeout', 'TimeoutError'); }
      // an aborted fetch (window.stop()) ends the request with abort
      else if (res.error === 'abort') requestError(x, s, 'abort', 'AbortError');
      else requestError(x, s, 'error', 'NetworkError');
      return;
    }
    uploadDone(s);
    if (s.gen !== gen) return;
    const response = toResponse(res, s.withCredentials);
    if (!response) { terminate(s); requestError(x, s, 'error', 'NetworkError'); return; }
    s.response = response;
    s.state = 2;
    fireRSC(x);
    if (s.gen !== gen || s.state !== 2 || res.partial) return;
    processPart(x, s, gen, response.body);
    if (s.gen === gen) processEnd(x, s);
  }
  // https://xhr.spec.whatwg.org/#the-send()-method: processBodyChunk
  function processPart(x, s, gen, bytes) {
    if (!bytes.length) return;
    gotBody(s, bytes);
    s.state = 3;
    fireRSC(x);
    if (s.gen !== gen) return;
    // at most one progress event in 50ms
    const now = now_();
    if (s.progressed >= 0 && now - s.progressTime < 50) return;
    s.progressed = s.loaded;
    s.progressTime = now;
    fire(x, 'progress', s.loaded, s.response.length);
  }
  function processEnd(x, s) {
    if (s.timer !== null) { clearTimeout_(s.timer); s.timer = null; }
    endOfBody(x, s);
  }

  function finalMime(s) {
    if (s.override) return s.override;
    return (s.response && extractMime(s.response.headers)) || { essence: 'text/xml', params: new Map() };
  }
  function finalCharset(s) {
    let label = null;
    const rm = s.response && extractMime(s.response.headers);
    if (rm && rm.params.has('charset')) label = rm.params.get('charset');
    if (s.override && s.override.params.has('charset')) label = s.override.params.get('charset');
    return label === null ? null : encodingOf(label);
  }
  function textResponse(s) {
    if (!s.response) return '';
    if (s.textCache !== null) return s.textCache;
    let charset = finalCharset(s);
    const bytes = received(s);
    if (s.responseType === '' && charset === null && isXMLMime(finalMime(s))) charset = xmlDeclEncoding(bytes);
    s.textCache = decode(bytes, charset || 'utf-8');
    return s.textCache;
  }
  function documentResponse(s) {
    if (!s.response) return null;
    const mime = finalMime(s);
    const html = mime.essence === 'text/html';
    if (!html && !isXMLMime(mime)) return null;
    if (s.responseType === '' && html) return null;
    const bytes = received(s);
    const bom = bomOf(bytes);
    let charset = bom ? bom[0] : finalCharset(s);
    let doc;
    if (html) {
      if (charset === null) charset = metaCharset(bytes);
      charset = charset || 'utf-8';
      doc = N.parseHTMLDocument(decode(bytes, charset));
    } else {
      if (charset === null) charset = xmlDeclEncoding(bytes);
      charset = charset || 'utf-8';
      // the text is already decoded: drop the declared encoding before parsing
      const text = decode(bytes, charset).replace(/^(<\?xml\b[^>]*?)\s+encoding\s*=\s*(["'])[^"']*\2/, '$1');
      doc = N.parseXMLDocument(text);
      const root = doc && doc.documentElement;
      if (!root || root.localName === 'parsererror') return null;
    }
    if (!doc) return null;
    const url = s.response.url;
    const fixed = { URL: url, documentURI: url, contentType: mime.essence };
    const cs = canonicalCharset(charset);
    for (const k of ['characterSet', 'charset', 'inputEncoding']) fixed[k] = cs;
    for (const [k, v] of Object.entries(fixed)) Object.defineProperty(doc, k, { get() { return v; }, configurable: true });
    return doc;
  }

  class XMLHttpRequest extends XMLHttpRequestEventTarget {
    constructor() {
      super(KEY);
      X.set(this, {
        upload: new XMLHttpRequestUpload(KEY), state: 0, send: false, sync: false, method: 'GET', url: '',
        headers: [], body: null, uploadComplete: false, uploadListener: false, timedOut: false,
        response: null, received: empty, parts: [], loaded: 0, responseObject: undefined, textCache: null, progressed: -1, progressTime: 0,
        responseType: '', timeout: 0, withCredentials: false, override: null, gen: 0, reqId: null, timer: null,
      });
    }
    get readyState() { return st(this).state; }
    get upload() { return st(this).upload; }
    get timeout() { return st(this).timeout; }
    set timeout(v) {
      const s = st(this);
      if (s.sync && G.document) throw new DOMException("Failed to set the 'timeout' property on 'XMLHttpRequest': Timeouts cannot be set for synchronous requests made from a document.", 'InvalidAccessError');
      s.timeout = Number(v) >>> 0;
    }
    get withCredentials() { return st(this).withCredentials; }
    set withCredentials(v) {
      const s = st(this);
      if ((s.state !== 0 && s.state !== 1) || s.send) throw new DOMException("Failed to set the 'withCredentials' property on 'XMLHttpRequest': The value may only be set if the object's state is UNSENT or OPENED.", 'InvalidStateError');
      s.withCredentials = !!v;
    }
    get responseType() { return st(this).responseType; }
    set responseType(v) {
      const s = st(this);
      v = String(v);
      if (!['', 'arraybuffer', 'blob', 'document', 'json', 'text'].includes(v)) return;
      if (s.state === 3 || s.state === 4) throw new DOMException("Failed to set the 'responseType' property on 'XMLHttpRequest': The response type cannot be set if the object's state is LOADING or DONE.", 'InvalidStateError');
      if (s.sync && G.document) throw new DOMException("Failed to set the 'responseType' property on 'XMLHttpRequest': The response type cannot be changed for synchronous requests made from a document.", 'InvalidAccessError');
      s.responseType = v;
    }
    get status() { const s = st(this); return s.response ? s.response.status : 0; }
    get statusText() { const s = st(this); return s.response ? s.response.statusText : ''; }
    get responseURL() { const s = st(this); return s.response ? s.response.url.replace(/#.*$/, '') : ''; }
    getResponseHeader(name) {
      const s = st(this);
      if (!s.response) return null;
      name = String(name).toLowerCase();
      const vs = s.response.headers.filter((h) => h[0] === name).map((h) => h[1]);
      return vs.length ? vs.join(', ') : null;
    }
    getAllResponseHeaders() {
      const s = st(this);
      if (!s.response) return '';
      const names = [];
      const values = new Map();
      for (const [n, v] of s.response.headers) {
        if (!values.has(n)) { values.set(n, []); names.push(n); }
        values.get(n).push(v);
      }
      names.sort((a, b) => { const A = a.toUpperCase(), B = b.toUpperCase(); return A < B ? -1 : A > B ? 1 : 0; });
      return names.map((n) => `${n}: ${values.get(n).join(', ')}\r\n`).join('');
    }
    overrideMimeType(mime) {
      const s = st(this);
      if (s.state === 3 || s.state === 4) throw invalidState('overrideMimeType', "MimeType cannot be overridden when the state is LOADING or DONE.");
      s.override = parseMime(String(mime)) || { essence: 'application/octet-stream', params: new Map() };
    }
    get responseText() {
      const s = st(this);
      if (s.responseType !== '' && s.responseType !== 'text') throw new DOMException(`Failed to read the 'responseText' property from 'XMLHttpRequest': The value is only accessible if the object's 'responseType' is '' or 'text' (was '${s.responseType}').`, 'InvalidStateError');
      if (s.state !== 3 && s.state !== 4) return '';
      return textResponse(s);
    }
    get responseXML() {
      const s = st(this);
      if (s.responseType !== '' && s.responseType !== 'document') throw new DOMException(`Failed to read the 'responseXML' property from 'XMLHttpRequest': The value is only accessible if the object's 'responseType' is '' or 'document' (was '${s.responseType}').`, 'InvalidStateError');
      if (s.state !== 4) return null;
      if (s.responseObject === undefined) s.responseObject = documentResponse(s);
      return s.responseObject;
    }
    get response() {
      const s = st(this);
      const t = s.responseType;
      if (t === '' || t === 'text') return s.state === 3 || s.state === 4 ? textResponse(s) : '';
      if (s.state !== 4 || !s.response) return null;
      if (s.responseObject !== undefined) return s.responseObject;
      let v = null;
      const bytes = received(s);
      if (t === 'arraybuffer') v = bytes.slice().buffer;
      else if (t === 'blob') v = new Blob([bytes], { type: serializeMime(finalMime(s)) });
      else if (t === 'document') v = documentResponse(s);
      else if (t === 'json') {
        if (!bytes.length) return null;
        try { v = JSON.parse(decode(bytes, 'utf-8')); } catch (e) { return null; }
      }
      s.responseObject = v;
      return v;
    }
    open(method, url) {
      const s = st(this);
      if (arguments.length < 2) throw new TypeError(`Failed to execute 'open' on 'XMLHttpRequest': 2 arguments required, but only ${arguments.length} present.`);
      if (realmGone()) throw invalidState('open', 'The document is not fully active.');
      method = String(method);
      if (!tokenRe.test(method)) throw new DOMException(`Failed to execute 'open' on 'XMLHttpRequest': '${method}' is not a valid HTTP method.`, 'SyntaxError');
      const upper = method.toUpperCase();
      if (upper === 'CONNECT' || upper === 'TRACE' || upper === 'TRACK') throw new DOMException(`Failed to execute 'open' on 'XMLHttpRequest': '${method}' HTTP method is unsupported.`, 'SecurityError');
      if (['DELETE', 'GET', 'HEAD', 'OPTIONS', 'POST', 'PUT'].includes(upper)) method = upper;
      let parsed;
      try { parsed = new URL(String(url), N.documentURL()); } catch (e) {
        throw new DOMException(`Failed to execute 'open' on 'XMLHttpRequest': Invalid URL`, 'SyntaxError');
      }
      let async = true;
      if (arguments.length > 2) {
        async = !!arguments[2];
        if (parsed.host) {
          if (arguments.length > 3 && arguments[3] !== undefined && arguments[3] !== null) parsed.username = String(arguments[3]);
          if (arguments.length > 4 && arguments[4] !== undefined && arguments[4] !== null) parsed.password = String(arguments[4]);
        }
      }
      if (!async && G.document && (s.timeout !== 0 || s.responseType !== '')) {
        throw new DOMException("Failed to execute 'open' on 'XMLHttpRequest': Synchronous requests from a document must not set a response type or a timeout.", 'InvalidAccessError');
      }
      terminate(s);
      s.send = false;
      s.uploadListener = false;
      s.method = method;
      s.url = parsed.href;
      s.sync = !async;
      s.headers = [];
      s.body = null;
      resetResponse(s);
      s.progressed = -1;
      if (s.state !== 1) {
        s.state = 1;
        fireRSC(this);
      }
    }
    setRequestHeader(name, value) {
      const s = st(this);
      if (arguments.length < 2) throw new TypeError(`Failed to execute 'setRequestHeader' on 'XMLHttpRequest': 2 arguments required, but only ${arguments.length} present.`);
      if (s.state !== 1 || s.send) throw invalidState('setRequestHeader', "The object's state must be OPENED.");
      name = String(name);
      value = String(value).replace(/^[\t\n\r ]+|[\t\n\r ]+$/g, '');
      if (!tokenRe.test(name)) throw new DOMException(`Failed to execute 'setRequestHeader' on 'XMLHttpRequest': '${name}' is not a valid HTTP header field name.`, 'SyntaxError');
      if (/[\0\r\n]/.test(value) || /[^\u0000-\u00ff]/.test(value)) throw new DOMException(`Failed to execute 'setRequestHeader' on 'XMLHttpRequest': '${value}' is not a valid HTTP header field value.`, 'SyntaxError');
      const lower = name.toLowerCase();
      if (N.isForbiddenRequestHeader && N.isForbiddenRequestHeader(lower, value)) return;
      const e = s.headers.find((h) => h[0].toLowerCase() === lower);
      if (e) e[1] = e[1] + ', ' + value; else s.headers.push([name, value]);
    }
    send(body = null) {
      const s = st(this);
      // nothing is fetched for a document that is gone
      if (realmGone()) throw new DOMException("Failed to execute 'send' on 'XMLHttpRequest': The document is not fully active.", 'NetworkError');
      if (s.state !== 1) throw invalidState('send', "The object's state must be OPENED.");
      if (s.send) throw invalidState('send', 'The object is already sending.');
      if (s.method === 'GET' || s.method === 'HEAD') body = null;
      let bytes = null;
      if (body !== null && body !== undefined) {
        let type = null;
        const ct = s.headers.find((h) => h[0].toLowerCase() === 'content-type');
        if (N.isNode(body) && body.nodeType === 9) {
          bytes = new TextEncoder().encode(new XMLSerializer().serializeToString(body));
          type = body instanceof HTMLDocument ? 'text/html;charset=UTF-8' : 'application/xml;charset=UTF-8';
        } else {
          const ex = N.extractBody(body);
          bytes = ex.bytes || empty;
          type = ex.type;
        }
        if (!ct) {
          if (type !== null) s.headers.push(['Content-Type', type]);
        } else if (typeof body === 'string' || (N.isNode(body) && body.nodeType === 9)) {
          const m = parseMime(ct[1]);
          if (m && m.params.has('charset') && m.params.get('charset').toLowerCase() !== 'utf-8') {
            m.params.set('charset', 'UTF-8');
            ct[1] = serializeMime(m);
          }
        }
      }
      s.body = bytes;
      s.uploadListener = N.hasEventListeners(s.upload);
      s.uploadComplete = bytes === null;
      s.timedOut = false;
      s.send = true;
      const gen = s.gen;
      const spec = {
        method: s.method, url: s.url, headers: s.headers.map((h) => [h[0], h[1]]), body: bytes,
        type: 'XHR', credentials: s.withCredentials ? 'include' : 'same-origin', timeout: s.sync ? s.timeout : 0,
      };
      const isBlob = s.url.startsWith('blob:');
      if (s.sync) {
        const res = isBlob ? blobResult(s.url, s.method) : N.request(spec);
        s.uploadComplete = true;
        if (res.error) { requestError(this, s, res.error === 'timeout' ? 'timeout' : 'error', res.error === 'timeout' ? 'TimeoutError' : 'NetworkError'); return; }
        const response = toResponse(res, s.withCredentials);
        if (!response) { requestError(this, s, 'error', 'NetworkError'); return; }
        s.response = response;
        gotBody(s, response.body);
        endOfBody(this, s);
        return;
      }
      const alive = () => s.gen === gen && s.state === 1 && s.send;
      fire(this, 'loadstart', 0, 0);
      if (!alive()) return;
      if (!s.uploadComplete && s.uploadListener) {
        fire(s.upload, 'loadstart', 0, bytes.length);
        if (!alive()) return;
      }
      const x = this;
      if (isBlob) {
        const res = blobResult(s.url, s.method);
        s.timer = setTimeout_(() => { s.timer = null; if (s.gen === gen) processResult(x, s, gen, res); }, 0);
        return;
      }
      s.reqId = N.request(spec, (res) => {
        s.reqId = null;
        if (s.gen !== gen) return;
        if (res) processResult(x, s, gen, res); else processEnd(x, s);
      }, (head) => {
        head.partial = true;
        if (s.gen === gen) processResult(x, s, gen, head);
      }, (part) => { if (s.gen === gen) processPart(x, s, gen, new Uint8Array(part)); });
      if (s.timeout) {
        s.timer = setTimeout_(() => {
          s.timer = null;
          if (s.gen !== gen || !s.send) return;
          terminate(s);
          s.timedOut = true;
          requestError(x, s, 'timeout', 'TimeoutError');
        }, s.timeout);
      }
    }
    abort() {
      const s = st(this);
      terminate(s);
      if ((s.state === 1 && s.send) || s.state === 2 || s.state === 3) requestError(this, s, 'abort', 'AbortError');
      if (s.state === 4) {
        s.state = 0;
        resetResponse(s);
      }
    }
  }
  N.defineEventHandler(XMLHttpRequest.prototype, 'readystatechange');
  ['UNSENT', 'OPENED', 'HEADERS_RECEIVED', 'LOADING', 'DONE'].forEach((n, i) => {
    Object.defineProperty(XMLHttpRequest, n, { value: i, enumerable: true });
    Object.defineProperty(XMLHttpRequest.prototype, n, { value: i, enumerable: true });
  });
  tag(XMLHttpRequest, 'XMLHttpRequest');

  defineGlobal('XMLHttpRequestEventTarget', XMLHttpRequestEventTarget);
  defineGlobal('XMLHttpRequestUpload', XMLHttpRequestUpload);
  defineGlobal('XMLHttpRequest', XMLHttpRequest);
})
