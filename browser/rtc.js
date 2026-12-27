(function (N) {
  'use strict';
  // Media streams and WebRTC. The embedder can supply native capture
  // and enable ICE. Without them, devices and network paths are absent.
  const G = globalThis;
  if (typeof EventTarget !== 'function') return;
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
  const setTimeout_ = setTimeout, clearTimeout_ = clearTimeout;
  const later = (fn, ms = 0) => apply(setTimeout_, G, [fn, ms]);
  const fire = (target, ev) => (N.dispatchTrusted ? N.dispatchTrusted(target, ev) : target.dispatchEvent(ev));
  const handlers = (proto, names) => { if (N.defineEventHandler) for (const n of names) N.defineEventHandler(proto, n); };
  const cryptoObj = G.crypto;
  const getRandomValues = cryptoObj && cryptoObj.getRandomValues;
  const random = (n) => apply(getRandomValues, cryptoObj, [new Uint8Array(n)]);
  const btoa_ = btoa;
  const perf = G.performance;
  const perfNow = perf && perf.now;
  const now = () => (perf ? perf.timeOrigin + apply(perfNow, perf, []) : Date.now());
  const uuid = () => {
    const b = random(16);
    b[6] = (b[6] & 0x0f) | 0x40;
    b[8] = (b[8] & 0x3f) | 0x80;
    const h = Array.from(b, (x) => x.toString(16).padStart(2, '0')).join('');
    return `${h.slice(0, 8)}-${h.slice(8, 12)}-${h.slice(12, 16)}-${h.slice(16, 20)}-${h.slice(20)}`;
  };
  const base64 = (bytes) => apply(btoa_, G, [Array.from(bytes, (b) => String.fromCharCode(b)).join('')]);
  const ctorMsg = (iface, msg) => `Failed to construct '${iface}': ${msg}`;
  const execMsg = (method, iface, msg) => `Failed to execute '${method}' on '${iface}': ${msg}`;
  const args = (n, have) => `${n} argument${n > 1 ? 's' : ''} required, but only ${have} present.`;
  const needCtor = (a, n, iface) => { if (a.length < n) throw new TypeError(ctorMsg(iface, args(n, a.length))); };
  const needExec = (a, n, method, iface) => { if (a.length < n) throw new TypeError(execMsg(method, iface, args(n, a.length))); };
  const domError = (msg, name) => new DOMException(msg, name);
  // promise runs a promise operation: its exceptions are rejections.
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
  // members defines WebIDL attributes (enumerable accessors) and
  // operations.
  const members = (proto, obj) => {
    for (const [k, d] of Object.entries(Object.getOwnPropertyDescriptors(obj))) {
      Object.defineProperty(proto, k, d.get || d.set
        ? { get: d.get, set: d.set, enumerable: true, configurable: true }
        : { value: d.value, writable: true, enumerable: true, configurable: true });
    }
  };
  const iface = (cls, name) => { tag(cls, name); defineGlobal(name, cls); return cls; };
  // initMember reads a member of an event's init dictionary.
  const initMember = (init, key, test, iface, dict, type, required) => {
    const v = init[key];
    if (v === undefined) {
      if (required) throw new TypeError(ctorMsg(iface, `Failed to read the '${key}' property from '${dict}': Required member is undefined.`));
      return null;
    }
    if (v === null && !required) return null;
    if (!test(v)) throw new TypeError(ctorMsg(iface, `Failed to read the '${key}' property from '${dict}': Failed to convert value to '${type}'.`));
    return v;
  };

  // ---------------------------------------------------------------- MediaStreamTrack
  const TRACKS = new WeakMap();
  const ts = (o) => TRACKS.get(o) || invalid();
  const isTrack = (v) => isObject(v) && TRACKS.has(v);
  const HINTS = { audio: ['', 'speech', 'speaking', 'music'], video: ['', 'motion', 'detail', 'text'] };
  class MediaStreamTrack extends EventTarget {
    constructor(k, s) { if (k !== KEY) illegal(); super(); TRACKS.set(this, s); }
  }
  members(MediaStreamTrack.prototype, {
    get kind() { return ts(this).kind; },
    get id() { return ts(this).id; },
    get label() { return ts(this).label; },
    get enabled() { return ts(this).enabled; },
    set enabled(v) {
      const s = ts(this);
      s.enabled = !!v;
      if (s.source && N.rtcEnable) N.rtcEnable(s.source, s.enabled);
    },
    get muted() { return ts(this).muted; },
    get readyState() { return ts(this).readyState; },
    get stats() { ts(this); return null; },
    get contentHint() { return ts(this).contentHint; },
    set contentHint(v) { const s = ts(this); const h = String(v); if (HINTS[s.kind].includes(h)) s.contentHint = h; },
    applyConstraints(constraints = undefined) {
      return promise(() => {
        const s = ts(this);
        const c = dictionary(constraints, 'MediaTrackConstraints', execMsg('applyConstraints', 'MediaStreamTrack', ''));
        if (s.readyState === 'ended') throw new OverconstrainedError('', 'The track is not connected to any source');
        if (s.source && s.settings) {
          const [required] = inputSelection(c);
          if (required.length && !required.includes(s.settings().deviceId)) throw new OverconstrainedError('deviceId', 'The track uses a different device.');
        }
        s.constraints = Object.assign({}, c);
      });
    },
    clone() {
      const s = ts(this);
      const source = s.source && N.rtcClone ? N.rtcClone(s.source) : s.source;
      return newTrack(Object.getPrototypeOf(this).constructor === CanvasCaptureMediaStreamTrack ? CanvasCaptureMediaStreamTrack : MediaStreamTrack,
        Object.assign({}, s, { source, id: uuid(), streams: new Set(), constraints: Object.assign({}, s.constraints) }));
    },
    getCapabilities() { const s = ts(this); return s.capabilities ? s.capabilities() : {}; },
    getConstraints() { return Object.assign({}, ts(this).constraints); },
    getSettings() { const s = ts(this); return s.settings ? s.settings() : {}; },
    stop() { endTrack(this); },
    getCaptureHandle() { ts(this); return null; },
  });
  handlers(MediaStreamTrack.prototype, ['mute', 'unmute', 'ended', 'capturehandlechange']);
  iface(MediaStreamTrack, 'MediaStreamTrack');
  const newTrack = (cls, s) => {
    const track = new cls(KEY, Object.assign({ enabled: true, muted: false, readyState: 'live', contentHint: '', constraints: {}, streams: new Set() }, s));
    if (s.source && N.rtcOnEnded) N.rtcOnEnded(s.source, () => {
      if (ts(track).readyState === 'ended') return;
      endTrack(track);
      fire(track, new Event('ended'));
    });
    return track;
  };
  const endTrack = (t) => {
    const s = ts(t);
    if (s.readyState === 'ended') return;
    s.readyState = 'ended';
    if (s.source && N.rtcStop) N.rtcStop(s.source);
    for (const ms of s.streams) {
      updateActive(ms);
      for (const update of STREAMS.get(ms).attachments) update();
    }
  };

  class CanvasCaptureMediaStreamTrack extends MediaStreamTrack {
    constructor(k, s) { if (k !== KEY) illegal(); super(k, s); }
  }
  members(CanvasCaptureMediaStreamTrack.prototype, {
    get canvas() { const s = ts(this); if (!s.canvas) invalid(); return s.canvas; },
    requestFrame() { if (!ts(this).canvas) invalid(); },
  });
  iface(CanvasCaptureMediaStreamTrack, 'CanvasCaptureMediaStreamTrack');

  class BrowserCaptureMediaStreamTrack extends MediaStreamTrack {
    constructor(k, s) { if (k !== KEY) illegal(); super(k, s); }
  }
  members(BrowserCaptureMediaStreamTrack.prototype, {
    cropTo(target) { return promise(() => { ts(this); needExec(arguments, 1, 'cropTo', 'BrowserCaptureMediaStreamTrack'); }); },
    restrictTo(target) { return promise(() => { ts(this); needExec(arguments, 1, 'restrictTo', 'BrowserCaptureMediaStreamTrack'); }); },
  });
  iface(BrowserCaptureMediaStreamTrack, 'BrowserCaptureMediaStreamTrack');

  // MediaStreamTrackGenerator makes a track from frames a script writes:
  // they go nowhere.
  const GENERATORS = new WeakMap();
  class MediaStreamTrackGenerator extends MediaStreamTrack {
    constructor(init) {
      needCtor(arguments, 1, 'MediaStreamTrackGenerator');
      const o = dictionary(init, 'MediaStreamTrackGeneratorInit', ctorMsg('MediaStreamTrackGenerator', ''));
      if (o.kind === undefined) throw new TypeError(ctorMsg('MediaStreamTrackGenerator', "Failed to read the 'kind' property from 'MediaStreamTrackGeneratorInit': Required member is undefined."));
      const kind = String(o.kind);
      if (kind !== 'audio' && kind !== 'video') throw new TypeError(ctorMsg('MediaStreamTrackGenerator', 'Invalid track generator kind'));
      super(KEY, { kind, id: uuid(), label: '', enabled: true, muted: false, readyState: 'live', contentHint: '', constraints: {}, streams: new Set() });
      GENERATORS.set(this, typeof WritableStream === 'function' ? new WritableStream({ write(frame) { if (frame && typeof frame.close === 'function') frame.close(); } }) : null);
    }
    get writable() { if (!GENERATORS.has(this)) invalid(); return GENERATORS.get(this); }
  }
  iface(MediaStreamTrackGenerator, 'MediaStreamTrackGenerator');

  const PROCESSORS = new WeakMap();
  class MediaStreamTrackProcessor {
    constructor(init) {
      needCtor(arguments, 1, 'MediaStreamTrackProcessor');
      const o = dictionary(init, 'MediaStreamTrackProcessorInit', ctorMsg('MediaStreamTrackProcessor', ''));
      if (o.track === undefined) throw new TypeError(ctorMsg('MediaStreamTrackProcessor', "Failed to read the 'track' property from 'MediaStreamTrackProcessorInit': Required member is undefined."));
      if (!isTrack(o.track)) throw new TypeError(ctorMsg('MediaStreamTrackProcessor', "Failed to read the 'track' property from 'MediaStreamTrackProcessorInit': Failed to convert value to 'MediaStreamTrack'."));
      if (ts(o.track).readyState === 'ended') throw new TypeError(ctorMsg('MediaStreamTrackProcessor', 'Input track cannot be ended'));
      // no frame ever comes
      PROCESSORS.set(this, typeof ReadableStream === 'function' ? new ReadableStream({}) : null);
    }
  }
  members(MediaStreamTrackProcessor.prototype, {
    get readable() { if (!PROCESSORS.has(this)) invalid(); return PROCESSORS.get(this); },
    get totalFrames() { if (!PROCESSORS.has(this)) invalid(); return 0; },
    get discardedFrames() { if (!PROCESSORS.has(this)) invalid(); return 0; },
  });
  iface(MediaStreamTrackProcessor, 'MediaStreamTrackProcessor');

  for (const [name, keys] of [
    ['MediaStreamTrackAudioStats', ['deliveredFrames', 'deliveredFramesDuration', 'totalFrames', 'totalFramesDuration', 'latency', 'averageLatency', 'minimumLatency', 'maximumLatency']],
    ['MediaStreamTrackVideoStats', ['deliveredFrames', 'discardedFrames', 'totalFrames']],
  ]) {
    const cls = { [name]: class { constructor() { illegal(); } } }[name];
    const m = {};
    for (const k of keys) Object.defineProperty(m, k, { get: { get [k]() { return invalid(); } }.__lookupGetter__(k), enumerable: true, configurable: true });
    if (name === 'MediaStreamTrackAudioStats') m.resetLatency = function resetLatency() { invalid(); };
    m.toJSON = function toJSON() { invalid(); };
    members(cls.prototype, m);
    iface(cls, name);
  }

  // ---------------------------------------------------------------- MediaStream
  const STREAMS = new WeakMap();
  const ss = (o) => STREAMS.get(o) || invalid();
  const isStream = (v) => isObject(v) && STREAMS.has(v);
  // updateActive follows a stream's tracks: it turns inactive when its
  // last live track ends (and active when one is added), with an event.
  const updateActive = (ms) => {
    const s = STREAMS.get(ms);
    const active = s.tracks.some((t) => TRACKS.get(t).readyState === 'live');
    if (active === s.active) return;
    s.active = active;
    later(() => fire(ms, new Event(active ? 'active' : 'inactive')));
  };
  const addTo = (ms, t) => {
    const s = STREAMS.get(ms);
    if (s.tracks.includes(t)) return false;
    s.tracks.push(t);
    TRACKS.get(t).streams.add(ms);
    for (const update of s.attachments) update();
    return true;
  };
  class MediaStream extends EventTarget {
    constructor(streamOrTracks = undefined) {
      let tracks = [];
      if (arguments.length && streamOrTracks !== undefined) {
        if (isStream(streamOrTracks)) tracks = STREAMS.get(streamOrTracks).tracks.slice();
        else if (isObject(streamOrTracks) && typeof streamOrTracks[Symbol.iterator] === 'function') {
          for (const t of streamOrTracks) {
            if (!isTrack(t)) throw new TypeError(ctorMsg('MediaStream', "Failed to convert value to 'MediaStreamTrack'."));
            tracks.push(t);
          }
        } else throw new TypeError(ctorMsg('MediaStream', 'Overload resolution failed.'));
      }
      super();
      STREAMS.set(this, { id: uuid(), tracks: [], active: false, attachments: new Set() });
      for (const t of tracks) addTo(this, t);
      STREAMS.get(this).active = tracks.some((t) => TRACKS.get(t).readyState === 'live');
    }
  }
  const trackArg = (t, method) => { if (!isTrack(t)) throw new TypeError(execMsg(method, 'MediaStream', "parameter 1 is not of type 'MediaStreamTrack'.")); return t; };
  members(MediaStream.prototype, {
    get id() { return ss(this).id; },
    get active() { return ss(this).active; },
    addTrack(track) {
      ss(this);
      needExec(arguments, 1, 'addTrack', 'MediaStream');
      if (addTo(this, trackArg(track, 'addTrack'))) updateActive(this);
    },
    clone() {
      const s = ss(this);
      const c = new MediaStream();
      for (const t of s.tracks) addTo(c, t.clone());
      STREAMS.get(c).active = s.active;
      return c;
    },
    getAudioTracks() { return ss(this).tracks.filter((t) => TRACKS.get(t).kind === 'audio'); },
    getTrackById(trackId) {
      const s = ss(this);
      needExec(arguments, 1, 'getTrackById', 'MediaStream');
      const id = String(trackId);
      return s.tracks.find((t) => TRACKS.get(t).id === id) || null;
    },
    getTracks() { return ss(this).tracks.slice(); },
    getVideoTracks() { return ss(this).tracks.filter((t) => TRACKS.get(t).kind === 'video'); },
    removeTrack(track) {
      const s = ss(this);
      needExec(arguments, 1, 'removeTrack', 'MediaStream');
      trackArg(track, 'removeTrack');
      const i = s.tracks.indexOf(track);
      if (i < 0) return;
      s.tracks.splice(i, 1);
      TRACKS.get(track).streams.delete(this);
      updateActive(this);
      for (const update of s.attachments) update();
    },
  });
  handlers(MediaStream.prototype, ['addtrack', 'removetrack', 'active', 'inactive']);
  iface(MediaStream, 'MediaStream');
  defineGlobal('webkitMediaStream', MediaStream);
  const newStream = (tracks, id) => {
    const ms = new MediaStream(tracks);
    if (id !== undefined) STREAMS.get(ms).id = id;
    return ms;
  };

  class MediaStreamTrackEvent extends Event {
    #track;
    constructor(type, init) {
      needCtor(arguments, 2, 'MediaStreamTrackEvent');
      const o = dictionary(init, 'MediaStreamTrackEventInit', ctorMsg('MediaStreamTrackEvent', ''));
      const track = initMember(o, 'track', isTrack, 'MediaStreamTrackEvent', 'MediaStreamTrackEventInit', 'MediaStreamTrack', true);
      super(type, o);
      this.#track = track;
    }
    get track() { return this.#track; }
  }
  iface(MediaStreamTrackEvent, 'MediaStreamTrackEvent');

  class MediaStreamEvent extends Event {
    #stream;
    constructor(type, init = undefined) {
      needCtor(arguments, 1, 'MediaStreamEvent');
      const o = dictionary(init, 'MediaStreamEventInit', ctorMsg('MediaStreamEvent', ''));
      const stream = initMember(o, 'stream', isStream, 'MediaStreamEvent', 'MediaStreamEventInit', 'MediaStream', false);
      super(type, o);
      this.#stream = stream;
    }
    get stream() { return this.#stream; }
  }
  iface(MediaStreamEvent, 'MediaStreamEvent');

  // OverconstrainedError is a DOMException with the constraint it failed.
  const OC = new WeakMap();
  class OverconstrainedError extends DOMException {
    constructor(constraint, message = '') {
      needCtor(arguments, 1, 'OverconstrainedError');
      super(String(message), 'OverconstrainedError');
      OC.set(this, String(constraint));
    }
  }
  members(OverconstrainedError.prototype, { get constraint() { if (!OC.has(this)) invalid(); return OC.get(this); } });
  iface(OverconstrainedError, 'OverconstrainedError');

  // ---------------------------------------------------------------- canvas capture
  const CP = typeof HTMLCanvasElement === 'function' ? HTMLCanvasElement.prototype : null;
  if (CP) {
    const captureStream = {
      captureStream(frameRequestRate = undefined) {
        if (!(this instanceof HTMLCanvasElement)) invalid();
        let rate = 60;
        if (frameRequestRate !== undefined) {
          rate = Number(frameRequestRate);
          if (!Number.isFinite(rate)) throw new TypeError(execMsg('captureStream', 'HTMLCanvasElement', 'The provided double value is non-finite.'));
          if (rate < 0) throw domError(execMsg('captureStream', 'HTMLCanvasElement', 'Given frame rate is not supported.'), 'NotSupportedError');
        }
        if (N.cvTainted(this)) throw domError(execMsg('captureStream', 'HTMLCanvasElement', 'Canvas is not origin-clean.'), 'SecurityError');
        const canvas = this;
        const label = base64(random(64));
        const size = () => [canvas.width, canvas.height];
        const t = newTrack(CanvasCaptureMediaStreamTrack, {
          kind: 'video', id: uuid(), label, canvas,
          settings() { const [w, h] = size(); return { aspectRatio: w / h, deviceId: label, frameRate: rate, height: h, resizeMode: 'none', width: w }; },
          capabilities() {
            const [w, h] = size();
            return { aspectRatio: { max: w, min: 1 / h }, deviceId: label, facingMode: [], frameRate: { max: rate, min: 0 }, height: { max: h, min: 1 }, resizeMode: ['none', 'crop-and-scale'], width: { max: w, min: 1 } };
          },
        });
        return newStream([t]);
      },
    }.captureStream;
    define(CP, 'captureStream', captureStream);
  }

  // HTMLMediaElement.srcObject plays native tracks from an attached stream.
  const MP = typeof HTMLMediaElement === 'function' ? HTMLMediaElement.prototype : null;
  const srcDesc = MP && Object.getOwnPropertyDescriptor(MP, 'srcObject');
  if (srcDesc && srcDesc.get && srcDesc.set) {
    const SRC = new WeakMap();
    const get = srcDesc.get, set = srcDesc.set;
    const attached = new WeakMap();
    const attach = (element, stream) => {
      if (!N.rtcAttach) return;
      const previous = attached.get(element);
      if (previous) {
        STREAMS.get(previous.stream).attachments.delete(previous.change);
        attached.delete(element);
      }
      if (!stream) {
        if (previous) N.rtcAttach(element, null, true);
        return;
      }
      const state = STREAMS.get(stream);
      const change = (replace = false) => N.rtcAttach(element, state.tracks.map((t) => TRACKS.get(t))
        .filter((t) => t.readyState === 'live' && t.source).map((t) => t.source), replace);
      state.attachments.add(change);
      attached.set(element, { stream, change });
      change(true);
    };
    Object.defineProperty(MP, 'srcObject', Object.assign({}, srcDesc, {
      get: { get srcObject() { const v = apply(get, this, []); return SRC.has(this) ? SRC.get(this) : v; } }.__lookupGetter__('srcObject'),
      set: { set srcObject(v) {
        if (isStream(v)) { apply(get, this, []); if (SRC.get(this) !== v) attach(this, v); SRC.set(this, v); return; }
        apply(set, this, [v]);
        attach(this, null);
        SRC.delete(this);
      } }.__lookupSetter__('srcObject'),
    }));
  }

  // ---------------------------------------------------------------- MediaRecorder
  // The native recorder packages one encoded audio track. Keep the
  // simulated Chrome format list only in realms without a recorder.
  const RECORDER_CODECS = N.rtcRecord ? {
    'audio/webm': ['opus'],
    'audio/mp4': ['opus', 'mp4a.40.2'],
  } : {
    'video/webm': ['vp8', 'vp9', 'h264', 'avc1', 'av1', 'opus', 'pcm', 'vp8.0', 'vp9.0', 'av01'],
    'video/x-matroska': ['vp8', 'vp9', 'h264', 'avc1', 'av1', 'opus', 'pcm', 'vp8.0', 'vp9.0', 'av01'],
    'audio/webm': ['opus', 'pcm'],
    'video/mp4': ['avc1', 'avc3', 'vp9', 'vp09', 'av01', 'av1', 'opus'],
    'audio/mp4': ['opus', 'mp4a.40.2'],
  };
  const parseRecorderType = (type) => {
    const s = String(type);
    if (s === '') return { container: '', codecs: [] };
    const m = /^\s*([^;\s]+)\s*(?:;\s*codecs\s*=\s*"?([^"]*)"?\s*)?$/i.exec(s);
    if (!m) return null;
    const container = m[1].toLowerCase();
    if (!RECORDER_CODECS[container]) return null;
    const codecs = m[2] === undefined ? [] : m[2].split(',').map((c) => c.trim().toLowerCase()).filter((c) => c);
    if (N.rtcRecord && codecs.length > 1) return null;
    for (const c of codecs) {
      const base = c.split('.')[0];
      const ok = RECORDER_CODECS[container].includes(c) || ((base === 'avc1' || base === 'avc3') && RECORDER_CODECS[container].includes(base));
      if (!ok) return null;
    }
    return { container, codecs };
  };
  const RECORDERS = new WeakMap();
  const rs = (o) => RECORDERS.get(o) || invalid();
  class BlobEvent extends Event {
    #data; #timecode;
    constructor(type, init) {
      needCtor(arguments, 2, 'BlobEvent');
      const o = dictionary(init, 'BlobEventInit', ctorMsg('BlobEvent', ''));
      const data = initMember(o, 'data', (v) => v instanceof Blob, 'BlobEvent', 'BlobEventInit', 'Blob', true);
      super(type, o);
      this.#data = data;
      this.#timecode = o.timecode === undefined ? 0 : Number(o.timecode);
    }
    get data() { return this.#data; }
    get timecode() { return this.#timecode; }
  }
  iface(BlobEvent, 'BlobEvent');
  class MediaRecorder extends EventTarget {
    constructor(stream, options = undefined) {
      needCtor(arguments, 1, 'MediaRecorder');
      if (!isStream(stream)) throw new TypeError(ctorMsg('MediaRecorder', "parameter 1 is not of type 'MediaStream'."));
      const o = dictionary(options, 'MediaRecorderOptions', ctorMsg('MediaRecorder', ''));
      const mimeType = o.mimeType === undefined ? '' : String(o.mimeType);
      const requested = parseRecorderType(mimeType);
      if (!requested) throw domError(ctorMsg('MediaRecorder', `Failed to initialize native MediaRecorder the type provided (${mimeType}) is not supported.`), 'NotSupportedError');
      let video = 2500000, audio = 128000;
      if (o.bitsPerSecond !== undefined) {
        const bps = Number(o.bitsPerSecond) >>> 0;
        audio = Math.max(Math.min(Math.floor(bps / 10), 500000), 6000);
        video = bps - audio;
      }
      if (o.videoBitsPerSecond !== undefined) video = Number(o.videoBitsPerSecond) >>> 0;
      if (o.audioBitsPerSecond !== undefined) audio = Number(o.audioBitsPerSecond) >>> 0;
      const mode = o.audioBitrateMode === undefined ? 'variable' : enumValue(o.audioBitrateMode, ['constant', 'variable'], 'BitrateMode', ctorMsg('MediaRecorder', "Failed to read the 'audioBitrateMode' property from 'MediaRecorderOptions': "));
      super();
      RECORDERS.set(this, { stream, mimeType, requested, state: 'inactive', video, audio, mode, started: 0 });
    }
    static isTypeSupported(type) {
      needExec(arguments, 1, 'isTypeSupported', 'MediaRecorder');
      return parseRecorderType(type) !== null;
    }
  }
  const recorderState = (r, method, want) => {
    const s = rs(r);
    if (want ? s.state !== want : s.state === 'inactive') throw domError(execMsg(method, 'MediaRecorder', `The MediaRecorder's state is '${s.state}'.`), 'InvalidStateError');
    return s;
  };
  const recorderData = (s, final) => {
    const data = s.control ? [s.control(final ? 'stop' : 'data')] : [];
    const time = now();
    if (s.first === undefined) s.first = time;
    return new BlobEvent('dataavailable', { data: new Blob(data, { type: s.mimeType }), timecode: time - s.first });
  };
  const finishRecorder = (r, s, error) => {
    if (s.state === 'inactive') return;
    s.state = 'inactive';
    if (s.timer !== undefined) apply(clearTimeout_, G, [s.timer]);
    if (s.update) ss(s.stream).attachments.delete(s.update);
    const event = recorderData(s, true);
    s.timer = s.control = s.update = undefined;
    later(() => {
      if (error) fire(r, new ErrorEvent('error', { error }));
      fire(r, event);
      fire(r, new Event('stop'));
    });
  };
  members(MediaRecorder.prototype, {
    get stream() { return rs(this).stream; },
    get mimeType() { return rs(this).mimeType; },
    get state() { return rs(this).state; },
    get videoBitsPerSecond() { return rs(this).video; },
    get audioBitsPerSecond() { return rs(this).audio; },
    get audioBitrateMode() { return rs(this).mode; },
    pause() {
      const s = recorderState(this, 'pause');
      if (s.state === 'paused') return;
      s.state = 'paused';
      if (s.control) s.control('pause');
      later(() => fire(this, new Event('pause')));
    },
    requestData() {
      const s = recorderState(this, 'requestData');
      const event = recorderData(s, false);
      later(() => fire(this, event));
    },
    resume() {
      const s = recorderState(this, 'resume');
      if (s.state === 'recording') return;
      s.state = 'recording';
      if (s.control) s.control('resume');
      later(() => fire(this, new Event('resume')));
    },
    start(timeslice = undefined) {
      const s = recorderState(this, 'start', 'inactive');
      const tracks = STREAMS.get(s.stream).tracks;
      if (!tracks.length) throw domError(execMsg('start', 'MediaRecorder', 'The MediaRecorder cannot start becausethere are no audio or video tracks available.'), 'NotSupportedError');
      const slice = timeslice === undefined ? 0xffffffff : Number(timeslice) >>> 0;
      const live = tracks.filter(t => ts(t).readyState === 'live');
      if (!live.length) throw domError(execMsg('start', 'MediaRecorder', 'The stream is inactive.'), 'NotSupportedError');
      const hasVideo = live.some(t => ts(t).kind === 'video'), hasAudio = live.some(t => ts(t).kind === 'audio');
      if (N.rtcRecord) {
        const { container, codecs } = s.requested;
        const recording = live.length === 1 && N.rtcRecord(ts(live[0]).source, container, codecs.join(','),
          () => finishRecorder(this, s, domError('Recording buffer full.', 'UnknownError')));
        if (!recording) throw domError(execMsg('start', 'MediaRecorder', 'Cannot record these tracks in the requested format.'), 'NotSupportedError');
        [s.mimeType, s.control] = recording;
        const initial = tracks.slice();
        s.update = () => {
          if (tracks.length !== initial.length || initial.some(t => !tracks.includes(t))) {
            finishRecorder(this, s, domError('The track set changed.', 'InvalidModificationError'));
          } else if (ts(live[0]).readyState === 'ended') {
            finishRecorder(this, s);
          }
        };
        ss(s.stream).attachments.add(s.update);
      }
      s.state = 'recording';
      s.first = undefined;
      const gen = ++s.started;
      // the encoder is set up asynchronously: start comes after pause and
      // resume events of the same task, and the type then shows
      later(() => {
        if (gen !== s.started) return;
        if (s.mimeType === '' || !s.mimeType.includes('codecs')) {
          const container = s.mimeType ? s.mimeType.split(';')[0].toLowerCase() : (hasVideo ? 'video/webm' : 'audio/webm');
          const codecs = [];
          if (hasVideo) codecs.push(container.endsWith('mp4') ? 'avc1.42001f' : 'vp8');
          if (hasAudio) codecs.push('opus');
          s.mimeType = `${container};codecs=${codecs.join(',')}`;
        }
        fire(this, new Event('start'));
      }, s.control ? 0 : 10);
      if (s.control && slice < 0x7fffffff) {
        const tick = () => {
          if (s.started !== gen || s.state === 'inactive') return;
          s.timer = later(tick, Math.max(slice, 20));
          if (s.state === 'recording') fire(this, recorderData(s, false));
        };
        s.timer = later(tick, Math.max(slice, 20));
      }
    },
    stop() { finishRecorder(this, rs(this)); },
  });
  handlers(MediaRecorder.prototype, ['start', 'stop', 'dataavailable', 'pause', 'resume', 'error']);
  iface(MediaRecorder, 'MediaRecorder');

  // ---------------------------------------------------------------- ImageCapture
  const CAPTURES = new WeakMap();
  class ImageCapture {
    constructor(track) {
      needCtor(arguments, 1, 'ImageCapture');
      if (!isTrack(track)) throw new TypeError(ctorMsg('ImageCapture', "parameter 1 is not of type 'MediaStreamTrack'."));
      if (TRACKS.get(track).kind !== 'video') throw domError(ctorMsg('ImageCapture', 'Cannot create an ImageCapturer from a non-video Track.'), 'NotSupportedError');
      CAPTURES.set(this, track);
    }
  }
  const capture = (o) => CAPTURES.get(o) || invalid();
  members(ImageCapture.prototype, {
    get track() { return capture(this); },
    getPhotoCapabilities() { return promise(() => { capture(this); return { redEyeReduction: 'never' }; }); },
    getPhotoSettings() { return promise(() => { capture(this); return { imageHeight: 0, imageWidth: 0 }; }); },
    // no frame ever arrives to grab
    grabFrame() { return promise(() => { capture(this); return Promise.reject(null); }); },
    takePhoto(photoSettings = undefined) { return promise(() => { capture(this); throw domError('setPhotoOptions failed', 'UnknownError'); }); },
  });
  iface(ImageCapture, 'ImageCapture');

  // ---------------------------------------------------------------- screen capture helpers
  class CaptureController extends EventTarget {
    #zoom = null;
    constructor() { super(); }
  }
  const ccCheck = (o) => (o instanceof CaptureController ? o : invalid());
  members(CaptureController.prototype, {
    setFocusBehavior(focusBehavior) {
      ccCheck(this);
      needExec(arguments, 1, 'setFocusBehavior', 'CaptureController');
      enumValue(focusBehavior, ['focus-capturing-application', 'focus-captured-surface', 'no-focus-change'], 'CaptureStartFocusBehavior', execMsg('setFocusBehavior', 'CaptureController', ''));
      throw domError(execMsg('setFocusBehavior', 'CaptureController', 'getDisplayMedia() not called yet.'), 'InvalidStateError');
    },
    get zoomLevel() { ccCheck(this); return null; },
    decreaseZoomLevel() { return promise(() => { ccCheck(this); throw domError('Capture-session not started.', 'InvalidStateError'); }); },
    forwardWheel(element) { return promise(() => { ccCheck(this); needExec(arguments, 1, 'forwardWheel', 'CaptureController'); throw domError('Capture-session not started.', 'InvalidStateError'); }); },
    getSupportedZoomLevels() { ccCheck(this); throw domError(execMsg('getSupportedZoomLevels', 'CaptureController', 'Capture-session not started.'), 'InvalidStateError'); },
    increaseZoomLevel() { return promise(() => { ccCheck(this); throw domError('Capture-session not started.', 'InvalidStateError'); }); },
    resetZoomLevel() { return promise(() => { ccCheck(this); throw domError('Capture-session not started.', 'InvalidStateError'); }); },
  });
  handlers(CaptureController.prototype, ['zoomlevelchange']);
  iface(CaptureController, 'CaptureController');
  for (const name of ['CropTarget', 'RestrictionTarget']) {
    const own = new WeakSet();
    const cls = { [name]: class { constructor(k) { if (k !== KEY) illegal(); own.add(this); } } }[name];
    define(cls, 'fromElement', { fromElement(element) {
      return promise(() => {
        needExec(arguments, 1, 'fromElement', name);
        if (!(element instanceof Element)) throw new TypeError(execMsg('fromElement', name, "parameter 1 is not of type 'Element'."));
        return new cls(KEY);
      });
    } }.fromElement);
    Object.defineProperty(cls, 'fromElement', { enumerable: true });
    iface(cls, name);
  }

  const constraintIDs = v => v == null ? [] : (Array.isArray(v) ? v.map(String) : [String(v)]);
  const inputSelection = request => {
    if (!request) return null;
    const id = request.deviceId;
    return isObject(id) && !Array.isArray(id)
      ? [constraintIDs(id.exact), constraintIDs(id.ideal)]
      : [[], constraintIDs(id)];
  };
  const captureDevices = (constraints) => promise(async () => {
    const tracks = await N.rtcCapture(inputSelection(constraints.audio), inputSelection(constraints.video)).catch(error => {
      if (error.name === 'OverconstrainedError') throw new OverconstrainedError('deviceId', 'The requested capture device is unavailable.');
      throw error;
    });
    return newStream(tracks.map(([kind, source, width, height, channelCount, deviceId, label]) => {
      const video = kind === 'video';
      return newTrack(MediaStreamTrack, {
        kind, source, id: uuid(), label,
        constraints: typeof constraints[kind] === 'object' ? Object.assign({}, constraints[kind]) : {},
        capabilities: () => ({ deviceId }),
        settings: () => video ? { deviceId, width, height, frameRate: 30 } : { deviceId, channelCount, sampleRate: 48000 },
      });
    }));
  });

  // for webrtc.js and navapis.js
  N.rtcMedia = { newTrack, newStream, MediaStreamTrack, isTrack, isStream, TRACKS, STREAMS, addTo, endTrack, uuid, capture: captureDevices };
})
