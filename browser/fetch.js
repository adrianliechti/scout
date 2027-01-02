(function (N) {
  'use strict';
  // Fetch Standard: Headers, Request, Response, the Body mixin and fetch(),
  // plus FormData (XHR Standard) and the XHR body encoding.
  const G = globalThis;
  const define = (obj, name, value) =>
    Object.defineProperty(obj, name, { value, writable: true, configurable: true, enumerable: false });
  const defineGlobal = (name, value) => define(G, name, value);
  const tag = (cls, name) =>
    Object.defineProperty(cls.prototype, Symbol.toStringTag, { value: name, configurable: true });
  const illegal = () => { throw new TypeError('Illegal invocation'); };
  const blobBytes = (b) => (N.blobBytes ? N.blobBytes(b) : b.__bytes());
  const isDisturbed = (s) => (N.streamIsDisturbed ? N.streamIsDisturbed(s) : false);
  const usv = N.usv;
  const utf8 = (s) => new TextEncoder().encode(s);
  const latin1 = (bytes) => {
    let s = '';
    for (let i = 0; i < bytes.length; i += 8192) s += String.fromCharCode.apply(null, bytes.subarray(i, i + 8192));
    return s;
  };
  const fromLatin1 = (s) => { const b = new Uint8Array(s.length); for (let i = 0; i < s.length; i++) b[i] = s.charCodeAt(i) & 0xff; return b; };
  const isObject = (v) => v !== null && (typeof v === 'object' || typeof v === 'function');

  // ---------------------------------------------------------------- FormData
  const fdLists = new WeakMap();
  const fdList = (o) => fdLists.get(o) || illegal();
  const constructing = new WeakSet();
  // https://xhr.spec.whatwg.org/#create-an-entry
  const makeEntry = (name, value, filename) => {
    name = usv(name);
    if (value instanceof Blob) {
      if (!(value instanceof File)) value = new File([value], 'blob', { type: value.type });
      if (filename !== undefined) value = new File([value], usv(filename), { type: value.type, lastModified: value.lastModified });
      return [name, value];
    }
    return [name, usv(value)];
  };
  class FormDataEvent extends Event {
    #fd;
    constructor(type, init) {
      if (arguments.length < 2 || !isObject(init) || !(init.formData instanceof FormData)) {
        throw new TypeError("Failed to construct 'FormDataEvent': required member formData is undefined.");
      }
      super(type, init);
      this.#fd = init.formData;
    }
    get formData() { return this.#fd; }
  }
  tag(FormDataEvent, 'FormDataEvent');
  defineGlobal('FormDataEvent', FormDataEvent);

  class FormData {
    constructor(form, submitter) {
      const list = [];
      fdLists.set(this, list);
      if (form === undefined) return;
      if ((!N.isNode(form) || !(form instanceof HTMLFormElement)) && N.foreignBrand(form) !== 'HTMLFormElement') throw new TypeError("Failed to construct 'FormData': parameter 1 is not of type 'HTMLFormElement'.");
      if (submitter !== undefined && submitter !== null) {
        const isSubmit = submitter instanceof HTMLElement && (submitter.localName === 'button' ? submitter.type === 'submit' : submitter.localName === 'input' && (submitter.type === 'submit' || submitter.type === 'image'));
        if (!isSubmit) throw new TypeError("Failed to construct 'FormData': The specified element is not a submit button.");
        if (submitter.form !== form) throw new DOMException("Failed to construct 'FormData': The specified element is not owned by this form element.", 'NotFoundError');
      }
      if (constructing.has(form)) throw new DOMException("Failed to construct 'FormData': The form is already constructing an entry list.", 'InvalidStateError');
      for (const e of constructEntryList(form, submitter === null ? undefined : submitter)) list.push(e);
    }
    append(name, value, filename) {
      if (arguments.length < 2) throw new TypeError("Failed to execute 'append' on 'FormData': 2 arguments required, but only " + arguments.length + ' present.');
      if (arguments.length > 2 && !(value instanceof Blob)) throw new TypeError("Failed to execute 'append' on 'FormData': parameter 2 is not of type 'Blob'.");
      fdList(this).push(makeEntry(name, value, arguments.length > 2 ? filename : undefined));
    }
    delete(name) {
      name = usv(name);
      const l = fdList(this);
      for (let i = l.length - 1; i >= 0; i--) if (l[i][0] === name) l.splice(i, 1);
    }
    get(name) { name = usv(name); const e = fdList(this).find((p) => p[0] === name); return e ? e[1] : null; }
    getAll(name) { name = usv(name); return fdList(this).filter((p) => p[0] === name).map((p) => p[1]); }
    has(name) { name = usv(name); return fdList(this).some((p) => p[0] === name); }
    set(name, value, filename) {
      if (arguments.length < 2) throw new TypeError("Failed to execute 'set' on 'FormData': 2 arguments required, but only " + arguments.length + ' present.');
      if (arguments.length > 2 && !(value instanceof Blob)) throw new TypeError("Failed to execute 'set' on 'FormData': parameter 2 is not of type 'Blob'.");
      const entry = makeEntry(name, value, arguments.length > 2 ? filename : undefined);
      const l = fdList(this);
      const i = l.findIndex((p) => p[0] === entry[0]);
      if (i < 0) { l.push(entry); return; }
      l[i] = entry;
      for (let j = l.length - 1; j > i; j--) if (l[j][0] === entry[0]) l.splice(j, 1);
    }
    forEach(cb, thisArg) {
      if (typeof cb !== 'function') throw new TypeError("Failed to execute 'forEach' on 'FormData': The callback provided as parameter 1 is not a function.");
      const l = fdList(this);
      for (let i = 0; i < l.length; i++) cb.call(thisArg, l[i][1], l[i][0], this);
    }
    keys() { return listIterator(fdList(this), 'key', 'FormData Iterator'); }
    values() { return listIterator(fdList(this), 'value', 'FormData Iterator'); }
    entries() { return listIterator(fdList(this), 'entry', 'FormData Iterator'); }
    [Symbol.iterator]() { return this.entries(); }
  }
  tag(FormData, 'FormData');
  defineGlobal('FormData', FormData);
  N.formDataEntries = (fd) => fdList(fd);

  // The HTML "constructing the entry list": the form's entries, then its
  // formdata event, whose listeners change them through a FormData over
  // the list; a copy is returned. null when the form is already
  // constructing one. charset is what a _charset_ input submits.
  function constructEntryList(form, submitter, charset) {
    if (constructing.has(form)) return null;
    const fd = new FormData();
    const list = fdList(fd);
    for (const [k, v, isFile] of N.formData(form, submitter, charset)) {
      list.push(isFile ? [k, new File([], '', { type: 'application/octet-stream' })] : [k, v]);
    }
    constructing.add(form);
    try {
      N.dispatchTrusted(form, new FormDataEvent('formdata', { bubbles: true, cancelable: false, formData: fd }));
    } finally {
      constructing.delete(form);
    }
    return list.map((e) => [e[0], e[1]]);
  }
  // A submitted form's entries (forms.go): a file as [name, file, its name,
  // type, bytes, relative path].
  N.formSubmissionEntries = (form, submitter, charset) => {
    const list = constructEntryList(form, submitter, charset);
    if (!list) return null;
    return list.map(([k, v]) => typeof v === 'string' ? [k, v] : [k, v, v.name, v.type, blobBytes(v) || new Uint8Array(0), v.webkitRelativePath]);
  };

  // A live iterator over a [name, value] list (index-based, like WebIDL pair
  // iterators: entries added or removed during iteration are seen).
  const iterProtos = {}, iterStates = new WeakMap();
  function listIterator(listOrFn, kind, name) {
    let proto = iterProtos[name];
    if (!proto) {
      proto = Object.create(Object.getPrototypeOf(Object.getPrototypeOf([][Symbol.iterator]())));
      Object.defineProperty(proto, 'next', { enumerable: true, configurable: true, writable: true, value: function next() {
        const st = iterStates.get(this);
        if (!st) throw new TypeError('Illegal invocation');
        const list = typeof st.list === 'function' ? st.list() : st.list;
        if (st.i >= list.length) return { value: undefined, done: true };
        const e = list[st.i++];
        return { value: st.kind === 'key' ? e[0] : st.kind === 'value' ? e[1] : [e[0], e[1]], done: false };
      } });
      Object.defineProperty(proto, Symbol.toStringTag, { value: name, configurable: true });
      iterProtos[name] = proto;
    }
    const it = Object.create(proto);
    iterStates.set(it, { list: listOrFn, kind, i: 0 });
    return it;
  }

  // multipart/form-data encoding (HTML "multipart/form-data encoding algorithm").
  const escapeName = (s) => s.replace(/\r\n|\r|\n/g, '\r\n').replace(/\n/g, '%0A').replace(/\r/g, '%0D').replace(/"/g, '%22');
  const escapeFileName = (s) => s.replace(/\n/g, '%0A').replace(/\r/g, '%0D').replace(/"/g, '%22');
  function encodeMultipart(fd) {
    const boundary = '----WebKitFormBoundary' + Array.from({ length: 16 }, () => 'ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789'[Math.floor(Math.random() * 62)]).join('');
    const chunks = [];
    for (const [name, value] of fdList(fd)) {
      if (typeof value === 'string') {
        chunks.push(utf8(`--${boundary}\r\nContent-Disposition: form-data; name="${escapeName(name).replace(/\r\n/g, '%0D%0A')}"\r\n\r\n${value.replace(/\r\n|\r|\n/g, '\r\n')}\r\n`));
      } else {
        chunks.push(utf8(`--${boundary}\r\nContent-Disposition: form-data; name="${escapeName(name).replace(/\r\n/g, '%0D%0A')}"; filename="${escapeFileName(value.webkitRelativePath || value.name)}"\r\nContent-Type: ${value.type || 'application/octet-stream'}\r\n\r\n`));
        chunks.push(blobBytes(value));
        chunks.push(utf8('\r\n'));
      }
    }
    chunks.push(utf8(`--${boundary}--\r\n`));
    return { bytes: concat(chunks), type: 'multipart/form-data; boundary=' + boundary };
  }
  N.encodeMultipart = encodeMultipart;
  function concat(chunks) {
    let n = 0;
    for (const c of chunks) n += c.byteLength;
    const out = new Uint8Array(n);
    let o = 0;
    for (const c of chunks) { out.set(c, o); o += c.byteLength; }
    return out;
  }

  // ---------------------------------------------------------------- MIME types
  // https://mimesniff.spec.whatwg.org/#parsing-a-mime-type: { essence, params }
  // (a Map), or null on failure.
  const TOKEN = /^[!#$%&'*+\-.^_`|~0-9A-Za-z]+$/;
  const QUOTED_TOKEN = /^[\t\x20-\x7e\x80-\xff]*$/;
  const HTTP_WS = '\t\n\r ';
  // Collects an HTTP quoted string at s[pos] (a '"'): [value, new pos].
  function quotedString(s, pos, extract) {
    const start = pos;
    let value = '';
    pos++;
    for (;;) {
      while (pos < s.length && s[pos] !== '"' && s[pos] !== '\\') value += s[pos++];
      if (pos >= s.length) break;
      const c = s[pos++];
      if (c === '\\') {
        if (pos >= s.length) { value += '\\'; break; }
        value += s[pos++];
      } else break;
    }
    return [extract ? value : s.slice(start, pos), pos];
  }
  function parseMime(input) {
    if (input === null || input === undefined) return null;
    let s = String(input);
    let a = 0, b = s.length;
    while (a < b && HTTP_WS.includes(s[a])) a++;
    while (b > a && HTTP_WS.includes(s[b - 1])) b--;
    s = s.slice(a, b);
    let pos = s.indexOf('/');
    if (pos < 0) return null;
    const type = s.slice(0, pos);
    if (!TOKEN.test(type)) return null;
    pos++;
    let end = s.indexOf(';', pos);
    if (end < 0) end = s.length;
    let subtype = s.slice(pos, end);
    let t = subtype.length;
    while (t > 0 && HTTP_WS.includes(subtype[t - 1])) t--;
    subtype = subtype.slice(0, t);
    if (!TOKEN.test(subtype)) return null;
    pos = end;
    const essence = (type + '/' + subtype).toLowerCase();
    const params = new Map();
    while (pos < s.length) {
      pos++; // the ';'
      while (pos < s.length && HTTP_WS.includes(s[pos])) pos++;
      let n = pos;
      while (n < s.length && s[n] !== ';' && s[n] !== '=') n++;
      const name = s.slice(pos, n).toLowerCase();
      pos = n;
      if (pos < s.length) {
        if (s[pos] === ';') continue;
        pos++; // the '='
      }
      if (pos >= s.length) break;
      let value;
      if (s[pos] === '"') {
        [value, pos] = quotedString(s, pos, true);
        while (pos < s.length && s[pos] !== ';') pos++;
      } else {
        let e = s.indexOf(';', pos);
        if (e < 0) e = s.length;
        value = s.slice(pos, e);
        pos = e;
        let v = value.length;
        while (v > 0 && HTTP_WS.includes(value[v - 1])) v--;
        value = value.slice(0, v);
        if (value === '') continue;
      }
      if (name !== '' && TOKEN.test(name) && QUOTED_TOKEN.test(value) && !params.has(name)) params.set(name, value);
    }
    return { essence, params };
  }
  function serializeMime(m) {
    let out = m.essence;
    for (const [k, v] of m.params) {
      out += ';' + k + '=' + (v !== '' && TOKEN.test(v) ? v : '"' + v.replace(/(["\\])/g, '\\$1') + '"');
    }
    return out;
  }
  // https://fetch.spec.whatwg.org/#header-value-get-decode-and-split
  function splitHeaderValue(input) {
    const values = [];
    let pos = 0, tmp = '';
    for (;;) {
      while (pos < input.length && input[pos] !== '"' && input[pos] !== ',') tmp += input[pos++];
      if (pos < input.length && input[pos] === '"') {
        let q;
        [q, pos] = quotedString(input, pos, false);
        tmp += q;
        if (pos < input.length) continue;
      }
      values.push(tmp.replace(/^[\t ]+|[\t ]+$/g, ''));
      tmp = '';
      if (pos >= input.length) return values;
      pos++; // the ','
    }
  }
  // https://fetch.spec.whatwg.org/#concept-header-extract-mime-type, from the
  // combined Content-Type value (null when absent).
  function extractMime(value) {
    if (value === null || value === undefined) return null;
    let mime = null, charset = null, essence = null;
    for (const v of splitHeaderValue(String(value))) {
      const m = parseMime(v);
      if (!m || m.essence === '*/*') continue;
      mime = m;
      if (m.essence !== essence) {
        charset = m.params.has('charset') ? m.params.get('charset') : null;
        essence = m.essence;
      } else if (!m.params.has('charset') && charset !== null) {
        m.params.set('charset', charset);
      }
    }
    return mime;
  }

  function parseMultipart(bytes, boundary) {
    const s = latin1(bytes);
    const delim = '--' + boundary;
    const fd = new FormData();
    const list = fdList(fd);
    let pos = s.indexOf(delim);
    if (pos < 0) throw new TypeError('Failed to parse body as FormData.');
    pos += delim.length;
    for (;;) {
      if (s.startsWith('--', pos)) break;
      if (!s.startsWith('\r\n', pos)) throw new TypeError('Failed to parse body as FormData.');
      pos += 2;
      const headEnd = s.indexOf('\r\n\r\n', pos);
      if (headEnd < 0) throw new TypeError('Failed to parse body as FormData.');
      const head = s.slice(pos, headEnd);
      const next = s.indexOf('\r\n' + delim, headEnd + 4);
      if (next < 0) throw new TypeError('Failed to parse body as FormData.');
      const content = s.slice(headEnd + 4, next);
      pos = next + 2 + delim.length;
      let name = null, filename = null, ctype = '';
      for (const line of head.split('\r\n')) {
        const i = line.indexOf(':');
        if (i < 0) continue;
        const hn = line.slice(0, i).trim().toLowerCase();
        const hv = line.slice(i + 1).trim();
        if (hn === 'content-disposition') {
          const re = /;\s*([^\s=;]+)\s*=\s*("(?:[^"\\]|\\.)*"|[^;]*)/g;
          if (!/^form-data\b/i.test(hv)) throw new TypeError('Failed to parse body as FormData.');
          let m;
          while ((m = re.exec(hv))) {
            const key = m[1].toLowerCase();
            let val = m[2].trim();
            if (val.startsWith('"')) val = val.slice(1, -1).replace(/%22/g, '"').replace(/%0D/g, '\r').replace(/%0A/g, '\n');
            if (key === 'name') name = val;
            else if (key === 'filename') filename = val;
          }
        } else if (hn === 'content-type') ctype = hv;
      }
      if (name === null) throw new TypeError('Failed to parse body as FormData.');
      const dec = (x) => new TextDecoder().decode(fromLatin1(x));
      if (filename !== null) list.push([dec(name), new File([fromLatin1(content)], dec(filename), { type: ctype || 'text/plain' })]);
      else list.push([dec(name), dec(content)]);
    }
    return fd;
  }

  // ---------------------------------------------------------------- Headers
  const HS = new WeakMap(); // Headers -> { list: [[lowerName, value]], guard }
  const hs = (o) => HS.get(o) || illegal();
  const tokenRe = /^[!#$%&'*+\-.^_`|~0-9A-Za-z]+$/;
  const byteString = (v, what) => {
    if (typeof v === 'symbol') throw new TypeError('Cannot convert a Symbol value to a string');
    v = String(v);
    if (/[^\u0000-\u00ff]/.test(v)) throw new TypeError(`Failed to execute '${what}' on 'Headers': Value is not a valid ByteString.`);
    return v;
  };
  const checkName = (n, what) => {
    n = byteString(n, what);
    if (!tokenRe.test(n)) throw new TypeError(`Failed to execute '${what}' on 'Headers': Invalid name`);
    return n.toLowerCase();
  };
  const checkValue = (v, what) => {
    v = byteString(v, what).replace(/^[\t\n\r ]+|[\t\n\r ]+$/g, '');
    if (/[\0\r\n]/.test(v)) throw new TypeError(`Failed to execute '${what}' on 'Headers': Invalid value`);
    return v;
  };
  const forbiddenRequest = new Set(['accept-charset', 'accept-encoding', 'access-control-request-headers', 'access-control-request-method', 'connection', 'content-length', 'cookie', 'cookie2', 'date', 'dnt', 'expect', 'host', 'keep-alive', 'origin', 'referer', 'set-cookie', 'te', 'trailer', 'transfer-encoding', 'upgrade', 'via']);
  const isForbiddenRequestHeader = (name, value) => {
    if (forbiddenRequest.has(name) || name.startsWith('proxy-') || name.startsWith('sec-')) return true;
    if (name === 'x-http-method' || name === 'x-http-method-override' || name === 'x-method-override') {
      return value.split(',').some((m) => ['CONNECT', 'TRACE', 'TRACK'].includes(m.trim().toUpperCase()));
    }
    return false;
  };
  const unsafeHeaderByte = /[\x00-\x08\x0a-\x1f"():<>?@[\\\]{}\x7f]/;
  // Range is privileged. Scripts cannot add it with the no-cors guard.
  const noCorsSafelisted = (name, value) => {
    if (value.length > 128) return false;
    switch (name) {
      case 'accept': return !unsafeHeaderByte.test(value);
      case 'accept-language': case 'content-language': return /^[0-9A-Za-z *,\-.;=]*$/.test(value);
      case 'content-type': {
        if (unsafeHeaderByte.test(value)) return false;
        const m = parseMime(value);
        return !!m && ['application/x-www-form-urlencoded', 'multipart/form-data', 'text/plain'].includes(m.essence);
      }
      default: return false;
    }
  };
  const noCorsNames = new Set(['accept', 'accept-language', 'content-language', 'content-type']);
  const combined = (list, name) => {
    const vs = list.filter((e) => e[0] === name).map((e) => e[1]);
    return vs.length ? vs.join(', ') : null;
  };
  function headersAppend(h, name, value, what = 'append') {
    const st = hs(h);
    name = checkName(name, what);
    value = checkValue(value, what);
    if (st.guard === 'immutable') throw new TypeError(`Failed to execute '${what}' on 'Headers': Headers are immutable`);
    if (st.guard === 'request' && isForbiddenRequestHeader(name, value)) return;
    if (st.guard === 'request-no-cors') {
      const cur = combined(st.list, name);
      if (!noCorsSafelisted(name, cur === null ? value : cur + ', ' + value)) return;
    }
    if (st.guard === 'response' && (name === 'set-cookie' || name === 'set-cookie2')) return;
    st.list.push([name, value]);
  }
  // Sort-and-combine: lowercased names in order, set-cookie kept separate.
  function sortAndCombine(list) {
    const names = [...new Set(list.map((e) => e[0]))].sort((a, b) => (a < b ? -1 : a > b ? 1 : 0));
    const out = [];
    for (const n of names) {
      if (n === 'set-cookie') { for (const e of list) if (e[0] === n) out.push([n, e[1]]); }
      else out.push([n, combined(list, n)]);
    }
    return out;
  }
  function fillHeaders(h, init) {
    if (init === undefined) return;
    if (!isObject(init)) throw new TypeError("Failed to construct 'Headers': The provided value is not of type '(record<ByteString, ByteString> or sequence<sequence<ByteString>>)'.");
    const iterFn = init[Symbol.iterator];
    if (iterFn !== undefined && iterFn !== null) {
      if (typeof iterFn !== 'function') throw new TypeError("Failed to construct 'Headers': The object must have a callable @@iterator property.");
      const pairs = [];
      for (const pair of { [Symbol.iterator]: () => iterFn.call(init) }) {
        if (!isObject(pair)) throw new TypeError("Failed to construct 'Headers': The provided value cannot be converted to a sequence.");
        const a = Array.from(pair);
        if (a.length !== 2) throw new TypeError("Failed to construct 'Headers': Invalid value");
        pairs.push(a);
      }
      for (const [k, v] of pairs) headersAppend(h, k, v);
      return;
    }
    for (const k of Reflect.ownKeys(init)) {
      const d = Object.getOwnPropertyDescriptor(init, k);
      if (!d || !d.enumerable) continue;
      headersAppend(h, byteString(k, 'Headers'), init[k]);
    }
  }
  class Headers {
    constructor(init = undefined) {
      HS.set(this, { list: [], guard: 'none' });
      fillHeaders(this, init);
    }
    append(name, value) {
      if (arguments.length < 2) throw new TypeError(`Failed to execute 'append' on 'Headers': 2 arguments required, but only ${arguments.length} present.`);
      headersAppend(this, name, value);
    }
    delete(name) {
      if (!arguments.length) throw new TypeError("Failed to execute 'delete' on 'Headers': 1 argument required.");
      const st = hs(this);
      name = checkName(name, 'delete');
      if (st.guard === 'immutable') throw new TypeError("Failed to execute 'delete' on 'Headers': Headers are immutable");
      if (st.guard === 'request' && isForbiddenRequestHeader(name, '')) return;
      if (st.guard === 'request-no-cors' && !noCorsNames.has(name) && name !== 'range') return;
      if (st.guard === 'response' && (name === 'set-cookie' || name === 'set-cookie2')) return;
      st.list = st.list.filter((e) => e[0] !== name);
    }
    get(name) {
      if (!arguments.length) throw new TypeError("Failed to execute 'get' on 'Headers': 1 argument required.");
      return combined(hs(this).list, checkName(name, 'get'));
    }
    getSetCookie() { return hs(this).list.filter((e) => e[0] === 'set-cookie').map((e) => e[1]); }
    has(name) {
      if (!arguments.length) throw new TypeError("Failed to execute 'has' on 'Headers': 1 argument required.");
      name = checkName(name, 'has');
      return hs(this).list.some((e) => e[0] === name);
    }
    set(name, value) {
      if (arguments.length < 2) throw new TypeError(`Failed to execute 'set' on 'Headers': 2 arguments required, but only ${arguments.length} present.`);
      const st = hs(this);
      name = checkName(name, 'set');
      value = checkValue(value, 'set');
      if (st.guard === 'immutable') throw new TypeError("Failed to execute 'set' on 'Headers': Headers are immutable");
      if (st.guard === 'request' && isForbiddenRequestHeader(name, value)) return;
      if (st.guard === 'request-no-cors' && !noCorsSafelisted(name, value)) return;
      if (st.guard === 'response' && (name === 'set-cookie' || name === 'set-cookie2')) return;
      const i = st.list.findIndex((e) => e[0] === name);
      if (i < 0) st.list.push([name, value]);
      else { st.list[i] = [name, value]; st.list = st.list.filter((e, j) => j <= i || e[0] !== name); }
    }
    forEach(cb, thisArg = undefined) {
      if (typeof cb !== 'function') throw new TypeError("Failed to execute 'forEach' on 'Headers': The callback provided as parameter 1 is not a function.");
      for (let i = 0; ; i++) {
        const pairs = sortAndCombine(hs(this).list);
        if (i >= pairs.length) break;
        cb.call(thisArg, pairs[i][1], pairs[i][0], this);
      }
    }
    keys() { const st = hs(this); return listIterator(() => sortAndCombine(st.list), 'key', 'Headers Iterator'); }
    values() { const st = hs(this); return listIterator(() => sortAndCombine(st.list), 'value', 'Headers Iterator'); }
    entries() { const st = hs(this); return listIterator(() => sortAndCombine(st.list), 'entry', 'Headers Iterator'); }
  }
  define(Headers.prototype, Symbol.iterator, Headers.prototype.entries);
  tag(Headers, 'Headers');
  defineGlobal('Headers', Headers);
  const newHeaders = (guard, list = []) => { const h = new Headers(); const st = hs(h); st.guard = guard; st.list = list.map((e) => [e[0], e[1]]); return h; };

  // ---------------------------------------------------------------- bodies
  // A body is { stream, bytes, used, fetch, feed } or null. Byte bodies
  // create their stream lazily; once created, the stream is the source of
  // truth. A body that is still arriving has a feed until all of it came.
  //
  // A source is a response's body on its way in: its parts go to the feeds,
  // one for each body (a response and its clones), which keep them until
  // something reads the body: a sink { data(bytes), end(error or null) }.
  const newSource = (cancel) => ({ feeds: new Set(), done: false, error: null, cancel });
  function newFeed(source, chunks = []) {
    const feed = { source, chunks, sink: null };
    source.feeds.add(feed);
    return feed;
  }
  function sourceData(source, bytes) {
    const shared = source.feeds.size > 1;
    for (const f of [...source.feeds]) {
      const b = shared ? bytes.slice() : bytes;
      if (f.sink) f.sink.data(b); else f.chunks.push(b);
    }
  }
  // error is { reason } or null. An abort ends a source that is done again:
  // what was not read yet is lost.
  function sourceEnd(source, error) {
    source.done = true;
    source.error = error;
    for (const f of [...source.feeds]) if (f.sink) f.sink.end(error);
  }
  function readFeed(feed, sink) {
    const { source, chunks } = feed;
    feed.sink = sink;
    feed.chunks = [];
    if (source.error === null) for (const c of chunks) sink.data(c);
    if (source.done) sink.end(source.error);
  }
  // Nobody wants the body any more: when that goes for all, the request ends.
  function dropFeed(feed) {
    const { source } = feed;
    source.feeds.delete(feed);
    if (!source.feeds.size && !source.done) source.cancel();
  }
  // A body that all came in is a byte body.
  function settleBody(b) {
    if (!b.feed || b.stream || b.used || !b.feed.source.done || b.feed.source.error) return;
    b.bytes = concat(b.feed.chunks);
    b.feed.source.feeds.delete(b.feed);
    b.feed = null;
  }
  function streamFromFeed(feed) {
    return N.bodyByteStream((c) => readFeed(feed, {
      data(x) { c.enqueue(x); },
      end(e) { if (e) c.error(e.reason); else c.close(); },
    }), null, () => dropFeed(feed));
  }
  const emptyBytes = () => new Uint8Array(0);
  // extract a body: returns { body, type }.
  function extractBody(object) {
    let bytes = null, type = null, stream = null;
    const SAB = G.SharedArrayBuffer;
    if (typeof SAB === 'function' && (object instanceof SAB || (ArrayBuffer.isView(object) && object.buffer instanceof SAB))) throw new TypeError('A shared buffer cannot be used as a body.');
    if (object instanceof Blob) { bytes = blobBytes(object).slice(); if (object.type) type = object.type; }
    else if (object instanceof ArrayBuffer) bytes = object.detached ? emptyBytes() : new Uint8Array(object.slice(0));
    else if (ArrayBuffer.isView(object)) bytes = object.buffer.detached ? emptyBytes() : new Uint8Array(object.buffer, object.byteOffset, object.byteLength).slice();
    else if (object instanceof FormData) { const m = encodeMultipart(object); bytes = m.bytes; type = m.type; }
    else if (object instanceof URLSearchParams) { bytes = utf8(object.toString()); type = 'application/x-www-form-urlencoded;charset=UTF-8'; }
    else if (typeof ReadableStream === 'function' && object instanceof ReadableStream) {
      if (object.locked || isDisturbed(object)) throw new TypeError('The provided ReadableStream is locked or disturbed.');
      stream = object;
    } else {
      // another realm's stream, bytes or params (a frame's Request given
      // its parent's), read through that realm
      const fb = isObject(object) && N.foreignBrand ? N.foreignBrand(object) : undefined;
      if (fb === 'FormData') {
        // Only the owning realm can read a FormData's private entry list.
        const part = N.foreignNative(object, 'encodeMultipart');
        return { body: { stream: null, bytes: new Uint8Array(N.foreignBytes(part.bytes)), used: false, fetch: null }, type: part.type };
      }
      const fbytes = fb !== undefined && fb !== 'ReadableStream' && fb !== 'URLSearchParams' ? N.foreignBytes(object) : null;
      if (fb === 'ReadableStream') {
        if (object.locked || N.foreignNative(object, 'streamIsDisturbed')) throw new TypeError('The provided ReadableStream is locked or disturbed.');
        stream = N.streamFromForeign(object);
      } else if (fbytes) {
        bytes = new Uint8Array(fbytes);
        if ((fb === 'Blob' || fb === 'File') && object.type) type = String(object.type);
      } else {
        bytes = utf8(usv(object));
        type = fb === 'URLSearchParams' ? 'application/x-www-form-urlencoded;charset=UTF-8' : 'text/plain;charset=UTF-8';
      }
    }
    return { body: { stream, bytes, used: false, fetch: null }, type };
  }
  N.parseMime = parseMime;
  N.serializeMime = serializeMime;
  N.extractMime = extractMime;
  N.isForbiddenRequestHeader = isForbiddenRequestHeader;
  N.extractBody = (o) => { const r = extractBody(o); return { bytes: r.body.bytes, type: r.type, stream: r.body.stream }; };

  function streamFromBytes(b) {
    const bytes = b.bytes;
    const fr = b.fetch;
    return N.bodyByteStream((c) => {
      if (fr && fr.aborted) c.error(fr.reason);
      else if (!bytes || !bytes.length) c.close();
    }, (c) => {
      if (fr && fr.aborted) { c.error(fr.reason); return; }
      c.enqueue(bytes.slice());
      c.close();
    });
  }
  function getStream(b) {
    settleBody(b);
    if (!b.stream && b.feed && !b.used) b.stream = streamFromFeed(b.feed);
    if (!b.stream) {
      b.stream = streamFromBytes(b);
      if (b.used) {
        // consumed before anyone asked for the stream: hand out a read one
        const r = b.stream.getReader();
        r.read().catch(() => {});
      }
      b.bytes = null;
    }
    return b.stream;
  }
  const unusable = (b) => b !== null && (b.stream ? b.stream.locked || isDisturbed(b.stream) : b.used);
  const bodyUsed = (b) => b !== null && (b.stream ? isDisturbed(b.stream) : b.used);
  async function readAllBytes(stream) {
    const reader = stream.getReader();
    const chunks = [];
    for (;;) {
      const { value, done } = await reader.read();
      if (done) break;
      if (!(value instanceof Uint8Array)) throw new TypeError('Failed to read body: a chunk is not a Uint8Array.');
      chunks.push(value);
    }
    return concat(chunks);
  }
  const bodyOwners = new WeakMap(); // Request/Response -> { body, headers }
  const owner = (o) => bodyOwners.get(o) || illegal();
  // Reads the whole body; the promise resolves with convert(bytes). The
  // bytes are handed over through callbacks, not promises, so a `then` on
  // Object.prototype can't feed or break the read.
  const readAllCb = (stream, ok, fail) => (N.streamReadAllBytesCb
    ? N.streamReadAllBytesCb(stream, ok, fail) : readAllBytes(stream).then(ok, fail));
  function consume(o, convert) {
    return new Promise((resolve, reject) => {
      const done = (bytes) => { try { resolve(convert(bytes)); } catch (e) { reject(e); } };
      let b;
      try {
        b = owner(o).body;
        if (b === null) return done(emptyBytes());
        if (unusable(b)) throw new TypeError('Failed to execute: body stream already read');
        if (b.fetch && b.fetch.aborted) throw b.fetch.reason;
        settleBody(b);
        if (!b.stream && b.feed) {
          b.used = true;
          const parts = [];
          readFeed(b.feed, {
            data(x) { parts.push(x); },
            end(e) { if (e) reject(e.reason); else done(parts.length === 1 ? parts[0] : concat(parts)); },
          });
          return;
        }
        if (!b.stream) {
          b.used = true;
          const x = b.bytes || emptyBytes();
          b.bytes = null;
          return done(x);
        }
      } catch (e) { return reject(e); }
      readAllCb(b.stream, done, reject);
    });
  }
  const consumeBytes = (o) => consume(o, (b) => b);
  function cloneBody(b) {
    if (b === null) return null;
    if (unusable(b)) throw new TypeError("Failed to execute 'clone': Response body is already used");
    settleBody(b);
    if (!b.stream && b.feed) {
      const feed = newFeed(b.feed.source, b.feed.chunks.map((c) => c.slice()));
      return { stream: null, bytes: null, used: false, fetch: b.fetch, feed };
    }
    if (!b.stream) return { stream: null, bytes: b.bytes, used: false, fetch: b.fetch };
    const [s1, s2] = N.streamTee(b.stream);
    b.stream = s1;
    return { stream: s2, bytes: null, used: false, fetch: b.fetch };
  }
  const mimeOf = (st) => {
    const m = extractMime(combined(hs(st.headers).list, 'content-type'));
    return m ? serializeMime(m) : '';
  };
  function installBody(proto, iface) {
    Object.defineProperty(proto, 'body', {
      get() { const b = owner(this).body; return b === null ? null : getStream(b); },
      configurable: true, enumerable: true,
    });
    Object.defineProperty(proto, 'bodyUsed', { get() { return bodyUsed(owner(this).body); }, configurable: true, enumerable: true });
    const methods = {
      arrayBuffer() { return consume(this, (b) => b.slice().buffer); },
      blob() { return consume(this, (b) => N.makeBlob(b.slice(), mimeOf(owner(this)))); },
      bytes() { return consume(this, (b) => b.slice()); },
      formData() {
        return consume(this, (b) => {
          const m = extractMime(combined(hs(owner(this).headers).list, 'content-type'));
          if (m && m.essence === 'multipart/form-data') {
            const boundary = m.params.get('boundary');
            if (!boundary) throw new TypeError('Failed to parse body as FormData: missing boundary.');
            return parseMultipart(b, boundary);
          }
          if (m && m.essence === 'application/x-www-form-urlencoded') {
            const fd = new FormData();
            for (const [k, v] of new URLSearchParams(new TextDecoder().decode(b))) fd.append(k, v);
            return fd;
          }
          throw new TypeError(`Failed to execute 'formData' on '${iface}': Invalid MIME type`);
        });
      },
      json() { return consume(this, (b) => JSON.parse(new TextDecoder().decode(b))); },
      text() { return consume(this, (b) => new TextDecoder().decode(b)); },
      textStream() {
        const b = owner(this).body;
        if (b === null) return new ReadableStream({ start(c) { c.close(); } });
        if (unusable(b)) throw new TypeError(`Failed to execute 'textStream' on '${iface}': body stream already read`);
        const dec = new TextDecoder();
        return getStream(b).pipeThrough(new TransformStream({
          transform(chunk, c) {
            if (!(chunk instanceof Uint8Array)) throw new TypeError('Failed to read body: a chunk is not a Uint8Array.');
            const s = dec.decode(chunk, { stream: true });
            if (s) c.enqueue(s);
          },
          flush(c) { const s = dec.decode(); if (s) c.enqueue(s); },
        }));
      },
    };
    for (const k of Object.keys(methods)) define(proto, k, methods[k]);
  }

  // ---------------------------------------------------------------- Request
  const RQ = new WeakMap();
  const rq = (o) => RQ.get(o) || illegal();
  const enums = {
    referrerPolicy: ['', 'no-referrer', 'no-referrer-when-downgrade', 'same-origin', 'origin', 'strict-origin', 'origin-when-cross-origin', 'strict-origin-when-cross-origin', 'unsafe-url'],
    mode: ['navigate', 'same-origin', 'no-cors', 'cors'],
    credentials: ['omit', 'same-origin', 'include'],
    duplex: ['half'],
    cache: ['default', 'no-store', 'reload', 'no-cache', 'force-cache', 'only-if-cached'],
    redirect: ['follow', 'error', 'manual'],
    priority: ['high', 'low', 'auto'],
  };
  const checkEnum = (k, v) => {
    v = String(v);
    if (!enums[k].includes(v)) throw new TypeError(`Failed to construct 'Request': The provided value '${v}' is not a valid enum value of type Request${k[0].toUpperCase() + k.slice(1)}.`);
    return v;
  };
  const docBase = () => N.documentURL();
  // URL accessors are replaceable by script. Keep the request's internal
  // address and its origin independent of the exposed URL prototype.
  const recordOrigin = (u) => u.protocol === 'file:' ? 'file://' : u.origin;
  const originOf = (url) => {
    const u = N.parseURL(url);
    return u ? recordOrigin(u) : 'null';
  };
  N.requestOrigin = originOf;
  // Reads a RequestInit like a WebIDL dictionary: members in sorted order,
  // each read once.
  const requestInitKeys = ['body', 'cache', 'credentials', 'duplex', 'headers', 'integrity', 'keepalive', 'method', 'mode', 'priority', 'redirect', 'referrer', 'referrerPolicy', 'signal', 'window'];
  function readInit(init, keys, iface) {
    const out = Object.create(null);
    if (init === undefined || init === null) return out;
    if (!isObject(init)) throw new TypeError(`Failed to construct '${iface}': The provided value is not of type '${iface}Init'.`);
    for (const k of keys) {
      const v = init[k];
      if (v !== undefined) out[k] = v;
    }
    return out;
  }
  const normalizeMethod = (m) => {
    const u = m.toUpperCase();
    return ['DELETE', 'GET', 'HEAD', 'OPTIONS', 'POST', 'PUT'].includes(u) ? u : m;
  };

  // Build the dependent signal in its source realm so that the normal
  // AbortSignal brand check and propagation apply across frame boundaries.
  N.requestSignal = signal => AbortSignal.any([signal]);
  class Request {
    constructor(input, init = undefined) {
      if (arguments.length < 1) throw new TypeError("Failed to construct 'Request': 1 argument required, but only 0 present.");
      let src = null;
      if (isObject(input) && RQ.has(input)) src = input;
      const urlString = src ? null : usv(input);
      const o = readInit(init, requestInitKeys, 'Request');
      let r;
      let fallbackMode = null;
      let signal = null;
      if (!src) {
        const parsed = N.parseURL(urlString, docBase());
        if (!parsed) throw new TypeError(`Failed to construct 'Request': Failed to parse URL from ${urlString}`);
        if (parsed.username || parsed.password) throw new TypeError(`Failed to construct 'Request': Request cannot be constructed from a URL that includes credentials: ${urlString}`);
        r = { url: parsed.href, method: 'GET', mode: 'cors', credentials: 'same-origin', cache: 'default', redirect: 'follow', referrer: 'about:client', referrerPolicy: '', integrity: '', keepalive: false, priority: 'auto', destination: '' };
        if (parsed.protocol === 'blob:') r.blob = N.requestBlob(r.url);
        fallbackMode = 'cors';
      } else {
        const s = rq(src);
        r = Object.assign({}, s);
        signal = src.signal;
      }
      if (Object.keys(o).length) {
        if (r.mode === 'navigate') r.mode = 'same-origin';
        r.isReloadNavigation = r.isHistoryNavigation = false;
        delete r.asker;
        r.referrer = 'about:client';
        r.referrerPolicy = '';
      }
      if (o.referrer !== undefined) {
        const ref = usv(o.referrer);
        if (ref === '') r.referrer = '';
        else {
          const pr = N.parseURL(ref, docBase());
          if (!pr) throw new TypeError(`Failed to construct 'Request': Failed to parse URL from ${ref}`);
          r.referrer = pr.href === 'about:client' || recordOrigin(pr) !== N.documentOrigin() ? 'about:client' : pr.href;
        }
      }
      if (o.referrerPolicy !== undefined) r.referrerPolicy = checkEnum('referrerPolicy', o.referrerPolicy);
      let mode = o.mode !== undefined ? checkEnum('mode', o.mode) : fallbackMode;
      if (mode === 'navigate') throw new TypeError("Failed to construct 'Request': Cannot construct a Request with a RequestInit whose mode member is set as 'navigate'.");
      if (mode !== null) r.mode = mode;
      if (o.credentials !== undefined) r.credentials = checkEnum('credentials', o.credentials);
      if (o.duplex !== undefined) checkEnum('duplex', o.duplex);
      if (o.cache !== undefined) r.cache = checkEnum('cache', o.cache);
      if (r.cache === 'only-if-cached' && r.mode !== 'same-origin') throw new TypeError("Failed to construct 'Request': 'only-if-cached' can be set only with 'same-origin' mode");
      if (o.redirect !== undefined) r.redirect = checkEnum('redirect', o.redirect);
      if (o.integrity !== undefined) r.integrity = String(o.integrity);
      if (o.keepalive !== undefined) r.keepalive = !!o.keepalive;
      if (o.method !== undefined) {
        const m = byteString(o.method, 'Request');
        if (!tokenRe.test(m)) throw new TypeError(`Failed to construct 'Request': '${m}' is not a valid HTTP method.`);
        if (['CONNECT', 'TRACE', 'TRACK'].includes(m.toUpperCase())) throw new TypeError(`Failed to construct 'Request': '${m}' HTTP method is unsupported.`);
        r.method = normalizeMethod(m);
      }
      if (o.priority !== undefined) r.priority = checkEnum('priority', o.priority);
      if (o.signal !== undefined) {
        signal = o.signal;
        if (signal !== null && !(signal instanceof AbortSignal)) {
          if (N.foreignBrand(signal) !== 'AbortSignal') throw new TypeError("Failed to construct 'Request': member signal is not of type AbortSignal.");
          const source = N.foreignNative(signal, 'requestSignal');
          const controller = new AbortController();
          if (source.aborted) controller.abort(source.reason);
          else source.addEventListener('abort', () => controller.abort(source.reason), { once: true });
          signal = controller.signal;
        }
      }
      if (o.window !== undefined && o.window !== null) throw new TypeError("Failed to construct 'Request': The `window` member of RequestInit can only be set to `null`.");
      r.signal = signal ? AbortSignal.any([signal]) : new AbortController().signal;
      // headers
      if (r.mode === 'no-cors' && !['GET', 'HEAD', 'POST'].includes(r.method)) throw new TypeError(`Failed to construct 'Request': '${r.method}' is unsupported in no-cors mode.`);
      const headers = newHeaders(r.mode === 'no-cors' ? 'request-no-cors' : 'request');
      if (o.headers !== undefined) fillHeaders(headers, o.headers);
      else if (src) for (const e of hs(owner(src).headers).list) headersAppend(headers, e[0], e[1]);
      // body
      const inputBody = src ? owner(src).body : null;
      if (((o.body !== undefined && o.body !== null) || inputBody !== null) && (r.method === 'GET' || r.method === 'HEAD')) {
        throw new TypeError("Failed to construct 'Request': Request with GET/HEAD method cannot have body.");
      }
      let initBody = null;
      if (o.body !== undefined && o.body !== null) {
        const ex = extractBody(o.body);
        initBody = ex.body;
        r.streaming = !!initBody.stream;
        if (r.streaming && o.duplex === undefined) throw new TypeError("Failed to construct 'Request': A stream body requires duplex 'half'.");
        if (ex.type !== null && !hs(headers).list.some((e) => e[0] === 'content-type')) headersAppend(headers, 'Content-Type', ex.type);
      }
      let finalBody = initBody !== null ? initBody : inputBody;
      if (r.keepalive && r.streaming) {
        throw new TypeError("Failed to construct 'Request': A stream body cannot be kept alive.");
      }
      if (r.streaming && r.mode !== 'same-origin' && r.mode !== 'cors') {
        throw new TypeError("Failed to construct 'Request': A stream body requires 'same-origin' or 'cors' mode.");
      }
      if (initBody === null && inputBody !== null) {
        if (unusable(inputBody)) throw new TypeError("Failed to construct 'Request': Cannot construct a Request with a Request object that has already been used.");
        // The new request takes the body over; the input's is now used.
        finalBody = { stream: inputBody.stream && N.streamProxy(inputBody.stream), bytes: inputBody.bytes, used: false, fetch: inputBody.fetch };
        if (!inputBody.stream) { inputBody.used = true; inputBody.bytes = null; }
      }
      RQ.set(this, r);
      bodyOwners.set(this, { body: finalBody, headers });
    }
    get method() { return rq(this).method; }
    get url() { return rq(this).url; }
    get headers() { return owner(this).headers; }
    get destination() { return rq(this).destination; }
    get referrer() { const r = rq(this).referrer; return r === '' ? '' : r === 'about:client' ? 'about:client' : r; }
    get referrerPolicy() { return rq(this).referrerPolicy; }
    get mode() { return rq(this).mode; }
    get credentials() { return rq(this).credentials; }
    get cache() { return rq(this).cache; }
    get redirect() { return rq(this).redirect; }
    get integrity() { return rq(this).integrity; }
    get keepalive() { return rq(this).keepalive; }
    get isReloadNavigation() { return !!rq(this).isReloadNavigation; }
    get isHistoryNavigation() { return !!rq(this).isHistoryNavigation; }
    get signal() { return rq(this).signal; }
    get duplex() { rq(this); return 'half'; }
    clone() {
      const st = owner(this);
      if (unusable(st.body)) throw new TypeError("Failed to execute 'clone' on 'Request': Request body is already used");
      const r = Object.assign({}, rq(this));
      r.signal = AbortSignal.any([rq(this).signal]);
      const c = Object.create(Request.prototype);
      RQ.set(c, r);
      bodyOwners.set(c, { body: cloneBody(st.body), headers: newHeaders(hs(st.headers).guard, hs(st.headers).list) });
      return c;
    }
  }
  installBody(Request.prototype, 'Request');
  tag(Request, 'Request');
  defineGlobal('Request', Request);
  // For service workers (serviceworker.js): the request of a fetch event,
  // a navigation's included, from its parts and body bytes (null: none).
  N.requestFromParts = (p, bytes) => {
    const c = Object.create(Request.prototype);
    RQ.set(c, {
      url: p.url, method: p.method, mode: p.mode, credentials: p.credentials, cache: p.cache || 'default',
      redirect: p.mode === 'navigate' ? 'manual' : p.redirect, referrer: p.referrer || '', referrerPolicy: p.referrerPolicy, integrity: '',
      isReloadNavigation: p.isReloadNavigation, isHistoryNavigation: p.isHistoryNavigation,
      keepalive: false, priority: 'auto', destination: p.destination, signal: new AbortController().signal, asker: p.asker,
    });
    bodyOwners.set(c, { body: bytes ? { stream: null, bytes: new Uint8Array(bytes), used: false, fetch: null } : null, headers: newHeaders('immutable', p.headers) });
    return c;
  };

  // ---------------------------------------------------------------- Response
  const RS = new WeakMap();
  const rs = (o) => RS.get(o) || illegal();
  const nullBodyStatus = (s) => s === 101 || s === 103 || s === 204 || s === 205 || s === 304;
  const makeResponse = (r, body, headers) => {
    const o = Object.create(Response.prototype);
    RS.set(o, r);
    bodyOwners.set(o, { body, headers });
    return o;
  };
  // For the Cache API (cache.js): a response's metadata, and a new
  // response made from stored metadata and bytes (null: no body).
  N.responseParts = (o) => Object.assign({}, rs(o), { headers: hs(owner(o).headers).list.map((e) => [e[0], e[1]]) });
  N.responseFromParts = (p, bytes) => {
    const r = Object.assign({}, p);
    delete r.headers;
    const guard = p.type === 'opaque' || p.type === 'opaqueredirect' || p.type === 'error' ? 'immutable' : 'response';
    return makeResponse(r, bytes === null ? null : { stream: null, bytes: bytes.slice(), used: false, fetch: null }, newHeaders(guard, p.headers));
  };
  function initResponse(r, headers, o, body) {
    const status = o.status === undefined ? 200 : Number(o.status) & 0xffff;
    if (status < 200 || status > 599) throw new RangeError(`Failed to construct 'Response': The status provided (${status}) is outside the range [200, 599].`);
    const statusText = o.statusText === undefined ? '' : byteString(o.statusText, 'Response');
    if (!/^[\t\x20-\x7e\x80-\xff]*$/.test(statusText)) throw new TypeError("Failed to construct 'Response': Invalid statusText");
    r.status = status;
    r.statusText = statusText;
    if (o.headers !== undefined) fillHeaders(headers, o.headers);
    if (body !== null) {
      if (nullBodyStatus(status)) throw new TypeError("Failed to construct 'Response': Response with null body status cannot have body");
      if (body.type !== null && !hs(headers).list.some((e) => e[0] === 'content-type')) hs(headers).list.push(['content-type', body.type]);
    }
  }
  class Response {
    constructor(body = null, init = undefined) {
      const o = readInit(init, ['headers', 'status', 'statusText'], 'Response');
      const r = { type: 'default', url: '', urlList: [], status: 200, statusText: '', redirected: false };
      const headers = newHeaders('response');
      const ex = body === null || body === undefined ? null : extractBody(body);
      initResponse(r, headers, o, ex);
      RS.set(this, r);
      bodyOwners.set(this, { body: ex ? ex.body : null, headers });
    }
    static error() { return makeResponse({ type: 'error', url: '', status: 0, statusText: '', redirected: false }, null, newHeaders('immutable')); }
    static redirect(url, status = 302) {
      if (!arguments.length) throw new TypeError("Failed to execute 'redirect' on 'Response': 1 argument required.");
      const parsed = N.parseURL(usv(url), docBase());
      if (!parsed) throw new TypeError(`Failed to execute 'redirect' on 'Response': Failed to parse URL from ${url}`);
      status = Number(status) & 0xffff;
      if (![301, 302, 303, 307, 308].includes(status)) throw new RangeError(`Failed to execute 'redirect' on 'Response': Invalid status code`);
      return makeResponse({ type: 'default', url: '', status, statusText: '', redirected: false }, null, newHeaders('immutable', [['location', parsed.href]]));
    }
    static json(data, init = undefined) {
      const text = JSON.stringify(data);
      if (text === undefined) throw new TypeError("Failed to execute 'json' on 'Response': The data is not JSON serializable");
      const o = readInit(init, ['headers', 'status', 'statusText'], 'Response');
      const r = { type: 'default', url: '', status: 200, statusText: '', redirected: false };
      const headers = newHeaders('response');
      const ex = { body: { stream: null, bytes: utf8(text), used: false, fetch: null }, type: 'application/json' };
      initResponse(r, headers, o, ex);
      return makeResponse(r, ex.body, headers);
    }
    get type() { return rs(this).type; }
    get url() { const u = rs(this).url; return u ? u.replace(/#.*$/, '') : ''; }
    get redirected() { return rs(this).redirected; }
    get status() { return rs(this).status; }
    get ok() { const s = rs(this).status; return s >= 200 && s <= 299; }
    get statusText() { return rs(this).statusText; }
    get headers() { return owner(this).headers; }
    clone() {
      const st = owner(this);
      if (unusable(st.body)) throw new TypeError("Failed to execute 'clone' on 'Response': Response body is already used");
      return makeResponse(Object.assign({}, rs(this)), cloneBody(st.body), newHeaders(hs(st.headers).guard, hs(st.headers).list));
    }
  }
  installBody(Response.prototype, 'Response');
  tag(Response, 'Response');
  defineGlobal('Response', Response);

  // ---------------------------------------------------------------- fetch
  const safelistedResponse = new Set(['cache-control', 'content-language', 'content-length', 'content-type', 'expires', 'last-modified', 'pragma']);
  // Reads a stream request body. Streaming uploads aren't supported (like
  // Chrome over HTTP/1.1), so a stream that stalls before closing rejects.
  function drainStreamBody(stream) {
    return new Promise((resolve, reject) => {
      const reader = stream.getReader();
      const chunks = [];
      const step = () => {
        let ready = false;
        const timer = G.setTimeout(() => {
          if (ready) return;
          reader.cancel().catch(() => {});
          reject(new TypeError('Failed to fetch: streaming request bodies are not supported.'));
        }, 0);
        reader.read().then(({ value, done }) => {
          ready = true;
          clearTimeout(timer);
          if (done) { resolve(concat(chunks)); return; }
          if (!(value instanceof Uint8Array)) { reject(new TypeError('Failed to fetch: a body chunk is not a Uint8Array.')); return; }
          chunks.push(value);
          step();
        }, (e) => { ready = true; clearTimeout(timer); reject(e); });
      };
      step();
    });
  }
  // Fetch and XHR expose the same CORS-filtered response. A malformed
  // expose list grants no additional names, even before the bad token.
  const trimHTTP = (s) => s.replace(/^[ \t]+|[ \t]+$/g, '');
  N.corsResponseHeaders = (headers, origin, credentials) => {
    const allow = combined(headers, 'access-control-allow-origin');
    if (allow === null || (trimHTTP(allow) !== origin && (credentials || trimHTTP(allow) !== '*'))) return null;
    if (credentials && trimHTTP(combined(headers, 'access-control-allow-credentials') || '') !== 'true') return null;
    const raw = combined(headers, 'access-control-expose-headers') || '';
    const names = raw.split(',').map(trimHTTP).filter(Boolean);
    const expose = new Set(names.every((n) => tokenRe.test(n)) ? names.map((n) => n.toLowerCase()) : []);
    if (!credentials && expose.has('*')) return headers;
    return headers.filter(([name]) => safelistedResponse.has(name) || expose.has(name));
  };
  // The origin a request has after its redirects: an opaque one, once
  // another origin sent it on to yet another.
  const redirectOrigin = (origins, origin) => (origins.some((o, i) => i > 0 && origins[i - 1] !== o && origins[i - 1] !== origin) ? 'null' : origin);
  N.redirectOrigin = redirectOrigin;
  const localScheme = (u) => /^(data|blob|about):/.test(u);
  function fetch(input, init = undefined) {
    if (!arguments.length) return Promise.reject(new TypeError("Failed to execute 'fetch': 1 argument required."));
    return new Promise((resolve, reject) => {
      let request;
      try { request = new Request(input, init); } catch (e) { reject(e); return; }
      const r = rq(request);
      const st = owner(request);
      const signal = r.signal;
      if (signal.aborted) {
        if (st.body && st.body.stream) N.streamCancel(st.body.stream, signal.reason);
        reject(signal.reason);
        return;
      }
      if (unusable(st.body)) { reject(new TypeError('Failed to fetch: the request body is already used.')); return; }
      const fr = { aborted: false, reason: undefined };
      let settled = false, reqId = null, source = null;
      const settle = (fn, v) => { if (!settled) { settled = true; fn(v); } };
      signal.addEventListener('abort', () => {
        fr.aborted = true;
        fr.reason = signal.reason;
        if (st.body && st.body.stream) N.streamCancel(st.body.stream, signal.reason);
        if (reqId !== null) { N.requestAbort(reqId); reqId = null; }
        settle(reject, signal.reason);
        if (source) sourceEnd(source, { reason: signal.reason });
      });
      (async () => {
        let body = null;
        // A data: URL is resolved locally. There is no upload to drain.
        if (st.body !== null && !r.url.startsWith('data:')) {
          if (r.keepalive && st.body.bytes && !st.body.stream) {
            // Dispatch an already buffered body before its frame can unload.
            st.body.used = true;
            body = st.body.bytes;
            st.body.bytes = null;
          } else if (st.body.stream && !st.body.used) body = await drainStreamBody(st.body.stream);
          else body = await consumeBytes(request);
        }
        if (fr.aborted) throw fr.reason;
        const url = r.url;
        const pairs = [];
        for (const e of hs(st.headers).list) pairs.push([e[0], e[1]]);
        const res = await new Promise((ok, fail) => {
          try {
            const spec = {
              method: r.method, url, headers: pairs, body, redirect: r.redirect, type: 'Fetch', credentials: r.credentials, mode: r.mode, cache: r.cache, asker: r.asker, integrity: r.integrity, keepalive: r.keepalive,
              referrer: r.referrer, referrerPolicy: r.referrerPolicy, streaming: !!r.streaming,
            };
            if (url.startsWith('blob:')) spec.blob = r.blob;
            reqId = N.request(spec, (x) => {
              reqId = null;
              if (source) sourceEnd(source, x ? { reason: new TypeError('network error') } : null);
              else ok(x);
            }, r.integrity ? undefined : (head) => { // (a hash is of all of the body)
              source = newSource(() => { if (reqId !== null) { N.requestAbort(reqId); reqId = null; } });
              head.feed = newFeed(source);
              ok(head);
            }, (part) => sourceData(source, new Uint8Array(part)));
          } catch (e) { fail(new TypeError('Failed to fetch')); }
        });
        if (fr.aborted) throw fr.reason;
        if (res.error) throw new TypeError('Failed to fetch');
        const feed = res.feed || null;
        const failed = () => { if (feed) dropFeed(feed); return new TypeError('Failed to fetch'); };
        // a body the page does not get still goes to the HTTP cache
        const unseen = () => { if (feed) source.feeds.delete(feed); };
        const finalURL = res.url;
        const isRedirect = [301, 302, 303, 307, 308].includes(res.status) && r.redirect === 'manual';
        if (isRedirect) {
          unseen();
          return makeResponse({ type: 'opaqueredirect', url, status: 0, statusText: '', redirected: false }, null, newHeaders('immutable'));
        }
        const origin = N.documentOrigin();
        const urls = res.urlList && res.urlList.length ? res.urlList : [finalURL];
        const tainted = urls.some((u) => !localScheme(u) && originOf(u) !== origin);
        let type = res.workerType || 'basic';
        let list = res.headers.filter((h) => h[0] !== 'set-cookie' && h[0] !== 'set-cookie2');
        if (type === 'opaque' || type === 'opaqueredirect') {
          return makeResponse({ type, url: type === 'opaque' ? '' : finalURL, status: 0, statusText: '', redirected: false }, null, newHeaders('immutable'));
        }
        if (!res.workerType && tainted && !(r.mode === 'cors' && N.corsDisabled())) {
          if (r.mode === 'same-origin') throw failed();
          if (r.mode === 'no-cors') {
            unseen();
            return makeResponse({ type: 'opaque', url: '', status: 0, statusText: '', redirected: false }, null, newHeaders('immutable'));
          }
          const reqOrigin = redirectOrigin(urls.map(originOf), origin);
          list = N.corsResponseHeaders(list, reqOrigin, r.credentials === 'include');
          if (!list) throw failed();
          type = 'cors';
        }
        const noBody = nullBodyStatus(res.status) || r.method === 'HEAD';
        // a body that failed to decode errors when read
        const bodyFetch = res.bodyError ? { aborted: true, reason: new TypeError('Failed to fetch: the response body could not be decoded.') } : fr;
        if (noBody) unseen();
        const bodyRec = noBody ? null : { stream: null, bytes: feed ? null : new Uint8Array(res.body), used: false, fetch: bodyFetch, feed };
        return makeResponse({ type, url: finalURL, status: res.status, statusText: res.statusText, redirected: !!res.redirected }, bodyRec, newHeaders('immutable', list));
      })().then((v) => settle(resolve, v), (e) => settle(reject, e));
    });
  }
  defineGlobal('fetch', fetch);


})
