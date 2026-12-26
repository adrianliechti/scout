(function (N) {
  'use strict';
  // Peer connections negotiate SDP and use Scout's optional native packet
  // transport. The no-network configuration retains the same DOM surface.
  const G = globalThis;
  const M = N.rtcMedia;
  if (!M) return;
  const stringify = JSON.stringify;
  const define = (obj, name, value) =>
    Object.defineProperty(obj, name, { value, writable: true, configurable: true, enumerable: false });
  const defineGlobal = (name, value) => define(G, name, value);
  const tag = (cls, name) =>
    Object.defineProperty(cls.prototype, Symbol.toStringTag, { value: name, configurable: true });
  const KEY = {};
  const illegal = () => { throw new TypeError('Illegal constructor'); };
  const invalid = () => { throw new TypeError('Illegal invocation'); };
  const isObject = (v) => v !== null && (typeof v === 'object' || typeof v === 'function');
  const apply = Reflect.apply;
  const setTimeout_ = setTimeout;
  const later = (fn, ms = 0) => apply(setTimeout_, G, [fn, ms]);
  const fire = (target, ev) => (N.dispatchTrusted ? N.dispatchTrusted(target, ev) : target.dispatchEvent(ev));
  const handlers = (proto, names) => { if (N.defineEventHandler) for (const n of names) N.defineEventHandler(proto, n); };
  const cryptoObj = G.crypto;
  const getRandomValues = cryptoObj && cryptoObj.getRandomValues;
  const random = (n) => apply(getRandomValues, cryptoObj, [new Uint8Array(n)]);
  const btoa_ = btoa;
  const perf = G.performance;
  const perfNow = perf && perf.now;
  const now = () => (perf ? Math.round((perf.timeOrigin + apply(perfNow, perf, [])) * 1000) / 1000 : Date.now());
  const B64 = 'ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/';
  const randomString = (n) => Array.from(random(n), (b) => B64[b & 63]).join('');
  const uuid = () => {
    const b = random(16);
    b[6] = (b[6] & 0x0f) | 0x40;
    b[8] = (b[8] & 0x3f) | 0x80;
    const h = Array.from(b, (x) => x.toString(16).padStart(2, '0')).join('');
    return `${h.slice(0, 8)}-${h.slice(8, 12)}-${h.slice(12, 16)}-${h.slice(16, 20)}-${h.slice(20)}`;
  };
  const u32 = () => { const b = random(4); return ((b[0] << 24) | (b[1] << 16) | (b[2] << 8) | b[3]) >>> 0; };
  // sessionId is a random 63-bit number, as libwebrtc's.
  const sessionId = () => {
    let n = 0n;
    for (const b of random(8)) n = (n << 8n) | BigInt(b);
    return String(n & 0x7fffffffffffffffn);
  };
  const base64 = (bytes) => apply(btoa_, G, [Array.from(bytes, (b) => String.fromCharCode(b)).join('')]);
  const ctorMsg = (iface, msg) => `Failed to construct '${iface}': ${msg}`;
  const execMsg = (method, iface, msg) => `Failed to execute '${method}' on '${iface}': ${msg}`;
  const args = (n, have) => `${n} argument${n > 1 ? 's' : ''} required, but only ${have} present.`;
  const needCtor = (a, n, iface) => { if (a.length < n) throw new TypeError(ctorMsg(iface, args(n, a.length))); };
  const needExec = (a, n, method, iface) => { if (a.length < n) throw new TypeError(execMsg(method, iface, args(n, a.length))); };
  const domError = (msg, name) => new DOMException(msg, name);
  const promise = (fn) => { try { return Promise.resolve(fn()); } catch (e) { return Promise.reject(e); } };
  const enumValue = (v, values, type, prefix) => {
    const s = String(v);
    if (!values.includes(s)) throw new TypeError(`${prefix}The provided value '${s}' is not a valid enum value of type ${type}.`);
    return s;
  };
  const dictionary = (v, type, where) => {
    if (v !== undefined && v !== null && !isObject(v)) throw new TypeError(`${where}The provided value is not of type '${type}'.`);
    return v === undefined || v === null ? {} : v;
  };
  const members = (proto, obj) => {
    for (const [k, d] of Object.entries(Object.getOwnPropertyDescriptors(obj))) {
      Object.defineProperty(proto, k, d.get || d.set
        ? { get: d.get, set: d.set, enumerable: true, configurable: true }
        : { value: d.value, writable: true, enumerable: true, configurable: true });
    }
  };
  const statics = (cls, obj) => {
    for (const [k, d] of Object.entries(Object.getOwnPropertyDescriptors(obj))) Object.defineProperty(cls, k, { value: d.value, writable: true, enumerable: true, configurable: true });
  };
  const iface = (cls, name) => { tag(cls, name); defineGlobal(name, cls); return cls; };
  const readMember = (o, key, dict, where) => `${where}Failed to read the '${key}' property from '${dict}': `;
  // unsignedShort converts with [EnforceRange].
  const enforce = (v, max, type, prefix) => {
    const n = Number(v);
    if (!Number.isFinite(n) || Math.trunc(n) < 0 || Math.trunc(n) > max) throw new TypeError(`${prefix}Value is outside the '${type}' value range.`);
    return Math.trunc(n);
  };
  const { newTrack, newStream, isTrack, isStream, TRACKS, STREAMS, addTo, endTrack } = M;
  const MediaStreamTrack = M.MediaStreamTrack;

  // ---------------------------------------------------------------- codecs
  // Chrome 158's codecs, in its order, with the payload types its offers
  // give them; video senders offer fewer than receivers decode.
  const FB = ['goog-remb', 'transport-cc', 'ccm fir', 'nack', 'nack pli'];
  const AUDIO = [
    { pt: 111, name: 'opus', clock: 48000, ch: 2, fmtp: 'minptime=10;useinbandfec=1', fb: ['transport-cc'], cap: 'minptime=10;useinbandfec=1' },
    { pt: 63, name: 'red', clock: 48000, ch: 2, fmtp: '111/111' },
    { pt: 9, name: 'G722', clock: 8000, ch: 1 },
    { pt: 0, name: 'PCMU', clock: 8000, ch: 1 },
    { pt: 8, name: 'PCMA', clock: 8000, ch: 1 },
    { pt: 13, name: 'CN', clock: 8000, ch: 1 },
    { pt: 110, name: 'telephone-event', clock: 48000, ch: 1 },
    { pt: 126, name: 'telephone-event', clock: 8000, ch: 1 },
  ];
  const h264 = (pt, rtx, mode, profile) => ({ pt, rtx, name: 'H264', fb: FB, fmtp: `level-asymmetry-allowed=1;packetization-mode=${mode};profile-level-id=${profile}` });
  const V = {
    vp8: { pt: 96, rtx: 97, name: 'VP8', fb: FB },
    vp9p0: { pt: 98, rtx: 99, name: 'VP9', fb: FB, fmtp: 'profile-id=0' },
    vp9p2: { pt: 100, rtx: 101, name: 'VP9', fb: FB, fmtp: 'profile-id=2' },
    vp9p1: { pt: 35, rtx: 36, name: 'VP9', fb: FB, fmtp: 'profile-id=1' },
    vp9p3: { pt: 37, rtx: 38, name: 'VP9', fb: FB, fmtp: 'profile-id=3' },
    h1: h264(102, 103, 1, '42001f'), h2: h264(104, 107, 0, '42001f'), h3: h264(108, 109, 1, '42e01f'), h4: h264(114, 115, 0, '42e01f'),
    h5: h264(116, 117, 1, '4d001f'), h6: h264(39, 40, 0, '4d001f'), h7: h264(41, 42, 1, 'f4001f'), h8: h264(43, 44, 0, 'f4001f'),
    av1p0: { pt: 45, rtx: 46, name: 'AV1', fb: FB, fmtp: 'level-idx=5;profile=0;tier=0' },
    av1p1: { pt: 47, rtx: 48, name: 'AV1', fb: FB, fmtp: 'level-idx=5;profile=1;tier=0' },
    red: { pt: 118, rtx: 119, name: 'red' },
    ulpfec: { pt: 120, name: 'ulpfec' },
    flexfec: { pt: 49, name: 'flexfec-03', fb: ['goog-remb', 'transport-cc'], fmtp: 'repair-window=10000000' },
  };
  const VIDEO_SEND = ['vp8', 'h1', 'h2', 'h3', 'h4', 'h5', 'h6', 'av1p0', 'vp9p0', 'vp9p2', 'red', 'ulpfec'].map((k) => Object.assign({ clock: 90000 }, V[k]));
  const VIDEO_RECV = ['vp8', 'vp9p0', 'vp9p2', 'vp9p1', 'vp9p3', 'h1', 'h2', 'h3', 'h4', 'h5', 'h6', 'h7', 'h8', 'av1p0', 'av1p1', 'red', 'ulpfec', 'flexfec'].map((k) => Object.assign({ clock: 90000 }, V[k]));
  const EXT = {
    audio: ['urn:ietf:params:rtp-hdrext:ssrc-audio-level', 'http://www.webrtc.org/experiments/rtp-hdrext/abs-send-time',
      'http://www.ietf.org/id/draft-holmer-rmcat-transport-wide-cc-extensions-01', 'urn:ietf:params:rtp-hdrext:sdes:mid'],
    video: ['urn:ietf:params:rtp-hdrext:toffset', 'http://www.webrtc.org/experiments/rtp-hdrext/abs-send-time', 'urn:3gpp:video-orientation',
      'http://www.ietf.org/id/draft-holmer-rmcat-transport-wide-cc-extensions-01', 'http://www.webrtc.org/experiments/rtp-hdrext/playout-delay',
      'http://www.webrtc.org/experiments/rtp-hdrext/video-content-type', 'http://www.webrtc.org/experiments/rtp-hdrext/video-timing',
      'http://www.webrtc.org/experiments/rtp-hdrext/color-space', 'urn:ietf:params:rtp-hdrext:sdes:mid',
      'urn:ietf:params:rtp-hdrext:sdes:rtp-stream-id', 'urn:ietf:params:rtp-hdrext:sdes:repaired-rtp-stream-id'],
  };
  const codecsFor = (kind, dir) => {
    const list = kind === 'audio' ? AUDIO : dir === 'recvonly' ? VIDEO_RECV : VIDEO_SEND;
    if (!N.rtcOpenICE) return list;
    if (kind === 'audio') {
      const opus = {...AUDIO[0], fb: []};
      return dir === 'recvonly' ? [opus] : [opus, AUDIO[3]];
    }
    return [V.h3, V.h1].map((codec) => ({...codec, clock: 90000, rtx: undefined, fb: ['nack', 'nack pli']}));

  };
  const capabilities = (kind, receiver) => {
    const list = codecsFor(kind, receiver ? 'recvonly' : 'sendrecv');
    const codecs = [];
    let rtx = false;
    for (const c of list) {
      const cap = { clockRate: c.clock, mimeType: `${kind}/${c.name}` };
      if (kind === 'audio') cap.channels = c.ch;
      const fmtp = kind === 'audio' ? c.cap : c.name === 'red' || c.name === 'ulpfec' ? undefined : c.fmtp;
      if (fmtp) cap.sdpFmtpLine = fmtp;
      if (kind === 'audio') codecs.push({ channels: cap.channels, clockRate: cap.clockRate, mimeType: cap.mimeType, ...(fmtp ? { sdpFmtpLine: fmtp } : {}) });
      else codecs.push(cap);
      if (c.rtx && !rtx) { codecs.push({ clockRate: 90000, mimeType: 'video/rtx' }); rtx = true; }
    }
    return { codecs, headerExtensions: EXT[kind].map((uri) => ({ direction: 'sendrecv', uri })) };
  };
  // codecLines writes a codec's rtpmap, rtcp-fb and fmtp lines, then its
  // retransmission codec's.
  const codecLines = (out, c, kind) => {
    out.push(`a=rtpmap:${c.pt} ${c.name}/${c.clock}${kind === 'audio' && c.ch > 1 ? '/' + c.ch : ''}`);
    for (const f of c.fb || []) out.push(`a=rtcp-fb:${c.pt} ${f}`);
    if (c.fmtp) out.push(`a=fmtp:${c.pt} ${c.fmtp}`);
    if (c.rtx !== undefined) out.push(`a=rtpmap:${c.rtx} rtx/90000`, `a=fmtp:${c.rtx} apt=${c.pt}`);
  };
  const payloads = (list) => list.flatMap((c) => (c.rtx !== undefined ? [c.pt, c.rtx] : [c.pt]));

  // ---------------------------------------------------------------- SDP parsing
  // parseSDP reads what negotiation needs of a session description; it
  // throws Chrome's parse errors.
  const parseSDP = (sdp, method) => {
    const lines = String(sdp).split(/\r?\n/).filter((l) => l !== '');
    const bad = (line, expect) => domError(execMsg(method, 'RTCPeerConnection', `Failed to parse SessionDescription. ${line} Expect line: ${expect}`), 'OperationError');
    if (!lines.length || !lines[0].startsWith('v=')) throw bad(lines[0] || '', 'v=');
    const d = { sections: [], bundle: [], ufrag: null, pwd: null, fingerprint: null, setup: null };
    let cur = d;
    for (const line of lines) {
      if (line.length < 2 || line[1] !== '=') throw domError(execMsg(method, 'RTCPeerConnection', `Failed to parse SessionDescription. ${line} Invalid SDP line.`), 'OperationError');
      const t = line[0], v = line.slice(2);
      if (t === 'm') {
        const f = v.split(' ');
        cur = { media: f[0], port: Number(f[1]), proto: f[2] || '', fmts: f.slice(3), mid: null, dir: 'sendrecv', msids: [], ssrcs: [], ssrcMsids: [], ufrag: d.ufrag, pwd: d.pwd, fingerprint: d.fingerprint, setup: d.setup, rtpmap: new Map(), fmtp: new Map(), feedback: new Map(), extmap: [], candidates: [], sctpPort: null, maxMessageSize: null };
        d.sections.push(cur);
        continue;
      }
      if (t !== 'a') continue;
      const i = v.indexOf(':');
      const name = i < 0 ? v : v.slice(0, i), val = i < 0 ? '' : v.slice(i + 1);
      switch (name) {
        case 'group': if (val.startsWith('BUNDLE')) d.bundle = val.split(' ').slice(1); break;
        case 'mid': cur.mid = val; break;
        case 'sendrecv': case 'sendonly': case 'recvonly': case 'inactive': cur.dir = name; break;
        case 'msid': if (cur !== d) cur.msids.push(val.split(' ')); break;
        case 'ssrc': {
          if (cur === d) break;
          const split = val.indexOf(' ');
          const ssrc = Number(val.slice(0, split));
          if (Number.isInteger(ssrc) && ssrc > 0 && ssrc <= 0xffffffff && !cur.ssrcs.includes(ssrc)) cur.ssrcs.push(ssrc);
          if (val.startsWith('msid:', split + 1)) cur.ssrcMsids.push(val.slice(split + 6).trim().split(/\s+/));
          break;
        }
        case 'ice-ufrag': cur.ufrag = val; break;
        case 'ice-pwd': cur.pwd = val; break;
        case 'ice-lite': d.iceLite = true; break;
        case 'candidate': if (cur !== d) cur.candidates.push('candidate:' + val); break;
        case 'end-of-candidates': if (cur !== d) cur.endOfCandidates = true; break;
        case 'fingerprint': cur.fingerprint = val; break;
        case 'setup': cur.setup = val; break;
        case 'rtpmap': { const [pt, enc] = val.split(' '); if (cur !== d) cur.rtpmap.set(pt, enc || ''); break; }
        case 'fmtp': { const j = val.indexOf(' '); if (cur !== d) cur.fmtp.set(val.slice(0, j), val.slice(j + 1)); break; }
        case 'rtcp-fb': {
          if (cur === d) break;
          const [pt, ...parts] = val.trim().split(/\s+/);
          if (!cur.feedback.has(pt)) cur.feedback.set(pt, new Set());
          cur.feedback.get(pt).add(parts.join(' '));
          break;
        }
        case 'extmap': { const [id, uri] = val.split(' '); if (cur !== d) cur.extmap.push([id.split('/')[0], uri]); break; }
        case 'sctp-port': cur.sctpPort = Number(val); break;
        case 'max-message-size': cur.maxMessageSize = Number(val); break;
      }
    }
    if (N.rtcOpenICE) for (const sec of d.sections) if (!sec.msids.length) sec.msids = sec.ssrcMsids;
    return d;
  };
  const hasFeedback = (sec, pt, kind) => !!(sec.feedback.get(pt)?.has(kind) || sec.feedback.get('*')?.has(kind));
  const kindOf = (sec) => (sec.media === 'audio' || sec.media === 'video' ? sec.media : sec.media === 'application' ? 'data' : null);
  const REVERSE = { sendrecv: 'sendrecv', sendonly: 'recvonly', recvonly: 'sendonly', inactive: 'inactive' };
  const intersect = (a, b) => {
    const send = (a === 'sendrecv' || a === 'sendonly') && (b === 'sendrecv' || b === 'sendonly');
    const recv = (a === 'sendrecv' || a === 'recvonly') && (b === 'sendrecv' || b === 'recvonly');
    return send && recv ? 'sendrecv' : send ? 'sendonly' : recv ? 'recvonly' : 'inactive';
  };
  const sends = (dir) => dir === 'sendrecv' || dir === 'sendonly';

  // ---------------------------------------------------------------- RTCSessionDescription
  const SDP_TYPES = ['offer', 'pranswer', 'answer', 'rollback'];
  const DESCS = new WeakMap();
  const ds = (o) => DESCS.get(o) || invalid();
  class RTCSessionDescription {
    constructor(descriptionInitDict = undefined) {
      const o = dictionary(descriptionInitDict, 'RTCSessionDescriptionInit', ctorMsg('RTCSessionDescription', ''));
      const type = o.type === undefined ? null : enumValue(o.type, SDP_TYPES, 'RTCSdpType', ctorMsg('RTCSessionDescription', "Failed to read the 'type' property from 'RTCSessionDescriptionInit': "));
      DESCS.set(this, { type, sdp: o.sdp === undefined ? '' : String(o.sdp) });
    }
  }
  members(RTCSessionDescription.prototype, {
    get type() { return ds(this).type; },
    set type(v) { const s = ds(this); if (v === null) { s.type = null; return; } const t = String(v); if (SDP_TYPES.includes(t)) s.type = t; },
    get sdp() { return ds(this).sdp; },
    set sdp(v) { ds(this).sdp = v === null ? '' : String(v); },
    toJSON() { const s = ds(this); return { type: s.type, sdp: s.sdp }; },
  });
  iface(RTCSessionDescription, 'RTCSessionDescription');
  const newDesc = (type, sdp) => new RTCSessionDescription({ type, sdp });

  // ---------------------------------------------------------------- RTCIceCandidate
  const CANDS = new WeakMap();
  const cs = (o) => CANDS.get(o) || invalid();
  // parseCandidate reads a candidate attribute's fields (null when it
  // isn't one).
  const parseCandidate = (str) => {
    const f = String(str).replace(/^a=/, '').split(/\s+/);
    if (f.length < 8 || !/^candidate:/i.test(f[0]) || f[6] !== 'typ') return null;
    const r = {
      foundation: f[0].slice(10), component: f[1] === '1' ? 'rtp' : f[1] === '2' ? 'rtcp' : null, protocol: f[2].toLowerCase(),
      priority: Number(f[3]) >>> 0, address: f[4].includes(':') ? `[${f[4]}]` : f[4], port: Number(f[5]) | 0, type: f[7],
      tcpType: null, relatedAddress: null, relatedPort: null,
    };
    if (!['host', 'srflx', 'prflx', 'relay'].includes(r.type) || !['udp', 'tcp'].includes(r.protocol)) return null;
    for (let i = 8; i + 1 < f.length; i += 2) {
      if (f[i] === 'raddr') r.relatedAddress = f[i + 1];
      else if (f[i] === 'rport') r.relatedPort = Number(f[i + 1]) | 0;
      else if (f[i] === 'tcptype') r.tcpType = f[i + 1];
    }
    return r;
  };
  class RTCIceCandidate {
    constructor(candidateInitDict = undefined) {
      const o = dictionary(candidateInitDict, 'RTCIceCandidateInit', ctorMsg('RTCIceCandidate', ''));
      const sdpMid = o.sdpMid === undefined || o.sdpMid === null ? null : String(o.sdpMid);
      const sdpMLineIndex = o.sdpMLineIndex === undefined || o.sdpMLineIndex === null ? null
        : enforce(o.sdpMLineIndex, 65535, 'unsigned short', ctorMsg('RTCIceCandidate', "Failed to read the 'sdpMLineIndex' property from 'RTCIceCandidateInit': "));
      if (sdpMid === null && sdpMLineIndex === null) throw new TypeError(ctorMsg('RTCIceCandidate', 'sdpMid and sdpMLineIndex are both null.'));
      const candidate = o.candidate === undefined ? '' : String(o.candidate);
      const ufrag = o.usernameFragment === undefined || o.usernameFragment === null ? null : String(o.usernameFragment);
      CANDS.set(this, { candidate, sdpMid, sdpMLineIndex, usernameFragment: ufrag, parsed: parseCandidate(candidate), url: null, relayProtocol: null });
    }
  }
  const field = (k) => function () { const s = cs(this); return s.parsed ? s.parsed[k] : null; };
  members(RTCIceCandidate.prototype, {
    get candidate() { return cs(this).candidate; },
    get sdpMid() { return cs(this).sdpMid; },
    get sdpMLineIndex() { return cs(this).sdpMLineIndex; },
    get foundation() { return apply(field('foundation'), this, []); },
    get component() { return apply(field('component'), this, []); },
    get priority() { return apply(field('priority'), this, []); },
    get address() { return apply(field('address'), this, []); },
    get protocol() { return apply(field('protocol'), this, []); },
    get port() { return apply(field('port'), this, []); },
    get type() { return apply(field('type'), this, []); },
    get tcpType() { return apply(field('tcpType'), this, []); },
    get relatedAddress() { return apply(field('relatedAddress'), this, []); },
    get relatedPort() { return apply(field('relatedPort'), this, []); },
    get usernameFragment() { return cs(this).usernameFragment; },
    get relayProtocol() { return cs(this).relayProtocol; },
    get url() { return cs(this).url; },
    toJSON() {
      const s = cs(this);
      const r = { candidate: s.candidate };
      if (s.sdpMid !== null || s.sdpMLineIndex !== null) r.sdpMid = s.sdpMid === null ? '' : s.sdpMid;
      if (s.sdpMLineIndex !== null) r.sdpMLineIndex = s.sdpMLineIndex;
      r.usernameFragment = s.usernameFragment === null ? '' : s.usernameFragment;
      return r;
    },
  });
  iface(RTCIceCandidate, 'RTCIceCandidate');

  // ---------------------------------------------------------------- events
  const eventClass = (name, init, keys, required, test, type, nArgs, defaults = {}) => {
    const cls = { [name]: class extends Event {
      constructor(t, dict) {
        needCtor(arguments, nArgs, name);
        const o = dictionary(dict, init, ctorMsg(name, ''));
        const vals = {};
        for (const k of keys) {
          const v = o[k];
          if (v === undefined) {
            if (required.includes(k)) throw new TypeError(ctorMsg(name, `Failed to read the '${k}' property from '${init}': Required member is undefined.`));
            vals[k] = k in defaults ? defaults[k] : null;
          } else if (test[k] && !(v === null && !required.includes(k)) && !test[k](v)) {
            throw new TypeError(ctorMsg(name, `Failed to read the '${k}' property from '${init}': Failed to convert value to '${type[k]}'.`));
          } else vals[k] = k in defaults ? String(v) : v;
        }
        super(t, o);
        EVENTS.set(this, vals);
      }
    } }[name];
    const m = {};
    for (const k of keys) Object.defineProperty(m, k, { get: { get [k]() { const s = EVENTS.get(this) || invalid(); return s[k]; } }.__lookupGetter__(k), enumerable: true, configurable: true });
    members(cls.prototype, m);
    return iface(cls, name);
  };
  const EVENTS = new WeakMap();
  const RTCPeerConnectionIceEvent = eventClass('RTCPeerConnectionIceEvent', 'RTCPeerConnectionIceEventInit', ['candidate'], [],
    { candidate: (v) => CANDS.has(v) }, { candidate: 'RTCIceCandidate' }, 1);
  eventClass('RTCDataChannelEvent', 'RTCDataChannelEventInit', ['channel'], ['channel'],
    { channel: (v) => CHANNELS.has(v) }, { channel: 'RTCDataChannel' }, 2);
  eventClass('RTCDTMFToneChangeEvent', 'RTCDTMFToneChangeEventInit', ['tone'], [], {}, {}, 1, { tone: '' });
  eventClass('RTCErrorEvent', 'RTCErrorEventInit', ['error'], ['error'],
    { error: (v) => RTC_ERRORS.has(v) }, { error: 'RTCError' }, 2);
  {
    // RTCPeerConnectionIceErrorEvent: address, port, hostCandidate, url,
    // errorCode (required) and errorText
    class RTCPeerConnectionIceErrorEvent extends Event {
      constructor(type, init) {
        needCtor(arguments, 2, 'RTCPeerConnectionIceErrorEvent');
        const o = dictionary(init, 'RTCPeerConnectionIceErrorEventInit', ctorMsg('RTCPeerConnectionIceErrorEvent', ''));
        if (o.errorCode === undefined) throw new TypeError(ctorMsg('RTCPeerConnectionIceErrorEvent', "Failed to read the 'errorCode' property from 'RTCPeerConnectionIceErrorEventInit': Required member is undefined."));
        const vals = {
          address: o.address === undefined || o.address === null ? null : String(o.address),
          port: o.port === undefined || o.port === null ? null : Number(o.port) & 0xffff,
          hostCandidate: o.hostCandidate === undefined ? '' : String(o.hostCandidate),
          url: o.url === undefined ? '' : String(o.url),
          errorCode: Number(o.errorCode) & 0xffff,
          errorText: o.errorText === undefined ? '' : String(o.errorText),
        };
        super(type, o);
        EVENTS.set(this, vals);
      }
    }
    const m = {};
    for (const k of ['address', 'port', 'hostCandidate', 'url', 'errorCode', 'errorText']) Object.defineProperty(m, k, { get: { get [k]() { return (EVENTS.get(this) || invalid())[k]; } }.__lookupGetter__(k), enumerable: true, configurable: true });
    members(RTCPeerConnectionIceErrorEvent.prototype, m);
    iface(RTCPeerConnectionIceErrorEvent, 'RTCPeerConnectionIceErrorEvent');
  }
  let RTCTrackEventClass;
  {
    class RTCTrackEvent extends Event {
      constructor(type, init) {
        needCtor(arguments, 2, 'RTCTrackEvent');
        const o = dictionary(init, 'RTCTrackEventInit', ctorMsg('RTCTrackEvent', ''));
        const read = (k, test, t) => {
          if (o[k] === undefined) throw new TypeError(ctorMsg('RTCTrackEvent', `Failed to read the '${k}' property from 'RTCTrackEventInit': Required member is undefined.`));
          if (!test(o[k])) throw new TypeError(ctorMsg('RTCTrackEvent', `Failed to read the '${k}' property from 'RTCTrackEventInit': Failed to convert value to '${t}'.`));
          return o[k];
        };
        const receiver = read('receiver', (v) => RECEIVERS.has(v), 'RTCRtpReceiver');
        const track = read('track', isTrack, 'MediaStreamTrack');
        const streams = o.streams === undefined ? [] : Array.from(o.streams, (s) => { if (!isStream(s)) throw new TypeError(ctorMsg('RTCTrackEvent', "Failed to read the 'streams' property from 'RTCTrackEventInit': Failed to convert value to 'MediaStream'.")); return s; });
        const transceiver = read('transceiver', (v) => TRANSCEIVERS.has(v), 'RTCRtpTransceiver');
        super(type, o);
        EVENTS.set(this, { receiver, track, streams: Object.freeze(streams), transceiver });
      }
    }
    const m = {};
    for (const k of ['receiver', 'track', 'streams', 'transceiver']) Object.defineProperty(m, k, { get: { get [k]() { return (EVENTS.get(this) || invalid())[k]; } }.__lookupGetter__(k), enumerable: true, configurable: true });
    members(RTCTrackEvent.prototype, m);
    RTCTrackEventClass = iface(RTCTrackEvent, 'RTCTrackEvent');
  }

  // RTCError is a DOMException ("OperationError") with WebRTC's details.
  const RTC_ERRORS = new WeakMap();
  const ERROR_DETAILS = ['data-channel-failure', 'dtls-failure', 'fingerprint-failure', 'sctp-failure', 'sdp-syntax-error', 'hardware-encoder-not-available', 'hardware-encoder-error'];
  class RTCError extends DOMException {
    constructor(init, message = undefined) {
      needCtor(arguments, 1, 'RTCError');
      const o = dictionary(init, 'RTCErrorInit', ctorMsg('RTCError', ''));
      if (o.errorDetail === undefined) throw new TypeError(ctorMsg('RTCError', "Failed to read the 'errorDetail' property from 'RTCErrorInit': Required member is undefined."));
      const detail = enumValue(o.errorDetail, ERROR_DETAILS, 'RTCErrorDetailType', ctorMsg('RTCError', "Failed to read the 'errorDetail' property from 'RTCErrorInit': "));
      super(message === undefined ? '' : String(message), 'OperationError');
      const opt = (k) => (o[k] === undefined || o[k] === null ? null : Number(o[k]));
      RTC_ERRORS.set(this, { errorDetail: detail, sdpLineNumber: opt('sdpLineNumber'), httpRequestStatusCode: opt('httpRequestStatusCode'), sctpCauseCode: opt('sctpCauseCode'), receivedAlert: opt('receivedAlert'), sentAlert: opt('sentAlert') });
    }
  }
  {
    const m = {};
    for (const k of ['errorDetail', 'sdpLineNumber', 'httpRequestStatusCode', 'sctpCauseCode', 'receivedAlert', 'sentAlert']) Object.defineProperty(m, k, { get: { get [k]() { return (RTC_ERRORS.get(this) || invalid())[k]; } }.__lookupGetter__(k), enumerable: true, configurable: true });
    members(RTCError.prototype, m);
    iface(RTCError, 'RTCError');
  }

  // ---------------------------------------------------------------- RTCCertificate
  const CERTS = new WeakMap();
  const certOf = (o) => CERTS.get(o) || invalid();
  class RTCCertificate { constructor(k, s) { if (k !== KEY) illegal(); CERTS.set(this, s); } }
  members(RTCCertificate.prototype, {
    get expires() { return certOf(this).expires; },
    getFingerprints() { return [{ algorithm: 'sha-256', value: certOf(this).fingerprint.toLowerCase() }]; },
  });
  iface(RTCCertificate, 'RTCCertificate');
  const MONTH = 30 * 24 * 3600 * 1000;
  // makeCertificate makes the key and certificate, which is ready a few
  // milliseconds later, as Chrome makes it on its worker thread.
  const makeCertificate = (rsaBits, expires) => new Promise((resolve, reject) => later(() => {
    const t = Date.now();
    const r = N.rtcCertificate ? N.rtcCertificate(rsaBits, t + expires) : null;
    if (!r) { reject(domError('Failed to generate certificate.', 'UnknownError')); return; }
    resolve(new RTCCertificate(KEY, { der: r[0], fingerprint: r[1], key: r[2], expires: t + expires }));
  }, 5));
  const generateCertificate = function generateCertificate(keygenAlgorithm) {
    return promise(() => {
      needExec(arguments, 1, 'generateCertificate', 'RTCPeerConnection');
      const fail = (m) => execMsg('generateCertificate', 'RTCPeerConnection', m);
      const a = typeof keygenAlgorithm === 'string' ? { name: keygenAlgorithm } : keygenAlgorithm;
      if (!isObject(a)) throw new TypeError(fail("The provided value is not of type '(object or DOMString)'."));
      if (a.name === undefined) throw new TypeError(fail('Algorithm: name: Missing or not a string'));
      const name = String(a.name).toUpperCase();
      const expires = a.expires === undefined ? MONTH : Math.max(0, Number(a.expires) || 0);
      const unsupported = () => domError(fail('The 1st argument provided is an AlgorithmIdentifier with a supported algorithm name, but the parameters are not supported.'), 'NotSupportedError');
      if (name === 'ECDSA') {
        if (typeof a.namedCurve !== 'string') throw new TypeError(fail('EcKeyGenParams: namedCurve: Missing or not a string'));
        if (a.namedCurve !== 'P-256') throw unsupported();
        return makeCertificate(0, expires);
      }
      if (name === 'RSASSA-PKCS1-V1_5') {
        if (a.modulusLength === undefined) throw new TypeError(fail('RsaHashedKeyGenParams: modulusLength: Missing required property'));
        if (a.publicExponent === undefined) throw new TypeError(fail('RsaHashedKeyGenParams: publicExponent: Missing required property'));
        if (a.hash === undefined) throw new TypeError(fail('RsaHashedKeyGenParams: hash: Missing required property'));
        const e = Array.from(new Uint8Array(ArrayBuffer.isView(a.publicExponent) ? a.publicExponent.buffer : a.publicExponent)).join();
        const bits = Number(a.modulusLength) >>> 0;
        if (e !== '1,0,1' || bits < 1024 || bits > 8192) throw unsupported();
        return makeCertificate(bits, expires);
      }
      if (['AES-GCM', 'AES-CBC', 'AES-CTR', 'AES-KW'].includes(name)) throw new TypeError(fail('AesKeyGenParams: length: Missing required property'));
      if (['ECDH', 'HMAC', 'RSA-PSS', 'RSA-OAEP', 'ED25519', 'X25519'].includes(name)) throw unsupported();
      throw domError(fail('Algorithm: Unrecognized name'), 'NotSupportedError');
    });
  };

  // ---------------------------------------------------------------- RTCStatsReport
  const REPORTS = new WeakMap();
  const rmap = (o) => REPORTS.get(o) || invalid();
  class RTCStatsReport { constructor(k, m) { if (k !== KEY) illegal(); REPORTS.set(this, m); } }
  members(RTCStatsReport.prototype, {
    get size() { return rmap(this).size; },
    entries() { return rmap(this).entries(); },
    forEach(callback, thisArg = undefined) {
      const m = rmap(this);
      if (typeof callback !== 'function') throw new TypeError(execMsg('forEach', 'RTCStatsReport', 'The callback provided as parameter 1 is not a function.'));
      m.forEach((v, k) => apply(callback, thisArg, [v, k, this]));
    },
    get(key) { needExec(arguments, 1, 'get', 'RTCStatsReport'); return rmap(this).get(String(key)); },
    has(key) { needExec(arguments, 1, 'has', 'RTCStatsReport'); return rmap(this).has(String(key)); },
    keys() { return rmap(this).keys(); },
    values() { return rmap(this).values(); },
  });
  define(RTCStatsReport.prototype, Symbol.iterator, RTCStatsReport.prototype.entries);
  iface(RTCStatsReport, 'RTCStatsReport');
  const report = (entries) => new RTCStatsReport(KEY, new Map(entries.sort((a, b) => (a.id < b.id ? -1 : a.id > b.id ? 1 : 0)).map((e) => [e.id, e])));

  // ---------------------------------------------------------------- transports
  const TRANSPORTS = new WeakMap();
  const tr = (o) => TRANSPORTS.get(o) || invalid();
  class RTCIceTransport extends EventTarget { constructor(k, s) { if (k !== KEY) illegal(); super(); TRANSPORTS.set(this, s); } }
  members(RTCIceTransport.prototype, {
    get role() { return tr(this).role; },
    get state() { return tr(this).state; },
    get gatheringState() { return tr(this).gatheringState; },
    getLocalCandidates() { const s = tr(this); return s.getCandidates ? s.getCandidates() : []; },
    getLocalParameters() { const s = tr(this); return s.local ? Object.assign({}, s.local) : null; },
    getRemoteCandidates() { tr(this); return []; },
    getRemoteParameters() { tr(this); return null; },
    getSelectedCandidatePair() { tr(this); return null; },
  });
  handlers(RTCIceTransport.prototype, ['statechange', 'gatheringstatechange', 'selectedcandidatepairchange']);
  iface(RTCIceTransport, 'RTCIceTransport');
  class RTCDtlsTransport extends EventTarget { constructor(k, s) { if (k !== KEY) illegal(); super(); TRANSPORTS.set(this, s); } }
  members(RTCDtlsTransport.prototype, {
    get iceTransport() { return tr(this).ice; },
    get state() { return tr(this).state; },
    getRemoteCertificates() { tr(this); return []; },
  });
  handlers(RTCDtlsTransport.prototype, ['statechange', 'error']);
  iface(RTCDtlsTransport, 'RTCDtlsTransport');
  class RTCSctpTransport extends EventTarget { constructor(k, s) { if (k !== KEY) illegal(); super(); TRANSPORTS.set(this, s); } }
  members(RTCSctpTransport.prototype, {
    get transport() { return tr(this).dtls; },
    get state() { return tr(this).state; },
    get maxMessageSize() { return tr(this).maxMessageSize; },
    get maxChannels() { return tr(this).maxChannels; },
  });
  handlers(RTCSctpTransport.prototype, ['statechange']);
  iface(RTCSctpTransport, 'RTCSctpTransport');

  // ---------------------------------------------------------------- RTCDTMFSender
  const DTMF = new WeakMap();
  class RTCDTMFSender extends EventTarget { constructor(k) { if (k !== KEY) illegal(); super(); DTMF.set(this, { toneBuffer: '' }); } }
  members(RTCDTMFSender.prototype, {
    get canInsertDTMF() { DTMF.get(this) || invalid(); return false; },
    get toneBuffer() { return (DTMF.get(this) || invalid()).toneBuffer; },
    insertDTMF(tones, duration = 100, interToneGap = 70) {
      DTMF.get(this) || invalid();
      needExec(arguments, 1, 'insertDTMF', 'RTCDTMFSender');
      throw domError(execMsg('insertDTMF', 'RTCDTMFSender', "The 'canInsertDTMF' attribute is false: this sender cannot send DTMF."), 'InvalidStateError');
    },
  });
  handlers(RTCDTMFSender.prototype, ['tonechange']);
  iface(RTCDTMFSender, 'RTCDTMFSender');

  // ---------------------------------------------------------------- senders, receivers, transceivers
  const SENDERS = new WeakMap(), RECEIVERS = new WeakMap(), TRANSCEIVERS = new WeakMap();
  const snd = (o) => SENDERS.get(o) || invalid();
  const rcv = (o) => RECEIVERS.get(o) || invalid();
  const txv = (o) => TRANSCEIVERS.get(o) || invalid();
  const emptyReport = () => report([]);
  class RTCRtpSender { constructor(k, s) { if (k !== KEY) illegal(); SENDERS.set(this, s); } }
  members(RTCRtpSender.prototype, {
    get track() { return snd(this).track; },
    get transport() { return snd(this).pc.dtls; },
    get rtcpTransport() { snd(this); return null; },
    get dtmf() { return snd(this).dtmf; },
    createEncodedStreams() {
      snd(this);
      throw domError(execMsg('createEncodedStreams', 'RTCRtpSender', 'Encoded audio streams not requested at PC initialization'), 'InvalidStateError');
    },
    getParameters() {
      const s = snd(this);
      s.transactionId = uuid();
      return {
        codecs: [], headerExtensions: [], rtcp: { cname: s.pc.local ? s.pc.cname : '', reducedSize: false },
        encodings: [{ active: s.active, adaptivePtime: false, networkPriority: 'low', priority: 'low' }], transactionId: s.transactionId,
      };
    },
    getStats() {
      return promise(async () => {
        const s = snd(this);
        await task();
        return s.pc.networkICE && !s.pc.closed && sends(s.tx.currentDirection) ? statsOf(s.pc, this) : emptyReport();
      });
    },
    replaceTrack(withTrack) {
      return promise(() => {
        const s = snd(this);
        needExec(arguments, 1, 'replaceTrack', 'RTCRtpSender');
        if (withTrack !== null && !isTrack(withTrack)) throw new TypeError(execMsg('replaceTrack', 'RTCRtpSender', "parameter 1 is not of type 'MediaStreamTrack'."));
        if (withTrack && TRACKS.get(withTrack).kind !== s.kind) throw new TypeError('The track kind does not match the sender kind.');
        return enqueue(s.pc, 'replaceTrack', async () => {
          if (s.pc.closed || s.tx.stopping) throw domError('The sender is stopped.', 'InvalidStateError');
          await task();
          if (s.pc.closed || s.tx.stopping) throw domError('The sender is stopped.', 'InvalidStateError');
          s.track = withTrack;
          bindNetworkTrack(s.tx);
        });
      });
    },
    setParameters(parameters, setParameterOptions = undefined) {
      return promise(async () => {
        const s = snd(this);
        needExec(arguments, 1, 'setParameters', 'RTCRtpSender');
        if (!isObject(parameters)) throw new TypeError(execMsg('setParameters', 'RTCRtpSender', "The provided value is not of type 'RTCRtpSendParameters'."));
        if (s.pc.closed || s.tx.stopping) throw domError('The sender is stopped.', 'InvalidStateError');
        if (s.transactionId === null || parameters.transactionId !== s.transactionId) throw domError('Read-only field modified in setParameters().', 'InvalidModificationError');
        const encodings = parameters.encodings;
        if (!encodings || encodings.length !== 1) throw domError('Cannot change the number of encodings.', 'InvalidModificationError');
        const active = encodings[0].active;
        s.transactionId = null;
        await task();
        if (s.pc.closed || s.tx.stopping) throw domError('The sender is stopped.', 'InvalidStateError');
        s.active = active === undefined || !!active;
        bindNetworkTrack(s.tx);
      });
    },
    setStreams() {
      const s = snd(this);
      if (s.pc.closed) throw domError(execMsg('setStreams', 'RTCRtpSender', 'The RTCPeerConnection is closed.'), 'InvalidStateError');
      const list = Array.from(arguments, (v) => { if (!isStream(v)) throw new TypeError(execMsg('setStreams', 'RTCRtpSender', "parameter 1 is not of type 'MediaStream'.")); return v; });
      s.streams = list.map((ms) => STREAMS.get(ms).id);
      needNegotiation(s.pc);
    },
    get transform() { snd(this); return null; },
    set transform(v) { snd(this); },
  });
  statics(RTCRtpSender, { getCapabilities(kind) { needExec(arguments, 1, 'getCapabilities', 'RTCRtpSender'); const k = String(kind); return k === 'audio' || k === 'video' ? capabilities(k, false) : null; } });
  iface(RTCRtpSender, 'RTCRtpSender');
  class RTCRtpReceiver { constructor(k, s) { if (k !== KEY) illegal(); RECEIVERS.set(this, s); } }
  members(RTCRtpReceiver.prototype, {
    get track() { return rcv(this).track; },
    get transport() { return rcv(this).pc.dtls; },
    get rtcpTransport() { rcv(this); return null; },
    get playoutDelayHint() { return rcv(this).playoutDelayHint; },
    set playoutDelayHint(v) {
      const s = rcv(this);
      if (v === null) { s.playoutDelayHint = null; return; }
      const n = Number(v);
      if (!Number.isFinite(n)) throw new TypeError("Failed to set the 'playoutDelayHint' property on 'RTCRtpReceiver': The provided double value is non-finite.");
      if (n < 0 || n > 20) throw new TypeError(`Failed to set the 'playoutDelayHint' property on 'RTCRtpReceiver': playoutDelayHint ${n} is out of range [0, 20]`);
      s.playoutDelayHint = n;
    },
    createEncodedStreams() {
      rcv(this);
      throw domError(execMsg('createEncodedStreams', 'RTCRtpReceiver', 'Encoded audio streams not requested at PC initialization'), 'InvalidStateError');
    },
    getContributingSources() { rcv(this); return []; },
    getParameters() {
      const s = rcv(this);
      return { codecs: [], headerExtensions: [], rtcp: { reducedSize: false }, encodings: s.tx.remoteKnown ? [{}] : [] };
    },
    getStats() {
      return promise(async () => {
        const s = rcv(this);
        await task();
        return s.pc.networkICE && !s.pc.closed && !s.tx.stopped ? statsOf(s.pc, this) : emptyReport();
      });
    },
    getSynchronizationSources() { rcv(this); return []; },
    get jitterBufferTarget() { return rcv(this).jitterBufferTarget; },
    set jitterBufferTarget(v) {
      const s = rcv(this);
      if (v === null) { s.jitterBufferTarget = null; return; }
      const n = Number(v);
      if (!Number.isFinite(n)) throw new TypeError("Failed to set the 'jitterBufferTarget' property on 'RTCRtpReceiver': The provided double value is non-finite.");
      if (n < 0 || n > 4000) throw new RangeError(`Failed to set the 'jitterBufferTarget' property on 'RTCRtpReceiver': jitterBufferTarget is out of expected range 0 to 4000 ms`);
      s.jitterBufferTarget = n;
    },
    get transform() { rcv(this); return null; },
    set transform(v) { rcv(this); },
  });
  statics(RTCRtpReceiver, { getCapabilities(kind) { needExec(arguments, 1, 'getCapabilities', 'RTCRtpReceiver'); const k = String(kind); return k === 'audio' || k === 'video' ? capabilities(k, true) : null; } });
  iface(RTCRtpReceiver, 'RTCRtpReceiver');
  const DIRECTIONS = ['sendrecv', 'sendonly', 'recvonly', 'inactive', 'stopped'];
  class RTCRtpTransceiver { constructor(k, s) { if (k !== KEY) illegal(); TRANSCEIVERS.set(this, s); } }
  members(RTCRtpTransceiver.prototype, {
    get mid() { return txv(this).mid; },
    get sender() { return txv(this).sender; },
    get receiver() { return txv(this).receiver; },
    get stopped() { return txv(this).stopped; },
    get direction() { return txv(this).direction; },
    set direction(v) {
      const s = txv(this);
      const d = String(v);
      if (!DIRECTIONS.includes(d)) return;
      if (d === 'stopped') throw new TypeError("Failed to set the 'direction' property on 'RTCRtpTransceiver': The provided value 'stopped' is not an allowed value.");
      if (s.stopping) throw domError("Failed to set the 'direction' property on 'RTCRtpTransceiver': Cannot set direction on a stopped transceiver.", 'InvalidStateError');
      if (s.pc.closed) throw domError("Failed to set the 'direction' property on 'RTCRtpTransceiver': The peer connection is closed.", 'InvalidStateError');
      if (s.direction === d) return;
      s.direction = d;
      needNegotiation(s.pc);
    },
    get currentDirection() { return txv(this).currentDirection; },
    getHeaderExtensionsToNegotiate() { const s = txv(this); return EXT[s.kind].map((uri) => ({ direction: 'sendrecv', uri })); },
    getNegotiatedHeaderExtensions() {
      const s = txv(this);
      const neg = s.currentDirection ? new Set(s.extensions || []) : new Set();
      return EXT[s.kind].map((uri) => ({ direction: neg.has(uri) ? 'sendrecv' : 'stopped', uri }));
    },
    setCodecPreferences(codecs) {
      const s = txv(this);
      needExec(arguments, 1, 'setCodecPreferences', 'RTCRtpTransceiver');
      if (!isObject(codecs)) throw new TypeError(execMsg('setCodecPreferences', 'RTCRtpTransceiver', "The provided value cannot be converted to a sequence."));
      const list = Array.from(codecs);
      const known = capabilities(s.kind, true).codecs.concat(capabilities(s.kind, false).codecs);
      for (const c of list) {
        if (!isObject(c) || !known.some((k) => k.mimeType.toLowerCase() === String(c.mimeType).toLowerCase())) {
          throw domError(execMsg('setCodecPreferences', 'RTCRtpTransceiver', 'Invalid codec preferences: Missing codec from codec capabilities.'), 'InvalidModificationError');
        }
      }
    },
    setHeaderExtensionsToNegotiate(extensions) {
      txv(this);
      needExec(arguments, 1, 'setHeaderExtensionsToNegotiate', 'RTCRtpTransceiver');
    },
    stop() {
      const s = txv(this);
      if (s.pc.closed) throw domError(execMsg('stop', 'RTCRtpTransceiver', 'The peer connection is closed.'), 'InvalidStateError');
      if (s.stopping) return;
      s.stopping = true;
      s.direction = 'stopped';
      bindNetworkTrack(s);
      endTrack(s.receiver.track);
      needNegotiation(s.pc);
    },
  });
  iface(RTCRtpTransceiver, 'RTCRtpTransceiver');

  // newTransceiver adds a transceiver of kind to pc, sending track.
  const newTransceiver = (pc, kind, direction, track, streams) => {
    const ts = { pc, kind, mid: null, pmid: null, direction, currentDirection: null, stopped: false, stopping: false, extensions: null };
    const rtrack = newTrack(MediaStreamTrack, { kind, id: uuid(), label: `remote ${kind}`, muted: true });
    ts.sender = new RTCRtpSender(KEY, {
      pc, kind, track, streams: streams || [], ssrc: u32(), rtxSsrc: kind === 'video' ? u32() : 0, trackId: track ? TRACKS.get(track).id : uuid(),
      dtmf: kind === 'audio' ? new RTCDTMFSender(KEY) : null, transactionId: null, tx: ts, active: true,
    });
    ts.receiver = new RTCRtpReceiver(KEY, { pc, track: rtrack, playoutDelayHint: null, jitterBufferTarget: null });
    const t = new RTCRtpTransceiver(KEY, ts);
    RECEIVERS.get(ts.receiver).tx = ts;
    pc.transceivers.push(t);
    return t;
  };

  // ---------------------------------------------------------------- RTCDataChannel
  const CHANNELS = new WeakMap();
  const ch = (o) => CHANNELS.get(o) || invalid();
  class RTCDataChannel extends EventTarget { constructor(k, s) { if (k !== KEY) illegal(); super(); CHANNELS.set(this, s); } }
  members(RTCDataChannel.prototype, {
    get label() { return ch(this).label; },
    get ordered() { return ch(this).ordered; },
    get maxPacketLifeTime() { return ch(this).maxPacketLifeTime; },
    get maxRetransmits() { return ch(this).maxRetransmits; },
    get protocol() { return ch(this).protocol; },
    get negotiated() { return ch(this).negotiated; },
    get id() { return ch(this).id; },
    get readyState() { return ch(this).readyState; },
    get bufferedAmount() { ch(this); return 0; },
    get bufferedAmountLowThreshold() { return ch(this).lowThreshold; },
    set bufferedAmountLowThreshold(v) { ch(this).lowThreshold = Number(v) >>> 0; },
    get binaryType() { return ch(this).binaryType; },
    set binaryType(v) { const s = ch(this); const t = String(v); if (t === 'blob' || t === 'arraybuffer') s.binaryType = t; },
    get reliable() { const s = ch(this); return s.maxPacketLifeTime === null && s.maxRetransmits === null; },
    close() {
      const s = ch(this);
      if (s.readyState === 'closing' || s.readyState === 'closed') return;
      s.readyState = 'closing';
      later(() => { s.readyState = 'closed'; fire(this, new Event('close')); });
    },
    send(data) {
      const s = ch(this);
      needExec(arguments, 1, 'send', 'RTCDataChannel');
      if (s.readyState !== 'open') throw domError(execMsg('send', 'RTCDataChannel', "RTCDataChannel.readyState is not 'open'"), 'InvalidStateError');
    },
  });
  handlers(RTCDataChannel.prototype, ['open', 'bufferedamountlow', 'error', 'closing', 'close', 'message']);
  iface(RTCDataChannel, 'RTCDataChannel');

  // ---------------------------------------------------------------- RTCPeerConnection
  const PCS = new WeakMap();
  const pcs = (o) => PCS.get(o) || invalid();
  const POLICIES = {
    bundlePolicy: [['balanced', 'max-compat', 'max-bundle'], 'RTCBundlePolicy'],
    iceTransportPolicy: [['relay', 'all'], 'RTCIceTransportPolicy'],
    rtcpMuxPolicy: [['require'], 'RTCRtcpMuxPolicy'],
  };
  // readConfiguration validates an RTCConfiguration as Chrome does.
  const readConfiguration = (cfg, where, base) => {
    const o = dictionary(cfg, 'RTCConfiguration', where);
    const read = (k) => `${where}Failed to read the '${k}' property from 'RTCConfiguration': `;
    const r = base ? Object.assign({}, base) : { bundlePolicy: 'balanced', certificates: [], iceCandidatePoolSize: 0, iceServers: [], iceTransportPolicy: 'all', rtcpMuxPolicy: 'require', encodedInsertableStreams: false, alwaysNegotiateDataChannels: false };
    for (const [k, [values, type]] of Object.entries(POLICIES)) if (o[k] !== undefined) r[k] = enumValue(o[k], values, type, read(k));
    if (o.iceCandidatePoolSize !== undefined) r.iceCandidatePoolSize = enforce(o.iceCandidatePoolSize, 255, 'octet', read('iceCandidatePoolSize'));
    if (o.certificates !== undefined && !base) {
      r.certificates = Array.from(o.certificates, (c) => { if (!CERTS.has(c)) throw new TypeError(`${read('certificates')}Failed to convert value to 'RTCCertificate'.`); return c; });
      for (const c of r.certificates) if (CERTS.get(c).expires <= Date.now()) throw domError(`${where}Expired certificate(s).`, 'InvalidAccessError');
    }
    if (o.encodedInsertableStreams !== undefined && !base) r.encodedInsertableStreams = !!o.encodedInsertableStreams;
    if (N.rtcOpenICE && r.encodedInsertableStreams) throw domError('Encoded media transforms are unavailable.', 'NotSupportedError');
    if (o.iceServers !== undefined) {
      if (!isObject(o.iceServers)) throw new TypeError(`${read('iceServers')}The provided value cannot be converted to a sequence.`);
      r.iceServers = Array.from(o.iceServers, (srv) => {
        if (!isObject(srv) || srv.urls === undefined) throw new TypeError(`${where}Malformed RTCIceServer`);
        const urls = typeof srv.urls === 'string' || !isObject(srv.urls) ? [String(srv.urls)] : Array.from(srv.urls, String);
        const username = srv.username === undefined ? '' : String(srv.username), credential = srv.credential === undefined ? '' : String(srv.credential);
        for (const u of urls) {
          const m = /^(stuns?|turns?):(.*)$/i.exec(u);
          if (!m) throw domError(`${where}'${u}' is not a valid stun or turn URL.`, 'SyntaxError');
          if (!m[2] || /^[?:]/.test(m[2])) throw domError(`${where}ICE server parsing failed: Invalid transport parameter in ICE URI`, 'SyntaxError');
          if (/^turns?$/i.test(m[1]) && (srv.username === undefined || srv.credential === undefined)) {
            throw domError(`${where}Both username and credential are required when the URL scheme is "turn" or "turns".`, 'InvalidAccessError');
          }
        }
        return { credential, urls, username };
      });
    }
    return r;
  };
  const configurationOf = (c) => ({
    alwaysNegotiateDataChannels: c.alwaysNegotiateDataChannels, bundlePolicy: c.bundlePolicy, certificates: c.certificates.map((x) => new RTCCertificate(KEY, CERTS.get(x))),
    encodedInsertableStreams: c.encodedInsertableStreams, iceCandidatePoolSize: c.iceCandidatePoolSize,
    iceServers: c.iceServers.map((s) => ({ credential: s.credential, urls: s.urls.slice(), username: s.username })),
    iceTransportPolicy: c.iceTransportPolicy, rtcpMuxPolicy: c.rtcpMuxPolicy,
  });

  class RTCPeerConnection extends EventTarget {
    constructor(configuration = undefined) {
      const cfg = readConfiguration(configuration, ctorMsg('RTCPeerConnection', ''));
      super();
      const credentials = newICECredentials();
      const s = {
        self: this, cfg, closed: false, signalingState: 'stable', iceGatheringState: 'new', iceConnectionState: 'new', connectionState: 'new',
        local: null, remote: null, pendingLocal: null, currentLocal: null, pendingRemote: null, currentRemote: null,
        transceivers: [], channels: [], sections: [], dataSection: null, sid: sessionId(), version: 1,
        ...credentials, stableCredentials: credentials, cname: randomString(16), extIds: new Map(),
        negotiationNeeded: false, negotiationQueued: false, lastOffer: null, lastAnswer: null, dtls: null, ice: null, sctp: null,
        dtlsRole: null, localStreams: [], channelSeq: 0, chain: Promise.resolve(), operations: 0,
      };
      s.certificate = cfg.certificates.length ? Promise.resolve(cfg.certificates[0]) : makeCertificate(0, MONTH);
      s.certificate.catch(() => {});
      PCS.set(this, s);
    }
  }
  // enqueue runs fn after the connection's earlier operations (its
  // operations chain).
  const enqueue = (s, method, fn) => {
    if (s.closed) return Promise.reject(closedError(method));
    s.operations++;
    const p = s.chain.then(fn);
    const finish = () => {
      s.operations--;
      scheduleNegotiation(s);
    };
    s.chain = p.then(finish, finish);
    return p;
  };
  const closedError = (method) => domError(execMsg(method, 'RTCPeerConnection', "The RTCPeerConnection's signalingState is 'closed'."), 'InvalidStateError');
  const checkOpen = (s, method) => { if (s.closed) throw closedError(method); };
  const needNegotiation = (s) => {
    s.negotiationNeeded = true;
    scheduleNegotiation(s);
  };
  const canNegotiate = (s) => !s.closed && !s.operations && s.negotiationNeeded &&
    !s.negotiationFired && s.signalingState === 'stable';
  const scheduleNegotiation = (s) => {
    if (!canNegotiate(s) || s.negotiationQueued) return;
    s.negotiationQueued = true;
    later(() => {
      s.negotiationQueued = false;
      if (!canNegotiate(s)) return;
      s.negotiationFired = true;
      fire(s.self, new Event('negotiationneeded'));
    });
  };
  const setSignaling = (s, state) => {
    if (s.signalingState === state) return;
    s.signalingState = state;
    fire(s.self, new Event('signalingstatechange'));
  };
  // extId gives a header extension its id in this connection: the one it
  // has, else its place in the default list if free, else the highest
  // free one (as libwebrtc).
  const extId = (s, uri, preferred) => {
    if (s.extIds.has(uri)) return s.extIds.get(uri);
    const used = new Set(s.extIds.values());
    let id = preferred;
    if (used.has(id)) for (id = 14; id > 0 && used.has(id); id--);
    s.extIds.set(uri, id);
    return id;
  };
  const fingerprintOf = (cert) => CERTS.get(cert).fingerprint;
  // mediaSection writes a transceiver's m-section.
  const mediaSection = (s, t, mid, cert, setup, offer, credentials) => {
    const ts = TRANSCEIVERS.get(t), sn = SENDERS.get(ts.sender);
    const dir = ts.direction === 'stopped' ? 'inactive' : ts.direction;
    const list = offer ? codecsFor(ts.kind, dir) : offer === false && ts.answerCodecs ? ts.answerCodecs : codecsFor(ts.kind, dir);
    const out = [`m=${ts.kind} ${ts.stopping ? 0 : 9} UDP/TLS/RTP/SAVPF ${payloads(list).join(' ')}`, 'c=IN IP4 0.0.0.0', 'a=rtcp:9 IN IP4 0.0.0.0',
      `a=ice-ufrag:${credentials.ufrag}`, `a=ice-pwd:${credentials.pwd}`, 'a=ice-options:trickle', `a=fingerprint:sha-256 ${fingerprintOf(cert)}`, `a=setup:${setup}`, `a=mid:${mid}`];
    const exts = offer === false && ts.answerExts ? ts.answerExts : EXT[ts.kind].map((uri, i) => [extId(s, uri, i + 1), uri]);
    for (const [id, uri] of exts) out.push(`a=extmap:${id} ${uri}`);
    const wire = offer === false ? ts.answerDirection : dir;
    out.push(`a=${wire}`);
    const streams = sn.streams.length ? sn.streams : ['-'];
    if (sends(wire)) for (const id of streams) out.push(`a=msid:${id} ${sn.trackId}`);
    out.push('a=rtcp-mux', 'a=rtcp-rsize', 'a=rtcp-xr:rcvr-rtt=all');
    for (const c of list) codecLines(out, c, ts.kind);
    if (sends(wire)) {
      const msid = `${streams[0]} ${sn.trackId}`;
      if (ts.kind === 'video' && !N.rtcOpenICE) {
        out.push(`a=ssrc-group:FID ${sn.ssrc} ${sn.rtxSsrc}`);
        for (const x of [sn.ssrc, sn.rtxSsrc]) out.push(`a=ssrc:${x} cname:${s.cname}`, `a=ssrc:${x} msid:${msid}`);
      } else out.push(`a=ssrc:${sn.ssrc} cname:${s.cname}`, `a=ssrc:${sn.ssrc} msid:${msid}`);
    }
    return out;
  };
  const dataSection = (credentials, mid, cert, setup) => ['m=application 9 UDP/DTLS/SCTP webrtc-datachannel', 'c=IN IP4 0.0.0.0',
    `a=ice-ufrag:${credentials.ufrag}`, `a=ice-pwd:${credentials.pwd}`, 'a=ice-options:trickle', `a=fingerprint:sha-256 ${fingerprintOf(cert)}`,
    `a=setup:${setup}`, `a=mid:${mid}`, 'a=sctp-port:5000', 'a=max-message-size:262144'];
  const sessionHead = (s, mids, streams) => {
    const out = ['v=0', `o=- ${s.sid} ${++s.version} IN IP4 127.0.0.1`, 's=-', 't=0 0'];
    if (mids.length) out.push(`a=group:BUNDLE ${mids.join(' ')}`);
    out.push('a=extmap-allow-mixed', `a=msid-semantic: WMS${streams.map((id) => ' ' + id).join('')}`);
    return out;
  };
  const streamIds = (s) => {
    const ids = [];
    for (const t of s.transceivers) {
      const ts = TRANSCEIVERS.get(t);
      if (sends(ts.direction)) for (const id of SENDERS.get(ts.sender).streams) if (!ids.includes(id)) ids.push(id);
    }
    return ids;
  };
  // buildOffer writes an offer: the m-sections negotiated before, then
  // new transceivers, then a data section if a channel needs one.
  const buildOffer = (s, cert, credentials = s) => {
    let next = 0;
    for (const sec of s.sections) next = Math.max(next, Number(sec.mid) + 1);
    const sections = s.sections.slice();
    for (const t of s.transceivers) {
      const ts = TRANSCEIVERS.get(t);
      if (ts.stopped || sections.some((x) => x.t === t)) continue;
      if (ts.pmid === null) ts.pmid = String(next++);
      sections.push({ t, mid: ts.pmid });
    }
    if (!sections.some((x) => x.data) && (s.channels.length || s.cfg.alwaysNegotiateDataChannels)) {
      if (s.dataPmid === undefined) s.dataPmid = String(next++);
      sections.push({ data: true, mid: s.dataPmid });
    }
    const body = [];
    for (const sec of sections) body.push(...(sec.data ? dataSection(credentials, sec.mid, cert, 'actpass') : mediaSection(s, sec.t, sec.mid, cert, 'actpass', true, credentials)));
    return { sdp: sessionHead(s, sections.filter((x) => !(x.t && TRANSCEIVERS.get(x.t).stopping)).map((x) => x.mid), streamIds(s)).concat(body).join('\r\n') + '\r\n', sections };
  };
  // buildAnswer answers the remote offer's m-sections in its order.
  const buildAnswer = (s, cert, credentials) => {
    const remote = s.remoteParsed;
    const body = [];
    const accepted = [];
    for (const sec of remote.sections) {
      const kind = kindOf(sec);
      if (!N.rtcOpenICE && kind === 'data' && sec.port !== 0 && sec.proto.includes('SCTP')) {
        body.push(...dataSection(credentials, sec.mid, cert, 'active'));
        accepted.push(sec.mid);
        continue;
      }
      const t = sec.transceiver;
      if (!t || sec.port === 0) {
        body.push(`m=${sec.media} 0 ${sec.proto} ${sec.fmts.join(' ') || '0'}`, 'c=IN IP4 0.0.0.0', `a=mid:${sec.mid}`);
        continue;
      }
      const ts = TRANSCEIVERS.get(t);
      ts.answerDirection = intersect(ts.direction === 'stopped' ? 'inactive' : ts.direction, REVERSE[sec.dir]);
      const ours = N.rtcOpenICE ? codecsFor(ts.kind, ts.answerDirection) :
        codecsFor(ts.kind, 'recvonly').concat(codecsFor(ts.kind, 'sendrecv'));
      const list = [];
      for (const pt of sec.fmts) {
        const enc = (sec.rtpmap.get(pt) || (N.rtcOpenICE && ts.kind === 'audio' && pt === '0' ? 'PCMU/8000' : '')).split('/');
        const fmtp = sec.fmtp.get(pt);
        const c = ours.find((x) => x.name.toLowerCase() === (enc[0] || '').toLowerCase() && String(x.clock) === enc[1] && (
          N.rtcOpenICE ? x.name === 'opus' || x.name === 'PCMU' || /(?:^|;)\s*packetization-mode=1(?:;|$)/.test(fmtp || '') &&
            /(?:^|;)\s*profile-level-id=42(?:e0|c0|00)[0-9a-f]{2}(?:;|$)/i.test(fmtp || '') :
          x.fmtp === undefined || x.name === 'red' || fmtp === undefined || x.fmtp === fmtp));
        if (c && !list.some((x) => x.pt === Number(pt))) {
          const rtx = [...sec.fmtp].find(([, v]) => v === `apt=${pt}`);
          list.push(Object.assign({}, c, { pt: Number(pt), rtx: c.rtx === undefined ? undefined : rtx ? Number(rtx[0]) : undefined, fb: N.rtcOpenICE ? (c.fb || []).filter((f) => hasFeedback(sec, pt, f)) : c.fb, fmtp: fmtp !== undefined ? fmtp : c.fmtp }));
        }
      }
      if (N.rtcOpenICE && !list.length) {
        ts.answerDirection = 'inactive';
        body.push(`m=${sec.media} 0 ${sec.proto} ${sec.fmts[0] || '0'}`, 'c=IN IP4 0.0.0.0', `a=mid:${sec.mid}`, 'a=inactive');
        continue;
      }
      if (N.rtcOpenICE && ts.kind === 'audio' && !list.some((codec) => codec.name === 'opus')) {
        // PCMU is available for sending only. Avoid agreeing to receive
        // an audio stream whose payload the native player cannot decode.
        ts.answerDirection = intersect(ts.answerDirection, 'sendonly');
      }
      ts.answerCodecs = list.length ? list : codecsFor(ts.kind, 'recvonly');
      const known = new Set(EXT[ts.kind]);
      ts.answerExts = sec.extmap.filter(([, uri]) => known.has(uri)).map(([id, uri]) => [Number(id), uri]);
      body.push(...mediaSection(s, t, sec.mid, cert, 'active', false, credentials));
      accepted.push(sec.mid);
    }
    const bundle = remote.bundle.filter((m) => accepted.includes(m));
    return sessionHead(s, bundle, streamIds(s)).concat(body).join('\r\n') + '\r\n';
  };
  // ensureTransports makes the bundled transport (and the SCTP one when a
  // data section is negotiated) on the first description set.
  const ensureTransports = (s, hasData, role) => {
    if (!s.dtls) {
      s.ice = new RTCIceTransport(KEY, { role: null, state: 'new', gatheringState: 'new' });
      s.dtls = new RTCDtlsTransport(KEY, { ice: s.ice, state: 'new' });
      s.iceRole = role;
    }
    if (hasData && !s.sctp) s.sctp = new RTCSctpTransport(KEY, { dtls: s.dtls, state: 'connecting', maxMessageSize: Infinity, maxChannels: null });
  };
  const iceSection = (parsed) => parsed && (parsed.sections.find((m) => m.port && m.ufrag && m.pwd && m.mid === parsed.bundle[0]) ||
    parsed.sections.find((m) => m.port && m.ufrag && m.pwd));
  const sameCredentials = (a, b) => a && b && a.ufrag === b.ufrag && a.pwd === b.pwd;
  const remoteRestart = (s) => {
    const stable = iceSection(s.stableRemoteParsed), remote = iceSection(s.remoteParsed);
    return stable && remote && !sameCredentials(stable, remote);
  };
  const awaitingICE = (s) => s.signalingState === 'have-local-offer' ||
    s.signalingState === 'have-remote-offer' && remoteRestart(s);
  const configureRemoteICE = (s) => {
    if (s.closed || !s.networkICE || !s.iceGeneration || !s.remoteParsed || awaitingICE(s)) return;
    const section = iceSection(s.remoteParsed);
    if (!section) return;
    s.networkICE.remote(section.ufrag, section.pwd, !!s.remoteParsed.iceLite);
    for (const media of s.remoteParsed.sections) {
      if (media.port && sameCredentials(section, media)) {
        for (const candidate of media.candidates) s.networkICE.candidate(candidate);
      }
    }
  };
  // A sender can change or stop its source even with another offer pending.
  // Use the last negotiated media parameters until the next answer.
  const bindNetworkTrack = (ts) => {
    const m = ts.media;
    if (!m || ts.pc.closed || !ts.pc.networkICE) return;
    const sn = SENDERS.get(ts.sender);
    const send = !ts.stopping && m.sending && sn.active && sn.track && TRACKS.get(sn.track).source;
    ts.pc.networkICE.media(m.config, ts.stopping ? null : m.receive, send || null);
  };
  const mediaPayloads = (kind, section) => {
    const name = kind === 'audio' ? 'opus/' : 'h264/';
    return section.fmts.filter((pt) => (section.rtpmap.get(pt) || '').toLowerCase().startsWith(name));
  };
  const midExtension = (section) => Number(section.extmap.find(([, uri]) => uri === 'urn:ietf:params:rtp-hdrext:sdes:mid')?.[0] || 0);
  const discardEarlyReceiver = (ts) => {
    if (!ts.media?.provisional) return;
    ts.media.receive = null;
    bindNetworkTrack(ts);
    ts.media = null;
    const track = TRACKS.get(rcv(ts.receiver).track);
    if (!ts.receiving) {
      track.source = null;
      track.muted = true;
    }
  };
  // Early media uses the last negotiated BUNDLE transport. New receivers
  // can only bind to RTP that identifies their MID on that transport.
  const prepareEarlyReceivers = (s, offer) => {
    if (!s.networkICE || !N.rtcRemoteSource || !s.stableICE || s.iceGeneration !== s.stableICE) return;
    const bundle = iceSection(offer);
    const remote = iceSection(s.stableRemoteParsed);
    if (!bundle || bundle.mid !== s.stableICE.section.mid || bundle.mid !== remote?.mid ||
        !offer.bundle.includes(bundle.mid) || !s.stableRemoteParsed.bundle.includes(bundle.mid)) return;
    for (const { t, mid } of s.offerSections) {
      if (!t || s.sections.some((sec) => sec.t === t)) continue;
      const ts = TRANSCEIVERS.get(t);
      const section = offer.sections.find((sec) => sec.mid === mid);
      if (!section?.port || kindOf(section) !== ts.kind || !sends(REVERSE[section.dir]) || ts.stopping ||
          !offer.bundle.includes(mid) || !sameCredentials(bundle, section)) continue;
      const payloads = mediaPayloads(ts.kind, section).map(Number);
      const midExt = midExtension(section);
      if (!Number.isInteger(midExt) || midExt < 1 || midExt > 255 || !payloads.length) continue;
      const track = TRACKS.get(rcv(ts.receiver).track);
      track.source ||= N.rtcRemoteSource(ts.kind);
      const config = stringify({ mid, kind: ts.kind, midExt, requireMID: true, payloads,
        sendPayload: -1, sendPCMU: -1, sendSSRC: SENDERS.get(ts.sender).ssrc, cname: s.cname });
      ts.media = { config, sending: false, receive: track.source, codecSection: section, provisional: true };
      bindNetworkTrack(ts);
    }
  };
  const syncNetworkMedia = (s) => {
    if (s.closed || !s.networkICE || !s.local || !s.remoteParsed || s.signalingState !== 'stable') return;
    const local = parseSDP(s.local.sdp, 'setLocalDescription');
    for (const t of s.transceivers) {
      const ts = TRANSCEIVERS.get(t), sn = SENDERS.get(ts.sender);
      if (ts.stopped) continue;
      const offer = s.remoteParsed.sections.find((sec) => sec.mid === ts.mid);
      const answer = local.sections.find((sec) => sec.mid === ts.mid);
      if (!offer || !answer) {
        discardEarlyReceiver(ts);
        continue;
      }
      const track = RECEIVERS.get(ts.receiver).track;
      const state = TRACKS.get(track);
      const payloads = mediaPayloads(ts.kind, answer).filter((pt) => offer.fmts.includes(pt)).map(Number);
      const accepted = offer.port !== 0 && answer.port !== 0;
      const sending = accepted && sends(ts.currentDirection);
      const receiving = accepted && (ts.currentDirection === 'recvonly' || ts.currentDirection === 'sendrecv');
      const pcmu = ts.kind === 'audio' && sending ? answer.fmts.find((pt) => offer.fmts.includes(pt) &&
        ((answer.rtpmap.get(pt) || '').toLowerCase().startsWith('pcmu/') || pt === '0')) : undefined;
      const feedback = (kind) => answer.fmts.filter((pt) => payloads.includes(Number(pt)) &&
        hasFeedback(offer, pt, kind) && hasFeedback(answer, pt, kind)).map(Number);
      const nacks = ts.kind === 'video' ? feedback('nack') : [];
      const config = stringify({ mid: ts.mid, kind: ts.kind, midExt: midExtension(offer),
        payloads, remoteSSRCs: offer.ssrcs, sendPayload: sending && payloads.length ? payloads[0] : -1,
        sendPCMU: pcmu === undefined ? -1 : Number(pcmu), sendSSRC: sn.ssrc, cname: s.cname,
        nackPayloads: nacks, sendNACK: nacks.includes(payloads[0]), pliPayloads: ts.kind === 'video' ? feedback('nack pli') : [],

      });
      if (!receiving) discardEarlyReceiver(ts);
      ts.media = { config, sending, receive: receiving && state.source || null, codecSection: s.local.type === 'offer' ? offer : answer };
      bindNetworkTrack(ts);
    }
  };
  const startNetworkDTLS = (s) => {
    const network = s.networkICE, role = s.dtlsRole;
    if (s.closed || !network || s.dtlsStarted || !['connected', 'completed'].includes(s.iceConnectionState) ||
        !role || !s.stableRemoteParsed || s.iceGeneration !== s.stableICE) return;
    const section = s.stableRemoteParsed.sections.find((m) => m.port && m.fingerprint);
    const fp = section && /^sha-256\s+((?:[0-9a-f]{2}:){31}[0-9a-f]{2})$/i.exec(section.fingerprint);
    if (!fp) return;
    s.dtlsStarted = true;
    syncNetworkMedia(s);
    TRANSPORTS.get(s.dtls).state = 'connecting';
    fire(s.dtls, new Event('statechange'));
    s.certificate.then((cert) => {
      if (s.closed || s.networkICE !== network) return;
      const state = CERTS.get(cert);
      network.secure(fp[1], state.key, state.der, role === 'client');
    });
  };
  const localWithICE = (s, description) => {
    const gen = description === s.local ? s.iceGeneration : description === s.currentLocal ? s.stableICE : null;
    if (!description || !gen || !gen.lines.length) return description;
    const lines = description.sdp.trimEnd().split('\r\n');
    const start = lines.indexOf('a=mid:' + gen.section.mid);
    if (start === -1) return description;
    let end = lines.findIndex((line, index) => index > start && line.startsWith('m='));
    if (end === -1) end = lines.length;
    lines.splice(end, 0, ...gen.lines.filter((line) => !lines.includes(line)));
    return newDesc(description.type, lines.join('\r\n') + '\r\n');
  };
  // Keep trickled attributes with the parsed ICE generation. A fresh
  // snapshot preserves the description a caller previously obtained.
  const remoteWithICE = (description, parsed) => {
    if (!description || !parsed?.sections.some((sec) => sec.trickled?.size)) return description;
    const blocks = description.sdp.trimEnd().split(/\r?\n(?=m=)/);
    for (let i = 0; i < parsed.sections.length; i++) {
      const additions = parsed.sections[i].trickled;
      if (additions?.size) blocks[i + 1] += '\r\n' + [...additions].join('\r\n');
    }
    return newDesc(description.type, blocks.join('\r\n').replace(/\r?\n/g, '\r\n') + '\r\n');
  };
  const gatheringState = (s, value) => {
    if (s.closed || s.iceGatheringState === value) return;
    TRANSPORTS.get(s.ice).gatheringState = value;
    s.iceGatheringState = value;
    fire(s.ice, new Event('gatheringstatechange'));
    fire(s.self, new Event('icegatheringstatechange'));
  };
  const connectionState = (s, value) => {
    const ice = TRANSPORTS.get(s.ice);
    if (ice.state !== value) {
      ice.state = value;
      s.iceConnectionState = value;
      fire(s.ice, new Event('statechange'));
      fire(s.self, new Event('iceconnectionstatechange'));
    }
    if (s.closed) return;
    const dtls = TRANSPORTS.get(s.dtls).state;
    const connected = value === 'completed' || value === 'connected';
    const state = dtls === 'failed' ? 'failed' : value === 'checking' || connected && dtls !== 'connected' ? 'connecting' : connected ? 'connected' : value;
    if (state !== s.connectionState) {
      s.connectionState = state;
      fire(s.self, new Event('connectionstatechange'));
    }
  };
  const localCandidate = (s, gen, value, relayProtocol) => {
    const candidate = new RTCIceCandidate({candidate: value, sdpMid: gen.section.mid,
      sdpMLineIndex: gen.index, usernameFragment: gen.section.ufrag});
    if (value) {
      if (relayProtocol) CANDS.get(candidate).relayProtocol = relayProtocol;
      gen.candidates.push(candidate);
    }
    gen.lines.push(value ? 'a=' + value : 'a=end-of-candidates');
    if (!s.closed && gen === s.iceGeneration) fire(s.self, new RTCPeerConnectionIceEvent('icecandidate', {candidate}));
  };
  const updateGathering = (s, gen, value) => {
    gen.state = value;
    if (s.closed || gen !== s.iceGeneration) return;
    gatheringState(s, value);
    if (!s.closed && value === 'complete') fire(s.self, new RTCPeerConnectionIceEvent('icecandidate', {candidate: null}));
  };
  const openNetwork = (s) => N.rtcOpenICE((event, value, id, relayProtocol) => {
    if (s.closed) return;
    const current = s.iceGeneration;
    const gen = id && s.stableICE?.id === id ? s.stableICE : current;
    if (id && (!gen || id !== gen.id)) return;
    if (event === 'gathering') {
      updateGathering(s, gen, value);
    } else if (event === 'candidate') {
      localCandidate(s, gen, value, relayProtocol);
    } else if (event === 'connection') {
      if (gen === current || !id) {
        connectionState(s, value);
        startNetworkDTLS(s);
      }
    } else if (event === 'dtls') {
      TRANSPORTS.get(s.dtls).state = value;
      fire(s.dtls, new Event('statechange'));
      if (!s.closed) connectionState(s, s.iceConnectionState);
    } else if (event === 'track') {
      const t = s.transceivers.find((tx) => { const ts = TRANSCEIVERS.get(tx); return !ts.stopped && ts.mid === value; });
      if (t) {
        const track = RECEIVERS.get(TRANSCEIVERS.get(t).receiver).track;
        TRACKS.get(track).muted = false;
        fire(track, new Event('unmute'));
      }
    }
  });
  const gather = (s, parsed) => {
    if (s.closed || !s.ice) return;
    const section = iceSection(parsed);
    if (!section || sameCredentials(section, s.iceGeneration?.section)) return;
    const controlling = s.local.type === 'offer' || !!(s.remoteParsed && s.remoteParsed.iceLite);
    const role = controlling ? 'controlling' : 'controlled';
    const gen = {id: 0, section, role, index: parsed.sections.indexOf(section), lines: [], candidates: [], state: 'new'};
    if (N.rtcOpenICE) {
      if (!s.networkICE) s.networkICE = openNetwork(s);
      const servers = s.cfg.iceServers.flatMap((server) => server.urls.map((url) => ({
        url, username: server.username, credential: server.credential,
      }))).slice(0, 8);
      gen.id = s.networkICE.gather(section.ufrag, section.pwd, controlling, s.cfg.iceTransportPolicy === 'relay', stringify(servers));
    } else {
      // Without networking, complete the signaling generation with an
      // empty candidate list in the same event order as native ICE.
      later(() => {
        updateGathering(s, gen, 'gathering');
        later(() => {
          localCandidate(s, gen, '');
          later(() => updateGathering(s, gen, 'complete'));
        });
      });
    }
    s.iceGeneration = gen;
    const ice = TRANSPORTS.get(s.ice);
    s.iceRole = ice.role = role;
    ice.local = {usernameFragment: section.ufrag, password: section.pwd};
    ice.getCandidates = () => s.iceGeneration ? s.iceGeneration.candidates.slice() : [];
    // A caller awaiting setLocalDescription must see that the new
    // gathering phase is pending even after the old one completed.
    ice.gatheringState = s.iceGatheringState = 'new';
  };
  const commitICE = (s) => {
    s.stableICE = s.iceGeneration;
    s.stableRemoteParsed = s.remoteParsed;
    s.stableCredentials = {ufrag: s.ufrag, pwd: s.pwd};
    if (sameCredentials(s.restartCredentials, s)) s.restartCredentials = null;
    s.answerCredentials = null;
  };
  const newICECredentials = () => ({ufrag: randomString(4), pwd: randomString(24)});
  // finishNegotiation applies the result of an offer/answer exchange.
  const finishNegotiation = (s, localIsOfferer, local) => {
    s.dtlsRole = localIsOfferer ? (s.remoteParsed && s.remoteParsed.sections.some((x) => x.setup === 'passive') ? 'client' : 'server') : 'client';
    for (const t of s.transceivers) {
      const ts = TRANSCEIVERS.get(t);
      if (ts.mid === null) continue;
      const sec = s.remoteParsed && s.remoteParsed.sections.find((x) => x.mid === ts.mid);
      if (!sec) continue;
      const localSection = local.sections.find((x) => x.mid === ts.mid);
      if (ts.stopping || sec.port === 0 || localSection?.port === 0) {
        ts.stopped = ts.stopping = true;
        ts.currentDirection = 'stopped';
        bindNetworkTrack(ts);
        ts.media = null;
        endTrack(RECEIVERS.get(ts.receiver).track);
        continue;
      }
      ts.currentDirection = localIsOfferer ? intersect(ts.direction, REVERSE[sec.dir]) : ts.answerDirection;
      ts.extensions = sec.extmap.map(([, uri]) => uri);
    }
    if (s.sctp) {
      const sec = s.remoteParsed && s.remoteParsed.sections.find((x) => kindOf(x) === 'data');
      if (sec) TRANSPORTS.get(s.sctp).maxMessageSize = Math.min(sec.maxMessageSize === null ? 65536 : sec.maxMessageSize || Infinity, 262144);
    }
    s.negotiatedAt = now();
  };
  const closeUnusedTransport = (s, local) => {
    if (s.closed || !s.dtls || local.sections.some((m) => m.port && s.remoteParsed.sections.some((r) => r.mid === m.mid && r.port))) {
      return;
    }
    if (s.networkICE) s.networkICE.close();
    s.networkICE = s.iceGeneration = s.stableICE = null;
    s.dtlsStarted = false;
    TRANSPORTS.get(s.dtls).state = 'closed';
    TRANSPORTS.get(s.ice).state = 'closed';
    if (s.sctp) TRANSPORTS.get(s.sctp).state = 'closed';
    s.iceConnectionState = s.connectionState = 'new';
    gatheringState(s, 'new');
    s.dtls = s.ice = s.sctp = null;
  };
  // remoteTracks associates the remote offer's or answer's m-sections with
  // transceivers and fires track for those that now receive.
  const applyRemote = (s, parsed, isOffer) => {
    const events = [];
    const streams = new Map();
    for (const sec of parsed.sections) {
      const kind = kindOf(sec);
      if (kind === 'data') { if (sec.port !== 0) ensureTransports(s, true, isOffer ? 'controlled' : 'controlling'); continue; }
      if (kind === null) continue;
      let t = s.transceivers.find((x) => { const ts = TRANSCEIVERS.get(x); return !ts.stopped && ts.mid === sec.mid; });
      if (!t && isOffer && sec.port) {
        t = s.transceivers.find((x) => { const ts = TRANSCEIVERS.get(x); return ts.mid === null && ts.kind === kind && !ts.stopping && ts.pmid === null && SENDERS.get(ts.sender).track; });
        if (!t) t = newTransceiver(s, kind, 'recvonly', null, []);
        TRANSCEIVERS.get(t).mid = sec.mid;
      }
      sec.transceiver = t;
      if (!t) continue;
      const ts = TRANSCEIVERS.get(t);
      ts.remoteKnown = true;
      ensureTransports(s, false, isOffer ? 'controlled' : 'controlling');
      const receiving = sends(sec.dir) && sec.port !== 0;
      if (receiving && !ts.receiving) {
        ts.receiving = true;
        if (N.rtcRemoteSource) {
          const track = TRACKS.get(RECEIVERS.get(ts.receiver).track);
          if (!ts.media?.provisional) track.source = N.rtcRemoteSource(kind);
          if (sec.msids.length && sec.msids[0][1]) track.id = sec.msids[0][1];
        }
        const ids = [...new Set(sec.msids.map((m) => m[0]).filter((id) => id && id !== '-'))];
        const list = ids.map((id) => {
          if (!streams.has(id)) streams.set(id, s.remoteStreams && s.remoteStreams.get(id) || newStream([], id));
          const ms = streams.get(id);
          addTo(ms, RECEIVERS.get(ts.receiver).track);
          return ms;
        });
        events.push([ts, list]);
      }
    }
    s.remoteStreams = s.remoteStreams || new Map();
    for (const [id, ms] of streams) s.remoteStreams.set(id, ms);
    return events;
  };
  const fireTracks = (s, events) => {
    for (const [ts, streams] of events) {
      if (s.closed) return;
      const t = s.transceivers.find((x) => TRANSCEIVERS.get(x) === ts);
      fire(s.self, new RTCTrackEventClass('track', { receiver: ts.receiver, track: RECEIVERS.get(ts.receiver).track, streams, transceiver: t }));
    }
  };
  // describe reads an RTCSessionDescriptionInit argument.
  const descriptionArg = (d, method, required) => {
    if (d === undefined || d === null) { if (required) return {}; return {}; }
    if (!isObject(d)) throw new TypeError(execMsg(method, 'RTCPeerConnection', "The provided value is not of type 'RTCSessionDescriptionInit'."));
    const type = d.type === undefined ? undefined : enumValue(d.type, SDP_TYPES, 'RTCSdpType', execMsg(method, 'RTCPeerConnection', "Failed to read the 'type' property from 'RTCSessionDescriptionInit': "));
    return { type, sdp: d.sdp === undefined ? undefined : String(d.sdp) };
  };
  const createOffer = async (s, options) => {
    if (s.closed) throw closedError('createOffer');
    if (s.signalingState !== 'stable' && s.signalingState !== 'have-local-offer') {
      throw domError(execMsg('createOffer', 'RTCPeerConnection', `Called in wrong signalingState: ${s.signalingState}`), 'InvalidStateError');
    }
    const o = options || {};
    for (const [k, kind] of [['offerToReceiveAudio', 'audio'], ['offerToReceiveVideo', 'video']]) {
      if (o[k] === undefined) continue;
      const want = typeof o[k] === 'boolean' ? o[k] : Number(o[k]) > 0;
      const mine = s.transceivers.filter((t) => { const ts = TRANSCEIVERS.get(t); return ts.kind === kind && !ts.stopping; });
      if (want && !mine.length) newTransceiver(s, kind, 'recvonly', null, []);
    }
    const credentials = s.restartCredentials || (o.iceRestart ? newICECredentials() : s);
    await task();
    const cert = await s.certificate;
    if (s.closed) throw closedError('createOffer');
    const { sdp, sections } = buildOffer(s, cert, credentials);
    s.lastOffer = sdp;
    s.lastOfferSections = sections;
    return { sdp, type: 'offer' };
  };
  const createAnswer = async (s) => {
    if (s.closed) throw closedError('createAnswer');
    if (s.signalingState !== 'have-remote-offer' && s.signalingState !== 'have-local-pranswer') {
      throw domError(execMsg('createAnswer', 'RTCPeerConnection', 'PeerConnection cannot create an answer in a state other than have-remote-offer or have-local-pranswer.'), 'InvalidStateError');
    }
    await task();
    const cert = await s.certificate;
    if (s.closed) throw closedError('createAnswer');
    let credentials = s;
    if (remoteRestart(s)) {
      credentials = s.restartCredentials || s.answerCredentials || (s.answerCredentials = newICECredentials());
    }
    const sdp = buildAnswer(s, cert, credentials);
    s.lastAnswer = sdp;
    return { sdp, type: 'answer' };
  };
  const wrongState = (method, what, type, state) => domError(execMsg(method, 'RTCPeerConnection', `Failed to set ${what} ${type} sdp: Called in wrong state: ${state}`), 'InvalidStateError');
  // task resolves in a later task: libwebrtc applies descriptions on its
  // signaling thread and answers with a task.
  const task = () => new Promise((resolve) => later(resolve));
  const rollbackLocal = (s) => {
    s.pendingLocal = null;
    for (const t of s.transceivers) {
      const ts = TRANSCEIVERS.get(t);
      discardEarlyReceiver(ts);
      if (!s.sections.some((x) => x.t === t)) ts.mid = ts.pmid = null;
    }
    s.offerSections = null;
    s.local = s.currentLocal;
    s.ufrag = s.stableCredentials.ufrag;
    s.pwd = s.stableCredentials.pwd;
    if (s.iceGeneration !== s.stableICE) {
      const id = s.networkICE ? s.networkICE.rollback() : s.stableICE?.id;
      s.iceGeneration = s.stableICE && s.stableICE.id === id ? s.stableICE : null;
      const ice = TRANSPORTS.get(s.ice);
      ice.local = s.iceGeneration ? {usernameFragment: s.ufrag, password: s.pwd} : null;
      ice.role = s.iceGeneration?.role ?? null;
      s.iceRole = ice.role;
      gatheringState(s, s.iceGeneration ? s.iceGeneration.state : 'new');
    }
    s.negotiationFired = false;
  };
  const setLocal = async (s, d) => {
    const method = 'setLocalDescription';
    if (s.closed) throw closedError(method);
    let type = d.type, sdp = d.sdp;
    if (type === 'rollback') {
      if (s.signalingState !== 'have-local-offer' && s.signalingState !== 'have-local-pranswer') throw domError(execMsg(method, 'RTCPeerConnection', `Called in wrong signalingState: ${s.signalingState}`), 'InvalidStateError');
      await task();
      if (s.closed) throw closedError(method);
      rollbackLocal(s);
      setSignaling(s, 'stable');
      if (s.restartCredentials || s.transceivers.some((t) => TRANSCEIVERS.get(t).mid === null && !TRANSCEIVERS.get(t).stopped)) needNegotiation(s);
      return;
    }
    await task();
    if (s.closed) throw closedError(method);
    if (type === undefined) type = s.signalingState === 'have-remote-offer' || s.signalingState === 'have-local-pranswer' ? 'answer' : 'offer';
    if (!sdp) sdp = type === 'offer' ? (await createOffer(s, {})).sdp : (await createAnswer(s)).sdp;
    if (s.closed) throw closedError(method);
    const parsed = parseSDP(sdp, method);
    if (type === 'offer') {
      if (s.signalingState !== 'stable' && s.signalingState !== 'have-local-offer') throw wrongState(method, 'local', 'offer', s.signalingState);
      const sections = s.lastOfferSections || buildOffer(s, await s.certificate).sections;
      for (const t of s.transceivers) discardEarlyReceiver(TRANSCEIVERS.get(t));
      for (const sec of sections) {
        if (sec.t) TRANSCEIVERS.get(sec.t).mid = sec.mid;
        else if (sec.data) s.dataSection = sec.mid;
      }
      s.offerSections = sections;
      ensureTransports(s, sections.some((x) => x.data), 'controlling');
      s.pendingLocal = newDesc('offer', sdp);
      s.local = s.pendingLocal;
      s.negotiationNeeded = false;
      s.negotiationFired = false;
      setSignaling(s, 'have-local-offer');
    } else {
      if (s.signalingState !== 'have-remote-offer' && s.signalingState !== 'have-local-pranswer') throw wrongState(method, 'local', type, s.signalingState);
      ensureTransports(s, s.remoteParsed.sections.some((x) => kindOf(x) === 'data' && x.port !== 0), 'controlled');
      const desc = newDesc(type, sdp);
      s.local = desc;
      if (type === 'answer') {
        s.currentLocal = desc; s.pendingLocal = null;
        s.currentRemote = s.pendingRemote; s.pendingRemote = null;
        s.sections = s.remoteParsed.sections.map((sec) => (kindOf(sec) === 'data' ? { data: true, mid: sec.mid } : { t: sec.transceiver, mid: sec.mid })).filter((x) => x.data || x.t);
        finishNegotiation(s, false, parsed);
        s.negotiationNeeded = s.transceivers.some((t) => TRANSCEIVERS.get(t).mid === null && !TRANSCEIVERS.get(t).stopped) || (s.channels.length > 0 && !s.sections.some((x) => x.data));
      } else {
        s.pendingLocal = desc;
        setSignaling(s, 'have-local-pranswer');
      }
    }
    const section = iceSection(parsed);
    if (section) {
      s.ufrag = section.ufrag;
      s.pwd = section.pwd;
    }
    gather(s, parsed);
    if (type === 'offer') prepareEarlyReceivers(s, parsed);
    if (type === 'answer') {
      commitICE(s);
      s.negotiationFired = false;
      setSignaling(s, 'stable');
      if (s.negotiationNeeded || s.restartCredentials) { s.negotiationNeeded = false; needNegotiation(s); }
      closeUnusedTransport(s, parsed);
    }
    configureRemoteICE(s);
    syncNetworkMedia(s);
    startNetworkDTLS(s);
  };
  const setRemote = async (s, d) => {
    const method = 'setRemoteDescription';
    if (s.closed) throw closedError(method);
    const type = d.type;
    if (type === 'rollback') {
      if (s.signalingState !== 'have-remote-offer' && s.signalingState !== 'have-remote-pranswer') throw domError(execMsg(method, 'RTCPeerConnection', `Called in wrong signalingState: ${s.signalingState}`), 'InvalidStateError');
      s.pendingRemote = null;
      s.remote = s.currentRemote;
      s.remoteParsed = s.stableRemoteParsed;
      s.answerCredentials = null;
      setSignaling(s, 'stable');
      if (s.restartCredentials) needNegotiation(s);
      return;
    }
    if (type === undefined) throw new TypeError(execMsg(method, 'RTCPeerConnection', "Failed to read the 'type' property from 'RTCSessionDescriptionInit': Required member is undefined."));
    const parsed = parseSDP(d.sdp === undefined ? '' : d.sdp, method);
    await task();
    if (s.closed) throw closedError(method);
    if (type === 'offer') {
      if (s.signalingState === 'have-local-offer') rollbackLocal(s);
      else if (s.signalingState !== 'stable' && s.signalingState !== 'have-remote-offer') throw wrongState(method, 'remote', 'offer', s.signalingState);
    } else if (s.signalingState !== 'have-local-offer' && s.signalingState !== 'have-remote-pranswer') throw wrongState(method, 'remote', type, s.signalingState);
    s.remoteParsed = parsed;
    const events = applyRemote(s, parsed, type === 'offer');
    const desc = newDesc(type, d.sdp);
    s.remote = desc;
    if (type === 'offer') {
      s.pendingRemote = desc;
      setSignaling(s, 'have-remote-offer');
    } else if (type === 'answer') {
      s.currentRemote = desc; s.pendingRemote = null;
      s.currentLocal = s.pendingLocal || s.currentLocal; s.pendingLocal = null;
      s.sections = s.offerSections ? s.offerSections.slice() : s.sections;
      const local = parseSDP(s.currentLocal.sdp, method);
      finishNegotiation(s, true, local);
      commitICE(s);
      s.negotiationFired = false;
      setSignaling(s, 'stable');
      if (s.negotiationNeeded || s.restartCredentials || s.transceivers.some((t) => TRANSCEIVERS.get(t).mid === null && !TRANSCEIVERS.get(t).stopped)) { s.negotiationNeeded = false; needNegotiation(s); }
      closeUnusedTransport(s, local);
    } else {
      s.pendingRemote = desc;
      setSignaling(s, 'have-remote-pranswer');
    }
    fireTracks(s, events);
    configureRemoteICE(s);
    syncNetworkMedia(s);
    startNetworkDTLS(s);
  };
  const codecStats = (out, codec, kind, timestamp, direction) => {
    const { pt, clock, name, ch, fmtp } = codec;
    const id = `C${direction}T01_${pt}${fmtp ? '_' + fmtp : ''}`;
    if (!out.some((e) => e.id === id)) {
      const e = { id, timestamp, type: 'codec', clockRate: clock, mimeType: `${kind}/${name}`, payloadType: pt, transportId: 'T01' };
      if (kind === 'audio') e.channels = ch;
      if (fmtp) e.sdpFmtpLine = fmtp;
      out.push(e);
    }
    return id;
  };
  const appendInboundStats = (out, ts, timestamp) => {
    if (!ts.media?.receive || ts.stopping) return;
    const stats = ts.pc.networkICE.receiverStats(ts.mid, ts.kind);
    if (!stats) return;
    const { payloadType, ...metrics } = stats;
    const section = ts.media.codecSection;
    const pt = String(payloadType);
    const mapping = section.rtpmap.get(pt);
    if (!mapping) return;
    const [name, clock, ch = '1'] = mapping.split('/');
    const codecId = codecStats(out, { pt: payloadType, name, clock: Number(clock), ch: Number(ch), fmtp: section.fmtp.get(pt) }, ts.kind, timestamp, 'I');
    out.push({ id: `IT01_${ts.mid}_${metrics.ssrc}`, timestamp, type: 'inbound-rtp', codecId,
      kind: ts.kind, mid: ts.mid, transportId: 'T01', trackIdentifier: TRACKS.get(rcv(ts.receiver).track).id, ...metrics });
  };
  const statsOf = async (s, selector) => {
    const t = now();
    const out = selector ? [] : [{ id: 'P', timestamp: t, type: 'peer-connection', dataChannelsClosed: 0, dataChannelsOpened: 0 }];
    if (s.closed) return report(out);
    for (const c of selector ? [] : s.channels) {
      const x = CHANNELS.get(c);
      const e = { id: `D${x.seq}`, timestamp: t, type: 'data-channel', bytesReceived: 0, bytesSent: 0 };
      if (x.id !== null) e.dataChannelIdentifier = x.id;
      Object.assign(e, { label: x.label, messagesReceived: 0, messagesSent: 0, protocol: x.protocol, state: x.readyState });
      out.push(e);
    }
    if (s.dtls) {
      const cert = await s.certificate;
      if (s.closed || !s.dtls) return report(out);
      const c = CERTS.get(cert);
      out.push({ id: `CF${c.fingerprint}`, timestamp: t, type: 'certificate', base64Certificate: base64(c.der), fingerprint: c.fingerprint, fingerprintAlgorithm: 'sha-256' });
      for (const tx of s.transceivers) {
        const ts = TRANSCEIVERS.get(tx), sn = SENDERS.get(ts.sender);
        if (s.networkICE && (!selector || ts.receiver === selector)) appendInboundStats(out, ts, t);
        if (selector && ts.sender !== selector) continue;
        if (!ts.currentDirection || !sends(ts.currentDirection)) continue;
        const c = (ts.answerCodecs || codecsFor(ts.kind, 'sendrecv'))[0];
        const codecId = codecStats(out, { ...c, fmtp: ts.kind === 'audio' ? c.cap : c.fmtp }, ts.kind, t, 'O');
        const o = { id: `OT01${ts.kind === 'audio' ? 'A' : 'V'}${sn.ssrc}`, timestamp: t, type: 'outbound-rtp', codecId, kind: ts.kind, mediaType: ts.kind, ssrc: sn.ssrc, transportId: 'T01', bytesSent: 0, packetsSent: 0, active: sn.active && !ts.stopping };
        if (ts.kind === 'audio') {
          Object.assign(o, { headerBytesSent: 0, mediaSourceId: 'SA0', mid: ts.mid, nackCount: 0, packetsSentWithEct1: 0, retransmittedBytesSent: 0, retransmittedPacketsSent: 0, totalPacketSendDelay: 0 });
        } else {
          Object.assign(o, {
            encodingIndex: 0, firCount: 0, framesEncoded: 0, framesSent: 0, headerBytesSent: 0, hugeFramesSent: 0, keyFramesEncoded: 0, mediaSourceId: 'SV0', mid: ts.mid,
            nackCount: 0, packetsSentWithEct1: 0, pliCount: 0, qualityLimitationDurations: { bandwidth: 0, cpu: 0, none: Math.round(t - (s.negotiatedAt || t)) / 1000, other: 0 },
            qualityLimitationReason: 'none', qualityLimitationResolutionChanges: 0, retransmittedBytesSent: 0, retransmittedPacketsSent: 0, rtxSsrc: sn.rtxSsrc, totalEncodeTime: 0, totalPacketSendDelay: 0,
          });
        }
        if (s.networkICE) Object.assign(o, s.networkICE.senderStats(ts.mid, ts.kind));
        out.push(o);
      }
      if (RECEIVERS.has(selector) && out.length === 1) return emptyReport();
      const transport = {
        id: 'T01', timestamp: t, type: 'transport', bytesReceived: 0, bytesSent: 0, dtlsRole: s.dtlsRole || 'unknown', dtlsState: TRANSPORTS.get(s.dtls).state,
        iceLocalUsernameFragment: s.ufrag, iceRole: s.iceRole, iceState: s.iceConnectionState, localCertificateId: `CF${c.fingerprint}`,
        packetsReceived: 0, packetsSent: 0, selectedCandidatePairChanges: 0,
      };
      if (s.networkICE) Object.assign(transport, s.networkICE.transportStats());
      out.push(transport);
    }
    return report(out);
  };
  members(RTCPeerConnection.prototype, {
    get localDescription() { const s = pcs(this); return localWithICE(s, s.local); },
    get currentLocalDescription() { const s = pcs(this); return localWithICE(s, s.currentLocal); },
    get pendingLocalDescription() { const s = pcs(this); return localWithICE(s, s.pendingLocal); },
    get remoteDescription() { const s = pcs(this); return remoteWithICE(s.remote, s.remoteParsed); },
    get currentRemoteDescription() { const s = pcs(this); return remoteWithICE(s.currentRemote, s.stableRemoteParsed); },
    get pendingRemoteDescription() { const s = pcs(this); return remoteWithICE(s.pendingRemote, s.remoteParsed); },
    get signalingState() { return pcs(this).signalingState; },
    get iceGatheringState() { return pcs(this).iceGatheringState; },
    get iceConnectionState() { return pcs(this).iceConnectionState; },
    get connectionState() { return pcs(this).connectionState; },
    get canTrickleIceCandidates() { const s = pcs(this); return s.remote ? true : null; },
    get sctp() { return pcs(this).sctp; },
    addIceCandidate(candidate = undefined, successCallback = undefined, failureCallback = undefined) {
      const p = promise(() => {
        const s = pcs(this);
        // Read the caller's dictionary now, but check the description only
        // after any pending setRemoteDescription has finished.
        const init = CANDS.get(candidate) || dictionary(candidate, '(RTCIceCandidate or RTCIceCandidateInit)', execMsg('addIceCandidate', 'RTCPeerConnection', ''));
        const { candidate: value = '', sdpMid = null, sdpMLineIndex = null, usernameFragment = null } = init;
        const fragment = usernameFragment === null ? null : String(usernameFragment);
        const str = value === null ? '' : String(value);
        const mid = sdpMid === null ? null : String(sdpMid);
        const index = sdpMLineIndex === null ? null : Number(sdpMLineIndex);
        if (str && mid === null && index === null) throw new TypeError(execMsg('addIceCandidate', 'RTCPeerConnection', 'Candidate missing values for both sdpMid and sdpMLineIndex'));
        return enqueue(s, 'addIceCandidate', () => {
          checkOpen(s, 'addIceCandidate');
          if (!s.remote) throw domError(execMsg('addIceCandidate', 'RTCPeerConnection', 'The remote description was null'), 'InvalidStateError');
          const all = mid === null && index === null;
          const sectionAt = (parsed) => parsed && (mid !== null ? parsed.sections.find((x) => x.mid === mid) : parsed.sections[index]);
          const current = s.remoteParsed;
          const stable = s.stableRemoteParsed;
          const latest = sectionAt(current);
          const previous = sectionAt(stable);
          const candidate = str.replace(/^a=/, '');
          // A trickled candidate is one SDP attribute, including any extension fields.
          if (!all && !latest || str && (/[\x00-\x1f\x7f]/.test(candidate) || !parseCandidate(candidate))) {
            throw domError(execMsg('addIceCandidate', 'RTCPeerConnection', 'Error processing ICE candidate'), 'OperationError');
          }
          const targets = all ? current.sections : [latest];
          const prior = stable && stable !== current ? (all ? stable.sections : previous ? [previous] : []) : [];
          if (fragment !== null && !targets.concat(prior).some((sec) => sec.ufrag === fragment)) {
            throw domError(execMsg('addIceCandidate', 'RTCPeerConnection', 'Candidate has an unknown ICE username fragment'), 'OperationError');
          }
          const line = candidate ? 'a=' + candidate : 'a=end-of-candidates';
          const bundled = iceSection(current);
          const add = (sec) => {
            if (!sec.port || sec.trickled?.has(line) || (candidate ? sec.candidates.includes(candidate) : sec.endOfCandidates)) return false;
            (sec.trickled ||= new Set()).add(line);
            if (candidate) sec.candidates.push(candidate);
            return true;
          };
          for (const sec of targets) {
            if (fragment !== null && sec.ufrag !== fragment) continue;
            if (add(sec) && candidate && s.networkICE && s.iceGeneration && sameCredentials(bundled, sec) && !awaitingICE(s)) {
              s.networkICE.candidate(candidate);
            }
          }
          for (const sec of prior) {
            if (fragment !== null ? sec.ufrag === fragment : targets.some((m) => m.mid === sec.mid && sameCredentials(m, sec))) {
              add(sec);
            }
          }
          return task();
        });
      });
      if (typeof successCallback === 'function') { p.then(() => successCallback(), (e) => typeof failureCallback === 'function' && failureCallback(e)); return Promise.resolve(); }
      return p;
    },
    addStream(stream) {
      const s = pcs(this);
      needExec(arguments, 1, 'addStream', 'RTCPeerConnection');
      if (!isStream(stream)) throw new TypeError(execMsg('addStream', 'RTCPeerConnection', "parameter 1 is not of type 'MediaStream'."));
      checkOpen(s, 'addStream');
      if (s.localStreams.includes(stream)) return;
      s.localStreams.push(stream);
      for (const t of STREAMS.get(stream).tracks) if (!s.transceivers.some((x) => SENDERS.get(TRANSCEIVERS.get(x).sender).track === t)) apply(RTCPeerConnection.prototype.addTrack, this, [t, stream]);
    },
    addTrack(track) {
      const s = pcs(this);
      needExec(arguments, 1, 'addTrack', 'RTCPeerConnection');
      if (!isTrack(track)) throw new TypeError(execMsg('addTrack', 'RTCPeerConnection', "parameter 1 is not of type 'MediaStreamTrack'."));
      const streams = Array.prototype.slice.call(arguments, 1).map((ms, i) => { if (!isStream(ms)) throw new TypeError(execMsg('addTrack', 'RTCPeerConnection', `parameter ${i + 2} is not of type 'MediaStream'.`)); return STREAMS.get(ms).id; });
      checkOpen(s, 'addTrack');
      if (s.transceivers.some((t) => SENDERS.get(TRANSCEIVERS.get(t).sender).track === track)) throw domError(execMsg('addTrack', 'RTCPeerConnection', 'A sender already exists for the track.'), 'InvalidAccessError');
      const kind = TRACKS.get(track).kind;
      // reuse a transceiver of the kind that has never sent
      const reuse = s.transceivers.find((t) => { const ts = TRANSCEIVERS.get(t); const sn = SENDERS.get(ts.sender); return ts.kind === kind && !ts.stopping && !sn.track && !sn.sent && ts.mid !== null; });
      if (reuse) {
        const ts = TRANSCEIVERS.get(reuse), sn = SENDERS.get(ts.sender);
        sn.track = track; sn.trackId = TRACKS.get(track).id; sn.streams = streams; sn.sent = true;
        ts.direction = ts.direction === 'recvonly' ? 'sendrecv' : ts.direction === 'inactive' ? 'sendonly' : ts.direction;
        needNegotiation(s);
        return ts.sender;
      }
      const t = newTransceiver(s, kind, 'sendrecv', track, streams);
      SENDERS.get(TRANSCEIVERS.get(t).sender).sent = true;
      needNegotiation(s);
      return TRANSCEIVERS.get(t).sender;
    },
    addTransceiver(trackOrKind, init = undefined) {
      const s = pcs(this);
      needExec(arguments, 1, 'addTransceiver', 'RTCPeerConnection');
      let kind, track = null;
      if (isTrack(trackOrKind)) { track = trackOrKind; kind = TRACKS.get(track).kind; } else {
        kind = String(trackOrKind);
        if (kind !== 'audio' && kind !== 'video') throw new TypeError(execMsg('addTransceiver', 'RTCPeerConnection', "The argument provided as parameter 1 is not a valid MediaStreamTrack kind ('audio' or 'video')."));
      }
      const o = dictionary(init, 'RTCRtpTransceiverInit', execMsg('addTransceiver', 'RTCPeerConnection', ''));
      const direction = o.direction === undefined ? 'sendrecv' : enumValue(o.direction, DIRECTIONS, 'RTCRtpTransceiverDirection', execMsg('addTransceiver', 'RTCPeerConnection', "Failed to read the 'direction' property from 'RTCRtpTransceiverInit': "));
      const streams = o.streams === undefined ? [] : Array.from(o.streams, (ms) => { if (!isStream(ms)) throw new TypeError(execMsg('addTransceiver', 'RTCPeerConnection', "Failed to read the 'streams' property from 'RTCRtpTransceiverInit': Failed to convert value to 'MediaStream'.")); return STREAMS.get(ms).id; });
      checkOpen(s, 'addTransceiver');
      if (direction === 'stopped') throw new TypeError(execMsg('addTransceiver', 'RTCPeerConnection', 'The provided direction is not supported.'));
      const encodings = o.sendEncodings === undefined ? [] : Array.from(o.sendEncodings);
      const active = encodings.length ? encodings[0].active : undefined;
      const t = newTransceiver(s, kind, direction, track, streams);
      SENDERS.get(TRANSCEIVERS.get(t).sender).active = active === undefined || !!active;
      needNegotiation(s);
      return t;
    },
    close() {
      const s = pcs(this);
      if (s.closed) return;
      s.closed = true;
      if (s.networkICE) s.networkICE.close();
      s.signalingState = 'closed';
      s.iceConnectionState = 'closed';
      s.connectionState = 'closed';
      for (const t of s.transceivers) {
        const ts = TRANSCEIVERS.get(t);
        ts.stopped = true; ts.stopping = true; ts.direction = 'stopped'; ts.currentDirection = 'stopped';
        endTrack(RECEIVERS.get(ts.receiver).track);
      }
      if (s.sctp) TRANSPORTS.get(s.sctp).state = 'closed';
      if (s.dtls) TRANSPORTS.get(s.dtls).state = 'closed';
      if (s.ice) TRANSPORTS.get(s.ice).state = 'closed';
      for (const c of s.channels) {
        const x = CHANNELS.get(c);
        if (x.readyState === 'closed') continue;
        // a channel on an SCTP transport goes through closing
        const transport = !!s.sctp;
        later(() => {
          if (x.readyState === 'closed') return;
          if (transport) {
            x.readyState = 'closing';
            fire(c, new Event('closing'));
          }
          x.readyState = 'closed';
          fire(c, new Event('close'));
        });
      }
    },
    createAnswer(options = undefined) {
      const self = this;
      if (typeof options === 'function') {
        const [success, failure] = arguments;
        promise(() => enqueue(pcs(self), 'createAnswer', () => createAnswer(pcs(self)))).then(success, (e) => typeof failure === 'function' && failure(e));
        return Promise.resolve();
      }
      return promise(() => enqueue(pcs(self), 'createAnswer', () => createAnswer(pcs(self))));
    },
    createDTMFSender(track) {
      const s = pcs(this);
      needExec(arguments, 1, 'createDTMFSender', 'RTCPeerConnection');
      if (!isTrack(track)) throw new TypeError(execMsg('createDTMFSender', 'RTCPeerConnection', "parameter 1 is not of type 'MediaStreamTrack'."));
      checkOpen(s, 'createDTMFSender');
      const t = s.transceivers.find((x) => SENDERS.get(TRANSCEIVERS.get(x).sender).track === track);
      if (!t) throw domError(execMsg('createDTMFSender', 'RTCPeerConnection', 'No RTCRtpSender is available for the track provided.'), 'SyntaxError');
      return SENDERS.get(TRANSCEIVERS.get(t).sender).dtmf || new RTCDTMFSender(KEY);
    },
    createDataChannel(label, dataChannelDict = undefined) {
      const s = pcs(this);
      needExec(arguments, 1, 'createDataChannel', 'RTCPeerConnection');
      const where = execMsg('createDataChannel', 'RTCPeerConnection', '');
      const o = dictionary(dataChannelDict, 'RTCDataChannelInit', where);
      const read = (k) => `${where}Failed to read the '${k}' property from 'RTCDataChannelInit': `;
      const str = String(label);
      const c = {
        label: str, ordered: o.ordered === undefined ? true : !!o.ordered,
        maxPacketLifeTime: o.maxPacketLifeTime === undefined ? null : enforce(o.maxPacketLifeTime, 65535, 'unsigned short', read('maxPacketLifeTime')),
        maxRetransmits: o.maxRetransmits === undefined ? null : enforce(o.maxRetransmits, 65535, 'unsigned short', read('maxRetransmits')),
        protocol: o.protocol === undefined ? '' : String(o.protocol), negotiated: o.negotiated === undefined ? false : !!o.negotiated,
        id: o.id === undefined ? null : enforce(o.id, 65535, 'unsigned short', read('id')),
        readyState: 'connecting', lowThreshold: 0, binaryType: 'arraybuffer',
      };
      if (o.priority !== undefined) enumValue(o.priority, ['very-low', 'low', 'medium', 'high'], 'RTCPriorityType', read('priority'));
      checkOpen(s, 'createDataChannel');
      const fail = (m) => new TypeError(execMsg('createDataChannel', 'RTCPeerConnection', m));
      if (new TextEncoder().encode(str).length > 65535) throw fail('RTCDataChannel label too long');
      if (new TextEncoder().encode(c.protocol).length > 65535) throw fail('RTCDataChannel protocol too long');
      if (c.maxRetransmits !== null && c.maxPacketLifeTime !== null) throw fail('RTCDataChannel cannot have both max retransmits and max lifetime');
      if (c.negotiated && c.id === null) throw fail('RTCDataChannel must have id set if negotiated is true');
      if (c.id !== null && c.id > 65534) throw fail('RTCDataChannel cannot have id > 65534');
      if (!c.negotiated) c.id = null;
      c.seq = ++s.channelSeq;
      const first = !s.channels.length;
      const dc = new RTCDataChannel(KEY, c);
      s.channels.push(dc);
      if (first && !s.sections.some((x) => x.data)) needNegotiation(s);
      return dc;
    },
    createOffer(options = undefined) {
      const self = this;
      if (typeof options === 'function') {
        const [success, failure, opts] = arguments;
        promise(() => enqueue(pcs(self), 'createOffer', () => createOffer(pcs(self), isObject(opts) ? opts : {}))).then(success, (e) => typeof failure === 'function' && failure(e));
        return Promise.resolve();
      }
      return promise(() => { const o = dictionary(options, 'RTCOfferOptions', execMsg('createOffer', 'RTCPeerConnection', '')); return enqueue(pcs(self), 'createOffer', () => createOffer(pcs(self), o)); });
    },
    getConfiguration() { return configurationOf(pcs(this).cfg); },
    getLocalStreams() { return pcs(this).localStreams.slice(); },
    getReceivers() { return pcs(this).transceivers.filter((t) => !TRANSCEIVERS.get(t).stopped).map((t) => TRANSCEIVERS.get(t).receiver); },
    getRemoteStreams() { const s = pcs(this); return s.remoteStreams ? [...s.remoteStreams.values()] : []; },
    getSenders() { return pcs(this).transceivers.filter((t) => !TRANSCEIVERS.get(t).stopped).map((t) => TRANSCEIVERS.get(t).sender); },
    getStats(selector = undefined) {
      const self = this;
      if (typeof selector === 'function') {
        const cb = selector;
        promise(async () => { const s = pcs(self); await task(); return statsOf(s); }).then((r) => cb(r));
        return Promise.resolve();
      }
      return promise(async () => {
        const s = pcs(self);
        if (selector !== undefined && selector !== null) {
          if (!isTrack(selector)) throw new TypeError(execMsg('getStats', 'RTCPeerConnection', "The provided value is not of type 'MediaStreamTrack'."));
          const matches = [];
          for (const t of s.transceivers) {
            const ts = TRANSCEIVERS.get(t);
            if (!ts.stopped && SENDERS.get(ts.sender).track === selector) matches.push(ts.sender);
            if (!ts.stopped && RECEIVERS.get(ts.receiver).track === selector) matches.push(ts.receiver);
          }
          if (matches.length !== 1) throw domError(execMsg('getStats', 'RTCPeerConnection', 'The track must match one sender or receiver.'), 'InvalidAccessError');
          return matches[0].getStats();
        }
        await task();
        return statsOf(s);
      });
    },
    getTransceivers() { return pcs(this).transceivers.filter((t) => !TRANSCEIVERS.get(t).stopped); },
    removeStream(stream) {
      const s = pcs(this);
      needExec(arguments, 1, 'removeStream', 'RTCPeerConnection');
      if (!isStream(stream)) throw new TypeError(execMsg('removeStream', 'RTCPeerConnection', "parameter 1 is not of type 'MediaStream'."));
      checkOpen(s, 'removeStream');
      const i = s.localStreams.indexOf(stream);
      if (i < 0) return;
      s.localStreams.splice(i, 1);
      for (const t of s.transceivers) {
        const sn = SENDERS.get(TRANSCEIVERS.get(t).sender);
        if (sn.track && STREAMS.get(stream).tracks.includes(sn.track)) apply(RTCPeerConnection.prototype.removeTrack, this, [TRANSCEIVERS.get(t).sender]);
      }
    },
    removeTrack(sender) {
      const s = pcs(this);
      needExec(arguments, 1, 'removeTrack', 'RTCPeerConnection');
      if (!SENDERS.has(sender)) throw new TypeError(execMsg('removeTrack', 'RTCPeerConnection', "parameter 1 is not of type 'RTCRtpSender'."));
      checkOpen(s, 'removeTrack');
      const t = s.transceivers.find((x) => TRANSCEIVERS.get(x).sender === sender);
      if (!t) throw domError(execMsg('removeTrack', 'RTCPeerConnection', 'The sender was not created by this peer connection.'), 'InvalidAccessError');
      const sn = SENDERS.get(sender), ts = TRANSCEIVERS.get(t);
      if (!sn.track) return;
      sn.track = null;
      bindNetworkTrack(ts);
      ts.direction = ts.direction === 'sendrecv' ? 'recvonly' : ts.direction === 'sendonly' ? 'inactive' : ts.direction;
      needNegotiation(s);
    },
    restartIce() { const s = pcs(this); if (s.closed || !s.iceGeneration) return; s.restartCredentials ||= newICECredentials(); needNegotiation(s); },
    setConfiguration(configuration = undefined) {
      const s = pcs(this);
      const where = execMsg('setConfiguration', 'RTCPeerConnection', '');
      const cfg = readConfiguration(configuration, where, s.cfg);
      checkOpen(s, 'setConfiguration');
      if (isObject(configuration) && configuration.bundlePolicy !== undefined && cfg.bundlePolicy !== s.cfg.bundlePolicy) {
        throw domError(`${where}Attempted to modify the PeerConnection's configuration in an unsupported way.`, 'InvalidModificationError');
      }
      s.cfg = cfg;
    },
    setLocalDescription(description = undefined) {
      const self = this;
      if (arguments.length > 1 && typeof arguments[1] === 'function') {
        const [, success, failure] = arguments;
        promise(() => { const d = descriptionArg(description, 'setLocalDescription'); return enqueue(pcs(self), 'setLocalDescription', () => setLocal(pcs(self), d)); }).then(() => success(), (e) => typeof failure === 'function' && failure(e));
        return Promise.resolve();
      }
      return promise(() => { const d = descriptionArg(description, 'setLocalDescription'); return enqueue(pcs(self), 'setLocalDescription', () => setLocal(pcs(self), d)); });
    },
    setRemoteDescription(description) {
      const self = this;
      if (arguments.length > 1 && typeof arguments[1] === 'function') {
        const [, success, failure] = arguments;
        promise(() => { const d = descriptionArg(description, 'setRemoteDescription', true); return enqueue(pcs(self), 'setRemoteDescription', () => setRemote(pcs(self), d)); }).then(() => success(), (e) => typeof failure === 'function' && failure(e));
        return Promise.resolve();
      }
      return promise(() => {
        pcs(self);
        needExec(arguments, 1, 'setRemoteDescription', 'RTCPeerConnection');
        const d = descriptionArg(description, 'setRemoteDescription', true);
        return enqueue(pcs(self), 'setRemoteDescription', () => setRemote(pcs(self), d));
      });
    },
  });
  handlers(RTCPeerConnection.prototype, ['negotiationneeded', 'icecandidate', 'signalingstatechange', 'iceconnectionstatechange',
    'connectionstatechange', 'icegatheringstatechange', 'icecandidateerror', 'track', 'datachannel', 'addstream', 'removestream']);
  statics(RTCPeerConnection, {
    generateCertificate,
    cancelDiagnosticLogging() {},
    startDiagnosticLogging() {},
    stopDiagnosticLogging() {},
  });
  iface(RTCPeerConnection, 'RTCPeerConnection');
  defineGlobal('webkitRTCPeerConnection', RTCPeerConnection);

  // ---------------------------------------------------------------- encoded transforms
  // Never offer a no-op transform on a connection that can send media.
  // Applications use these hooks for end-to-end encryption.
  if (N.rtcOpenICE) {
    for (const proto of [RTCRtpSender.prototype, RTCRtpReceiver.prototype]) {
      delete proto.createEncodedStreams;
      delete proto.transform;
    }
    return;
  }
  // Encoded frames only exist inside a transform, which needs a connected
  // sender or receiver.
  for (const [name, keys] of [['RTCEncodedAudioFrame', ['timestamp', 'data']], ['RTCEncodedVideoFrame', ['type', 'timestamp', 'data']]]) {
    const cls = { [name]: class {
      constructor(originalFrame, options = undefined) {
        needCtor(arguments, 1, name);
        throw new TypeError(ctorMsg(name, `parameter 1 is not of type '${name}'.`));
      }
    } }[name];
    const m = {};
    for (const k of keys) {
      Object.defineProperty(m, k, {
        get: { get [k]() { return invalid(); } }.__lookupGetter__(k),
        set: k === 'data' ? { set [k](v) { invalid(); } }.__lookupSetter__(k) : undefined,
        enumerable: true, configurable: true,
      });
    }
    m.getMetadata = function getMetadata() { invalid(); };
    m.toString = function toString() { invalid(); };
    members(cls.prototype, m);
    iface(cls, name);
  }
  {
    const own = new WeakSet();
    class RTCRtpScriptTransform {
      constructor(worker, options = undefined, transfer = undefined) {
        needCtor(arguments, 1, 'RTCRtpScriptTransform');
        if (!(N.global('Worker') && worker instanceof N.global('Worker'))) throw new TypeError(ctorMsg('RTCRtpScriptTransform', "parameter 1 is not of type 'Worker'."));
        own.add(this);
      }
    }
    iface(RTCRtpScriptTransform, 'RTCRtpScriptTransform');
  }
})
