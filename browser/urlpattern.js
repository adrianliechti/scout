(function (N) {
  'use strict';
  // URLPattern (URL Pattern Standard): tokenizer, pattern parser, regexp and
  // pattern-string generation, constructor-string parser, init processing
  // and matching. URL canonicalization is delegated to the native WHATWG
  // URL parser (N.urlCanon / N.parseURL).
  const G = globalThis;

  const typeError = (msg) => new TypeError(msg);
  const SPECIAL = ['ftp', 'file', 'http', 'https', 'ws', 'wss'];
  const DEFAULT_PORT = { ftp: '21', http: '80', https: '443', ws: '80', wss: '443' };
  const COMPONENTS = ['protocol', 'username', 'password', 'hostname', 'port', 'pathname', 'search', 'hash'];
  const usv = N.usv;

  // ------------------------------------------------------------ tokenizer
  const isASCII = (cp) => cp.codePointAt(0) <= 0x7f;
  const validNameCP = (cp, first) => N.isIdentCodePoint(cp, first);

  function tokenize(input, strict) {
    const cps = Array.from(input);
    const tokens = [];
    let index = 0, next = 0, cp = '';
    const getNext = () => { cp = cps[next]; next++; };
    const seek = (pos) => { next = pos; getNext(); };
    const add = (type, nextPos, valuePos, valueLen) => {
      tokens.push({ type, index, value: cps.slice(valuePos, valuePos + valueLen).join('') });
      index = nextPos;
    };
    const addDefault = (type) => add(type, next, index, next - index);
    const error = (nextPos, valuePos) => {
      if (strict) throw typeError("Failed to construct 'URLPattern': invalid pattern.");
      add('invalid-char', nextPos, valuePos, nextPos - valuePos);
    };
    while (index < cps.length) {
      seek(index);
      if (cp === '*') { addDefault('asterisk'); continue; }
      if (cp === '+' || cp === '?') { addDefault('other-modifier'); continue; }
      if (cp === '\\') {
        if (index === cps.length - 1) { error(next, index); continue; }
        const escaped = next;
        getNext();
        add('escaped-char', next, escaped, next - escaped);
        continue;
      }
      if (cp === '{') { addDefault('open'); continue; }
      if (cp === '}') { addDefault('close'); continue; }
      if (cp === ':') {
        let pos = next;
        const start = pos;
        while (pos < cps.length) {
          seek(pos);
          if (!validNameCP(cp, pos === start)) break;
          pos = next;
        }
        if (pos <= start) { error(start, index); continue; }
        add('name', pos, start, pos - start);
        continue;
      }
      if (cp === '(') {
        let depth = 1, pos = next, err = false;
        const start = pos;
        while (pos < cps.length) {
          seek(pos);
          if (!isASCII(cp)) { error(start, index); err = true; break; }
          if (pos === start && cp === '?') { error(start, index); err = true; break; }
          if (cp === '\\') {
            if (pos === cps.length - 1) { error(start, index); err = true; break; }
            getNext();
            if (!isASCII(cp)) { error(start, index); err = true; break; }
            pos = next;
            continue;
          }
          if (cp === ')') {
            depth--;
            if (depth === 0) { pos = next; break; }
          } else if (cp === '(') {
            depth++;
            if (pos === cps.length - 1) { error(start, index); err = true; break; }
            const tmp = next;
            getNext();
            if (cp !== '?') { error(start, index); err = true; break; }
            next = tmp;
          }
          pos = next;
        }
        if (err) continue;
        if (depth !== 0) { error(start, index); continue; }
        const len = pos - start - 1;
        if (len === 0) { error(start, index); continue; }
        add('regexp', pos, start, len);
        continue;
      }
      addDefault('char');
    }
    tokens.push({ type: 'end', index: cps.length, value: '' });
    return tokens;
  }

  // ------------------------------------------------------------ pattern parser
  const escapeRegExp = (s) => s.replace(/[.+*?^${}()[\]|/\\]/g, '\\$&');
  const escapePattern = (s) => s.replace(/[+*?:{}()\\]/g, '\\$&');
  const FULL_WILDCARD = '.*';
  const segmentWildcard = (opts) => '[^' + escapeRegExp(opts.delimiter) + ']+?';
  const modifierString = (m) => (m === 'zero-or-more' ? '*' : m === 'optional' ? '?' : m === 'one-or-more' ? '+' : '');

  function parsePattern(input, opts, encode) {
    const tokens = tokenize(input, true);
    const parts = [];
    const segWild = segmentWildcard(opts);
    let pending = '', i = 0, nextNumeric = 0;
    const tryConsume = (type) => { const t = tokens[i]; if (t.type !== type) return null; i++; return t; };
    const tryModifier = () => tryConsume('other-modifier') || tryConsume('asterisk');
    const tryRegexpOrWildcard = (name) => { let t = tryConsume('regexp'); if (!name && !t) t = tryConsume('asterisk'); return t; };
    const consumeRequired = (type) => { const t = tryConsume(type); if (!t) throw typeError("Failed to construct 'URLPattern': invalid pattern."); return t; };
    const consumeText = () => {
      let r = '';
      for (;;) { const t = tryConsume('char') || tryConsume('escaped-char'); if (!t) break; r += t.value; }
      return r;
    };
    const flushPending = () => {
      if (pending === '') return;
      const encoded = encode(pending);
      pending = '';
      parts.push({ type: 'fixed-text', value: encoded, modifier: 'none', name: '', prefix: '', suffix: '' });
    };
    const addPart = (prefix, nameTok, reTok, suffix, modTok) => {
      let modifier = 'none';
      if (modTok) modifier = modTok.value === '?' ? 'optional' : modTok.value === '*' ? 'zero-or-more' : 'one-or-more';
      if (!nameTok && !reTok && modifier === 'none') { pending += prefix; return; }
      flushPending();
      if (!nameTok && !reTok) {
        if (prefix === '') return;
        parts.push({ type: 'fixed-text', value: encode(prefix), modifier, name: '', prefix: '', suffix: '' });
        return;
      }
      let reValue = '';
      if (!reTok) reValue = segWild;
      else if (reTok.type === 'asterisk') reValue = FULL_WILDCARD;
      else reValue = reTok.value;
      let type = 'regexp';
      if (reValue === segWild) { type = 'segment-wildcard'; reValue = ''; }
      else if (reValue === FULL_WILDCARD) { type = 'full-wildcard'; reValue = ''; }
      let name = '';
      if (nameTok) name = nameTok.value;
      else if (reTok) name = String(nextNumeric++);
      if (parts.some((p) => p.name === name)) throw typeError("Failed to construct 'URLPattern': duplicate group name.");
      parts.push({ type, value: reValue, modifier, name, prefix: encode(prefix), suffix: encode(suffix) });
    };
    while (i < tokens.length) {
      const charTok = tryConsume('char');
      const nameTok = tryConsume('name');
      const reTok = tryRegexpOrWildcard(nameTok);
      if (nameTok || reTok) {
        let prefix = charTok ? charTok.value : '';
        if (prefix !== '' && prefix !== opts.prefix) { pending += prefix; prefix = ''; }
        flushPending();
        const modTok = tryModifier();
        addPart(prefix, nameTok, reTok, '', modTok);
        continue;
      }
      const fixedTok = charTok || tryConsume('escaped-char');
      if (fixedTok) { pending += fixedTok.value; continue; }
      const openTok = tryConsume('open');
      if (openTok) {
        const prefix = consumeText();
        const nt = tryConsume('name');
        const rt = tryRegexpOrWildcard(nt);
        const suffix = consumeText();
        consumeRequired('close');
        const mt = tryModifier();
        addPart(prefix, nt, rt, suffix, mt);
        continue;
      }
      flushPending();
      consumeRequired('end');
    }
    return parts;
  }

  function generateRegExp(parts, opts) {
    let r = '^';
    const names = [];
    for (const part of parts) {
      if (part.type === 'fixed-text') {
        if (part.modifier === 'none') r += escapeRegExp(part.value);
        else r += '(?:' + escapeRegExp(part.value) + ')' + modifierString(part.modifier);
        continue;
      }
      names.push(part.name);
      let value = part.value;
      if (part.type === 'segment-wildcard') value = segmentWildcard(opts);
      else if (part.type === 'full-wildcard') value = FULL_WILDCARD;
      if (part.prefix === '' && part.suffix === '') {
        if (part.modifier === 'none' || part.modifier === 'optional') r += '(' + value + ')' + modifierString(part.modifier);
        else r += '((?:' + value + ')' + modifierString(part.modifier) + ')';
        continue;
      }
      const pre = escapeRegExp(part.prefix), suf = escapeRegExp(part.suffix);
      if (part.modifier === 'none' || part.modifier === 'optional') {
        r += '(?:' + pre + '(' + value + ')' + suf + ')' + modifierString(part.modifier);
        continue;
      }
      r += '(?:' + pre + '((?:' + value + ')(?:' + suf + pre + '(?:' + value + '))*)' + suf + ')';
      if (part.modifier === 'zero-or-more') r += '?';
    }
    return { source: r + '$', names };
  }

  function generatePatternString(parts, opts) {
    let r = '';
    for (let i = 0; i < parts.length; i++) {
      const part = parts[i];
      const prev = i > 0 ? parts[i - 1] : null;
      const next = i < parts.length - 1 ? parts[i + 1] : null;
      if (part.type === 'fixed-text') {
        if (part.modifier === 'none') r += escapePattern(part.value);
        else r += '{' + escapePattern(part.value) + '}' + modifierString(part.modifier);
        continue;
      }
      const customName = !/^[0-9]/.test(part.name);
      let grouping = part.suffix !== '' || (part.prefix !== '' && part.prefix !== opts.prefix);
      if (!grouping && customName && part.type === 'segment-wildcard' && part.modifier === 'none' && next && next.prefix === '' && next.suffix === '') {
        if (next.type === 'fixed-text') grouping = next.value !== '' && validNameCP(Array.from(next.value)[0], false);
        else grouping = /^[0-9]/.test(next.name);
      }
      if (!grouping && part.prefix === '' && prev && prev.type === 'fixed-text' && prev.value !== '' && Array.from(prev.value).pop() === opts.prefix) grouping = true;
      if (grouping) r += '{';
      r += escapePattern(part.prefix);
      if (customName) r += ':' + part.name;
      if (part.type === 'regexp') r += '(' + part.value + ')';
      else if (part.type === 'segment-wildcard' && !customName) r += '(' + segmentWildcard(opts) + ')';
      else if (part.type === 'full-wildcard') {
        if (!customName && (!prev || prev.type === 'fixed-text' || prev.modifier !== 'none' || grouping || part.prefix !== '')) r += '*';
        else r += '(' + FULL_WILDCARD + ')';
      }
      if (part.type === 'segment-wildcard' && customName && part.suffix !== '' && validNameCP(Array.from(part.suffix)[0], false)) r += '\\';
      r += escapePattern(part.suffix);
      if (grouping) r += '}';
      r += modifierString(part.modifier);
    }
    return r;
  }

  // ------------------------------------------------------------ canonicalization
  const canon = (kind, value, protocol) => {
    const r = N.urlCanon(kind, value, protocol);
    if (r === null) throw typeError(`Failed to construct 'URLPattern': Invalid ${kind} '${value}'.`);
    return r;
  };
  const ENCODERS = {
    protocol: (v) => canon('protocol', v),
    username: (v) => canon('username', v),
    password: (v) => canon('password', v),
    hostname: (v) => canon('hostname', v),
    ipv6hostname: (v) => canon('ipv6hostname', v),
    port: (v) => canon('port', v),
    pathname: (v) => canon('pathname', v),
    opaquepathname: (v) => canon('opaquepathname', v),
    search: (v) => canon('search', v),
    hash: (v) => canon('hash', v),
  };
  const DEFAULT_OPTS = { delimiter: '', prefix: '', ignoreCase: false };
  const HOSTNAME_OPTS = { delimiter: '.', prefix: '', ignoreCase: false };
  const PATHNAME_OPTS = { delimiter: '/', prefix: '/', ignoreCase: false };

  function compileComponent(input, encode, opts) {
    const parts = parsePattern(input, opts, encode);
    const { source, names } = generateRegExp(parts, opts);
    let regexp;
    try { regexp = new RegExp(source, opts.ignoreCase ? 'ui' : 'u'); } catch (e) { throw typeError(`Failed to construct 'URLPattern': invalid regular expression '${source}'.`); }
    return {
      pattern: generatePatternString(parts, opts), regexp, names, parts, encode, opts,
      hasRegExpGroups: parts.some((p) => p.type === 'regexp'),
    };
  }
  const matchesSpecialScheme = (comp) => SPECIAL.some((s) => comp.regexp.test(s));

  // ------------------------------------------------------------ constructor string parser
  function parseConstructorString(input) {
    const tokens = tokenize(input, false);
    const result = {};
    let componentStart = 0, tokenIndex = 0, tokenIncrement = 1, groupDepth = 0, ipv6Depth = 0, special = false, state = 'init';
    const safe = (i) => (i < tokens.length ? tokens[i] : tokens[tokens.length - 1]);
    const nonSpecial = (i, v) => { const t = safe(i); return t.value === v && (t.type === 'char' || t.type === 'escaped-char' || t.type === 'invalid-char'); };
    const isProtocolSuffix = () => nonSpecial(tokenIndex, ':');
    const nextIsAuthoritySlashes = () => nonSpecial(tokenIndex + 1, '/') && nonSpecial(tokenIndex + 2, '/');
    const isIdentityTerminator = () => nonSpecial(tokenIndex, '@');
    const isPasswordPrefix = () => nonSpecial(tokenIndex, ':');
    const isPortPrefix = () => nonSpecial(tokenIndex, ':');
    const isPathnameStart = () => nonSpecial(tokenIndex, '/');
    const isSearchPrefix = () => {
      if (nonSpecial(tokenIndex, '?')) return true;
      if (tokens[tokenIndex].value !== '?') return false;
      if (tokenIndex - 1 < 0) return true;
      const prev = safe(tokenIndex - 1);
      return !(prev.type === 'name' || prev.type === 'regexp' || prev.type === 'close' || prev.type === 'asterisk');
    };
    const isHashPrefix = () => nonSpecial(tokenIndex, '#');
    const isIPv6Open = () => nonSpecial(tokenIndex, '[');
    const isIPv6Close = () => nonSpecial(tokenIndex, ']');
    const componentString = () => {
      const t = tokens[tokenIndex];
      const startTok = safe(componentStart);
      return Array.from(input).slice(startTok.index, t.index).join('');
    };
    const changeState = (newState, skip) => {
      if (state !== 'init' && state !== 'authority' && state !== 'done') result[state] = componentString();
      if (state !== 'init' && newState !== 'done') {
        if (['protocol', 'authority', 'username', 'password'].includes(state) && ['port', 'pathname', 'search', 'hash'].includes(newState) && !('hostname' in result)) result.hostname = '';
        if (['protocol', 'authority', 'username', 'password', 'hostname', 'port'].includes(state) && ['search', 'hash'].includes(newState) && !('pathname' in result)) result.pathname = special ? '/' : '';
        if (['protocol', 'authority', 'username', 'password', 'hostname', 'port', 'pathname'].includes(state) && newState === 'hash' && !('search' in result)) result.search = '';
      }
      state = newState;
      tokenIndex += skip;
      componentStart = tokenIndex;
      tokenIncrement = 0;
    };
    const rewind = () => { tokenIndex = componentStart; tokenIncrement = 0; };
    const rewindAndSet = (s) => { rewind(); state = s; };
    while (tokenIndex < tokens.length) {
      tokenIncrement = 1;
      if (tokens[tokenIndex].type === 'end') {
        if (state === 'init') {
          rewind();
          if (isHashPrefix()) changeState('hash', 1);
          else if (isSearchPrefix()) changeState('search', 1);
          else changeState('pathname', 0);
          tokenIndex += tokenIncrement;
          continue;
        }
        if (state === 'authority') {
          rewindAndSet('hostname');
          tokenIndex += tokenIncrement;
          continue;
        }
        changeState('done', 0);
        break;
      }
      if (tokens[tokenIndex].type === 'open') { groupDepth++; tokenIndex += tokenIncrement; continue; }
      if (groupDepth > 0) {
        if (tokens[tokenIndex].type === 'close') groupDepth--;
        else { tokenIndex += tokenIncrement; continue; }
      }
      switch (state) {
        case 'init':
          if (isProtocolSuffix()) rewindAndSet('protocol');
          break;
        case 'protocol':
          if (isProtocolSuffix()) {
            special = matchesSpecialScheme(compileComponent(componentString(), ENCODERS.protocol, DEFAULT_OPTS));
            let ns = 'pathname', skip = 1;
            if (nextIsAuthoritySlashes()) { ns = 'authority'; skip = 3; }
            else if (special) ns = 'authority';
            changeState(ns, skip);
          }
          break;
        case 'authority':
          if (isIdentityTerminator()) rewindAndSet('username');
          else if (isPathnameStart() || isSearchPrefix() || isHashPrefix()) rewindAndSet('hostname');
          break;
        case 'username':
          if (isPasswordPrefix()) changeState('password', 1);
          else if (isIdentityTerminator()) changeState('hostname', 1);
          break;
        case 'password':
          if (isIdentityTerminator()) changeState('hostname', 1);
          break;
        case 'hostname':
          if (isIPv6Open()) ipv6Depth++;
          else if (isIPv6Close()) ipv6Depth--;
          else if (isPortPrefix() && ipv6Depth === 0) changeState('port', 1);
          else if (isPathnameStart()) changeState('pathname', 0);
          else if (isSearchPrefix()) changeState('search', 1);
          else if (isHashPrefix()) changeState('hash', 1);
          break;
        case 'port':
          if (isPathnameStart()) changeState('pathname', 0);
          else if (isSearchPrefix()) changeState('search', 1);
          else if (isHashPrefix()) changeState('hash', 1);
          break;
        case 'pathname':
          if (isSearchPrefix()) changeState('search', 1);
          else if (isHashPrefix()) changeState('hash', 1);
          break;
        case 'search':
          if (isHashPrefix()) changeState('hash', 1);
          break;
      }
      tokenIndex += tokenIncrement;
    }
    if ('hostname' in result && !('port' in result)) result.port = '';
    return result;
  }

  // ------------------------------------------------------------ init processing
  const isSpecialScheme = (s) => SPECIAL.includes(s);
  const processBase = (s, type) => (type === 'pattern' ? escapePattern(s) : s);
  const isAbsolutePathname = (s, type) => {
    if (s === '') return false;
    if (s[0] === '/') return true;
    if (type === 'url') return false;
    if (s.length < 2) return false;
    return (s[0] === '\\' || s[0] === '{') && s[1] === '/';
  };

  function processInit(init, type, defaults) {
    const result = {};
    if (defaults) for (const k of COMPONENTS) result[k] = '';
    const has = (k) => init[k] !== undefined;
    const get = (k) => usv(init[k]);
    let base = null;
    if (has('baseURL')) {
      base = N.parseURL(get('baseURL'));
      if (!base) throw typeError("Failed to construct 'URLPattern': Invalid baseURL.");
      if (!has('protocol')) result.protocol = processBase(base.scheme, type);
      if (type !== 'pattern' && !has('protocol') && !has('hostname') && !has('port') && !has('username')) result.username = processBase(base.username, type);
      if (type !== 'pattern' && !has('protocol') && !has('hostname') && !has('port') && !has('username') && !has('password')) result.password = processBase(base.password, type);
      if (!has('protocol') && !has('hostname')) result.hostname = processBase(base.hostname, type);
      if (!has('protocol') && !has('hostname') && !has('port')) result.port = base.port;
      if (!has('protocol') && !has('hostname') && !has('port') && !has('pathname')) result.pathname = processBase(base.pathname, type);
      if (!has('protocol') && !has('hostname') && !has('port') && !has('pathname') && !has('search')) result.search = processBase(base.query ?? '', type);
      if (!has('protocol') && !has('hostname') && !has('port') && !has('pathname') && !has('search') && !has('hash')) result.hash = processBase(base.fragment ?? '', type);
    }
    if (has('protocol')) {
      const v = get('protocol').replace(/:$/, '');
      result.protocol = type === 'pattern' ? v : canon('protocol', v);
    }
    if (has('username')) result.username = type === 'pattern' ? get('username') : canon('username', get('username'));
    if (has('password')) result.password = type === 'pattern' ? get('password') : canon('password', get('password'));
    if (has('hostname')) result.hostname = type === 'pattern' ? get('hostname') : canon('hostname', get('hostname'));
    if (has('port')) result.port = type === 'pattern' ? get('port') : canon('port', get('port'), result.protocol);
    if (has('pathname')) {
      let p = get('pathname');
      if (base && !base.opaque && !isAbsolutePathname(p, type)) {
        const basePath = processBase(base.pathname, type);
        const slash = basePath.lastIndexOf('/');
        if (slash >= 0) p = basePath.slice(0, slash + 1) + p;
      }
      if (type !== 'pattern') {
        const proto = result.protocol;
        p = proto === undefined || proto === '' || isSpecialScheme(proto) ? canon('pathname', p) : canon('opaquepathname', p);
      }
      result.pathname = p;
    }
    if (has('search')) {
      const v = get('search').replace(/^\?/, '');
      result.search = type === 'pattern' ? v : canon('search', v);
    }
    if (has('hash')) {
      const v = get('hash').replace(/^#/, '');
      result.hash = type === 'pattern' ? v : canon('hash', v);
    }
    return result;
  }

  const isIPv6Pattern = (s) => {
    const c = Array.from(s);
    if (c.length < 2) return false;
    return c[0] === '[' || ((c[0] === '{' || c[0] === '\\') && c[1] === '[');
  };
  const isInit = (v) => v !== null && typeof v === 'object';

  // ------------------------------------------------------------ URLPattern
  class URLPattern {
    #c;
    constructor(input = {}, baseURL, options) {
      if (isInit(baseURL)) { options = baseURL; baseURL = undefined; }
      const ignoreCase = !!(options && options.ignoreCase);
      let init;
      if (!isInit(input)) {
        init = parseConstructorString(usv(input));
        if (baseURL === undefined && !('protocol' in init)) throw typeError("Failed to construct 'URLPattern': Relative constructor string must have a base URL.");
        if (baseURL !== undefined) init.baseURL = usv(baseURL);
      } else {
        if (baseURL !== undefined) throw typeError("Failed to construct 'URLPattern': Invalid second argument baseURL with a URLPatternInit input.");
        init = input;
      }
      const p = processInit(init, 'pattern', false);
      for (const k of COMPONENTS) if (p[k] === undefined) p[k] = '*';
      if (isSpecialScheme(p.protocol) && p.port === DEFAULT_PORT[p.protocol]) p.port = '';
      const c = {};
      c.protocol = compileComponent(p.protocol, ENCODERS.protocol, DEFAULT_OPTS);
      c.username = compileComponent(p.username, ENCODERS.username, DEFAULT_OPTS);
      c.password = compileComponent(p.password, ENCODERS.password, DEFAULT_OPTS);
      c.hostname = isIPv6Pattern(p.hostname)
        ? compileComponent(p.hostname, ENCODERS.ipv6hostname, HOSTNAME_OPTS)
        : compileComponent(p.hostname, ENCODERS.hostname, HOSTNAME_OPTS);
      c.port = compileComponent(p.port, ENCODERS.port, DEFAULT_OPTS);
      const opts = Object.assign({}, DEFAULT_OPTS, { ignoreCase });
      if (matchesSpecialScheme(c.protocol)) c.pathname = compileComponent(p.pathname, ENCODERS.pathname, Object.assign({}, PATHNAME_OPTS, { ignoreCase }));
      else c.pathname = compileComponent(p.pathname, ENCODERS.opaquepathname, opts);
      c.search = compileComponent(p.search, ENCODERS.search, opts);
      c.hash = compileComponent(p.hash, ENCODERS.hash, opts);
      this.#c = c;
    }
    get protocol() { return this.#c.protocol.pattern; }
    get username() { return this.#c.username.pattern; }
    get password() { return this.#c.password.pattern; }
    get hostname() { return this.#c.hostname.pattern; }
    get port() { return this.#c.port.pattern; }
    get pathname() { return this.#c.pathname.pattern; }
    get search() { return this.#c.search.pattern; }
    get hash() { return this.#c.hash.pattern; }
    get hasRegExpGroups() { return COMPONENTS.some((k) => this.#c[k].hasRegExpGroups); }
    test(input = {}, baseURL) { return this.#match(input, baseURL) !== null; }
    exec(input = {}, baseURL) { return this.#match(input, baseURL); }
    #match(input, baseURL) {
      let values;
      const inputs = [];
      if (isInit(input)) {
        if (baseURL !== undefined) throw typeError("Failed to execute 'exec' on 'URLPattern': Invalid second argument baseURL with a URLPatternInit input.");
        inputs.push(input);
        try { values = processInit(input, 'url', true); } catch (e) { return null; }
      } else {
        const s = usv(input);
        inputs.push(s);
        let base;
        if (baseURL !== undefined) {
          inputs.push(usv(baseURL));
          base = usv(baseURL);
          if (!N.parseURL(base)) return null;
        }
        const u = base === undefined ? N.parseURL(s) : N.parseURL(s, base);
        if (!u) return null;
        values = {
          protocol: u.scheme, username: u.username, password: u.password, hostname: u.hostname, port: u.port,
          pathname: u.pathname, search: u.query ?? '', hash: u.fragment ?? '',
        };
      }
      const result = { inputs };
      for (const k of COMPONENTS) {
        const comp = this.#c[k];
        const m = execBounded(comp, values[k]);
        if (!m) return null;
        const groups = {};
        for (let i = 1; i < m.length; i++) groups[comp.names[i - 1]] = m[i];
        result[k] = { input: values[k], groups };
      }
      return result;
    }
  }

  // Browsers run URLPattern regexps on a backtracking engine with a
  // backtrack limit: a regexp group whose alternative nests unbounded
  // quantifiers ("(?:a+)+b") backtracks exponentially on a near miss, gives
  // up, and the match fails even where a later alternative would match.
  // goja's engine does not backtrack there, so emulate the limit: on long
  // inputs, such a group may only match through the alternatives up to the
  // first catastrophic one (with its nesting collapsed, which is what a
  // successful greedy match without backtracking looks like).
  const NESTED_QUANTIFIER = /(\((?:\?:)?[^()]*[+*]\))[+*]/;
  const splitAlternatives = (s) => {
    const out = [];
    let depth = 0, cls = false, cur = '';
    for (let i = 0; i < s.length; i++) {
      const ch = s[i];
      if (ch === '\\') { cur += ch + (s[i + 1] || ''); i++; continue; }
      if (cls) { if (ch === ']') cls = false; } else if (ch === '[') cls = true;
      else if (ch === '(') depth++;
      else if (ch === ')') depth--;
      else if (ch === '|' && depth === 0) { out.push(cur); cur = ''; continue; }
      cur += ch;
    }
    out.push(cur);
    return out;
  };
  function boundedVariant(comp) {
    if (comp.variant !== undefined) return comp.variant;
    comp.variant = null;
    if (!comp.hasRegExpGroups) return null;
    let changed = false;
    const parts = comp.parts.map((p) => {
      if (p.type !== 'regexp') return p;
      const alts = splitAlternatives(p.value);
      const k = alts.findIndex((a) => NESTED_QUANTIFIER.test(a));
      if (k < 0) return p;
      changed = true;
      const kept = alts.slice(0, k).concat([alts[k].replace(new RegExp(NESTED_QUANTIFIER.source, 'g'), '$1')]);
      return Object.assign({}, p, { value: kept.join('|') });
    });
    if (changed) {
      try { comp.variant = new RegExp(generateRegExp(parts, comp.opts).source, comp.opts.ignoreCase ? 'ui' : 'u'); } catch (e) { comp.variant = null; }
    }
    return comp.variant;
  }
  const BACKTRACK_INPUT_LIMIT = 25;
  function execBounded(comp, value) {
    if (value.length > BACKTRACK_INPUT_LIMIT) {
      const v = boundedVariant(comp);
      if (v && !v.test(value)) return null;
    }
    return comp.regexp.exec(value);
  }

  for (const k of Object.getOwnPropertyNames(URLPattern.prototype)) {
    if (k === 'constructor') continue;
    const d = Object.getOwnPropertyDescriptor(URLPattern.prototype, k);
    d.enumerable = true;
    Object.defineProperty(URLPattern.prototype, k, d);
  }
  Object.defineProperty(URLPattern.prototype, Symbol.toStringTag, { value: 'URLPattern', configurable: true });
  Object.defineProperty(G, 'URLPattern', { value: URLPattern, writable: true, configurable: true, enumerable: false });
})
