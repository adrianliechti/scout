(function (N) {
  'use strict';
  // EventSource (HTML Standard, server-sent events) on N.requestStream.
  const G = globalThis;
  const define = (obj, name, value) =>
    Object.defineProperty(obj, name, { value, writable: true, configurable: true, enumerable: false });
  const defineGlobal = (name, value) => define(G, name, value);
  const tag = (cls, name) =>
    Object.defineProperty(cls.prototype, Symbol.toStringTag, { value: name, configurable: true });
  const setTimeout_ = G.setTimeout, clearTimeout_ = G.clearTimeout;
  const dispatch = (target, ev) => (N.dispatchTrusted ? N.dispatchTrusted(target, ev) : target.dispatchEvent(ev));
  const constants = (cls, names) => names.forEach((n, i) => {
    Object.defineProperty(cls, n, { value: i, enumerable: true });
    Object.defineProperty(cls.prototype, n, { value: i, enumerable: true });
  });

  // ---------------------------------------------------------------- EventSource
  if (N.requestStream) {
  const ES = new WeakMap();
  const es = (o) => ES.get(o) || (() => { throw new TypeError('Illegal invocation'); })();
  const CONNECTING = 0, OPEN = 1, CLOSED = 2;

  function connect(x, s) {
    s.reqId = null;
    s.decoder = new TextDecoder();
    s.buffer = '';
    s.data = '';
    s.eventType = '';
    s.pendingLastId = s.lastEventId;
    const scheme = s.url.slice(0, s.url.indexOf(':'));
    if (scheme !== 'http' && scheme !== 'https') {
      s.timer = setTimeout_(() => { s.timer = null; fail(x, s); }, 0);
      return;
    }
    const headers = [['Accept', 'text/event-stream'], ['Cache-Control', 'no-cache']];
    if (s.lastEventId !== '') headers.push(['Last-Event-ID', s.lastEventId]);
    const gen = ++s.gen;
    s.reqId = N.requestStream({
      method: 'GET', url: s.url, headers, type: 'EventSource', cache: 'no-store',
      credentials: s.withCredentials ? 'include' : 'same-origin',
    }, (head) => {
      if (s.gen !== gen || s.state === CLOSED) return;
      const ct = (head.headers.find((h) => h[0] === 'content-type') || [null, ''])[1];
      const mime = N.parseMime ? N.parseMime(ct.split(',')[0]) : null;
      if (head.status !== 200 || !mime || mime.essence !== 'text/event-stream') { fail(x, s); return; }
      s.origin = new URL(head.url).origin;
      s.state = OPEN;
      dispatch(x, new Event('open'));
    }, (chunk) => {
      if (s.gen !== gen || s.state !== OPEN) return;
      feed(x, s, s.decoder.decode(new Uint8Array(chunk), { stream: true }), gen);
    }, (err) => {
      if (s.gen !== gen) return;
      s.reqId = null;
      if (s.state === CLOSED) return;
      if (s.state === OPEN) feed(x, s, s.decoder.decode() + (s.buffer.endsWith('\r') ? '\n' : ''), gen);
      if (s.state !== CLOSED && s.gen === gen) reestablish(x, s);
    });
  }
  function fail(x, s) {
    if (s.state === CLOSED) return;
    stop(s);
    s.state = CLOSED;
    dispatch(x, new Event('error'));
  }
  function stop(s) {
    s.gen++;
    if (s.reqId !== null) { N.requestAbort(s.reqId); s.reqId = null; }
    if (s.timer !== null) { clearTimeout_(s.timer); s.timer = null; }
  }
  function reestablish(x, s) {
    stop(s);
    s.state = CONNECTING;
    dispatch(x, new Event('error'));
    if (s.state !== CONNECTING) return;
    s.timer = setTimeout_(() => {
      s.timer = null;
      if (s.state === CONNECTING) connect(x, s);
    }, s.retry);
  }
  // https://html.spec.whatwg.org/multipage/server-sent-events.html#event-stream-interpretation
  function feed(x, s, text, gen) {
    s.buffer += text;
    for (;;) {
      if (s.gen !== gen || s.state !== OPEN) return;
      const m = /\r\n|\r|\n/.exec(s.buffer);
      if (!m) return;
      // a lone CR at the end may be the first half of CRLF
      if (m[0] === '\r' && m.index === s.buffer.length - 1) return;
      const line = s.buffer.slice(0, m.index);
      s.buffer = s.buffer.slice(m.index + m[0].length);
      processLine(x, s, line);
    }
  }
  function processLine(x, s, line) {
    if (line === '') { dispatchMessage(x, s); return; }
    if (line[0] === ':') return;
    const i = line.indexOf(':');
    let field = line, value = '';
    if (i >= 0) {
      field = line.slice(0, i);
      value = line.slice(i + 1);
      if (value[0] === ' ') value = value.slice(1);
    }
    switch (field) {
      case 'event': s.eventType = value; break;
      case 'data': s.data += value + '\n'; break;
      case 'id': if (!value.includes('\0')) s.pendingLastId = value; break;
      case 'retry': if (/^[0-9]+$/.test(value)) s.retry = Number(value); break;
    }
  }
  function dispatchMessage(x, s) {
    s.lastEventId = s.pendingLastId;
    if (s.data === '') { s.eventType = ''; return; }
    const data = s.data.endsWith('\n') ? s.data.slice(0, -1) : s.data;
    const type = s.eventType || 'message';
    s.data = '';
    s.eventType = '';
    dispatch(x, new MessageEvent(type, { data, origin: s.origin, lastEventId: s.lastEventId }));
  }

  class EventSource extends EventTarget {
    constructor(url, init = undefined) {
      if (arguments.length < 1) throw new TypeError("Failed to construct 'EventSource': 1 argument required, but only 0 present.");
      super();
      let parsed;
      try { parsed = new URL(String(url), N.documentURL()); } catch (e) {
        throw new DOMException(`Failed to construct 'EventSource': Cannot open an EventSource to '${url}'. The URL is invalid.`, 'SyntaxError');
      }
      const s = {
        url: parsed.href, withCredentials: !!(init && init.withCredentials), state: CONNECTING,
        lastEventId: '', pendingLastId: '', retry: 3000, origin: parsed.origin, gen: 0, reqId: null, timer: null,
        decoder: null, buffer: '', data: '', eventType: '',
      };
      ES.set(this, s);
      connect(this, s);
    }
    get url() { return es(this).url; }
    get withCredentials() { return es(this).withCredentials; }
    get readyState() { return es(this).state; }
    close() {
      const s = es(this);
      stop(s);
      s.state = CLOSED;
    }
  }
  constants(EventSource, ['CONNECTING', 'OPEN', 'CLOSED']);
  for (const t of ['open', 'message', 'error']) N.defineEventHandler(EventSource.prototype, t);
  tag(EventSource, 'EventSource');
  defineGlobal('EventSource', EventSource);
  }

  // ---------------------------------------------------------------- WebSocket
  // https://websockets.spec.whatwg.org/ on N.wsConnect (websocket.go).
  if (!N.wsConnect) return;
  const WS = new WeakMap();
  const wst = (o) => WS.get(o) || (() => { throw new TypeError('Illegal invocation'); })();
  const tokenRe = /^[!#$%&'*+\-.^_`|~0-9A-Za-z]+$/;
  const utf8Len = (str) => new TextEncoder().encode(str).length;
  const wsSyntax = (msg) => new DOMException(`Failed to construct 'WebSocket': ${msg}`, 'SyntaxError');

  function wsEvent(x, s, type, a, b, c) {
    switch (type) {
      case 'open':
        if (s.state !== 0) return;
        s.state = 1;
        s.protocol = a || '';
        s.extensions = b || '';
        dispatch(x, new Event('open'));
        return;
      case 'text':
      case 'binary': {
        if (s.state !== 1) return;
        let data = a;
        if (type === 'binary') data = s.binaryType === 'arraybuffer' ? a : new Blob([a]);
        dispatch(x, new MessageEvent('message', { data, origin: s.origin }));
        return;
      }
      case 'sent':
        s.buffered = Math.max(0, s.buffered - a);
        return;
      case 'close':
        s.id = null;
        s.state = 3;
        dispatch(x, new CloseEvent('close', { wasClean: !!c, code: a, reason: b }));
        return;
      case 'fail':
        s.id = null;
        wsFail(x, s);
        return;
    }
  }
  // fail the WebSocket connection: error, then an abnormal close
  function wsFail(x, s) {
    if (s.state === 3) return;
    s.state = 3;
    dispatch(x, new Event('error'));
    dispatch(x, new CloseEvent('close', { wasClean: false, code: 1006, reason: '' }));
  }

  class WebSocket extends EventTarget {
    constructor(url, protocols = undefined) {
      if (arguments.length < 1) throw new TypeError("Failed to construct 'WebSocket': 1 argument required, but only 0 present.");
      super();
      let parsed;
      try { parsed = new URL(String(url), N.documentURL()); } catch (e) {
        throw wsSyntax(`The URL '${url}' is invalid.`);
      }
      if (parsed.protocol === 'http:') parsed.protocol = 'ws:';
      else if (parsed.protocol === 'https:') parsed.protocol = 'wss:';
      if (parsed.protocol !== 'ws:' && parsed.protocol !== 'wss:') {
        throw wsSyntax(`The URL's scheme must be either 'http', 'https', 'ws', or 'wss'. '${parsed.protocol.slice(0, -1)}' is not allowed.`);
      }
      if (parsed.hash !== '' || parsed.href.endsWith('#')) {
        throw wsSyntax(`The URL contains a fragment identifier ('${parsed.hash}'). Fragment identifiers are not allowed in WebSocket URLs.`);
      }
      let list = [];
      if (protocols !== undefined) {
        if (typeof protocols === 'object' && protocols !== null && typeof protocols[Symbol.iterator] === 'function') {
          list = Array.from(protocols, (p) => String(p));
        } else list = [String(protocols)];
      }
      const seen = new Set();
      for (const p of list) {
        if (!tokenRe.test(p)) throw wsSyntax(`The subprotocol '${p}' is invalid.`);
        if (seen.has(p)) throw wsSyntax(`The subprotocol '${p}' is duplicated.`);
        seen.add(p);
      }
      const s = {
        url: parsed.href, origin: parsed.origin.replace(/^http/, 'ws'), state: 0, protocol: '', extensions: '',
        binaryType: 'blob', buffered: 0, id: null,
      };
      if (parsed.origin === 'null') s.origin = parsed.protocol + '//' + parsed.host;
      WS.set(this, s);
      const x = this;
      s.id = N.wsConnect(s.url, list, (type, a, b, c) => wsEvent(x, s, type, a, b, c));
    }
    get url() { return wst(this).url; }
    get readyState() { return wst(this).state; }
    get bufferedAmount() { return wst(this).buffered; }
    get extensions() { return wst(this).extensions; }
    get protocol() { return wst(this).protocol; }
    get binaryType() { return wst(this).binaryType; }
    set binaryType(v) {
      v = String(v);
      if (v === 'blob' || v === 'arraybuffer') wst(this).binaryType = v;
    }
    send(data) {
      const s = wst(this);
      if (arguments.length < 1) throw new TypeError("Failed to execute 'send' on 'WebSocket': 1 argument required, but only 0 present.");
      if (s.state === 0) throw new DOMException("Failed to execute 'send' on 'WebSocket': Still in CONNECTING state.", 'InvalidStateError');
      let text = true, payload, size;
      if (data instanceof ArrayBuffer) { text = false; payload = new Uint8Array(data.slice(0)); }
      else if (ArrayBuffer.isView(data)) { text = false; payload = new Uint8Array(data.buffer, data.byteOffset, data.byteLength).slice(); }
      else if (data instanceof Blob) { text = false; payload = (N.blobBytes(data) || new Uint8Array(0)).slice(); }
      else payload = String(data).replace(/[\uD800-\uDBFF](?![\uDC00-\uDFFF])|(^|[^\uD800-\uDBFF])[\uDC00-\uDFFF]/g, (m) => m.replace(/[\uD800-\uDFFF]/, '�'));
      size = text ? utf8Len(payload) : payload.byteLength;
      s.buffered += size;
      if (s.state !== 1 || s.id === null) return;
      N.wsSend(s.id, text, text ? payload : payload.buffer);
    }
    close(code = undefined, reason = undefined) {
      const s = wst(this);
      if (code !== undefined) {
        code = Number(code) & 0xffff;
        if (code !== 1000 && (code < 3000 || code > 4999)) {
          throw new DOMException(`Failed to execute 'close' on 'WebSocket': The close code must be either 1000, or between 3000 and 4999. ${code} is neither.`, 'InvalidAccessError');
        }
      }
      if (reason !== undefined) {
        reason = String(reason);
        if (utf8Len(reason) > 123) throw new DOMException("Failed to execute 'close' on 'WebSocket': The close reason must not be greater than 123 UTF-8 bytes.", 'SyntaxError');
      }
      if (s.state === 2 || s.state === 3) return;
      if (s.state === 0) {
        // fail the connection: error and an abnormal close, asynchronously
        s.state = 2;
        if (s.id !== null) { N.wsAbort(s.id); s.id = null; }
        G.setTimeout(() => wsFail(this, s), 0);
        return;
      }
      s.state = 2;
      if (s.id !== null) N.wsClose(s.id, code === undefined ? null : code, reason === undefined ? '' : reason);
    }
  }
  constants(WebSocket, ['CONNECTING', 'OPEN', 'CLOSING', 'CLOSED']);
  for (const t of ['open', 'message', 'error', 'close']) N.defineEventHandler(WebSocket.prototype, t);
  tag(WebSocket, 'WebSocket');
  defineGlobal('WebSocket', WebSocket);
})
