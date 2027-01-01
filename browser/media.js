(function (N) {
  'use strict';
  // Media data types that need no decoder: MediaError, VTTRegion (WebVTT;
  // the parser's, as Chrome exposes no VTTRegion) and VideoColorSpace
  // (WebCodecs).
  const G = globalThis;
  const define = (obj, name, value) =>
    Object.defineProperty(obj, name, { value, writable: true, configurable: true, enumerable: false });
  const defineGlobal = (name, value) => { if (!(name in G)) define(G, name, value); };
  const tag = (cls, name) =>
    Object.defineProperty(cls.prototype, Symbol.toStringTag, { value: name, configurable: true });
  const isObject = (v) => v !== null && (typeof v === 'object' || typeof v === 'function');
  const slots = new WeakMap();
  const slot = (o) => slots.get(o) || (() => { throw new TypeError('Illegal invocation'); })();

  // ---------------------------------------------------------------- MediaError
  class MediaError {
    constructor() { throw new TypeError('Illegal constructor'); }
    get code() { return slot(this).code; }
    get message() { return slot(this).message; }
  }
  for (const [k, v] of [['MEDIA_ERR_ABORTED', 1], ['MEDIA_ERR_NETWORK', 2], ['MEDIA_ERR_DECODE', 3], ['MEDIA_ERR_SRC_NOT_SUPPORTED', 4]]) {
    Object.defineProperty(MediaError, k, { value: v, enumerable: true });
    Object.defineProperty(MediaError.prototype, k, { value: v, enumerable: true });
  }
  tag(MediaError, 'MediaError');
  N.newMediaError = (code, message) => { const e = Object.create(MediaError.prototype); slots.set(e, { code, message: String(message || '') }); return e; };
  defineGlobal('MediaError', MediaError);

  // ---------------------------------------------------------------- VTTRegion
  const finite = (v, what) => {
    const n = Number(v);
    if (!Number.isFinite(n)) throw new TypeError(`Failed to set the '${what}' property on 'VTTRegion': The provided double value is non-finite.`);
    return n;
  };
  const percent = (v, what) => {
    const n = finite(v, what);
    if (n < 0 || n > 100) throw new DOMException(`Failed to set the '${what}' property on 'VTTRegion': The value provided (${n}) is not between 0 and 100.`, 'IndexSizeError');
    return n;
  };
  class VTTRegion {
    constructor() {
      slots.set(this, { id: '', width: 100, lines: 3, regionAnchorX: 0, regionAnchorY: 100, viewportAnchorX: 0, viewportAnchorY: 100, scroll: '' });
    }
    get id() { return slot(this).id; }
    set id(v) { slot(this).id = String(v); }
    get lines() { return slot(this).lines; }
    set lines(v) { const n = Number(v); slot(this).lines = Number.isFinite(n) ? Math.trunc(n) >>> 0 : 0; }
    get scroll() { return slot(this).scroll; }
    set scroll(v) { v = String(v); if (v === '' || v === 'up') slot(this).scroll = v; }
  }
  for (const k of ['width', 'regionAnchorX', 'regionAnchorY', 'viewportAnchorX', 'viewportAnchorY']) {
    Object.defineProperty(VTTRegion.prototype, k, {
      get() { return slot(this)[k]; },
      set(v) { const s = slot(this); s[k] = percent(v, k); },
      enumerable: true, configurable: true,
    });
  }
  tag(VTTRegion, 'VTTRegion');

  // ---------------------------------------------------------------- VideoColorSpace
  const enums = {
    primaries: ['bt709', 'bt470bg', 'smpte170m', 'bt2020', 'smpte432'],
    transfer: ['bt709', 'smpte170m', 'iec61966-2-1', 'linear', 'pq', 'hlg'],
    matrix: ['rgb', 'bt709', 'bt470bg', 'smpte170m', 'bt2020-ncl'],
  };
  class VideoColorSpace {
    constructor(init = undefined) {
      if (init !== undefined && init !== null && !isObject(init)) throw new TypeError("Failed to construct 'VideoColorSpace': The provided value is not of type 'VideoColorSpaceInit'.");
      const o = init || {};
      const s = { fullRange: null, matrix: null, primaries: null, transfer: null };
      const fr = o.fullRange;
      if (fr !== undefined && fr !== null) s.fullRange = !!fr;
      for (const k of ['matrix', 'primaries', 'transfer']) {
        const raw = o[k];
        if (raw === undefined || raw === null) continue;
        const v = String(raw);
        if (!enums[k].includes(v)) throw new TypeError(`Failed to construct 'VideoColorSpace': The provided value '${v}' is not a valid enum value.`);
        s[k] = v;
      }
      slots.set(this, s);
    }
    get primaries() { return slot(this).primaries; }
    get transfer() { return slot(this).transfer; }
    get matrix() { return slot(this).matrix; }
    get fullRange() { return slot(this).fullRange; }
    toJSON() { const s = slot(this); return { fullRange: s.fullRange, matrix: s.matrix, primaries: s.primaries, transfer: s.transfer }; }
  }
  tag(VideoColorSpace, 'VideoColorSpace');
  defineGlobal('VideoColorSpace', VideoColorSpace);

  // ---------------------------------------------------------------- WebCodecs
  // EncodedAudioChunk/EncodedVideoChunk and the AudioDecoder, VideoDecoder,
  // AudioEncoder and VideoEncoder state machines (configure, control message
  // queue, flush, reset, close), VideoFrame and AudioData. Decoders decode
  // through webcodecs.go (the page's CodecHost, or PCM itself), video
  // encoders encode through webcodecs_encoder.go (its EncoderHost). Audio
  // encoders report every configuration unsupported, so a configured one
  // closes with NotSupportedError once its configure message runs.
  if (typeof EventTarget === 'function' && !('AudioDecoder' in G)) {
    const KEY = {};
    const setTimeoutRef = setTimeout;
    const queueTask = (fn) => setTimeoutRef(fn, 0);
    const fireTrusted = (target, ev) => (typeof N.dispatchTrusted === 'function' ? N.dispatchTrusted(target, ev) : target.dispatchEvent(ev));
    // Intrinsic accessors: page code can't intercept them with own properties.
    const desc = (o, k) => Object.getOwnPropertyDescriptor(o, k);
    const TA = Object.getPrototypeOf(Uint8Array.prototype);
    const TA_BUFFER = desc(TA, 'buffer').get, TA_OFFSET = desc(TA, 'byteOffset').get, TA_LENGTH = desc(TA, 'byteLength').get;
    const DV_BUFFER = desc(DataView.prototype, 'buffer').get, DV_OFFSET = desc(DataView.prototype, 'byteOffset').get, DV_LENGTH = desc(DataView.prototype, 'byteLength').get;
    const AB_DETACHED = (desc(ArrayBuffer.prototype, 'detached') || {}).get;
    const AB_LENGTH = desc(ArrayBuffer.prototype, 'byteLength').get;
    const AB_TRANSFER = ArrayBuffer.prototype.transfer;
    const SAB = G.SharedArrayBuffer;
    // goja's byteLength getter throws on a detached buffer: brand-check
    // through the detached getter when there is one.
    const isAB = (v) => { try { (AB_DETACHED || AB_LENGTH).call(v); return true; } catch { return false; } };
    const isSAB = (v) => typeof SAB === 'function' && v instanceof SAB;
    const isBufferSource = (v) => ArrayBuffer.isView(v) || isAB(v) || isSAB(v);
    // { buffer, offset, length } of a BufferSource, read through intrinsics.
    const region = (v) => {
      if (ArrayBuffer.isView(v)) {
        let buffer, ta = true;
        try { buffer = TA_BUFFER.call(v); } catch { buffer = DV_BUFFER.call(v); ta = false; }
        if (isDetached(buffer)) return { buffer, offset: 0, length: 0 };
        return ta ? { buffer, offset: TA_OFFSET.call(v), length: TA_LENGTH.call(v) } : { buffer, offset: DV_OFFSET.call(v), length: DV_LENGTH.call(v) };
      }
      if (isAB(v)) return { buffer: v, offset: 0, length: isDetached(v) ? 0 : AB_LENGTH.call(v) };
      return { buffer: v, offset: 0, length: v.byteLength };
    };
    const isDetached = (buf) => (AB_DETACHED && isAB(buf) ? AB_DETACHED.call(buf) : false);
    const copyBytes = (v) => {
      const r = region(v);
      if (isDetached(r.buffer)) return new Uint8Array(0);
      return new Uint8Array(r.buffer, r.offset, r.length).slice();
    };
    const enforceInt = (v, min, max, what) => {
      let n = Number(v);
      if (!Number.isFinite(n) || (n = Math.trunc(n)) < min || n > max) throw new TypeError(`${what}: Value is outside the '${min < 0 ? 'long long' : 'unsigned long long'}' value range.`);
      return n === 0 ? 0 : n;
    };
    const toULong = (v) => { const n = Number(v); return Number.isFinite(n) ? Math.trunc(n) >>> 0 : 0; };

    // ---- encoded chunks
    const CHUNKS = new WeakMap();
    const chunkSlot = (o) => { const c = CHUNKS.get(o); if (!c) throw new TypeError('Illegal invocation'); return c; };
    const makeChunkClass = (iface) => {
      const fail = (msg) => new TypeError(`Failed to construct '${iface}': ${msg}`);
      const cls = {
        [iface]: class {
          constructor(init) {
            if (arguments.length < 1) throw fail('1 argument required, but only 0 present.');
            if (!isObject(init)) throw fail(`The provided value is not of type '${iface}Init'.`);
            // Dictionary members are read in lexicographic order.
            const data = init.data;
            if (data === undefined) throw fail(`Failed to read the 'data' property from '${iface}Init': Required member is undefined.`);
            if (!isBufferSource(data)) throw fail(`Failed to read the 'data' property from '${iface}Init': The provided value is not of type '(ArrayBuffer or ArrayBufferView)'.`);
            const dv = init.duration;
            const duration = dv === undefined ? null : enforceInt(dv, 0, Number.MAX_SAFE_INTEGER, `Failed to construct '${iface}'`);
            const tv = init.timestamp;
            if (tv === undefined) throw fail(`Failed to read the 'timestamp' property from '${iface}Init': Required member is undefined.`);
            const timestamp = enforceInt(tv, -Number.MAX_SAFE_INTEGER, Number.MAX_SAFE_INTEGER, `Failed to construct '${iface}'`);
            const xv = init.transfer;
            let transfer = [];
            if (xv !== undefined) {
              if (!isObject(xv) || typeof xv[Symbol.iterator] !== 'function') throw fail("Failed to read the 'transfer' property: The provided value cannot be converted to a sequence.");
              transfer = Array.from(xv);
              for (const b of transfer) if (!isAB(b)) throw fail("Failed to read the 'transfer' property: The provided value is not of type 'ArrayBuffer'.");
            }
            const ty = init.type;
            if (ty === undefined) throw fail(`Failed to read the 'type' property from '${iface}Init': Required member is undefined.`);
            const type = String(ty);
            if (type !== 'key' && type !== 'delta') throw fail(`Failed to read the 'type' property from '${iface}Init': The provided value '${type}' is not a valid enum value of type EncodedAudioChunkType.`);
            if (new Set(transfer).size !== transfer.length) throw new DOMException(`Failed to construct '${iface}': Duplicate ArrayBuffers in transfer.`, 'DataCloneError');
            for (const b of transfer) if (isDetached(b)) throw new DOMException(`Failed to construct '${iface}': An ArrayBuffer in transfer is detached.`, 'DataCloneError');
            const bytes = copyBytes(data);
            if (AB_TRANSFER) for (const b of transfer) AB_TRANSFER.call(b);
            CHUNKS.set(this, { type, timestamp, duration, bytes });
          }
          get type() { return chunkSlot(this).type; }
          get timestamp() { return chunkSlot(this).timestamp; }
          get duration() { return chunkSlot(this).duration; }
          get byteLength() { return chunkSlot(this).bytes.length; }
          copyTo(destination) {
            const s = chunkSlot(this);
            if (arguments.length < 1) throw new TypeError(`Failed to execute 'copyTo' on '${iface}': 1 argument required, but only 0 present.`);
            if (!isBufferSource(destination)) throw new TypeError(`Failed to execute 'copyTo' on '${iface}': The provided value is not of type '(ArrayBuffer or ArrayBufferView)'.`);
            const r = region(destination);
            if (isDetached(r.buffer) || r.length < s.bytes.length) throw new TypeError(`Failed to execute 'copyTo' on '${iface}': destination is not large enough.`);
            new Uint8Array(r.buffer, r.offset, s.bytes.length).set(s.bytes);
          }
        },
      }[iface];
      if (N.cloneSym) {
        define(cls.prototype, N.cloneSym, function () {
          const c = Object.create(cls.prototype);
          CHUNKS.set(c, Object.assign({}, chunkSlot(this)));
          return c;
        });
      }
      tag(cls, iface);
      return cls;
    };
    const EncodedAudioChunk = makeChunkClass('EncodedAudioChunk');
    const EncodedVideoChunk = makeChunkClass('EncodedVideoChunk');

    // ---- configurations
    const enumOf = (v, values, def) => { if (v === undefined) return def; const s = String(v); if (!values.includes(s)) throw new TypeError(`The provided value '${s}' is not a valid enum value.`); return s; };
    const required = (o, k, dict) => { const v = o[k]; if (v === undefined) throw new TypeError(`Failed to read the '${k}' property from '${dict}': Required member is undefined.`); return v; };
    const bufferMember = (v, k) => {
      if (v === undefined) return undefined;
      if (!isBufferSource(v)) throw new TypeError(`Failed to read the '${k}' property: The provided value is not of type '(ArrayBuffer or ArrayBufferView)'.`);
      return v;
    };
    const optULong = (o, k) => { const v = o[k]; return v === undefined ? undefined : toULong(v); };
    const opt = (o, k, conv, def = undefined) => { const v = o[k]; return v === undefined ? def : conv(v); };
    const subDict = (v, fields) => {
      if (v === undefined || v === null) return undefined;
      if (!isObject(v)) throw new TypeError('The provided value is not an object.');
      const out = {};
      for (const [k, conv] of fields) { const x = v[k]; if (x !== undefined) out[k] = conv(x); }
      return out;
    };
    const num = (x) => Number(x);
    const HW = ['no-preference', 'prefer-hardware', 'prefer-software'];
    // Each returns { dict, valid } where dict is the converted dictionary.
    const audioDecoderConfig = (c) => {
      if (!isObject(c)) throw new TypeError("The provided value is not of type 'AudioDecoderConfig'.");
      const d = {};
      d.codec = String(required(c, 'codec', 'AudioDecoderConfig'));
      d.description = bufferMember(c.description, 'description');
      d.numberOfChannels = toULong(required(c, 'numberOfChannels', 'AudioDecoderConfig'));
      d.sampleRate = toULong(required(c, 'sampleRate', 'AudioDecoderConfig'));
      const valid = d.codec.trim() !== '' && d.numberOfChannels > 0 && d.sampleRate > 0 && !(d.description && isDetached(region(d.description).buffer));
      return { d, valid };
    };
    const videoDecoderConfig = (c) => {
      if (!isObject(c)) throw new TypeError("The provided value is not of type 'VideoDecoderConfig'.");
      const d = {};
      d.codec = String(required(c, 'codec', 'VideoDecoderConfig'));
      d.codedHeight = optULong(c, 'codedHeight');
      d.codedWidth = optULong(c, 'codedWidth');
      d.colorSpace = subDict(c.colorSpace, [['fullRange', Boolean], ['matrix', String], ['primaries', String], ['transfer', String]]);
      d.description = bufferMember(c.description, 'description');
      d.displayAspectHeight = optULong(c, 'displayAspectHeight');
      d.displayAspectWidth = optULong(c, 'displayAspectWidth');
      d.flip = opt(c, 'flip', Boolean, false);
      d.hardwareAcceleration = enumOf(c.hardwareAcceleration, HW, 'no-preference');
      d.optimizeForLatency = opt(c, 'optimizeForLatency', Boolean);
      d.rotation = opt(c, 'rotation', toULong, 0);
      let valid = d.codec.trim() !== '';
      if ((d.codedWidth === undefined) !== (d.codedHeight === undefined) || d.codedWidth === 0 || d.codedHeight === 0) valid = false;
      if ((d.displayAspectWidth === undefined) !== (d.displayAspectHeight === undefined) || d.displayAspectWidth === 0 || d.displayAspectHeight === 0) valid = false;
      if (d.description && isDetached(region(d.description).buffer)) valid = false;
      return { d, valid };
    };
    const audioEncoderConfig = (c) => {
      if (!isObject(c)) throw new TypeError("The provided value is not of type 'AudioEncoderConfig'.");
      const d = {};
      d.aac = subDict(c.aac, [['format', String]]);
      d.bitrate = opt(c, 'bitrate', (v) => enforceInt(v, 0, Number.MAX_SAFE_INTEGER, 'bitrate'));
      d.bitrateMode = enumOf(c.bitrateMode, ['constant', 'variable'], 'variable');
      d.codec = String(required(c, 'codec', 'AudioEncoderConfig'));
      d.flac = subDict(c.flac, [['blockSize', toULong], ['compressLevel', toULong]]);
      d.numberOfChannels = toULong(required(c, 'numberOfChannels', 'AudioEncoderConfig'));
      d.opus = subDict(c.opus, [['application', String], ['complexity', toULong], ['format', String], ['frameDuration', num], ['packetlossperc', toULong], ['signal', String], ['usedtx', Boolean], ['useinbandfec', Boolean]]);
      d.sampleRate = toULong(required(c, 'sampleRate', 'AudioEncoderConfig'));
      let valid = d.codec.trim() !== '' && d.numberOfChannels > 0 && d.sampleRate > 0 && d.bitrate !== 0;
      if (d.opus) {
        if (d.opus.complexity !== undefined && d.opus.complexity > 10) valid = false;
        if (d.opus.packetlossperc !== undefined && d.opus.packetlossperc > 100) valid = false;
      }
      if (d.flac && d.flac.compressLevel !== undefined && d.flac.compressLevel > 8) valid = false;
      return { d, valid };
    };
    const videoEncoderConfig = (c) => {
      if (!isObject(c)) throw new TypeError("The provided value is not of type 'VideoEncoderConfig'.");
      const d = {};
      d.alpha = enumOf(c.alpha, ['keep', 'discard'], 'discard');
      d.avc = subDict(c.avc, [['format', (v) => enumOf(v, ['annexb', 'avc'])]]);
      d.bitrate = opt(c, 'bitrate', (v) => enforceInt(v, 0, Number.MAX_SAFE_INTEGER, 'bitrate'));
      d.bitrateMode = enumOf(c.bitrateMode, ['constant', 'variable', 'quantizer'], 'variable');
      d.codec = String(required(c, 'codec', 'VideoEncoderConfig'));
      d.contentHint = opt(c, 'contentHint', String);
      d.displayHeight = optULong(c, 'displayHeight');
      d.displayWidth = optULong(c, 'displayWidth');
      d.framerate = opt(c, 'framerate', Number);
      d.hardwareAcceleration = enumOf(c.hardwareAcceleration, HW, 'no-preference');
      d.height = enforceInt(required(c, 'height', 'VideoEncoderConfig'), 0, 4294967295, 'height');
      d.hevc = subDict(c.hevc, [['format', String]]);
      d.latencyMode = enumOf(c.latencyMode, ['quality', 'realtime'], 'quality');
      d.scalabilityMode = opt(c, 'scalabilityMode', String);
      d.width = enforceInt(required(c, 'width', 'VideoEncoderConfig'), 0, 4294967295, 'width');
      let valid = d.codec.trim() !== '' && d.width > 0 && d.height > 0 && d.bitrate !== 0;
      if ((d.displayWidth === undefined) !== (d.displayHeight === undefined) || d.displayWidth === 0 || d.displayHeight === 0) valid = false;
      if (d.framerate !== undefined && !(d.framerate > 0)) valid = false;
      return { d, valid };
    };
    // "Clone configuration": the dictionary's present members, buffers copied.
    const cloneConfig = (d) => {
      const out = {};
      for (const [k, v] of Object.entries(d)) {
        if (v === undefined) continue;
        if (k === 'description') out[k] = copyBytes(v).buffer;
        else out[k] = isObject(v) ? Object.assign({}, v) : v;
      }
      return out;
    };

    // ---- codecs
    const CODECS = new WeakMap();
    // A codec works, and calls back, in the realm it was made in: once that
    // realm's document is gone, it is closed without calling back.
    const realmGone = () => typeof N.realmGone === 'function' && N.realmGone();
    const codecSlot = (o) => {
      const c = CODECS.get(o);
      if (!c) throw new TypeError('Illegal invocation');
      if (c.state !== 'closed' && realmGone()) closeCodec(o, c, abortError('the document going away'));
      return c;
    };
    const notSupported = () => new DOMException('Unsupported configuration.', 'NotSupportedError');
    const scheduleDequeue = (codec, s) => {
      if (s.dequeueScheduled || realmGone()) return;
      s.dequeueScheduled = true;
      queueTask(() => { s.dequeueScheduled = false; fireTrusted(codec, new Event('dequeue')); });
    };
    const processQueue = (s) => {
      while (!s.blocked && s.messages.length) {
        if (s.messages[0]() === 'not processed') break;
        s.messages.shift();
      }
    };
    const resetCodec = (codec, s, exception) => {
      if (s.handle) { N.codecClose(s.handle); s.handle = null; }
      s.state = 'unconfigured';
      s.generation++;
      s.messages = [];
      s.blocked = false;
      if (s.queueSize > 0) { s.queueSize = 0; scheduleDequeue(codec, s); }
      const flushes = s.flushes;
      s.flushes = [];
      for (const d of flushes) d.reject(exception);
    };
    const closeCodec = (codec, s, exception) => {
      resetCodec(codec, s, exception);
      s.state = 'closed';
      if (exception.name !== 'AbortError' && !realmGone()) {
        try { s.error.call(undefined, exception); } catch (e) { if (typeof reportError === 'function') reportError(e); }
      }
    };
    const abortError = (what) => new DOMException(`Aborted due to ${what}.`, 'AbortError');

    // An encoder's chunk and its metadata: with a decoder configuration
    // when that is new.
    const encodedOutput = (s, [buf, key, timestamp, duration, config]) => {
      const chunk = Object.create(EncodedVideoChunk.prototype);
      CHUNKS.set(chunk, { type: key ? 'key' : 'delta', timestamp, duration, bytes: new Uint8Array(buf) });
      const metadata = {};
      if (config) {
        const c = s.config;
        const d = metadata.decoderConfig = { codec: c.codec, codedWidth: c.width, codedHeight: c.height, colorSpace: config.colorSpace };
        if (c.displayWidth !== undefined) { d.displayAspectWidth = c.displayWidth; d.displayAspectHeight = c.displayHeight; }
        if (config.description) d.description = config.description;
        if (s.orientation) [d.rotation, d.flip] = s.orientation;
      }
      return [chunk, metadata];
    };

    // What a codec (webcodecs.go) says: frames, audio and chunks for the
    // output callback, flushes done, no longer saturated, failed.
    const codecSink = (codec, s, handle) => (type, ...a) => {
      if (s.handle !== handle || s.state !== 'configured') return;
      switch (type) {
        case 'chunk': {
          try { s.output.apply(undefined, encodedOutput(s, a)); } catch (e) { if (typeof reportError === 'function') reportError(e); }
          break;
        }
        case 'frame': case 'audio': {
          const out = type === 'frame'
            ? N.makeVideoFrame(a[0], a[1], a[2], a[3], { x: a[4][0], y: a[4][1], width: a[4][2], height: a[4][3] }, a[5], a[6], a[7], a[8], a[9], a[10])
            : N.makeAudioData(a[0], a[1], a[2], a[3], a[4]);
          try { s.output.call(undefined, out); } catch (e) { if (typeof reportError === 'function') reportError(e); }
          break;
        }
        case 'flushed': {
          const i = s.flushes.indexOf(a[0]);
          if (i >= 0) { s.flushes.splice(i, 1); a[0].resolve(); }
          break;
        }
        case 'ready': processQueue(s); break;
        case 'error': closeCodec(codec, s, new DOMException(String(a[0]), 'EncodingError')); break;
      }
    };
    const makeCodecClass = (iface, isDecoder, checkConfig, isInput, queueName, isOpen) => {
      const op = isDecoder ? 'decode' : 'encode';
      const video = iface.startsWith('Video');
      const kind = (video ? 'video' : 'audio') + (isDecoder ? '' : '-encoder');
      const works = isDecoder || video;
      // Another realm's codec, with a method of ours borrowed onto it: the
      // call happens in that realm.
      const foreign = (o) => !CODECS.has(o) && typeof N.foreignBrand === 'function' && N.foreignBrand(o) === iface;
      const cls = {
        [iface]: class extends EventTarget {
          constructor(init) {
            if (arguments.length < 1) throw new TypeError(`Failed to construct '${iface}': 1 argument required, but only 0 present.`);
            if (!isObject(init)) throw new TypeError(`Failed to construct '${iface}': The provided value is not of type '${iface}Init'.`);
            const error = init.error;
            if (error === undefined) throw new TypeError(`Failed to construct '${iface}': Failed to read the 'error' property from '${iface}Init': Required member is undefined.`);
            if (typeof error !== 'function') throw new TypeError(`Failed to construct '${iface}': The 'error' property is not a function.`);
            const output = init.output;
            if (output === undefined) throw new TypeError(`Failed to construct '${iface}': Failed to read the 'output' property from '${iface}Init': Required member is undefined.`);
            if (typeof output !== 'function') throw new TypeError(`Failed to construct '${iface}': The 'output' property is not a function.`);
            super();
            CODECS.set(this, {
              state: 'unconfigured', queueSize: 0, output, error, messages: [], blocked: false, flushes: [],
              keyRequired: true, dequeueScheduled: false, generation: 0,
            });
          }
          get state() { return codecSlot(this).state; }
          configure(config) {
            if (foreign(this)) return N.forwardMethod(this, 'configure', arguments);
            const s = codecSlot(this);
            if (arguments.length < 1) throw new TypeError(`Failed to execute 'configure' on '${iface}': 1 argument required, but only 0 present.`);
            const { d, valid } = checkConfig(config);
            if (!valid) throw new TypeError(`Failed to execute 'configure' on '${iface}': Invalid config.`);
            if (s.state === 'closed') throw new DOMException(`Failed to execute 'configure' on '${iface}': Cannot call 'configure' on a closed codec.`, 'InvalidStateError');
            s.state = 'configured';
            s.keyRequired = true;
            const cfg = cloneConfig(d);
            if (!isDecoder) s.orientation = null;
            s.messages.push(() => {
              // An encoder's frames come out with the configuration they
              // were given with.
              if (!isDecoder && s.handle && !N.codecDrained(s.handle)) return 'not processed';
              // The configuration check runs "in parallel"; the queue waits.
              s.blocked = true;
              const gen = s.generation;
              let ok = false;
              if (s.handle) ok = N.codecConfigure(s.handle, cfg);
              else if (works) {
                const handle = N.codecOpen(kind, cfg, (...a) => sink(...a));
                const sink = codecSink(this, s, handle);
                if (handle) { s.handle = handle; ok = true; }
              }
              s.config = cfg;
              queueTask(() => {
                if (s.generation !== gen || s.state === 'closed') return;
                if (!ok) { closeCodec(this, s, notSupported()); return; }
                s.blocked = false;
                processQueue(s);
              });
              return 'processed';
            });
            processQueue(s);
          }
          [op](input, options = undefined) {
            if (foreign(this)) return N.forwardMethod(this, op, arguments);
            const s = codecSlot(this);
            if (arguments.length < 1) throw new TypeError(`Failed to execute '${op}' on '${iface}': 1 argument required, but only 0 present.`);
            if (!isInput(input)) throw new TypeError(`Failed to execute '${op}' on '${iface}': parameter 1 is not of the expected type.`);
            const source = isDecoder ? null : isOpen(input);
            if (!isDecoder && !source) throw new TypeError(`Failed to execute '${op}' on '${iface}': Cannot encode closed ${video ? 'frame' : 'data'}.`);
            const key = !isDecoder && video && isObject(options) && !!options.keyFrame;
            if (s.state !== 'configured') throw new DOMException(`Failed to execute '${op}' on '${iface}': Cannot call '${op}' on ${s.state === 'closed' ? 'a closed' : 'an unconfigured'} codec.`, 'InvalidStateError');
            if (isDecoder && s.keyRequired) {
              if (CHUNKS.get(input).type !== 'key') throw new DOMException(`Failed to execute 'decode' on '${iface}': A key frame is required after configure() or flush().`, 'DataError');
              s.keyRequired = false;
            }
            let frame = null;
            if (!isDecoder && video) {
              // The frame's state now: closing it after changes nothing.
              const { res, visible: v, colorSpace, timestamp, duration, rotation, flip } = source;
              if (s.orientation && (s.orientation[0] !== rotation || s.orientation[1] !== flip)) throw new DOMException(`Failed to execute 'encode' on '${iface}': The orientation of the frame differs from the first one's.`, 'DataError');
              s.orientation = [rotation, flip];
              frame = [res.handle, [v.x, v.y, v.width, v.height], colorSpace.toJSON(), timestamp, duration, key];
            }
            s.queueSize++;
            const chunk = isDecoder ? CHUNKS.get(input) : null;
            s.messages.push(() => {
              if (s.handle) {
                if (N.codecBusy(s.handle)) return 'not processed';
                const err = frame ? N.codecEncode(s.handle, ...frame) : N.codecDecode(s.handle, chunk.bytes, chunk.type === 'key', chunk.timestamp, chunk.duration);
                if (err) { // the codec fails: nothing after runs
                  s.blocked = true;
                  const gen = s.generation;
                  queueTask(() => { if (s.generation === gen && s.state !== 'closed') closeCodec(this, s, new DOMException(err, 'EncodingError')); });
                }
              }
              s.queueSize--;
              scheduleDequeue(this, s);
              return 'processed';
            });
            processQueue(s);
          }
          flush() {
            let s;
            try {
              if (foreign(this)) return N.forwardMethod(this, 'flush', arguments);
              s = codecSlot(this);
            } catch (e) { return Promise.reject(e); }
            if (s.state !== 'configured') {
              return Promise.reject(new DOMException(`Failed to execute 'flush' on '${iface}': Cannot call 'flush' on ${s.state === 'closed' ? 'a closed' : 'an unconfigured'} codec.`, 'InvalidStateError'));
            }
            if (isDecoder) s.keyRequired = true;
            const d = {};
            d.promise = new Promise((resolve, reject) => { d.resolve = resolve; d.reject = reject; });
            s.flushes.push(d);
            s.messages.push(() => {
              if (s.handle) { N.codecFlush(s.handle, d); return 'processed'; }
              queueTask(() => {
                const i = s.flushes.indexOf(d);
                if (i >= 0) { s.flushes.splice(i, 1); d.resolve(); }
              });
              return 'processed';
            });
            processQueue(s);
            return d.promise;
          }
          reset() {
            if (foreign(this)) return N.forwardMethod(this, 'reset', arguments);
            const s = codecSlot(this);
            if (s.state === 'closed') throw new DOMException(`Failed to execute 'reset' on '${iface}': Cannot call 'reset' on a closed codec.`, 'InvalidStateError');
            resetCodec(this, s, abortError('reset'));
          }
          close() {
            if (foreign(this)) return N.forwardMethod(this, 'close', arguments);
            const s = codecSlot(this);
            if (s.state === 'closed') throw new DOMException(`Failed to execute 'close' on '${iface}': Cannot call 'close' on a closed codec.`, 'InvalidStateError');
            closeCodec(this, s, abortError('close'));
          }
          static isConfigSupported(config) {
            try {
              const { d, valid } = checkConfig(config);
              if (!valid) throw new TypeError(`Failed to execute 'isConfigSupported' on '${iface}': Invalid config.`);
              const cfg = cloneConfig(d);
              return Promise.resolve({ supported: works && N.codecSupported(kind, cfg), config: cfg });
            } catch (e) {
              return Promise.reject(e);
            }
          }
        },
      }[iface];
      Object.defineProperty(cls.prototype, queueName, {
        get: Object.getOwnPropertyDescriptor({ get [queueName]() { return codecSlot(this).queueSize; } }, queueName).get,
        enumerable: true, configurable: true,
      });
      if (typeof N.defineEventHandler === 'function') N.defineEventHandler(cls.prototype, 'dequeue');
      tag(cls, iface);
      return cls;
    };
    const isChunk = (cls) => (v) => CHUNKS.has(v) && v instanceof cls;
    const isA = (name) => (v) => typeof G[name] === 'function' && v instanceof G[name];
    const AudioDecoder = makeCodecClass('AudioDecoder', true, audioDecoderConfig, isChunk(EncodedAudioChunk), 'decodeQueueSize');
    const VideoDecoder = makeCodecClass('VideoDecoder', true, videoDecoderConfig, isChunk(EncodedVideoChunk), 'decodeQueueSize');
    const AudioEncoder = makeCodecClass('AudioEncoder', false, audioEncoderConfig, isA('AudioData'), 'encodeQueueSize', (v) => { const a = AUDIO.get(v); return a && a.res ? a : null; });
    const VideoEncoder = makeCodecClass('VideoEncoder', false, videoEncoderConfig, isA('VideoFrame'), 'encodeQueueSize', (v) => { const f = FRAMES.get(v); return f && f.res ? f : null; });

    // ---- AudioData
    const SAMPLE = {
      u8: [1, false], s16: [2, false], s32: [4, false], f32: [4, false],
      'u8-planar': [1, true], 's16-planar': [2, true], 's32-planar': [4, true], 'f32-planar': [4, true],
    };
    const baseFormat = (f) => f.replace('-planar', '');
    // Samples go through float32: u8 and the signed formats map their full
    // range onto [-1, 1] (u8 0/128/255 -> -1/0/1).
    const readSample = (dv, fmt, i) => {
      switch (baseFormat(fmt)) {
        case 'u8': { const v = dv.getUint8(i); return v < 128 ? (v - 128) / 128 : (v - 128) / 127; }
        case 's16': return dv.getInt16(i * 2, true) / 32768;
        case 's32': return dv.getInt32(i * 4, true) / 2147483648;
        default: return dv.getFloat32(i * 4, true);
      }
    };
    const clampUnit = (v) => (Number.isNaN(v) ? 0 : Math.max(-1, Math.min(1, v)));
    const writeSample = (dv, fmt, i, v) => {
      switch (baseFormat(fmt)) {
        case 'u8': dv.setUint8(i, Math.round((clampUnit(v) + 1) * 127.5)); break;
        case 's16': dv.setInt16(i * 2, Math.max(-32768, Math.min(32767, Math.round(clampUnit(v) * 32768))), true); break;
        case 's32': dv.setInt32(i * 4, Math.max(-2147483648, Math.min(2147483647, Math.round(clampUnit(v) * 2147483648))), true); break;
        default: dv.setFloat32(i * 4, v, true);
      }
    };
    const AUDIO = new WeakMap();
    const audioSlot = (o) => { const a = AUDIO.get(o); if (!a) throw new TypeError('Illegal invocation'); return a; };
    const openAudio = (o, what) => {
      const a = audioSlot(o);
      if (!a.res) throw new DOMException(`Failed to execute '${what}' on 'AudioData': AudioData is closed.`, 'InvalidStateError');
      return a;
    };
    const enforceU32 = (v, what) => enforceInt(v, 0, 4294967295, what);
    class AudioData {
      constructor(init) {
        const fail = (msg) => new TypeError(`Failed to construct 'AudioData': ${msg}`);
        if (arguments.length < 1) throw fail('1 argument required, but only 0 present.');
        if (!isObject(init)) throw fail("The provided value is not of type 'AudioDataInit'.");
        const req = (k) => { const v = init[k]; if (v === undefined) throw fail(`Failed to read the '${k}' property from 'AudioDataInit': Required member is undefined.`); return v; };
        const data = req('data');
        if (!isBufferSource(data)) throw fail("Failed to read the 'data' property from 'AudioDataInit': The provided value is not of type '(ArrayBuffer or ArrayBufferView)'.");
        const format = String(req('format'));
        if (!(format in SAMPLE)) throw fail(`The provided value '${format}' is not a valid enum value of type AudioSampleFormat.`);
        const numberOfChannels = enforceU32(req('numberOfChannels'), "Failed to construct 'AudioData'");
        const numberOfFrames = enforceU32(req('numberOfFrames'), "Failed to construct 'AudioData'");
        const sr = Number(req('sampleRate'));
        if (!Number.isFinite(sr)) throw fail('The provided float value is non-finite.');
        const sampleRate = Math.fround(sr);
        const timestamp = enforceInt(req('timestamp'), -Number.MAX_SAFE_INTEGER, Number.MAX_SAFE_INTEGER, "Failed to construct 'AudioData'");
        const xv = init.transfer;
        let transfer = [];
        if (xv !== undefined) {
          if (!isObject(xv) || typeof xv[Symbol.iterator] !== 'function') throw fail("Failed to read the 'transfer' property: The provided value cannot be converted to a sequence.");
          transfer = Array.from(xv);
          for (const b of transfer) if (!isAB(b)) throw fail("Failed to read the 'transfer' property: The provided value is not of type 'ArrayBuffer'.");
        }
        if (!(sampleRate > 0)) throw fail('sampleRate must be greater than 0.');
        if (numberOfFrames === 0) throw fail('numberOfFrames must be greater than 0.');
        if (numberOfChannels === 0) throw fail('numberOfChannels must be greater than 0.');
        const size = numberOfFrames * numberOfChannels * SAMPLE[format][0];
        if (region(data).length < size || isDetached(region(data).buffer)) throw fail(`data is too small: needs ${size} bytes.`);
        if (new Set(transfer).size !== transfer.length) throw new DOMException("Failed to construct 'AudioData': Duplicate ArrayBuffers in transfer.", 'DataCloneError');
        for (const b of transfer) if (isDetached(b)) throw new DOMException("Failed to construct 'AudioData': An ArrayBuffer in transfer is detached.", 'DataCloneError');
        const bytes = copyBytes(data).slice(0, size);
        if (AB_TRANSFER) for (const b of transfer) AB_TRANSFER.call(b);
        AUDIO.set(this, { timestamp, res: { format, sampleRate, numberOfFrames, numberOfChannels, bytes } });
      }
      get format() { const a = audioSlot(this); return a.res ? a.res.format : null; }
      get sampleRate() { const a = audioSlot(this); return a.res ? a.res.sampleRate : 0; }
      get numberOfFrames() { const a = audioSlot(this); return a.res ? a.res.numberOfFrames : 0; }
      get numberOfChannels() { const a = audioSlot(this); return a.res ? a.res.numberOfChannels : 0; }
      get duration() {
        const a = audioSlot(this);
        if (!a.res) return 0;
        return Math.min(2 ** 64, Math.trunc(a.res.numberOfFrames / a.res.sampleRate * 1e6));
      }
      get timestamp() { return audioSlot(this).timestamp; }
      allocationSize(options) {
        const a = openAudio(this, 'allocationSize');
        const plan = copyPlan(a.res, options, 'allocationSize');
        return plan.count * SAMPLE[plan.format][0];
      }
      copyTo(destination, options) {
        audioSlot(this);
        if (arguments.length < 2) throw new TypeError(`Failed to execute 'copyTo' on 'AudioData': 2 arguments required, but only ${arguments.length} present.`);
        if (!isBufferSource(destination)) throw new TypeError("Failed to execute 'copyTo' on 'AudioData': parameter 1 is not of type '(ArrayBuffer or ArrayBufferView)'.");
        const a = openAudio(this, 'copyTo');
        const plan = copyPlan(a.res, options, 'copyTo');
        const need = plan.count * SAMPLE[plan.format][0];
        const r = region(destination);
        if (isDetached(r.buffer) || r.length < need) throw new RangeError(`Failed to execute 'copyTo' on 'AudioData': destination is not large enough (needs ${need} bytes).`);
        const res = a.res;
        const src = new DataView(res.bytes.buffer, res.bytes.byteOffset, res.bytes.byteLength);
        const dst = new DataView(r.buffer, r.offset, need);
        const srcPlanar = SAMPLE[res.format][1];
        const ch = res.numberOfChannels, frames = res.numberOfFrames;
        const srcIndex = (c, f) => (srcPlanar ? c * frames + f : f * ch + c);
        if (plan.format === res.format) { // the bytes as they are
          const size = SAMPLE[res.format][0];
          const start = (srcPlanar ? plan.plane * frames + plan.offset : plan.offset * ch) * size;
          new Uint8Array(r.buffer, r.offset, need).set(res.bytes.subarray(start, start + need));
          return;
        }
        if (SAMPLE[plan.format][1]) {
          for (let i = 0; i < plan.frames; i++) writeSample(dst, plan.format, i, readSample(src, res.format, srcIndex(plan.plane, plan.offset + i)));
        } else {
          for (let i = 0; i < plan.frames; i++) {
            for (let c = 0; c < ch; c++) writeSample(dst, plan.format, i * ch + c, readSample(src, res.format, srcIndex(c, plan.offset + i)));
          }
        }
      }
      clone() {
        const a = openAudio(this, 'clone');
        const c = Object.create(AudioData.prototype);
        AUDIO.set(c, { timestamp: a.timestamp, res: a.res });
        return c;
      }
      close() { audioSlot(this).res = null; }
    }
    // AudioDataCopyToOptions -> { format, plane, offset, frames, count }
    function copyPlan(res, options, method) {
      if (!isObject(options)) throw new TypeError(`Failed to execute '${method}' on 'AudioData': parameter 1 is not of type 'AudioDataCopyToOptions'.`);
      const fv = options.format;
      const format = fv === undefined ? res.format : String(fv);
      if (!(format in SAMPLE)) throw new TypeError(`Failed to execute '${method}' on 'AudioData': The provided value '${format}' is not a valid enum value of type AudioSampleFormat.`);
      const fcv = options.frameCount;
      const fc = fcv === undefined ? undefined : enforceU32(fcv, method);
      const fov = options.frameOffset;
      const offset = fov === undefined ? 0 : enforceU32(fov, method);
      const pv = options.planeIndex;
      if (pv === undefined) throw new TypeError(`Failed to execute '${method}' on 'AudioData': Failed to read the 'planeIndex' property from 'AudioDataCopyToOptions': Required member is undefined.`);
      const plane = enforceU32(pv, method);
      const planar = SAMPLE[format][1];
      if (!planar && plane > 0) throw new RangeError(`Failed to execute '${method}' on 'AudioData': planeIndex ${plane} is out of range for an interleaved format.`);
      if (planar && plane >= res.numberOfChannels) throw new RangeError(`Failed to execute '${method}' on 'AudioData': planeIndex ${plane} is out of range.`);
      if (offset >= res.numberOfFrames) throw new RangeError(`Failed to execute '${method}' on 'AudioData': frameOffset ${offset} is out of range.`);
      let frames = res.numberOfFrames - offset;
      if (fc !== undefined) {
        if (fc > frames) throw new RangeError(`Failed to execute '${method}' on 'AudioData': frameCount ${fc} is out of range.`);
        frames = fc;
      }
      return { format, plane, offset, frames, count: planar ? frames : frames * res.numberOfChannels };
    }
    if (N.cloneSym) {
      define(AudioData.prototype, N.cloneSym, function () {
        const a = audioSlot(this);
        if (!a.res) throw new DOMException('An AudioData is closed and could not be cloned.', 'DataCloneError');
        return this.clone();
      });
    }
    tag(AudioData, 'AudioData');
    defineGlobal('AudioData', AudioData);
    // Decoders' output audio: f32-planar frames.
    N.makeAudioData = (buf, sampleRate, frames, channels, timestamp) => {
      const a = Object.create(AudioData.prototype);
      AUDIO.set(a, { timestamp, res: { format: 'f32-planar', sampleRate: Math.fround(sampleRate), numberOfFrames: frames, numberOfChannels: channels, bytes: new Uint8Array(buf) } });
      return a;
    };

    // ---- VideoFrame
    // A frame's pixels are a handle (videoframe.go): its planes in its
    // format at its coded size, shared by its clones. A frame is drawn
    // (canvas.js) as its visible rectangle at its display size.
    const FRAMES = new WeakMap();
    const frameSlot = (o) => { const f = FRAMES.get(o); if (!f) throw new TypeError('Illegal invocation'); return f; };
    const PIXEL_FORMATS = ['I420', 'I420P10', 'I420P12', 'I420A', 'I420AP10', 'I420AP12', 'I422', 'I422P10', 'I422P12', 'I422A',
      'I422AP10', 'I422AP12', 'I444', 'I444P10', 'I444P12', 'I444A', 'I444AP10', 'I444AP12', 'NV12', 'RGBA', 'RGBX', 'BGRA', 'BGRX'];
    const RGB_FORMATS = ['RGBA', 'RGBX', 'BGRA', 'BGRX'];
    // { planes: [[sampleWidth, sampleHeight, sampleBytes]], alpha, opaque }
    const formatInfo = (name) => { const i = N.vfFormat(name); return { planes: i[0], alpha: i[1], opaque: i[2] }; };
    const MAX_TS = Number.MAX_SAFE_INTEGER;
    const rectInit = (v, what) => {
      if (v === undefined) return undefined;
      if (!isObject(v)) throw new TypeError(`${what}: The provided value is not of type 'DOMRectInit'.`);
      const n = (k) => { const x = v[k]; if (x === undefined) return 0; const d = Number(x); if (!Number.isFinite(d)) throw new TypeError(`${what}: The provided double value is non-finite.`); return d; };
      const height = n('height'), width = n('width'), x = n('x'), y = n('y');
      return { x, y, width, height };
    };
    const layoutInit = (v, what) => {
      if (v === undefined) return undefined;
      if (!isObject(v) || typeof v[Symbol.iterator] !== 'function') throw new TypeError(`${what}: The provided value cannot be converted to a sequence.`);
      return Array.from(v, (p) => {
        if (!isObject(p)) throw new TypeError(`${what}: The provided value is not of type 'PlaneLayout'.`);
        const m = (k) => { const x = p[k]; if (x === undefined) throw new TypeError(`${what}: Failed to read the '${k}' property from 'PlaneLayout': Required member is undefined.`); return enforceInt(x, 0, 4294967295, what); };
        const offset = m('offset'), stride = m('stride');
        return { offset, stride };
      });
    };
    const metadataInit = (v, what) => {
      if (v === undefined || v === null) return {};
      if (!isObject(v)) throw new TypeError(`${what}: The provided value is not of type 'VideoFrameMetadata'.`);
      const out = {};
      for (const k of ['captureTime', 'receiveTime', 'rtpTimestamp']) {
        const x = v[k];
        if (x !== undefined) out[k] = k === 'rtpTimestamp' ? toULong(x) : Number(x);
      }
      return out;
    };
    // "Parse Visible Rect": override (when given) inside the coded size and
    // aligned to the format's subsampling.
    const parseRect = (def, over, cw, ch, info, what) => {
      let r = def;
      if (over !== undefined) {
        if (over.x < 0 || over.y < 0 || over.width < 0 || over.height < 0) throw new TypeError(`${what}: Invalid rect: negative values are not allowed.`);
        if (over.width === 0 || over.height === 0) throw new TypeError(`${what}: Invalid rect: ${over.width === 0 ? 'width' : 'height'} must be nonzero.`);
        if (over.x + over.width > cw) throw new TypeError(`${what}: Invalid rect: right ${over.x + over.width} exceeds codedWidth ${cw}.`);
        if (over.y + over.height > ch) throw new TypeError(`${what}: Invalid rect: bottom ${over.y + over.height} exceeds codedHeight ${ch}.`);
        r = { x: Math.trunc(over.x), y: Math.trunc(over.y), width: Math.trunc(over.width), height: Math.trunc(over.height) };
      }
      if (info) {
        for (const [sw, sh] of info.planes) {
          if (r.x % sw || r.y % sh) throw new TypeError(`${what}: Invalid rect: (${r.x}, ${r.y}) is not sample-aligned.`);
        }
      }
      return r;
    };
    // "Compute Layout and Allocation Size": each plane's rows of the
    // rectangle at its destination offset and stride.
    const computeLayout = (rect, info, layout, what) => {
      const planes = info.planes;
      if (layout !== undefined && layout.length !== planes.length) throw new TypeError(`${what}: Invalid layout: expected ${planes.length} planes, found ${layout.length}.`);
      let size = 0;
      const out = [], ends = [];
      planes.forEach(([sw, sh, sb], i) => {
        const height = Math.ceil(rect.height / sh);
        const widthBytes = Math.ceil(rect.width / sw) * sb;
        let offset = size, stride = widthBytes;
        if (layout !== undefined) {
          ({ offset, stride } = layout[i]);
          if (stride < widthBytes) throw new TypeError(`${what}: Invalid layout: plane ${i} stride ${stride} is less than its width ${widthBytes}.`);
        }
        const planeSize = stride * height, end = planeSize + offset;
        if (planeSize > 0xffffffff || end > 0xffffffff) throw new TypeError(`${what}: Invalid layout: plane ${i} is too large.`);
        for (let j = 0; j < i; j++) {
          if (!(end <= out[j].offset || ends[j] <= offset)) throw new TypeError(`${what}: Invalid layout: planes ${j} and ${i} overlap.`);
        }
        ends.push(end);
        size = Math.max(size, end);
        out.push({ offset, stride });
      });
      return { layouts: out, size };
    };
    const parseRotation = (v, what) => {
      const r = Number(v);
      if (!Number.isFinite(r)) throw new TypeError(`${what}: The provided double value is non-finite.`);
      const a = ((Math.round(r) % 360) + 360) % 360;
      if (a % 90 !== 0 || Math.round(r) !== r) throw new TypeError(`${what}: Invalid rotation: rotation must be a multiple of 90 degrees.`);
      return a;
    };
    const rgbSpace = () => ({ primaries: 'bt709', transfer: 'iec61966-2-1', matrix: 'rgb', fullRange: true });
    const yuvSpace = () => ({ primaries: 'bt709', transfer: 'bt709', matrix: 'bt709', fullRange: false });
    // Display size from the visible size, after a rotation.
    const displayOf = (w, h, rotation) => (rotation % 180 ? [h, w] : [w, h]);
    // A frame's state: res is { handle, format (as the handle has it) },
    // null once closed.
    const newFrame = (proto, st) => {
      const f = Object.create(proto);
      FRAMES.set(f, st);
      return f;
    };
    const frameState = (res, format, cw, ch, visible, display, rotation, flip, timestamp, duration, cs, metadata) => ({
      res, format, codedWidth: cw, codedHeight: ch, visible, display, rotation, flip, timestamp, duration,
      colorSpace: cs instanceof VideoColorSpace ? cs : new VideoColorSpace(cs), metadata,
    });
    const closeFrame = (s) => {
      s.res = null; s.format = null; s.codedWidth = 0; s.codedHeight = 0; s.visible = null;
      s.display = [0, 0]; s.rotation = 0; s.flip = false; s.metadata = {};
    };
    const openFrame = (o, what) => {
      const s = frameSlot(o);
      if (!s.res) throw new DOMException(`Failed to execute '${what}' on 'VideoFrame': VideoFrame is closed.`, 'InvalidStateError');
      return s;
    };
    const cloneState = (s) => Object.assign({}, s, { visible: Object.assign({}, s.visible), display: s.display.slice(), metadata: Object.assign({}, s.metadata) });
    // VideoFrame(data, init): planes copied from a buffer.
    const bufferFrame = (data, init, fail, what) => {
      if (!isObject(init)) throw fail("The provided value is not of type 'VideoFrameBufferInit'.");
      const req = (k) => { const v = init[k]; if (v === undefined) throw fail(`Failed to read the '${k}' property from 'VideoFrameBufferInit': Required member is undefined.`); return v; };
      const u32 = (v) => enforceInt(v, 0, 4294967295, what);
      const codedHeight = u32(req('codedHeight'));
      const codedWidth = u32(req('codedWidth'));
      const csInit = init.colorSpace;
      if (csInit !== undefined && csInit !== null && !isObject(csInit)) throw fail("The provided value is not of type 'VideoColorSpaceInit'.");
      const displayHeight = opt(init, 'displayHeight', u32);
      const displayWidth = opt(init, 'displayWidth', u32);
      const duration = opt(init, 'duration', (v) => enforceInt(v, 0, MAX_TS, what), null);
      const flip = opt(init, 'flip', Boolean, false);
      const format = String(req('format'));
      if (!PIXEL_FORMATS.includes(format)) throw fail(`The provided value '${format}' is not a valid enum value of type VideoPixelFormat.`);
      const layout = layoutInit(init.layout, what);
      const metadata = metadataInit(init.metadata, what);
      const rotationIn = opt(init, 'rotation', (v) => v, 0);
      const timestamp = enforceInt(req('timestamp'), -MAX_TS, MAX_TS, what);
      const xv = init.transfer;
      let transfer = [];
      if (xv !== undefined) {
        if (!isObject(xv) || typeof xv[Symbol.iterator] !== 'function') throw fail("Failed to read the 'transfer' property: The provided value cannot be converted to a sequence.");
        transfer = Array.from(xv);
        for (const b of transfer) if (!isAB(b)) throw fail("Failed to read the 'transfer' property: The provided value is not of type 'ArrayBuffer'.");
      }
      const visibleRect = rectInit(init.visibleRect, what);
      if (codedWidth === 0) throw fail('Invalid codedWidth: codedWidth must be nonzero.');
      if (codedHeight === 0) throw fail('Invalid codedHeight: codedHeight must be nonzero.');
      if ((displayWidth === undefined) !== (displayHeight === undefined)) throw fail('Invalid display size: displayWidth and displayHeight must both be specified.');
      if (displayWidth === 0 || displayHeight === 0) throw fail(`Invalid display size: ${displayWidth === 0 ? 'displayWidth' : 'displayHeight'} must be nonzero.`);
      const rotation = parseRotation(rotationIn, what);
      const info = formatInfo(format);
      const coded = { x: 0, y: 0, width: codedWidth, height: codedHeight };
      const visible = parseRect(coded, visibleRect, codedWidth, codedHeight, info, what);
      const combined = computeLayout(coded, info, layout, what);
      const r = region(data);
      if (isDetached(r.buffer) || r.length < combined.size) throw fail(`data is not large enough: ${combined.size} bytes needed, ${r.length} provided.`);
      if (new Set(transfer).size !== transfer.length) throw new DOMException(`${what}: Duplicate ArrayBuffers in transfer.`, 'DataCloneError');
      for (const b of transfer) if (isDetached(b)) throw new DOMException(`${what}: An ArrayBuffer in transfer is detached.`, 'DataCloneError');
      const rgb = RGB_FORMATS.includes(format);
      const cs = csInit === undefined || csInit === null ? (rgb ? rgbSpace() : yuvSpace()) : new VideoColorSpace(csInit);
      const handle = N.vfFromBuffer(new Uint8Array(r.buffer, r.offset, r.length), format, codedWidth, codedHeight,
        combined.layouts.map((l) => l.offset), combined.layouts.map((l) => l.stride), cs.matrix || 'bt709', !!cs.fullRange);
      if (!handle) throw new RangeError(`${what}: Out of memory.`);
      if (AB_TRANSFER) for (const b of transfer) AB_TRANSFER.call(b);
      const display = displayWidth !== undefined ? [displayWidth, displayHeight] : displayOf(visible.width, visible.height, rotation);
      return frameState({ handle, format }, format, codedWidth, codedHeight, visible, display, rotation, flip, timestamp, duration, cs, metadata);
    };
    // VideoFrame(image, init): an image source's pixels, or another frame's.
    const imageFrame = (image, init, fail, what) => {
      if (init !== undefined && init !== null && !isObject(init)) throw fail("The provided value is not of type 'VideoFrameInit'.");
      const o = init || {};
      const u32 = (v) => enforceInt(v, 0, 4294967295, what);
      const alphaIn = o.alpha;
      const alpha = alphaIn === undefined ? 'keep' : String(alphaIn);
      if (alpha !== 'keep' && alpha !== 'discard') throw fail(`The provided value '${alpha}' is not a valid enum value of type AlphaOption.`);
      const displayHeight = opt(o, 'displayHeight', u32);
      const displayWidth = opt(o, 'displayWidth', u32);
      const duration = opt(o, 'duration', (v) => enforceInt(v, 0, MAX_TS, what));
      const flip = opt(o, 'flip', Boolean);
      const metadata = o.metadata === undefined ? undefined : metadataInit(o.metadata, what);
      const rotationIn = opt(o, 'rotation', (v) => v);
      const timestamp = opt(o, 'timestamp', (v) => enforceInt(v, -MAX_TS, MAX_TS, what));
      const visibleRect = rectInit(o.visibleRect, what);
      if ((displayWidth === undefined) !== (displayHeight === undefined)) throw fail('Invalid display size: displayWidth and displayHeight must both be specified.');
      if (displayWidth === 0 || displayHeight === 0) throw fail(`Invalid display size: ${displayWidth === 0 ? 'displayWidth' : 'displayHeight'} must be nonzero.`);
      const rotation = rotationIn === undefined ? 0 : parseRotation(rotationIn, what);
      if (FRAMES.has(image)) {
        // "Initialize Frame From Other Frame"
        const other = FRAMES.get(image);
        if (!other.res) throw new DOMException(`${what}: Can't construct a VideoFrame from a closed VideoFrame.`, 'InvalidStateError');
        const info = formatInfo(other.format);
        const format = alpha === 'discard' ? info.opaque : other.format;
        const visible = parseRect(other.visible, visibleRect, other.codedWidth, other.codedHeight, info, what);
        // Rotations add (subtract under a flip); flips combine.
        const rot = other.flip ? (other.rotation - rotation + 360) % 360 : (other.rotation + rotation) % 360;
        const fl = other.flip !== !!flip;
        let display;
        if (displayWidth !== undefined) display = [displayWidth, displayHeight];
        else {
          // The other frame's display scale, applied to the new visible size.
          const [ow, oh] = displayOf(other.display[0], other.display[1], other.rotation);
          const sx = ow / other.visible.width, sy = oh / other.visible.height;
          display = displayOf(Math.round(visible.width * sx), Math.round(visible.height * sy), rot);
        }
        return frameState(other.res, format, other.codedWidth, other.codedHeight, visible, display, rot, fl,
          timestamp === undefined ? other.timestamp : timestamp, duration === undefined ? other.duration : duration,
          other.colorSpace.toJSON(), metadata === undefined ? Object.assign({}, other.metadata) : metadata);
      }
      const src = typeof N.imageSourceFor === 'function' ? N.imageSourceFor(image) : 'type';
      if (src === 'type') throw fail("The provided value is not of type '(CSSImageValue or HTMLCanvasElement or HTMLImageElement or HTMLVideoElement or ImageBitmap or OffscreenCanvas or SVGImageElement or VideoFrame)'.");
      if (src === 'tainted') throw new DOMException(`${what}: VideoFrames can't be created from tainted sources.`, 'SecurityError');
      if (src === 'unusable') throw new DOMException(`${what}: The provided image cannot be used.`, 'InvalidStateError');
      if (timestamp === undefined) throw fail('A timestamp must be provided when constructing a VideoFrame from an image source.');
      const got = N.vfFromImage(src, alpha === 'discard');
      if (!got) throw new DOMException(`${what}: The provided image cannot be used.`, 'InvalidStateError');
      const [handle, format, w, h] = got;
      const visible = parseRect({ x: 0, y: 0, width: w, height: h }, visibleRect, w, h, null, what);
      const display = displayWidth !== undefined ? [displayWidth, displayHeight] : displayOf(visible.width, visible.height, rotation);
      return frameState({ handle, format }, format, w, h, visible, display, rotation, !!flip, timestamp,
        duration === undefined ? null : duration, rgbSpace(), metadata || {});
    };
    const rectObject = (x, y, w, h) => new (N.global('DOMRectReadOnly'))(x, y, w, h);
    // VideoFrameCopyToOptions -> { rect, format, combined }
    const frameCopyPlan = (s, options, method) => {
      const what = `Failed to execute '${method}' on 'VideoFrame'`;
      if (options !== undefined && options !== null && !isObject(options)) throw new TypeError(`${what}: The provided value is not of type 'VideoFrameCopyToOptions'.`);
      const o = options || {};
      const csv = o.colorSpace;
      if (csv !== undefined) { const v = String(csv); if (v !== 'srgb' && v !== 'display-p3') throw new TypeError(`${what}: The provided value '${v}' is not a valid enum value of type PredefinedColorSpace.`); }
      const fv = o.format;
      const fmt = fv === undefined ? undefined : String(fv);
      if (fmt !== undefined && !PIXEL_FORMATS.includes(fmt)) throw new TypeError(`${what}: The provided value '${fmt}' is not a valid enum value of type VideoPixelFormat.`);
      const layout = layoutInit(o.layout, what);
      const rectIn = rectInit(o.rect, what);
      let format = s.format;
      if (fmt !== undefined && fmt !== format) {
        if (!RGB_FORMATS.includes(fmt)) throw new DOMException(`${what}: Conversion from ${format} to ${fmt} is not supported.`, 'NotSupportedError');
        format = fmt;
      }
      const rect = parseRect(s.visible, rectIn, s.codedWidth, s.codedHeight, formatInfo(s.format), what);
      return { rect, format, combined: computeLayout(rect, formatInfo(format), layout, what) };
    };
    class VideoFrame {
      constructor(image, init = undefined) {
        const what = "Failed to construct 'VideoFrame'";
        const fail = (msg) => new TypeError(`${what}: ${msg}`);
        if (arguments.length < 1) throw fail('1 argument required, but only 0 present.');
        FRAMES.set(this, isBufferSource(image) ? bufferFrame(image, init, fail, what) : imageFrame(image, init, fail, what));
      }
      get format() { return frameSlot(this).format; }
      get codedWidth() { return frameSlot(this).codedWidth; }
      get codedHeight() { return frameSlot(this).codedHeight; }
      get codedRect() { const s = frameSlot(this); return s.res ? rectObject(0, 0, s.codedWidth, s.codedHeight) : null; }
      get visibleRect() { const s = frameSlot(this); return s.res ? rectObject(s.visible.x, s.visible.y, s.visible.width, s.visible.height) : null; }
      get rotation() { return frameSlot(this).rotation; }
      get flip() { return frameSlot(this).flip; }
      get displayWidth() { return frameSlot(this).display[0]; }
      get displayHeight() { return frameSlot(this).display[1]; }
      get duration() { return frameSlot(this).duration; }
      get timestamp() { return frameSlot(this).timestamp; }
      get colorSpace() { return frameSlot(this).colorSpace; }
      metadata() { return Object.assign({}, openFrame(this, 'metadata').metadata); }
      allocationSize(options = undefined) {
        const s = openFrame(this, 'allocationSize');
        return frameCopyPlan(s, options, 'allocationSize').combined.size;
      }
      copyTo(destination, options = undefined) {
        try {
          const s = frameSlot(this);
          if (arguments.length < 1) throw new TypeError("Failed to execute 'copyTo' on 'VideoFrame': 1 argument required, but only 0 present.");
          if (!isBufferSource(destination)) throw new TypeError("Failed to execute 'copyTo' on 'VideoFrame': parameter 1 is not of type '(ArrayBuffer or ArrayBufferView)'.");
          if (!s.res) throw new DOMException("Failed to execute 'copyTo' on 'VideoFrame': Cannot copy closed frame.", 'InvalidStateError');
          const plan = frameCopyPlan(s, options, 'copyTo');
          const r = region(destination);
          if (isDetached(r.buffer) || r.length < plan.combined.size) throw new TypeError(`Failed to execute 'copyTo' on 'VideoFrame': The provided buffer has byteLength ${r.length}, less than the required ${plan.combined.size}.`);
          const { x, y, width, height } = plan.rect;
          N.vfCopy(s.res.handle, new Uint8Array(r.buffer, r.offset, r.length), x, y, width, height,
            plan.combined.layouts.map((l) => l.offset), plan.combined.layouts.map((l) => l.stride), plan.format);
          return Promise.resolve(plan.combined.layouts.map((l) => ({ offset: l.offset, stride: l.stride })));
        } catch (e) {
          return Promise.reject(e);
        }
      }
      clone() { return newFrame(VideoFrame.prototype, cloneState(openFrame(this, 'clone'))); }
      close() { closeFrame(frameSlot(this)); }
    }
    tag(VideoFrame, 'VideoFrame');
    // canvas.js draws a frame through the image of its visible rectangle:
    // null when closed, undefined for what isn't a frame.
    N.videoFrameImage = (v) => {
      const s = FRAMES.get(v);
      if (!s) return undefined;
      if (!s.res) return null;
      const info = formatInfo(s.format);
      return N.vfImage(s.res.handle, s.visible.x, s.visible.y, s.visible.width, s.visible.height, s.display[0], s.display[1], s.rotation, s.flip, !info.alpha);
    };
    // Decoders' output frames.
    N.makeVideoFrame = (handle, format, cw, ch, visible, display, rotation, flip, timestamp, duration, cs) =>
      newFrame(VideoFrame.prototype, frameState({ handle, format }, format, cw, ch, visible, display, rotation, flip, timestamp, duration, cs, {}));
    if (N.cloneSym) {
      define(VideoFrame.prototype, N.cloneSym, function () {
        const s = frameSlot(this);
        if (!s.res) throw new DOMException('A VideoFrame is closed and could not be cloned.', 'DataCloneError');
        return this.clone();
      });
    }
    if (N.transferSym) {
      define(VideoFrame.prototype, N.transferSym, function () {
        const s = frameSlot(this);
        if (!s.res) throw new DOMException('A VideoFrame is closed and could not be transferred.', 'DataCloneError');
        const f = newFrame(VideoFrame.prototype, cloneState(s));
        closeFrame(s);
        return f;
      });
    }
    if (N.detachedSym) {
      Object.defineProperty(VideoFrame.prototype, N.detachedSym, { get() { const s = FRAMES.get(this); return !s || !s.res; }, configurable: true });
    }
    if (N.realmCloneSym && N.realmDecoders) {
      define(VideoFrame.prototype, N.realmCloneSym, function () {
        const s = frameSlot(this);
        if (!s.res) throw new DOMException('A VideoFrame is closed and could not be cloned.', 'DataCloneError');
        return { type: 'VideoFrame', data: {
          pixels: N.vfExport(s.res.handle), format: s.format, visible: Object.assign({}, s.visible), display: s.display.slice(), rotation: s.rotation, flip: s.flip,
          timestamp: s.timestamp, duration: s.duration, colorSpace: s.colorSpace.toJSON(), metadata: Object.assign({}, s.metadata),
        } };
      });
      N.realmDecoders.VideoFrame = (d) => {
        const [buf, format, w, h, matrix, full] = d.pixels;
        const handle = N.vfImport(buf, format, w, h, matrix, full);
        return newFrame(VideoFrame.prototype, frameState({ handle, format }, d.format, w, h, d.visible, d.display, d.rotation, d.flip, d.timestamp, d.duration, d.colorSpace, d.metadata));
      };
    }
    defineGlobal('VideoFrame', VideoFrame);

    for (const [name, cls] of Object.entries({ EncodedAudioChunk, EncodedVideoChunk, AudioDecoder, VideoDecoder, AudioEncoder, VideoEncoder })) {
      defineGlobal(name, cls);
    }
  }

  // ---------------------------------------------------------------- Web Audio (silent)
  // The Web Audio API with no audio stack behind it: contexts, nodes, params
  // and buffers have the spec's interfaces and state machines, but nothing is
  // rendered (an OfflineAudioContext renders silence, an AudioParam keeps the
  // value it was given) and no audio format can be decoded.
  if (typeof EventTarget === 'function' && !('AudioContext' in G)) {
    const KEY = {};
    const illegal = () => { throw new TypeError('Illegal constructor'); };
    const setTimeoutRef = setTimeout, clearTimeoutRef = clearTimeout;
    const queueTask = (fn, ms = 0) => setTimeoutRef(fn, ms);
    const fireTrusted = (target, ev) => (typeof N.dispatchTrusted === 'function' ? N.dispatchTrusted(target, ev) : target.dispatchEvent(ev));
    const handlers = (proto, names) => { if (typeof N.defineEventHandler === 'function') for (const n of names) N.defineEventHandler(proto, n); };
    // Once this realm's document is gone, nothing more is done or called back.
    const realmGone = () => typeof N.realmGone === 'function' && N.realmGone();
    const dom = (msg, name) => new DOMException(msg, name);
    const notActive = (what) => dom(`${what}: The document is not fully active.`, 'InvalidStateError');
    const brand = (map, o) => { const s = map.get(o); if (!s) throw new TypeError('Illegal invocation'); return s; };
    const getterOf = (name, fn) => Object.getOwnPropertyDescriptor({ get [name]() { return fn.call(this); } }, name).get;
    const toDouble = (v, what) => { const n = Number(v); if (!Number.isFinite(n)) throw new TypeError(`${what}: The provided double value is non-finite.`); return n; };
    const toFloat = (v, what) => { const n = Number(v); if (!Number.isFinite(n)) throw new TypeError(`${what}: The provided float value is non-finite.`); return Math.fround(n); };
    const toULong = (v) => Number(v) >>> 0;
    const argc = (args, n, what) => { if (args.length < n) throw new TypeError(`${what}: ${n} argument${n > 1 ? 's' : ''} required, but only ${args.length} present.`); };
    const required = (o, k, dict, what) => { const v = o[k]; if (v === undefined) throw new TypeError(`${what}: Failed to read the '${k}' property from '${dict}': Required member is undefined.`); return v; };
    const dictionary = (v, dict, what) => {
      if (v === undefined || v === null) return {};
      if (!isObject(v)) throw new TypeError(`${what}: The provided value is not of type '${dict}'.`);
      return v;
    };
    const enumArg = (v, values, type, what) => { const s = String(v); if (!values.includes(s)) throw new TypeError(`${what}: The provided value '${s}' is not a valid enum value of type ${type}.`); return s; };
    const MF = 3.4028234663852886e38; // the most positive single-precision float
    const QUANTUM = 128;
    const clock = () => (G.performance ? G.performance.now() : Date.now()) / 1000;
    const AB_LENGTH = Object.getOwnPropertyDescriptor(ArrayBuffer.prototype, 'byteLength').get;
    const AB_DETACHED = (Object.getOwnPropertyDescriptor(ArrayBuffer.prototype, 'detached') || {}).get;
    const AB_TRANSFER = ArrayBuffer.prototype.transfer;
    const isAB = (v) => { try { (AB_DETACHED || AB_LENGTH).call(v); return true; } catch { return false; } };
    const checkRate = (rate, what) => {
      if (!(rate >= 3000 && rate <= 768000)) throw dom(`${what}: The sample rate provided (${rate}) is outside the range [3000, 768000].`, 'NotSupportedError');
      return rate;
    };
    const checkChannels = (n, what) => {
      if (n < 1 || n > 32) throw dom(`${what}: The number of channels provided (${n}) is outside the range [1, 32].`, 'NotSupportedError');
      return n;
    };
    const checkLength = (n, what) => {
      if (n < 1) throw dom(`${what}: The number of frames provided (${n}) is less than or equal to the minimum bound (0).`, 'NotSupportedError');
      return n;
    };

    // ---- AudioBuffer
    const BUFFERS = new WeakMap();
    const bufferSlot = (o) => brand(BUFFERS, o);
    const initBuffer = (o, channels, length, rate, what) => {
      checkChannels(channels, what);
      checkLength(length, what);
      checkRate(rate, what);
      BUFFERS.set(o, { rate, length, data: Array.from({ length: channels }, () => new Float32Array(length)) });
      return o;
    };
    const newBuffer = (channels, length, rate, what) => initBuffer(Object.create(AudioBuffer.prototype), channels, length, rate, what);
    const channelOf = (b, ch, what) => {
      if (ch >= b.data.length) throw dom(`${what}: The channel index provided (${ch}) is outside the range [0, ${b.data.length - 1}].`, 'IndexSizeError');
      return b.data[ch];
    };
    class AudioBuffer {
      constructor(options) {
        const what = "Failed to construct 'AudioBuffer'";
        argc(arguments, 1, what);
        if (!isObject(options)) throw new TypeError(`${what}: The provided value is not of type 'AudioBufferOptions'.`);
        const length = toULong(required(options, 'length', 'AudioBufferOptions', what));
        const nv = options.numberOfChannels;
        const channels = nv === undefined ? 1 : toULong(nv);
        const rate = toFloat(required(options, 'sampleRate', 'AudioBufferOptions', what), what);
        initBuffer(this, channels, length, rate, what);
      }
      get sampleRate() { return bufferSlot(this).rate; }
      get length() { return bufferSlot(this).length; }
      get duration() { const b = bufferSlot(this); return b.length / b.rate; }
      get numberOfChannels() { return bufferSlot(this).data.length; }
      getChannelData(channel) {
        const what = "Failed to execute 'getChannelData' on 'AudioBuffer'";
        const b = bufferSlot(this);
        argc(arguments, 1, what);
        return channelOf(b, toULong(channel), what);
      }
      copyFromChannel(destination, channelNumber, bufferOffset = 0) {
        const what = "Failed to execute 'copyFromChannel' on 'AudioBuffer'";
        const b = bufferSlot(this);
        argc(arguments, 2, what);
        if (!(destination instanceof Float32Array)) throw new TypeError(`${what}: parameter 1 is not of type 'Float32Array'.`);
        const src = channelOf(b, toULong(channelNumber), what);
        const offset = toULong(bufferOffset);
        if (offset < src.length) destination.set(src.subarray(offset, offset + destination.length));
      }
      copyToChannel(source, channelNumber, bufferOffset = 0) {
        const what = "Failed to execute 'copyToChannel' on 'AudioBuffer'";
        const b = bufferSlot(this);
        argc(arguments, 2, what);
        if (!(source instanceof Float32Array)) throw new TypeError(`${what}: parameter 1 is not of type 'Float32Array'.`);
        const dst = channelOf(b, toULong(channelNumber), what);
        const offset = toULong(bufferOffset);
        if (offset < dst.length) dst.set(source.subarray(0, dst.length - offset), offset);
      }
    }
    tag(AudioBuffer, 'AudioBuffer');

    // ---- AudioParam (automation is checked, then has no effect)
    const PARAMS = new WeakMap();
    const paramSlot = (o) => brand(PARAMS, o);
    const newParam = (ctx, value, min, max, rate = 'a-rate', fixed = false) => {
      const p = Object.create(AudioParam.prototype);
      PARAMS.set(p, { ctx, value: Math.fround(value), def: Math.fround(value), min: Math.fround(min), max: Math.fround(max), rate, fixed });
      return p;
    };
    const timeArg = (v, what, label = 'time') => {
      const t = toDouble(v, what);
      if (t < 0) throw new RangeError(`${what}: The ${label} provided (${t}) is less than the minimum bound (0).`);
      return t;
    };
    class AudioParam {
      constructor() { illegal(); }
      get value() { return paramSlot(this).value; }
      set value(v) { const p = paramSlot(this); p.value = toFloat(v, "Failed to set the 'value' property on 'AudioParam'"); }
      get defaultValue() { return paramSlot(this).def; }
      get minValue() { return paramSlot(this).min; }
      get maxValue() { return paramSlot(this).max; }
      get automationRate() { return paramSlot(this).rate; }
      set automationRate(v) {
        const p = paramSlot(this);
        const rate = String(v);
        if (rate !== 'a-rate' && rate !== 'k-rate') return;
        if (p.fixed && rate !== p.rate) throw dom(`Failed to set the 'automationRate' property on 'AudioParam': This AudioParam's automationRate cannot be changed from '${p.rate}'.`, 'InvalidStateError');
        p.rate = rate;
      }
      setValueAtTime(value, startTime) {
        const what = "Failed to execute 'setValueAtTime' on 'AudioParam'";
        paramSlot(this); argc(arguments, 2, what); toFloat(value, what); timeArg(startTime, what);
        return this;
      }
      linearRampToValueAtTime(value, endTime) {
        const what = "Failed to execute 'linearRampToValueAtTime' on 'AudioParam'";
        paramSlot(this); argc(arguments, 2, what); toFloat(value, what); timeArg(endTime, what);
        return this;
      }
      exponentialRampToValueAtTime(value, endTime) {
        const what = "Failed to execute 'exponentialRampToValueAtTime' on 'AudioParam'";
        paramSlot(this); argc(arguments, 2, what);
        if (toFloat(value, what) === 0) throw new RangeError(`${what}: The float target value provided (0) should not be in the range (-1.40130e-45, 1.40130e-45).`);
        timeArg(endTime, what);
        return this;
      }
      setTargetAtTime(target, startTime, timeConstant) {
        const what = "Failed to execute 'setTargetAtTime' on 'AudioParam'";
        paramSlot(this); argc(arguments, 3, what); toFloat(target, what); timeArg(startTime, what); timeArg(timeConstant, what, 'time constant');
        return this;
      }
      setValueCurveAtTime(values, startTime, duration) {
        const what = "Failed to execute 'setValueCurveAtTime' on 'AudioParam'";
        paramSlot(this); argc(arguments, 3, what);
        if (!isObject(values) || typeof values[Symbol.iterator] !== 'function') throw new TypeError(`${what}: The provided value cannot be converted to a sequence.`);
        const curve = Array.from(values, (v) => toFloat(v, what));
        timeArg(startTime, what);
        if (!(toDouble(duration, what) > 0)) throw new RangeError(`${what}: The duration provided (${duration}) is less than or equal to the minimum bound (0).`);
        if (curve.length < 2) throw dom(`${what}: The curve length provided (${curve.length}) is less than the minimum bound (2).`, 'InvalidStateError');
        return this;
      }
      cancelScheduledValues(cancelTime) {
        const what = "Failed to execute 'cancelScheduledValues' on 'AudioParam'";
        paramSlot(this); argc(arguments, 1, what); timeArg(cancelTime, what);
        return this;
      }
      cancelAndHoldAtTime(cancelTime) {
        const what = "Failed to execute 'cancelAndHoldAtTime' on 'AudioParam'";
        paramSlot(this); argc(arguments, 1, what); timeArg(cancelTime, what);
        return this;
      }
    }
    tag(AudioParam, 'AudioParam');

    // ---- AudioNode
    // A node's kind: { name, inputs, outputs, count, mode, interp, limit,
    // params, shape(options), init(node, slot, options), proto }. limit is
    // 'clamped' (at most 2 channels, not 'max'), 'fixed' (channel count and
    // mode can't change), 'script' (ditto, NotSupportedError) or
    // 'destination' (at most maxChannelCount channels).
    const NODES = new WeakMap();
    const nodeSlot = (o) => brand(NODES, o);
    const own = (o, name) => { const s = nodeSlot(o); if (s.kind.name !== name) throw new TypeError('Illegal invocation'); return s; };
    const MODES = ['max', 'clamped-max', 'explicit'];
    const INTERPRETATIONS = ['speakers', 'discrete'];
    class AudioNode extends EventTarget {
      constructor(key, context, kind, shape) {
        if (key !== KEY) illegal();
        super();
        NODES.set(this, Object.assign({ ctx: context, kind, links: [], params: {} }, shape));
      }
      get context() { return nodeSlot(this).ctx; }
      get numberOfInputs() { return nodeSlot(this).inputs; }
      get numberOfOutputs() { return nodeSlot(this).outputs; }
      get channelCount() { return nodeSlot(this).count; }
      set channelCount(v) {
        const s = nodeSlot(this), limit = s.kind.limit;
        const what = "Failed to set the 'channelCount' property on 'AudioNode'";
        const n = toULong(v);
        if ((limit === 'fixed' || limit === 'script') && n !== s.count) throw dom(`${what}: The channel count cannot be changed from ${s.count}.`, limit === 'fixed' ? 'InvalidStateError' : 'NotSupportedError');
        if (n === 0 || n > 32) throw dom(`${what}: The channel count provided (${n}) is outside the range [1, 32].`, 'NotSupportedError');
        if (limit === 'clamped' && n > 2) throw dom(`${what}: The channel count provided (${n}) is outside the range [1, 2].`, 'NotSupportedError');
        if (limit === 'destination' && n > s.maxCount) throw dom(`${what}: The channel count provided (${n}) is outside the range [1, ${s.maxCount}].`, 'IndexSizeError');
        s.count = n;
      }
      get channelCountMode() { return nodeSlot(this).mode; }
      set channelCountMode(v) {
        const s = nodeSlot(this), limit = s.kind.limit, mode = String(v);
        if (!MODES.includes(mode)) return;
        const what = "Failed to set the 'channelCountMode' property on 'AudioNode'";
        if ((limit === 'fixed' || limit === 'script') && mode !== s.mode) throw dom(`${what}: The channel count mode cannot be changed from '${s.mode}'.`, limit === 'fixed' ? 'InvalidStateError' : 'NotSupportedError');
        if (limit === 'clamped' && mode === 'max') throw dom(`${what}: The channel count mode cannot be set to 'max'.`, 'NotSupportedError');
        s.mode = mode;
      }
      get channelInterpretation() { return nodeSlot(this).interp; }
      set channelInterpretation(v) {
        const s = nodeSlot(this), interp = String(v);
        if (!INTERPRETATIONS.includes(interp)) return;
        if (s.kind.fixedInterpretation && interp !== s.interp) throw dom(`Failed to set the 'channelInterpretation' property on 'AudioNode': The channel interpretation cannot be changed from '${s.interp}'.`, 'InvalidStateError');
        s.interp = interp;
      }
      connect(destination, output = 0, input = 0) {
        const s = nodeSlot(this);
        const what = "Failed to execute 'connect' on 'AudioNode'";
        argc(arguments, 1, what);
        const param = PARAMS.get(destination), node = NODES.get(destination);
        if (!param && !node) throw new TypeError(`${what}: Overload resolution failed.`);
        if ((param || node).ctx !== s.ctx) throw dom(`${what}: cannot connect to ${param ? 'an AudioParam' : 'an AudioNode'} belonging to a different audio context.`, 'InvalidAccessError');
        const out = toULong(output);
        if (out >= s.outputs) throw dom(`${what}: output index (${out}) exceeds number of outputs (${s.outputs}).`, 'IndexSizeError');
        const inp = param ? -1 : toULong(input);
        if (node && inp >= node.inputs) throw dom(`${what}: input index (${inp}) exceeds number of inputs (${node.inputs}).`, 'IndexSizeError');
        if (!s.links.some((l) => l.to === destination && l.out === out && l.in === inp)) {
          s.links.push({ to: destination, out, in: inp });
          if (node && node.kind.name === 'AnalyserNode' && s.inputTrack) node.inputsFrom.add(s);
        }
        return param ? undefined : destination;
      }
      disconnect(destinationOrOutput = undefined, output = undefined, input = undefined) {
        const s = nodeSlot(this);
        const what = "Failed to execute 'disconnect' on 'AudioNode'";
        const keepLinks = links => {
          if (s.inputTrack) for (const link of s.links) {
            if (!links.includes(link)) NODES.get(link.to)?.inputsFrom?.delete(s);
          }
          s.links = links;
        };
        if (arguments.length === 0) { keepLinks([]); return; }
        const outOf = (v) => {
          const out = toULong(v);
          if (out >= s.outputs) throw dom(`${what}: The output index provided (${out}) is outside the range [0, ${s.outputs - 1}].`, 'IndexSizeError');
          return out;
        };
        if (!isObject(destinationOrOutput)) {
          const out = outOf(destinationOrOutput);
          keepLinks(s.links.filter((l) => l.out !== out));
          return;
        }
        const target = destinationOrOutput;
        const node = NODES.get(target);
        if (!node && !PARAMS.has(target)) throw new TypeError(`${what}: Overload resolution failed.`);
        const out = arguments.length > 1 ? outOf(output) : -1;
        const inp = arguments.length > 2 && node ? toULong(input) : -1;
        if (node && inp >= node.inputs) throw dom(`${what}: The input index provided (${inp}) is outside the range [0, ${node.inputs - 1}].`, 'IndexSizeError');
        const keep = s.links.filter((l) => !(l.to === target && (out < 0 || l.out === out) && (inp < 0 || l.in === inp)));
        if (keep.length === s.links.length) throw dom(`${what}: the given destination is not connected.`, 'InvalidAccessError');
        keepLinks(keep);
      }
    }
    tag(AudioNode, 'AudioNode');

    // ---- source nodes: start/stop, and 'ended' once the stop time passes
    const startSource = (node, iface, when, offset, duration) => {
      const s = nodeSlot(node);
      const what = `Failed to execute 'start' on '${iface}'`;
      if (s.started) throw dom(`${what}: cannot call start more than once.`, 'InvalidStateError');
      s.startAt = timeArg(when, what, 'start time');
      if (offset !== undefined) s.offset = timeArg(offset, what, 'offset');
      if (duration !== undefined) s.duration = timeArg(duration, what, 'duration');
      s.started = true;
      ctxSlot(s.ctx).sources.add(node);
      schedule(s.ctx);
    };
    const endOf = (s) => {
      let end = s.stopAt === undefined ? Infinity : Math.max(s.stopAt, s.startAt);
      if (s.kind.name === 'AudioBufferSourceNode') {
        if (s.duration !== undefined && !s.loop) end = Math.min(end, s.startAt + s.duration);
        if (s.buffer && !s.loop) {
          const b = bufferSlot(s.buffer);
          end = Math.min(end, s.startAt + Math.max(0, b.length / b.rate - (s.offset || 0)));
        }
      }
      return end;
    };
    class AudioScheduledSourceNode extends AudioNode {
      constructor(key, context, kind, shape) { if (key !== KEY) illegal(); super(key, context, kind, shape); }
      start(when = 0) { nodeSlot(this); startSource(this, 'AudioScheduledSourceNode', when); }
      stop(when = 0) {
        const s = nodeSlot(this);
        const what = "Failed to execute 'stop' on 'AudioScheduledSourceNode'";
        if (!s.started) throw dom(`${what}: cannot call stop without calling start first.`, 'InvalidStateError');
        s.stopAt = timeArg(when, what, 'stop time');
        schedule(s.ctx);
      }
    }
    tag(AudioScheduledSourceNode, 'AudioScheduledSourceNode');
    handlers(AudioScheduledSourceNode.prototype, ['ended']);

    // Fires 'ended' at the sources whose end has passed, and wakes up for the
    // next one while a realtime context runs.
    const schedule = (ctx) => {
      const c = ctxSlot(ctx);
      if (c.timer !== null) { clearTimeoutRef(c.timer); c.timer = null; }
      if (realmGone()) return;
      const now = timeOf(c);
      let next = Infinity;
      for (const node of c.sources) {
        const end = endOf(nodeSlot(node));
        if (end <= now) {
          c.sources.delete(node);
          queueTask(() => { if (!realmGone()) fireTrusted(node, new Event('ended')); });
        } else next = Math.min(next, end);
      }
      if (!c.offline && c.state === 'running' && next < Infinity) c.timer = queueTask(() => { c.timer = null; schedule(ctx); }, (next - now) * 1000 + 1);
    };

    // ---- node classes
    const makeNode = (name, kind, base = AudioNode) => {
      kind.name = name;
      const params = typeof kind.params === 'function' ? null : kind.params || [];
      const cls = {
        [name]: class extends base {
          constructor(context, options = undefined) {
            const what = `Failed to construct '${name}'`;
            if (kind.illegal && arguments[2] !== KEY) illegal();
            argc(arguments, kind.argc || 1, what);
            const c = CONTEXTS.get(context);
            if (!c || (kind.realtime && c.offline)) throw new TypeError(`${what}: parameter 1 is not of type '${kind.realtime ? 'AudioContext' : 'BaseAudioContext'}'.`);
            const o = dictionary(options, `${name.replace(/Node$/, '')}Options`, what);
            const shape = { inputs: kind.inputs, outputs: kind.outputs, count: kind.count || 2, mode: kind.mode || 'max', interp: kind.interp || 'speakers' };
            if (kind.shape) Object.assign(shape, kind.shape(o, what));
            super(KEY, context, kind, shape);
            const s = nodeSlot(this);
            const nyq = c.rate / 2;
            for (const [p, def, min, max, rate, fixed] of params || kind.params(o, what)) {
              const lim = (v) => (v === 'nyquist' ? nyq : v === '-nyquist' ? -nyq : v);
              s.params[p] = newParam(context, def, lim(min), lim(max), rate, fixed);
            }
            if (o.channelCount !== undefined) this.channelCount = o.channelCount;
            if (o.channelCountMode !== undefined) this.channelCountMode = enumArg(o.channelCountMode, MODES, 'ChannelCountMode', what);
            if (o.channelInterpretation !== undefined) this.channelInterpretation = enumArg(o.channelInterpretation, INTERPRETATIONS, 'ChannelInterpretation', what);
            for (const p of Object.keys(s.params)) if (o[p] !== undefined) paramSlot(s.params[p]).value = toFloat(o[p], what);
            if (kind.init) kind.init(this, s, o, what);
          }
        },
      }[name];
      for (const p of kind.paramNames || params.map((x) => x[0])) {
        Object.defineProperty(cls.prototype, p, { get: getterOf(p, function () { return own(this, name).params[p]; }), enumerable: true, configurable: true });
      }
      if (kind.proto) {
        const descs = Object.getOwnPropertyDescriptors(kind.proto);
        for (const k of Object.keys(descs)) if (descs[k].value && descs[k].value[ATTR]) descs[k] = descs[k].value;
        Object.defineProperties(cls.prototype, descs);
      }
      tag(cls, name);
      if (kind.events) handlers(cls.prototype, kind.events);
      return cls;
    };
    // An attribute of a node kind: a converted value, with a check.
    const ATTR = Symbol('attribute');
    const attr = (name, iface, conv, check) => ({
      [ATTR]: true,
      get() { return own(this, iface)[name]; },
      set(v) {
        const s = own(this, iface);
        const x = conv(v, `Failed to set the '${name}' property on '${iface}'`);
        if (x === undefined) return;
        if (check) check(x, s, `Failed to set the '${name}' property on '${iface}'`);
        s[name] = x;
      },
      enumerable: true, configurable: true,
    });
    const enumConv = (values) => (v) => (values.includes(String(v)) ? String(v) : undefined);
    const fill = (arr, v, what, type = Float32Array) => {
      if (!(arr instanceof type)) throw new TypeError(`${what}: parameter 1 is not of type '${type.name}'.`);
      arr.fill(v);
    };
    const responseArgs = (args, what) => {
      argc(args, 3, what);
      for (let i = 0; i < 3; i++) if (!(args[i] instanceof Float32Array)) throw new TypeError(`${what}: parameter ${i + 1} is not of type 'Float32Array'.`);
      if (args[1].length < args[0].length || args[2].length < args[0].length) throw dom(`${what}: The lengths of the arrays must match.`, 'InvalidAccessError');
    };
    // H(e^jw) of b(z)/a(z) at each frequency: |H| and arg H.
    const iirResponse = (b, a, rate, freqs, mag, phase) => {
      for (let i = 0; i < freqs.length; i++) {
        const f = freqs[i];
        if (!(f >= 0 && f <= rate / 2)) { mag[i] = NaN; phase[i] = NaN; continue; }
        const w = 2 * Math.PI * f / rate;
        const eval_ = (c) => { let re = 0, im = 0; for (let k = 0; k < c.length; k++) { re += c[k] * Math.cos(k * w); im -= c[k] * Math.sin(k * w); } return [re, im]; };
        const [nr, ni] = eval_(b), [dr, di] = eval_(a);
        const den = dr * dr + di * di;
        const re = (nr * dr + ni * di) / den, im = (ni * dr - nr * di) / den;
        mag[i] = Math.hypot(re, im);
        phase[i] = Math.atan2(im, re);
      }
    };
    // Coefficients of a BiquadFilterNode (Audio EQ Cookbook, as in the spec).
    const biquad = (type, freq, detune, Q, gain, rate) => {
      const f0 = Math.min(Math.max(freq * 2 ** (detune / 1200), 0), rate / 2);
      const w0 = 2 * Math.PI * f0 / rate, A = 10 ** (gain / 40);
      const cos = Math.cos(w0), sin = Math.sin(w0);
      const aQ = sin / (2 * Q), aQdB = sin / (2 * 10 ** (Q / 20)), aS = sin / 2 * Math.SQRT2;
      switch (type) {
        case 'lowpass': return [[(1 - cos) / 2, 1 - cos, (1 - cos) / 2], [1 + aQdB, -2 * cos, 1 - aQdB]];
        case 'highpass': return [[(1 + cos) / 2, -(1 + cos), (1 + cos) / 2], [1 + aQdB, -2 * cos, 1 - aQdB]];
        case 'bandpass': return [[aQ, 0, -aQ], [1 + aQ, -2 * cos, 1 - aQ]];
        case 'notch': return [[1, -2 * cos, 1], [1 + aQ, -2 * cos, 1 - aQ]];
        case 'allpass': return [[1 - aQ, -2 * cos, 1 + aQ], [1 + aQ, -2 * cos, 1 - aQ]];
        case 'peaking': return [[1 + aQ * A, -2 * cos, 1 - aQ * A], [1 + aQ / A, -2 * cos, 1 - aQ / A]];
        case 'lowshelf': {
          const k = 2 * Math.sqrt(A) * aS;
          return [[A * ((A + 1) - (A - 1) * cos + k), 2 * A * ((A - 1) - (A + 1) * cos), A * ((A + 1) - (A - 1) * cos - k)],
            [(A + 1) + (A - 1) * cos + k, -2 * ((A - 1) + (A + 1) * cos), (A + 1) + (A - 1) * cos - k]];
        }
        default: {
          const k = 2 * Math.sqrt(A) * aS;
          return [[A * ((A + 1) + (A - 1) * cos + k), -2 * A * ((A - 1) + (A + 1) * cos), A * ((A + 1) + (A - 1) * cos - k)],
            [(A + 1) - (A - 1) * cos + k, 2 * ((A - 1) - (A + 1) * cos), (A + 1) - (A - 1) * cos - k]];
        }
      }
    };
    const pv = (s, p) => paramSlot(s.params[p]).value;
    const DETUNE = 153600; // 1200 * log2 of the most positive float
    const OSC_TYPES = ['sine', 'square', 'sawtooth', 'triangle', 'custom'];
    const BIQUAD_TYPES = ['lowpass', 'highpass', 'bandpass', 'lowshelf', 'highshelf', 'peaking', 'notch', 'allpass'];
    const WAVES = new WeakSet();
    const MEDIA_SOURCES = new WeakSet();

    const AudioDestinationNode = makeNode('AudioDestinationNode', { illegal: true, inputs: 1, outputs: 1, mode: 'explicit', limit: 'destination', shape: (o) => ({ count: o.channels, maxCount: o.channels }), proto: {
      get maxChannelCount() { return own(this, 'AudioDestinationNode').maxCount; },
    } });
    const GainNode = makeNode('GainNode', { inputs: 1, outputs: 1, params: [['gain', 1, -MF, MF]] });
    const DelayNode = makeNode('DelayNode', {
      inputs: 1, outputs: 1, paramNames: ['delayTime'],
      params(o, what) {
        const max = o.maxDelayTime === undefined ? 1 : toDouble(o.maxDelayTime, what);
        if (!(max > 0 && max < 180)) throw dom(`${what}: The max delay time provided (${max}) is outside the range (0, 180).`, 'NotSupportedError');
        return [['delayTime', 0, 0, max]];
      },
    });
    const StereoPannerNode = makeNode('StereoPannerNode', { inputs: 1, outputs: 1, mode: 'clamped-max', limit: 'clamped', params: [['pan', 0, -1, 1]] });
    const DynamicsCompressorNode = makeNode('DynamicsCompressorNode', {
      inputs: 1, outputs: 1, mode: 'clamped-max', limit: 'clamped',
      params: [['threshold', -24, -100, 0, 'k-rate', true], ['knee', 30, 0, 40, 'k-rate', true], ['ratio', 12, 1, 20, 'k-rate', true],
        ['attack', 0.003, 0, 1, 'k-rate', true], ['release', 0.25, 0, 1, 'k-rate', true]],
      proto: { get reduction() { own(this, 'DynamicsCompressorNode'); return 0; } },
    });
    const BiquadFilterNode = makeNode('BiquadFilterNode', {
      inputs: 1, outputs: 1,
      params: [['frequency', 350, 0, 'nyquist'], ['detune', 0, -DETUNE, DETUNE], ['Q', 1, -MF, MF], ['gain', 0, -MF, 40 * Math.log10(MF)]],
      init(node, s, o, what) { s.type = o.type === undefined ? 'lowpass' : enumArg(o.type, BIQUAD_TYPES, 'BiquadFilterType', what); },
      proto: {
        get type() { return own(this, 'BiquadFilterNode').type; },
        set type(v) { const s = own(this, 'BiquadFilterNode'); if (BIQUAD_TYPES.includes(String(v))) s.type = String(v); },
        getFrequencyResponse(frequencyHz, magResponse, phaseResponse) {
          const s = own(this, 'BiquadFilterNode');
          responseArgs(arguments, "Failed to execute 'getFrequencyResponse' on 'BiquadFilterNode'");
          const [b, a] = biquad(s.type, pv(s, 'frequency'), pv(s, 'detune'), pv(s, 'Q'), pv(s, 'gain'), ctxSlot(s.ctx).rate);
          iirResponse(b, a, ctxSlot(s.ctx).rate, frequencyHz, magResponse, phaseResponse);
        },
      },
    });
    const IIRFilterNode = makeNode('IIRFilterNode', {
      inputs: 1, outputs: 1,
      init(node, s, o, what) {
        const coeffs = (k) => {
          const v = required(o, k, 'IIRFilterOptions', what);
          if (!isObject(v) || typeof v[Symbol.iterator] !== 'function') throw new TypeError(`${what}: The provided value cannot be converted to a sequence.`);
          const c = Array.from(v, (x) => toDouble(x, what));
          if (c.length < 1 || c.length > 20) throw dom(`${what}: The ${k} array length provided (${c.length}) is outside the range [1, 20].`, 'NotSupportedError');
          if (k === 'feedback' ? c[0] === 0 : c.every((x) => x === 0)) throw dom(`${what}: ${k === 'feedback' ? 'First feedback coefficient cannot be zero' : 'At least one feedforward coefficient must be non-zero'}.`, 'InvalidStateError');
          return c;
        };
        s.b = coeffs('feedforward');
        s.a = coeffs('feedback');
      },
      proto: {
        getFrequencyResponse(frequencyHz, magResponse, phaseResponse) {
          const s = own(this, 'IIRFilterNode');
          responseArgs(arguments, "Failed to execute 'getFrequencyResponse' on 'IIRFilterNode'");
          iirResponse(s.b, s.a, ctxSlot(s.ctx).rate, frequencyHz, magResponse, phaseResponse);
        },
      },
    });
    const WaveShaperNode = makeNode('WaveShaperNode', {
      inputs: 1, outputs: 1,
      init(node, s, o, what) {
        s.curve = null;
        s.oversample = o.oversample === undefined ? 'none' : enumArg(o.oversample, ['none', '2x', '4x'], 'OverSampleType', what);
        if (o.curve !== undefined && o.curve !== null) {
          if (!isObject(o.curve) || typeof o.curve[Symbol.iterator] !== 'function') throw new TypeError(`${what}: The provided value cannot be converted to a sequence.`);
          node.curve = Float32Array.from(o.curve, (x) => toFloat(x, what));
        }
      },
      proto: {
        get curve() { return own(this, 'WaveShaperNode').curve; },
        set curve(v) {
          const s = own(this, 'WaveShaperNode');
          const what = "Failed to set the 'curve' property on 'WaveShaperNode'";
          if (v !== null && !(v instanceof Float32Array)) throw new TypeError(`${what}: The provided value is not of type 'Float32Array'.`);
          if (v !== null && v.length < 2) throw dom(`${what}: The curve length provided (${v.length}) is less than the minimum bound (2).`, 'InvalidStateError');
          s.curve = v === null ? null : v.slice();
        },
        oversample: attr('oversample', 'WaveShaperNode', enumConv(['none', '2x', '4x'])),
      },
    });
    const ConvolverNode = makeNode('ConvolverNode', {
      inputs: 1, outputs: 1, mode: 'clamped-max', limit: 'clamped',
      init(node, s, o) {
        s.buffer = null;
        s.normalize = !o.disableNormalization;
        if (o.buffer !== undefined && o.buffer !== null) node.buffer = o.buffer;
      },
      proto: {
        get buffer() { return own(this, 'ConvolverNode').buffer; },
        set buffer(v) {
          const s = own(this, 'ConvolverNode');
          const what = "Failed to set the 'buffer' property on 'ConvolverNode'";
          if (v !== null && !BUFFERS.has(v)) throw new TypeError(`${what}: The provided value is not of type 'AudioBuffer'.`);
          if (v !== null) {
            const b = bufferSlot(v);
            if (![1, 2, 4].includes(b.data.length)) throw dom(`${what}: The buffer must have 1, 2, or 4 channels, not ${b.data.length}.`, 'NotSupportedError');
            if (b.rate !== ctxSlot(s.ctx).rate) throw dom(`${what}: The buffer sample rate (${b.rate}) does not match the context rate (${ctxSlot(s.ctx).rate}).`, 'NotSupportedError');
          }
          s.buffer = v;
        },
        normalize: attr('normalize', 'ConvolverNode', (v) => !!v),
      },
    });
    const timeDomain = (node, array, floats) => {
      const s = own(node, 'AnalyserNode');
      const type = floats ? Float32Array : Uint8Array;
      const method = floats ? 'getFloatTimeDomainData' : 'getByteTimeDomainData';
      if (!(array instanceof type)) throw new TypeError(`Failed to execute '${method}' on 'AnalyserNode': parameter 1 is not of type '${type.name}'.`);
      array.fill(floats ? 0 : 128, 0, s.fftSize);
      if (!N.rtcWaveform || ctxSlot(s.ctx).state !== 'running') return;
      for (const input of s.inputsFrom) {
        const track = input.inputTrack;
        if (track.source && track.enabled && track.readyState === 'live') {
          N.rtcWaveform(track.source, array, floats, s.fftSize);
          break;
        }
      }
    };
    const AnalyserNode = makeNode('AnalyserNode', {
      inputs: 1, outputs: 1,
      init(node, s, o) {
        s.inputsFrom = new Set();
        Object.assign(s, { fftSize: 2048, minDecibels: -100, maxDecibels: -30, smoothingTimeConstant: 0.8 });
        if (o.fftSize !== undefined) node.fftSize = o.fftSize;
        if (o.maxDecibels !== undefined) node.maxDecibels = o.maxDecibels;
        if (o.minDecibels !== undefined) node.minDecibels = o.minDecibels;
        if (o.smoothingTimeConstant !== undefined) node.smoothingTimeConstant = o.smoothingTimeConstant;
      },
      proto: {
        fftSize: attr('fftSize', 'AnalyserNode', toULong, (n, s, what) => {
          if (n < 32 || n > 32768 || (n & (n - 1)) !== 0) throw dom(`${what}: The value provided (${n}) is not a power of two between 32 and 32768.`, 'IndexSizeError');
        }),
        get frequencyBinCount() { return own(this, 'AnalyserNode').fftSize / 2; },
        minDecibels: attr('minDecibels', 'AnalyserNode', toDouble, (v, s, what) => {
          if (v >= s.maxDecibels) throw dom(`${what}: The value provided (${v}) must be less than the maximum bound (${s.maxDecibels}).`, 'IndexSizeError');
        }),
        maxDecibels: attr('maxDecibels', 'AnalyserNode', toDouble, (v, s, what) => {
          if (v <= s.minDecibels) throw dom(`${what}: The value provided (${v}) must be greater than the minimum bound (${s.minDecibels}).`, 'IndexSizeError');
        }),
        smoothingTimeConstant: attr('smoothingTimeConstant', 'AnalyserNode', toDouble, (v, s, what) => {
          if (v < 0 || v > 1) throw dom(`${what}: The value provided (${v}) is outside the range [0, 1].`, 'IndexSizeError');
        }),
        // Frequency-domain analysis is not implemented.
        getFloatFrequencyData(array) { own(this, 'AnalyserNode'); fill(array, -Infinity, "Failed to execute 'getFloatFrequencyData' on 'AnalyserNode'"); },
        getByteFrequencyData(array) { own(this, 'AnalyserNode'); fill(array, 0, "Failed to execute 'getByteFrequencyData' on 'AnalyserNode'", Uint8Array); },
        getFloatTimeDomainData(array) { timeDomain(this, array, true); },
        getByteTimeDomainData(array) { timeDomain(this, array, false); },
      },
    });
    const PANNING = ['equalpower', 'HRTF'], DISTANCE = ['linear', 'inverse', 'exponential'];
    const PannerNode = makeNode('PannerNode', {
      inputs: 1, outputs: 1, mode: 'clamped-max', limit: 'clamped',
      params: [['positionX', 0, -MF, MF], ['positionY', 0, -MF, MF], ['positionZ', 0, -MF, MF],
        ['orientationX', 1, -MF, MF], ['orientationY', 0, -MF, MF], ['orientationZ', 0, -MF, MF]],
      init(node, s, o, what) {
        Object.assign(s, { panningModel: 'equalpower', distanceModel: 'inverse', refDistance: 1, maxDistance: 10000, rolloffFactor: 1, coneInnerAngle: 360, coneOuterAngle: 360, coneOuterGain: 0 });
        if (o.panningModel !== undefined) s.panningModel = enumArg(o.panningModel, PANNING, 'PanningModelType', what);
        if (o.distanceModel !== undefined) s.distanceModel = enumArg(o.distanceModel, DISTANCE, 'DistanceModelType', what);
        for (const k of ['refDistance', 'maxDistance', 'rolloffFactor', 'coneInnerAngle', 'coneOuterAngle', 'coneOuterGain']) if (o[k] !== undefined) node[k] = o[k];
      },
      proto: {
        panningModel: attr('panningModel', 'PannerNode', enumConv(PANNING)),
        distanceModel: attr('distanceModel', 'PannerNode', enumConv(DISTANCE)),
        refDistance: attr('refDistance', 'PannerNode', toDouble, (v, s, what) => { if (v < 0) throw new RangeError(`${what}: The value provided (${v}) is less than the minimum bound (0).`); }),
        maxDistance: attr('maxDistance', 'PannerNode', toDouble, (v, s, what) => { if (v <= 0) throw new RangeError(`${what}: The value provided (${v}) is less than or equal to the minimum bound (0).`); }),
        rolloffFactor: attr('rolloffFactor', 'PannerNode', toDouble, (v, s, what) => { if (v < 0) throw new RangeError(`${what}: The value provided (${v}) is less than the minimum bound (0).`); }),
        coneInnerAngle: attr('coneInnerAngle', 'PannerNode', toDouble),
        coneOuterAngle: attr('coneOuterAngle', 'PannerNode', toDouble),
        coneOuterGain: attr('coneOuterGain', 'PannerNode', toDouble, (v, s, what) => { if (v < 0 || v > 1) throw dom(`${what}: The value provided (${v}) is outside the range [0, 1].`, 'InvalidStateError'); }),
        setPosition(x, y, z) {
          const s = own(this, 'PannerNode');
          const what = "Failed to execute 'setPosition' on 'PannerNode'";
          argc(arguments, 3, what);
          [x, y, z].forEach((v, i) => { paramSlot(s.params['position' + 'XYZ'[i]]).value = toFloat(v, what); });
        },
        setOrientation(x, y, z) {
          const s = own(this, 'PannerNode');
          const what = "Failed to execute 'setOrientation' on 'PannerNode'";
          argc(arguments, 3, what);
          [x, y, z].forEach((v, i) => { paramSlot(s.params['orientation' + 'XYZ'[i]]).value = toFloat(v, what); });
        },
      },
    });
    const ChannelSplitterNode = makeNode('ChannelSplitterNode', {
      inputs: 1, mode: 'explicit', interp: 'discrete', limit: 'fixed', fixedInterpretation: true,
      shape(o, what) {
        const n = o.numberOfOutputs === undefined ? 6 : toULong(o.numberOfOutputs);
        if (n < 1 || n > 32) throw dom(`${what}: The number of outputs provided (${n}) is outside the range [1, 32].`, 'IndexSizeError');
        return { outputs: n, count: n };
      },
    });
    const ChannelMergerNode = makeNode('ChannelMergerNode', {
      outputs: 1, count: 1, mode: 'explicit', limit: 'fixed',
      shape(o, what) {
        const n = o.numberOfInputs === undefined ? 6 : toULong(o.numberOfInputs);
        if (n < 1 || n > 32) throw dom(`${what}: The number of inputs provided (${n}) is outside the range [1, 32].`, 'IndexSizeError');
        return { inputs: n };
      },
    });
    // Made by createScriptProcessor() only; audioprocess never fires.
    const ScriptProcessorNode = makeNode('ScriptProcessorNode', {
      illegal: true, inputs: 1, outputs: 1, mode: 'explicit', limit: 'script', events: ['audioprocess'], shape: (o) => ({ count: o.count, bufferSize: o.bufferSize }),
      proto: { get bufferSize() { return own(this, 'ScriptProcessorNode').bufferSize; } },
    });
    const MediaElementAudioSourceNode = makeNode('MediaElementAudioSourceNode', {
      inputs: 0, outputs: 1, realtime: true,
      init(node, s, o, what) {
        const el = required(o, 'mediaElement', 'MediaElementAudioSourceOptions', what);
        if (typeof HTMLMediaElement !== 'function' || !(el instanceof HTMLMediaElement)) throw new TypeError(`${what}: Failed to read the 'mediaElement' property from 'MediaElementAudioSourceOptions': Failed to convert value to 'HTMLMediaElement'.`);
        if (MEDIA_SOURCES.has(el)) throw dom(`${what}: HTMLMediaElement already connected previously to a different MediaElementSourceNode.`, 'InvalidStateError');
        MEDIA_SOURCES.add(el);
        s.mediaElement = el;
      },
      proto: { get mediaElement() { return own(this, 'MediaElementAudioSourceNode').mediaElement; } },
    });
    // Media stream nodes (rtc.js has the streams): a source plays a
    // stream's audio track, a destination makes a stream of one.
    const media = () => N.rtcMedia;
    const MediaStreamAudioSourceNode = makeNode('MediaStreamAudioSourceNode', {
      inputs: 0, outputs: 1, realtime: true, argc: 2,
      init(node, s, o, what) {
        const ms = required(o, 'mediaStream', 'MediaStreamAudioSourceOptions', what);
        if (!media() || !media().isStream(ms)) throw new TypeError(`${what}: Failed to read the 'mediaStream' property from 'MediaStreamAudioSourceOptions': Failed to convert value to 'MediaStream'.`);
        if (!ms.getAudioTracks().length) throw dom(`${what}: MediaStream has no audio track`, 'InvalidStateError');
        s.mediaStream = ms;
        const m = media();
        const tracks = m.STREAMS.get(ms).tracks.map(t => m.TRACKS.get(t)).filter(t => t.kind === 'audio');
        s.inputTrack = tracks.sort((a, b) => a.id < b.id ? -1 : a.id > b.id ? 1 : 0)[0];
      },
      proto: { get mediaStream() { return own(this, 'MediaStreamAudioSourceNode').mediaStream; } },
    });
    const MediaStreamAudioDestinationNode = makeNode('MediaStreamAudioDestinationNode', {
      inputs: 1, outputs: 0, count: 2, mode: 'explicit', realtime: true,
      init(node, s) {
        const m = media();
        if (!m) { s.stream = null; return; }
        const deviceId = `WebAudio-${m.uuid()}`, rate = CONTEXTS.get(node.context).rate;
        s.stream = m.newStream([m.newTrack(m.MediaStreamTrack, {
          kind: 'audio', id: m.uuid(), label: 'MediaStreamAudioDestinationNode',
          settings: () => ({ channelCount: 2, deviceId, latency: 0.01, sampleRate: rate, sampleSize: 16 }),
        })]);
      },
      proto: { get stream() { return own(this, 'MediaStreamAudioDestinationNode').stream; } },
    });
    // AudioWorklet: a context's worklet fetches modules as Chrome does,
    // but runs no script: the processors a module registers are read from
    // its source (registerProcessor('name', ...)), so AudioWorkletNodes can
    // be made for them; like every node here, they process nothing.
    const WORKLETS = new WeakMap();
    const fetchRef = fetch;
    class Worklet {
      constructor(k) { if (k !== KEY) illegal(); }
      addModule(moduleURL, options = undefined) {
        const w = WORKLETS.get(this);
        if (!w) return Promise.reject(new TypeError('Illegal invocation'));
        const what = "Failed to execute 'addModule' on 'Worklet'";
        if (!arguments.length) return Promise.reject(new TypeError(`${what}: 1 argument required, but only 0 present.`));
        let url;
        try { url = new URL(String(moduleURL), G.document.baseURI).href; } catch (e) { return Promise.reject(dom(`${what}: The URL '${moduleURL}' is invalid.`, 'SyntaxError')); }
        const failed = (status) => dom(`Failed to load worklet module script: ${url}${status ? ` (HTTP status: ${status})` : ''}`, 'AbortError');
        return Reflect.apply(fetchRef, G, [url]).then((r) => {
          if (!r.ok) throw failed(r.status);
          return r.text();
        }, () => { throw failed(0); }).then((src) => {
          for (const m of src.matchAll(/registerProcessor\s*\(\s*(['"`])((?:(?!\1)[^\\]|\\.)*)\1/g)) w.names.add(m[2]);
          w.loaded = true;
        });
      }
    }
    tag(Worklet, 'Worklet');
    class AudioWorklet extends Worklet { constructor(k) { if (k !== KEY) illegal(); super(k); } }
    tag(AudioWorklet, 'AudioWorklet');
    const PARAMMAPS = new WeakMap();
    const pm = (o) => brand(PARAMMAPS, o);
    class AudioParamMap {
      constructor(k, map) { if (k !== KEY) illegal(); PARAMMAPS.set(this, map); }
      get size() { return pm(this).size; }
      entries() { return pm(this).entries(); }
      forEach(callback, thisArg = undefined) {
        const m = pm(this);
        if (typeof callback !== 'function') throw new TypeError("Failed to execute 'forEach' on 'AudioParamMap': The callback provided as parameter 1 is not a function.");
        m.forEach((v, k) => callback.call(thisArg, v, k, this));
      }
      get(key) { argc(arguments, 1, "Failed to execute 'get' on 'AudioParamMap'"); return pm(this).get(String(key)); }
      has(key) { argc(arguments, 1, "Failed to execute 'has' on 'AudioParamMap'"); return pm(this).has(String(key)); }
      keys() { return pm(this).keys(); }
      values() { return pm(this).values(); }
    }
    Object.defineProperty(AudioParamMap.prototype, Symbol.iterator, { value: AudioParamMap.prototype.entries, writable: true, configurable: true });
    tag(AudioParamMap, 'AudioParamMap');
    const WORKLET_NODE = { name: 'AudioWorkletNode' };
    class AudioWorkletNode extends AudioNode {
      constructor(context, name, options = undefined) {
        const what = "Failed to construct 'AudioWorkletNode'";
        argc(arguments, 2, what);
        const c = CONTEXTS.get(context);
        if (!c) throw new TypeError(`${what}: parameter 1 is not of type 'BaseAudioContext'.`);
        const n = String(name);
        const o = dictionary(options, 'AudioWorkletNodeOptions', what);
        const w = c.worklet && WORKLETS.get(c.worklet);
        if (!w || !w.loaded) throw dom(`${what}: AudioWorkletNode cannot be created: AudioWorklet does not have a valid AudioWorkletGlobalScope. Load a script via audioWorklet.addModule() first.`, 'InvalidStateError');
        if (!w.names.has(n)) throw dom(`${what}: AudioWorkletNode cannot be created: The node name '${n}' is not defined in AudioWorkletGlobalScope.`, 'InvalidStateError');
        const inputs = o.numberOfInputs === undefined ? 1 : toULong(o.numberOfInputs);
        const outputs = o.numberOfOutputs === undefined ? 1 : toULong(o.numberOfOutputs);
        if (inputs === 0 && outputs === 0) throw dom(`${what}: AudioWorkletNode cannot be created: number of inputs and number of outputs cannot be both zero.`, 'NotSupportedError');
        super(KEY, context, WORKLET_NODE, { inputs, outputs, count: o.channelCount === undefined ? 2 : toULong(o.channelCount), mode: 'max', interp: 'speakers' });
        const s = nodeSlot(this);
        s.parameters = new AudioParamMap(KEY, new Map());
        s.port = new MessageChannel().port1;
      }
      get parameters() { return own(this, 'AudioWorkletNode').parameters; }
      get port() { return own(this, 'AudioWorkletNode').port; }
    }
    tag(AudioWorkletNode, 'AudioWorkletNode');
    handlers(AudioWorkletNode.prototype, ['processorerror']);
    const OscillatorNode = makeNode('OscillatorNode', {
      inputs: 0, outputs: 1,
      params: [['frequency', 440, '-nyquist', 'nyquist'], ['detune', 0, -DETUNE, DETUNE]],
      init(node, s, o, what) {
        s.type = 'sine';
        if (o.periodicWave !== undefined && o.periodicWave !== null) {
          if (!WAVES.has(o.periodicWave)) throw new TypeError(`${what}: Failed to read the 'periodicWave' property from 'OscillatorOptions': Failed to convert value to 'PeriodicWave'.`);
          s.type = 'custom';
        } else if (o.type !== undefined) {
          s.type = enumArg(o.type, OSC_TYPES, 'OscillatorType', what);
          if (s.type === 'custom') throw dom(`${what}: A PeriodicWave must be specified if the type is set to "custom".`, 'InvalidStateError');
        }
      },
      proto: {
        get type() { return own(this, 'OscillatorNode').type; },
        set type(v) {
          const s = own(this, 'OscillatorNode'), t = String(v);
          if (!OSC_TYPES.includes(t)) return;
          if (t === 'custom') throw dom("Failed to set the 'type' property on 'OscillatorNode': 'type' cannot be set directly to 'custom'.  Use setPeriodicWave() to create a custom Oscillator type.", 'InvalidStateError');
          s.type = t;
        },
        setPeriodicWave(periodicWave) {
          const s = own(this, 'OscillatorNode');
          if (!WAVES.has(periodicWave)) throw new TypeError("Failed to execute 'setPeriodicWave' on 'OscillatorNode': parameter 1 is not of type 'PeriodicWave'.");
          s.type = 'custom';
        },
      },
    }, AudioScheduledSourceNode);
    const ConstantSourceNode = makeNode('ConstantSourceNode', { inputs: 0, outputs: 1, params: [['offset', 1, -MF, MF]] }, AudioScheduledSourceNode);
    const AudioBufferSourceNode = makeNode('AudioBufferSourceNode', {
      inputs: 0, outputs: 1,
      params: [['playbackRate', 1, -MF, MF, 'k-rate', true], ['detune', 0, -MF, MF, 'k-rate', true]],
      init(node, s, o, what) {
        Object.assign(s, { buffer: null, bufferSet: false, loop: !!o.loop, loopStart: 0, loopEnd: 0 });
        if (o.loopStart !== undefined) s.loopStart = toDouble(o.loopStart, what);
        if (o.loopEnd !== undefined) s.loopEnd = toDouble(o.loopEnd, what);
        if (o.buffer !== undefined && o.buffer !== null) node.buffer = o.buffer;
      },
      proto: {
        get buffer() { return own(this, 'AudioBufferSourceNode').buffer; },
        set buffer(v) {
          const s = own(this, 'AudioBufferSourceNode');
          const what = "Failed to set the 'buffer' property on 'AudioBufferSourceNode'";
          if (v !== null && !BUFFERS.has(v)) throw new TypeError(`${what}: The provided value is not of type 'AudioBuffer'.`);
          if (v !== null && s.bufferSet) throw dom(`${what}: Cannot set buffer to non-null after it has been already been set to a non-null buffer.`, 'InvalidStateError');
          if (v !== null) s.bufferSet = true;
          s.buffer = v;
        },
        loop: attr('loop', 'AudioBufferSourceNode', (v) => !!v),
        loopStart: attr('loopStart', 'AudioBufferSourceNode', toDouble),
        loopEnd: attr('loopEnd', 'AudioBufferSourceNode', toDouble),
        start(when = 0, offset = undefined, duration = undefined) {
          own(this, 'AudioBufferSourceNode');
          startSource(this, 'AudioBufferSourceNode', when, offset, duration);
        },
      },
    }, AudioScheduledSourceNode);

    // ---- PeriodicWave, AudioListener
    class PeriodicWave {
      constructor(context, options = undefined) {
        const what = "Failed to construct 'PeriodicWave'";
        argc(arguments, 1, what);
        if (!CONTEXTS.has(context)) throw new TypeError(`${what}: parameter 1 is not of type 'BaseAudioContext'.`);
        const o = dictionary(options, 'PeriodicWaveOptions', what);
        const seq = (v) => {
          if (v === undefined) return undefined;
          if (!isObject(v) || typeof v[Symbol.iterator] !== 'function') throw new TypeError(`${what}: The provided value cannot be converted to a sequence.`);
          return Array.from(v, (x) => toFloat(x, what));
        };
        const real = seq(o.real), imag = seq(o.imag);
        if (real && imag && real.length !== imag.length) throw dom(`${what}: length of real array (${real.length}) and length of imaginary array (${imag.length}) must match.`, 'IndexSizeError');
        const n = (real || imag || [0, 0]).length;
        if (n < 2) throw dom(`${what}: length of the arrays (${n}) must be at least 2.`, 'IndexSizeError');
        WAVES.add(this);
      }
    }
    tag(PeriodicWave, 'PeriodicWave');
    const LISTENERS = new WeakMap();
    const LISTENER_PARAMS = [['positionX', 0], ['positionY', 0], ['positionZ', 0], ['forwardX', 0], ['forwardY', 0], ['forwardZ', -1], ['upX', 0], ['upY', 1], ['upZ', 0]];
    class AudioListener {
      constructor() { illegal(); }
      setPosition(x, y, z) {
        const p = brand(LISTENERS, this);
        const what = "Failed to execute 'setPosition' on 'AudioListener'";
        argc(arguments, 3, what);
        [x, y, z].forEach((v, i) => { paramSlot(p[LISTENER_PARAMS[i][0]]).value = toFloat(v, what); });
      }
      setOrientation(x, y, z, xUp, yUp, zUp) {
        const p = brand(LISTENERS, this);
        const what = "Failed to execute 'setOrientation' on 'AudioListener'";
        argc(arguments, 6, what);
        [x, y, z, xUp, yUp, zUp].forEach((v, i) => { paramSlot(p[LISTENER_PARAMS[i + 3][0]]).value = toFloat(v, what); });
      }
    }
    for (const [p] of LISTENER_PARAMS) Object.defineProperty(AudioListener.prototype, p, { get: getterOf(p, function () { return brand(LISTENERS, this)[p]; }), enumerable: true, configurable: true });
    tag(AudioListener, 'AudioListener');

    // ---- contexts
    const CONTEXTS = new WeakMap();
    const ctxSlot = (o) => brand(CONTEXTS, o);
    const realtime = (o) => { const c = ctxSlot(o); if (c.offline) throw new TypeError('Illegal invocation'); return c; };
    const offline = (o) => { const c = ctxSlot(o); if (!c.offline) throw new TypeError('Illegal invocation'); return c; };
    // A realtime context's clock runs while it is running, a quantum at a time.
    const timeOf = (c) => {
      if (c.offline) return c.frame / c.rate;
      const secs = c.elapsed + (c.since === null ? 0 : clock() - c.since);
      return Math.floor(secs * c.rate / QUANTUM) * QUANTUM / c.rate;
    };
    // Sets the state attribute and fires statechange (from a task).
    const setState = (ctx, c, state) => {
      if (c.state === state) return;
      if (!c.offline) {
        if (state === 'running') c.since = clock();
        else if (c.since !== null) { c.elapsed += clock() - c.since; c.since = null; }
      }
      c.state = state;
      fireTrusted(ctx, new Event('statechange'));
      schedule(ctx);
    };
    class BaseAudioContext extends EventTarget {
      constructor(key, rate, channels, isOffline) {
        if (key !== KEY) illegal();
        super();
        const c = { rate, state: 'suspended', offline: isOffline, closing: false, elapsed: 0, since: null, frame: 0, sources: new Set(), timer: null, listener: null };
        CONTEXTS.set(this, c);
        c.destination = new AudioDestinationNode(this, { channels }, KEY);
      }
      get sampleRate() { return ctxSlot(this).rate; }
      get currentTime() { return timeOf(ctxSlot(this)); }
      get destination() { return ctxSlot(this).destination; }
      get listener() {
        const c = ctxSlot(this);
        if (!c.listener) {
          c.listener = Object.create(AudioListener.prototype);
          const p = {};
          for (const [name, def] of LISTENER_PARAMS) p[name] = newParam(this, def, -MF, MF);
          LISTENERS.set(c.listener, p);
        }
        return c.listener;
      }
      get state() { return ctxSlot(this).state; }
      createBuffer(numberOfChannels, length, sampleRate) {
        const what = "Failed to execute 'createBuffer' on 'BaseAudioContext'";
        ctxSlot(this);
        argc(arguments, 3, what);
        return newBuffer(toULong(numberOfChannels), toULong(length), toFloat(sampleRate, what), what);
      }
      createBufferSource() { return new AudioBufferSourceNode(this); }
      createConstantSource() { return new ConstantSourceNode(this); }
      createOscillator() { return new OscillatorNode(this); }
      createGain() { return new GainNode(this); }
      createDelay(maxDelayTime = 1) { return new DelayNode(this, { maxDelayTime }); }
      createBiquadFilter() { return new BiquadFilterNode(this); }
      createIIRFilter(feedforward, feedback) { return new IIRFilterNode(this, { feedforward, feedback }); }
      createWaveShaper() { return new WaveShaperNode(this); }
      createPanner() { return new PannerNode(this); }
      createStereoPanner() { return new StereoPannerNode(this); }
      createConvolver() { return new ConvolverNode(this); }
      createDynamicsCompressor() { return new DynamicsCompressorNode(this); }
      createAnalyser() { return new AnalyserNode(this); }
      createChannelSplitter(numberOfOutputs = 6) { return new ChannelSplitterNode(this, { numberOfOutputs }); }
      createChannelMerger(numberOfInputs = 6) { return new ChannelMergerNode(this, { numberOfInputs }); }
      createPeriodicWave(real, imag, constraints = undefined) {
        argc(arguments, 2, "Failed to execute 'createPeriodicWave' on 'BaseAudioContext'");
        return new PeriodicWave(this, { real, imag, disableNormalization: isObject(constraints) && !!constraints.disableNormalization });
      }
      createScriptProcessor(bufferSize = 0, numberOfInputChannels = 2, numberOfOutputChannels = 2) {
        const what = "Failed to execute 'createScriptProcessor' on 'BaseAudioContext'";
        ctxSlot(this);
        const size = toULong(bufferSize), ins = toULong(numberOfInputChannels), outs = toULong(numberOfOutputChannels);
        if (size !== 0 && (size < 256 || size > 16384 || (size & (size - 1)) !== 0)) throw dom(`${what}: buffer size (${size}) must be 0 or a power of two between 256 and 16384.`, 'IndexSizeError');
        if (ins === 0 && outs === 0) throw dom(`${what}: number of input channels and output channels cannot both be zero.`, 'IndexSizeError');
        if (ins > 32 || outs > 32) throw dom(`${what}: number of channels (${Math.max(ins, outs)}) exceeds maximum (32).`, 'IndexSizeError');
        return new ScriptProcessorNode(this, { count: ins || 1, bufferSize: size || 1024 }, KEY);
      }
      decodeAudioData(audioData, successCallback = null, errorCallback = null) {
        const what = "Failed to execute 'decodeAudioData' on 'BaseAudioContext'";
        try {
          ctxSlot(this);
          if (realmGone()) throw notActive(what);
          argc(arguments, 1, what);
          if (!isAB(audioData)) throw new TypeError(`${what}: parameter 1 is not of type 'ArrayBuffer'.`);
          for (const [i, cb] of [[2, successCallback], [3, errorCallback]]) {
            if (cb !== null && cb !== undefined && typeof cb !== 'function') throw new TypeError(`${what}: The callback provided as parameter ${i} is not a function.`);
          }
          let error;
          if (AB_DETACHED && AB_DETACHED.call(audioData)) error = dom(`${what}: Cannot decode detached ArrayBuffer.`, 'DataCloneError');
          else {
            if (AB_TRANSFER) AB_TRANSFER.call(audioData);
            error = dom('Unable to decode audio data', 'EncodingError');
          }
          return new Promise((resolve, reject) => {
            queueTask(() => {
              if (realmGone()) return;
              reject(error);
              if (typeof errorCallback === 'function') {
                try { errorCallback.call(undefined, error); } catch (e) { if (typeof reportError === 'function') reportError(e); }
              }
            });
          });
        } catch (e) {
          return Promise.reject(e);
        }
      }
    }
    tag(BaseAudioContext, 'BaseAudioContext');
    handlers(BaseAudioContext.prototype, ['statechange']);
    if (G.isSecureContext) {
      Object.defineProperty(BaseAudioContext.prototype, 'audioWorklet', {
        get: getterOf('audioWorklet', function () {
          const c = ctxSlot(this);
          if (!c.worklet) { c.worklet = new AudioWorklet(KEY); WORKLETS.set(c.worklet, { names: new Set(), loaded: false }); }
          return c.worklet;
        }),
        enumerable: true, configurable: true,
      });
    }

    // suspend(), resume() and close() of an AudioContext.
    const transition = (ctx, method, state) => {
      const what = `Failed to execute '${method}' on 'AudioContext'`;
      try {
        const c = realtime(ctx);
        if (realmGone()) throw notActive(what);
        if (c.closing) throw dom(`${what}: Cannot ${method} a context that is being closed or has already been closed.`, 'InvalidStateError');
        if (state === 'closed') c.closing = true;
        c.byUser = state === 'suspended';
        return new Promise((resolve) => {
          queueTask(() => {
            if (realmGone()) return;
            if (state === 'closed' || !c.closing) setState(ctx, c, state);
            if (state === 'closed') c.sources.clear();
            resolve();
          });
        });
      } catch (e) {
        return Promise.reject(e);
      }
    };
    const LATENCY = ['balanced', 'interactive', 'playback'];
    class AudioContext extends BaseAudioContext {
      constructor(contextOptions = undefined) {
        const what = "Failed to construct 'AudioContext'";
        const o = dictionary(contextOptions, 'AudioContextOptions', what);
        if (o.latencyHint !== undefined && typeof o.latencyHint !== 'number') enumArg(o.latencyHint, LATENCY, 'AudioContextLatencyCategory', what);
        const rate = o.sampleRate === undefined ? 44100 : checkRate(toFloat(o.sampleRate, what), what);
        super(KEY, rate, 2, false);
        const c = ctxSlot(this);
        // Allowed to start: it starts running in a task of its own.
        queueTask(() => { if (!realmGone() && !c.closing && !c.byUser) setState(this, c, 'running'); });
      }
      get baseLatency() { return 2 * QUANTUM / realtime(this).rate; }
      get outputLatency() { realtime(this); return 0; }
      getOutputTimestamp() {
        const c = realtime(this);
        return { contextTime: timeOf(c), performanceTime: G.performance ? G.performance.now() : 0 };
      }
      resume() { return transition(this, 'resume', 'running'); }
      suspend() { return transition(this, 'suspend', 'suspended'); }
      close() { return transition(this, 'close', 'closed'); }
      createMediaElementSource(mediaElement) {
        argc(arguments, 1, "Failed to execute 'createMediaElementSource' on 'AudioContext'");
        return new MediaElementAudioSourceNode(this, { mediaElement });
      }
      createMediaStreamDestination(options = undefined) {
        realtime(this);
        return new MediaStreamAudioDestinationNode(this, options);
      }
      createMediaStreamSource(mediaStream) {
        realtime(this);
        const what = "Failed to execute 'createMediaStreamSource' on 'AudioContext'";
        argc(arguments, 1, what);
        if (!media() || !media().isStream(mediaStream)) throw new TypeError(`${what}: parameter 1 is not of type 'MediaStream'.`);
        if (!mediaStream.getAudioTracks().length) throw dom(`${what}: MediaStream has no audio track`, 'InvalidStateError');
        return new MediaStreamAudioSourceNode(this, { mediaStream });
      }
    }
    tag(AudioContext, 'AudioContext');

    const COMPLETION = new WeakMap();
    class OfflineAudioCompletionEvent extends Event {
      constructor(type, eventInitDict) {
        const what = "Failed to construct 'OfflineAudioCompletionEvent'";
        argc(arguments, 2, what);
        if (!isObject(eventInitDict)) throw new TypeError(`${what}: The provided value is not of type 'OfflineAudioCompletionEventInit'.`);
        const b = required(eventInitDict, 'renderedBuffer', 'OfflineAudioCompletionEventInit', what);
        if (!BUFFERS.has(b)) throw new TypeError(`${what}: Failed to read the 'renderedBuffer' property from 'OfflineAudioCompletionEventInit': Failed to convert value to 'AudioBuffer'.`);
        super(type, eventInitDict);
        COMPLETION.set(this, b);
      }
      get renderedBuffer() { return brand(COMPLETION, this); }
    }
    tag(OfflineAudioCompletionEvent, 'OfflineAudioCompletionEvent');

    // Renders up to the next scheduled suspend, or to the end: silence.
    const renderOffline = (ctx, c) => {
      queueTask(() => {
        if (realmGone()) return;
        const stop = c.suspends.find((x) => !x.done && x.frame >= c.frame);
        if (stop) {
          stop.done = true;
          c.frame = stop.frame;
          c.waiting = true;
          setState(ctx, c, 'suspended');
          stop.resolve();
          return;
        }
        c.frame = c.length;
        schedule(ctx);
        const rendered = newBuffer(c.channels, c.length, c.rate, '');
        setState(ctx, c, 'closed');
        c.rendered(rendered);
        queueTask(() => { if (!realmGone()) fireTrusted(ctx, new OfflineAudioCompletionEvent('complete', { renderedBuffer: rendered })); });
      });
    };
    class OfflineAudioContext extends BaseAudioContext {
      constructor(contextOptions, length = undefined, sampleRate = undefined) {
        const what = "Failed to construct 'OfflineAudioContext'";
        let channels, frames, rate;
        if (arguments.length === 1) {
          if (!isObject(contextOptions)) throw new TypeError(`${what}: The provided value is not of type 'OfflineAudioContextOptions'.`);
          frames = toULong(required(contextOptions, 'length', 'OfflineAudioContextOptions', what));
          const nv = contextOptions.numberOfChannels;
          channels = nv === undefined ? 1 : toULong(nv);
          rate = toFloat(required(contextOptions, 'sampleRate', 'OfflineAudioContextOptions', what), what);
        } else {
          argc(arguments, arguments.length === 0 ? 1 : 3, what);
          channels = toULong(contextOptions);
          frames = toULong(length);
          rate = toFloat(sampleRate, what);
        }
        checkChannels(channels, what);
        checkLength(frames, what);
        checkRate(rate, what);
        super(KEY, rate, channels, true);
        Object.assign(ctxSlot(this), { length: frames, channels, started: false, suspends: [], waiting: false, rendered: null });
      }
      get length() { return offline(this).length; }
      startRendering() {
        const what = "Failed to execute 'startRendering' on 'OfflineAudioContext'";
        try {
          const c = offline(this);
          if (realmGone()) throw notActive(what);
          if (c.started) throw dom(`${what}: cannot call startRendering more than once.`, 'InvalidStateError');
          c.started = true;
          return new Promise((resolve) => {
            c.rendered = resolve;
            queueTask(() => {
              if (realmGone()) return;
              setState(this, c, 'running');
              renderOffline(this, c);
            });
          });
        } catch (e) {
          return Promise.reject(e);
        }
      }
      suspend(suspendTime) {
        const what = "Failed to execute 'suspend' on 'OfflineAudioContext'";
        try {
          const c = offline(this);
          if (realmGone()) throw notActive(what);
          argc(arguments, 1, what);
          const t = toDouble(suspendTime, what);
          if (c.state === 'closed') throw dom(`${what}: Cannot suspend a closed context.`, 'InvalidStateError');
          if (t < 0) throw dom(`${what}: negative suspend time (${t}) is not allowed.`, 'InvalidStateError');
          const frame = Math.ceil(t * c.rate / QUANTUM) * QUANTUM;
          if (frame >= c.length) throw dom(`${what}: cannot schedule a suspend at frame ${frame} (${t} seconds) because it is greater than or equal to the total render duration of ${c.length} frames.`, 'InvalidStateError');
          if (c.started && frame <= c.frame) throw dom(`${what}: cannot schedule a suspend at frame ${frame} (${t} seconds) because it is earlier than the current frame of ${c.frame}.`, 'InvalidStateError');
          if (c.suspends.some((x) => x.frame === frame)) throw dom(`${what}: cannot schedule more than one suspend at frame ${frame} (${t} seconds).`, 'InvalidStateError');
          return new Promise((resolve) => {
            c.suspends.push({ frame, resolve, done: false });
            c.suspends.sort((a, b) => a.frame - b.frame);
          });
        } catch (e) {
          return Promise.reject(e);
        }
      }
      resume() {
        const what = "Failed to execute 'resume' on 'OfflineAudioContext'";
        try {
          const c = offline(this);
          if (realmGone()) throw notActive(what);
          if (!c.started) throw dom(`${what}: cannot resume an offline context that has not started.`, 'InvalidStateError');
          if (c.state === 'closed') throw dom(`${what}: cannot resume a closed offline context.`, 'InvalidStateError');
          return new Promise((resolve) => {
            queueTask(() => {
              if (realmGone()) return;
              if (c.waiting) {
                c.waiting = false;
                setState(this, c, 'running');
                renderOffline(this, c);
              }
              resolve();
            });
          });
        } catch (e) {
          return Promise.reject(e);
        }
      }
    }
    tag(OfflineAudioContext, 'OfflineAudioContext');
    handlers(OfflineAudioContext.prototype, ['complete']);

    for (const [name, cls] of Object.entries({
      AudioBuffer, AudioParam, AudioNode, AudioScheduledSourceNode, AudioDestinationNode, AudioListener, PeriodicWave,
      BaseAudioContext, AudioContext, OfflineAudioContext, OfflineAudioCompletionEvent,
      GainNode, DelayNode, StereoPannerNode, DynamicsCompressorNode, BiquadFilterNode, IIRFilterNode, WaveShaperNode,
      ConvolverNode, AnalyserNode, PannerNode, ChannelSplitterNode, ChannelMergerNode, ScriptProcessorNode,
      MediaElementAudioSourceNode, MediaStreamAudioSourceNode, MediaStreamAudioDestinationNode, OscillatorNode, ConstantSourceNode, AudioBufferSourceNode,
      AudioParamMap, ...(G.isSecureContext ? { Worklet, AudioWorklet, AudioWorkletNode } : {}),
    })) {
      defineGlobal(name, cls);
    }
  }

  // ---------------------------------------------------------------- Text tracks (HTML + WebVTT)
  // TextTrack, TextTrackList, TextTrackCue/VTTCue, TextTrackCueList, the
  // <track> processing model (fetch + WebVTT parser) and getCueAsHTML.
  if (typeof EventTarget === 'function' && !('VTTCue' in G)) {
    const KEY = {};
    const illegal = () => { throw new TypeError('Illegal constructor'); };
    const setTimeoutRef = setTimeout;
    const fetchRef = fetch;
    const queueTask = (fn) => setTimeoutRef(fn, 0);
    const fireTrusted = (target, ev) => (typeof N.dispatchTrusted === 'function' ? N.dispatchTrusted(target, ev) : target.dispatchEvent(ev));
    const handlers = (proto, names) => { if (typeof N.defineEventHandler === 'function') for (const n of names) N.defineEventHandler(proto, n); };
    const getterOf = (name, fn) => Object.getOwnPropertyDescriptor({ get [name]() { return fn.call(this); } }, name).get;
    const isIndex = (p) => typeof p === 'string' && /^(?:0|[1-9]\d*)$/.test(p) && +p < 4294967295;
    const WS = /[\t\n\f\r ]+/;
    const KINDS = ['subtitles', 'captions', 'descriptions', 'chapters', 'metadata'];
    const MODES = ['disabled', 'hidden', 'showing'];
    const ALIGN = ['start', 'center', 'end', 'left', 'right'];
    const LINE_ALIGN = ['start', 'center', 'end'];
    const DIRECTION = ['', 'rl', 'lr'];

    // ---- cues
    const CUES = new WeakMap();
    const cueSlot = (o) => { const s = CUES.get(o); if (!s) throw new TypeError('Illegal invocation'); return s; };
    const nonFinite = (where) => new TypeError(`Failed to ${where}: The provided double value is non-finite.`);
    const toDouble = (v, where) => { const n = Number(v); if (!Number.isFinite(n)) throw nonFinite(where); return n; };
    // endTime is an unrestricted double, but NaN and -Infinity are rejected.
    const toEndTime = (v, where) => { const n = Number(v); if (Number.isNaN(n) || n === -Infinity) throw nonFinite(where); return n; };

    class TextTrackCue extends EventTarget {
      constructor(k) { if (k !== KEY) illegal(); super(); }
      get track() { return cueSlot(this).track; }
      get id() { return cueSlot(this).id; }
      set id(v) { cueSlot(this).id = String(v); }
      get startTime() { return cueSlot(this).startTime; }
      set startTime(v) { const s = cueSlot(this); s.startTime = toDouble(v, "set the 'startTime' property on 'TextTrackCue'"); }
      get endTime() { return cueSlot(this).endTime; }
      set endTime(v) { const s = cueSlot(this); s.endTime = toEndTime(v, "set the 'endTime' property on 'TextTrackCue'"); }
      get pauseOnExit() { return cueSlot(this).pauseOnExit; }
      set pauseOnExit(v) { cueSlot(this).pauseOnExit = !!v; }
    }
    handlers(TextTrackCue.prototype, ['enter', 'exit']);
    tag(TextTrackCue, 'TextTrackCue');

    // (double or AutoKeyword)
    const lineOrPosition = (v, prop) => {
      if (typeof v === 'number') {
        if (!Number.isFinite(v)) throw nonFinite(`set the '${prop}' property on 'VTTCue'`);
        return v;
      }
      const sv = String(v);
      if (sv !== 'auto') throw new TypeError(`Failed to set the '${prop}' property on 'VTTCue': The provided value '${sv}' is not a valid enum value of type AutoKeyword.`);
      return 'auto';
    };
    const percentSetting = (n, prop) => {
      if (n < 0 || n > 100) throw new DOMException(`Failed to set the '${prop}' property on 'VTTCue': The value provided (${n}) is not between 0 and 100.`, 'IndexSizeError');
      return n;
    };
    const newCueState = (startTime, endTime, text) => ({
      track: null, id: '', startTime, endTime, pauseOnExit: false, text,
      region: null, vertical: '', snapToLines: true, line: 'auto', lineAlign: 'start',
      position: 'auto', positionAlign: 'auto', size: 100, align: 'center',
    });

    class VTTCue extends TextTrackCue {
      constructor(startTime, endTime, text) {
        if (arguments.length < 3) throw new TypeError(`Failed to construct 'VTTCue': 3 arguments required, but only ${arguments.length} present.`);
        const st = toDouble(startTime, "construct 'VTTCue'");
        const et = toEndTime(endTime, "construct 'VTTCue'");
        const tx = String(text);
        super(KEY);
        CUES.set(this, newCueState(st, et, tx));
      }
      get vertical() { return cueSlot(this).vertical; }
      set vertical(v) { const s = cueSlot(this); v = String(v); if (DIRECTION.includes(v)) s.vertical = v; }
      get snapToLines() { return cueSlot(this).snapToLines; }
      set snapToLines(v) { cueSlot(this).snapToLines = !!v; }
      get line() { return cueSlot(this).line; }
      set line(v) { const s = cueSlot(this); s.line = lineOrPosition(v, 'line'); }
      get position() { return cueSlot(this).position; }
      set position(v) {
        const s = cueSlot(this);
        const p = lineOrPosition(v, 'position');
        s.position = p === 'auto' ? p : percentSetting(p, 'position');
      }
      get size() { return cueSlot(this).size; }
      set size(v) { const s = cueSlot(this); s.size = percentSetting(toDouble(v, "set the 'size' property on 'VTTCue'"), 'size'); }
      get align() { return cueSlot(this).align; }
      set align(v) { const s = cueSlot(this); v = String(v); if (ALIGN.includes(v)) s.align = v; }
      get text() { return cueSlot(this).text; }
      set text(v) { cueSlot(this).text = String(v); }
      getCueAsHTML() { return cueTextToDOM(cueSlot(this).text); }
    }
    tag(VTTCue, 'VTTCue');
    const newParsedCue = () => { const c = new VTTCue(0, 0, ''); return c; };

    // ---- cue lists (live, sorted by start time then end time descending)
    const CUELISTS = new WeakMap();
    const cueListItems = (o) => { const f = CUELISTS.get(o); if (!f) throw new TypeError('Illegal invocation'); return f(); };
    class TextTrackCueList {
      constructor(k) { if (k !== KEY) illegal(); }
      get length() { return cueListItems(this).length; }
      getCueById(id) {
        id = String(id);
        if (id === '') return null;
        for (const c of cueListItems(this)) if (CUES.get(c).id === id) return c;
        return null;
      }
    }
    define(TextTrackCueList.prototype, Symbol.iterator, Array.prototype.values);
    tag(TextTrackCueList, 'TextTrackCueList');
    const makeCueList = (items) => {
      const proxy = new Proxy(new TextTrackCueList(KEY), {
        get(t, p, r) { return isIndex(p) ? items()[+p] : Reflect.get(t, p, r); },
        has(t, p) { return isIndex(p) ? +p < items().length : Reflect.has(t, p); },
        getOwnPropertyDescriptor(t, p) {
          if (isIndex(p)) { const v = items()[+p]; return v === undefined ? undefined : { value: v, writable: false, enumerable: true, configurable: true }; }
          return Reflect.getOwnPropertyDescriptor(t, p);
        },
        ownKeys(t) { return [...items().map((_, i) => String(i)), ...Reflect.ownKeys(t)]; },
        set(t, p, v, r) { return isIndex(p) ? false : Reflect.set(t, p, v, r); },
        defineProperty(t, p, d) { return isIndex(p) ? false : Reflect.defineProperty(t, p, d); },
        deleteProperty(t, p) { return isIndex(p) ? !(+p < items().length) : Reflect.deleteProperty(t, p); },
      });
      CUELISTS.set(proxy, items);
      return proxy;
    };
    const sortedCues = (list) => list
      .map((c, i) => [c, CUES.get(c), i])
      .sort((a, b) => (a[1].startTime < b[1].startTime ? -1 : a[1].startTime > b[1].startTime ? 1
        : a[1].endTime > b[1].endTime ? -1 : a[1].endTime < b[1].endTime ? 1 : a[2] - b[2]))
      .map((e) => e[0]);

    // ---- text tracks
    const TRACKS = new WeakMap();
    const trackSlot = (o) => { const s = TRACKS.get(o); if (!s) throw new TypeError('Illegal invocation'); return s; };
    const HTML_NS = 'http://www.w3.org/1999/xhtml';
    const isMedia = (n) => typeof HTMLMediaElement === 'function' && n instanceof HTMLMediaElement;
    // The media element whose list of text tracks holds track (or null).
    const mediaOf = (s) => (s.el ? (isMedia(s.el.parentNode) ? s.el.parentNode : null) : s.media);

    class TextTrack extends EventTarget {
      constructor(k) { if (k !== KEY) illegal(); super(); }
      get kind() { const s = trackSlot(this); return s.el ? s.el.kind : s.kind; }
      get label() { const s = trackSlot(this); return s.el ? s.el.label : s.label; }
      get language() { const s = trackSlot(this); return s.el ? s.el.srclang : s.language; }
      get id() { const s = trackSlot(this); return s.el ? s.el.id : ''; }
      get mode() { return trackSlot(this).mode; }
      set mode(v) {
        const s = trackSlot(this);
        v = String(v);
        if (!MODES.includes(v) || s.mode === v) return;
        setMode(this, s, v);
      }
      get cues() { const s = trackSlot(this); return s.mode === 'disabled' ? null : s.cueList; }
      get activeCues() { const s = trackSlot(this); return s.mode === 'disabled' ? null : s.activeList; }
      addCue(cue) {
        const s = trackSlot(this);
        if (arguments.length < 1) throw new TypeError("Failed to execute 'addCue' on 'TextTrack': 1 argument required, but only 0 present.");
        const c = CUES.get(cue);
        if (!c) throw new TypeError("Failed to execute 'addCue' on 'TextTrack': parameter 1 is not of type 'TextTrackCue'.");
        if (c.track) {
          const o = trackSlot(c.track).cues;
          const i = o.indexOf(cue);
          if (i >= 0) o.splice(i, 1);
        }
        c.track = this;
        s.cues.push(cue);
      }
      removeCue(cue) {
        const s = trackSlot(this);
        if (arguments.length < 1) throw new TypeError("Failed to execute 'removeCue' on 'TextTrack': 1 argument required, but only 0 present.");
        const c = CUES.get(cue);
        if (!c) throw new TypeError("Failed to execute 'removeCue' on 'TextTrack': parameter 1 is not of type 'TextTrackCue'.");
        const i = s.cues.indexOf(cue);
        if (i < 0) throw new DOMException("Failed to execute 'removeCue' on 'TextTrack': The specified cue is not listed in the TextTrack's list of cues.", 'NotFoundError');
        s.cues.splice(i, 1);
        c.track = null;
      }
    }
    handlers(TextTrack.prototype, ['cuechange']);
    tag(TextTrack, 'TextTrack');
    const newTrack = (init) => {
      const t = new TextTrack(KEY);
      const s = {
        kind: init.kind || 'subtitles', label: init.label || '', language: init.language || '',
        el: init.el || null, media: init.media || null, mode: init.mode, readiness: init.readiness,
        processing: false, cues: [],
      };
      s.cueList = makeCueList(() => sortedCues(s.cues));
      s.activeList = makeCueList(() => []);
      TRACKS.set(t, s);
      return t;
    };
    function setMode(track, s, mode) {
      s.mode = mode;
      if (s.el && mode !== 'disabled' && s.readiness === 0) startTrackProcessing(track);
      const media = mediaOf(s);
      if (media) {
        const ms = mediaState(media);
        if (!ms.changeQueued) {
          ms.changeQueued = true;
          queueTask(() => { ms.changeQueued = false; fireTrusted(ms.list, new Event('change')); });
        }
      }
    }

    // ---- per-media-element list of text tracks
    const TLISTS = new WeakMap();
    class TextTrackList extends EventTarget {
      constructor(k) { if (k !== KEY) illegal(); super(); }
      get length() { return syncList(this).length; }
      getTrackById(id) {
        id = String(id);
        for (const t of syncList(this)) if (t.id === id) return t;
        return null;
      }
    }
    handlers(TextTrackList.prototype, ['change', 'addtrack', 'removetrack']);
    define(TextTrackList.prototype, Symbol.iterator, Array.prototype.values);
    tag(TextTrackList, 'TextTrackList');

    const MEDIA = new WeakMap();
    const ELTRACK = new WeakMap();
    function mediaState(media) {
      let st = MEDIA.get(media);
      if (!st) {
        st = { list: new TextTrackList(KEY), added: [], changeQueued: false };
        MEDIA.set(media, st);
        TLISTS.set(st.list, { media, defined: 0 });
      }
      return st;
    }
    // <track> children in tree order, then the addTextTrack() tracks.
    function mediaTracks(media) {
      const out = [];
      for (let ch = media.firstElementChild; ch; ch = ch.nextElementSibling) {
        if (ch.localName === 'track' && ch.namespaceURI === HTML_NS) out.push(trackOf(ch));
      }
      const st = MEDIA.get(media);
      if (st) out.push(...st.added);
      return out;
    }
    // Indexed properties are own accessors, refreshed whenever the list is read.
    function syncList(list) {
      const ls = TLISTS.get(list);
      if (!ls) throw new TypeError('Illegal invocation');
      const items = mediaTracks(ls.media);
      for (let i = ls.defined; i < items.length; i++) {
        const idx = i;
        Object.defineProperty(list, idx, {
          get: getterOf(String(idx), () => mediaTracks(ls.media)[idx]),
          enumerable: true, configurable: true,
        });
      }
      for (let i = items.length; i < ls.defined; i++) delete list[i];
      ls.defined = items.length;
      return items;
    }
    function trackOf(el) {
      let t = ELTRACK.get(el);
      if (!t) { t = newTrack({ el, mode: 'disabled', readiness: 0 }); ELTRACK.set(el, t); }
      return t;
    }

    // TrackEvent
    if (!('TrackEvent' in G)) {
      class TrackEvent extends Event {
        #track = null;
        constructor(type, eventInitDict = undefined) {
          super(type, eventInitDict);
          const t = eventInitDict == null ? null : eventInitDict.track;
          if (t != null) {
            if (!TRACKS.has(t)) throw new TypeError("Failed to construct 'TrackEvent': The provided value is not of type '(AudioTrack or TextTrack or VideoTrack)'.");
            this.#track = t;
          }
        }
        get track() { return this.#track; }
      }
      tag(TrackEvent, 'TrackEvent');
      define(G, 'TrackEvent', TrackEvent);
    }

    const MP = typeof HTMLMediaElement === 'function' ? HTMLMediaElement.prototype : null;
    if (MP && !('textTracks' in MP)) {
      Object.defineProperty(MP, 'textTracks', {
        get: getterOf('textTracks', function () {
          if (!isMedia(this)) throw new TypeError('Illegal invocation');
          const st = mediaState(this);
          syncList(st.list);
          return st.list;
        }),
        enumerable: true, configurable: true,
      });
      define(MP, 'addTextTrack', function addTextTrack(kind, label = '', language = '') {
        if (!isMedia(this)) throw new TypeError('Illegal invocation');
        if (arguments.length < 1) throw new TypeError("Failed to execute 'addTextTrack' on 'HTMLMediaElement': 1 argument required, but only 0 present.");
        kind = String(kind);
        if (!KINDS.includes(kind)) throw new TypeError(`Failed to execute 'addTextTrack' on 'HTMLMediaElement': The provided value '${kind}' is not a valid enum value of type TextTrackKind.`);
        const t = newTrack({ kind, label: String(label), language: String(language), media: this, mode: 'hidden', readiness: 2 });
        const st = mediaState(this);
        st.added.push(t);
        syncList(st.list);
        queueTask(() => fireTrusted(st.list, new (G.TrackEvent)('addtrack', { track: t })));
        return t;
      });
    }

    const TP = typeof HTMLTrackElement === 'function' ? HTMLTrackElement.prototype : null;
    if (TP) {
      const isTrackEl = (n) => n instanceof HTMLTrackElement;
      Object.defineProperty(TP, 'track', {
        get: getterOf('track', function () { if (!isTrackEl(this)) throw new TypeError('Illegal invocation'); return trackOf(this); }),
        enumerable: true, configurable: true,
      });
      Object.defineProperty(TP, 'readyState', {
        get: getterOf('readyState', function () {
          if (!isTrackEl(this)) throw new TypeError('Illegal invocation');
          const t = ELTRACK.get(this);
          return t ? TRACKS.get(t).readiness : 0;
        }),
        enumerable: true, configurable: true,
      });
    }

    // Honor user preferences for automatic text track selection, then start
    // the processing model of the inserted track (HTML "track" insertion).
    N.trackInserted = (media, el) => {
      if (!isMedia(media) || el.parentNode !== media) return;
      const tracks = mediaTracks(media);
      const sub = tracks.filter((t) => t.kind === 'subtitles' || t.kind === 'captions');
      if (!sub.some((t) => TRACKS.get(t).mode === 'showing')) {
        const def = sub.find((t) => { const s = TRACKS.get(t); return s.el && s.el.hasAttribute('default') && s.mode === 'disabled'; });
        if (def) setMode(def, TRACKS.get(def), 'showing');
      }
      for (const t of tracks) {
        const s = TRACKS.get(t);
        if ((t.kind === 'chapters' || t.kind === 'metadata') && s.el && s.el.hasAttribute('default') && s.mode === 'disabled') setMode(t, s, 'hidden');
      }
      const t = trackOf(el);
      const s = TRACKS.get(t);
      if (s.mode !== 'disabled') startTrackProcessing(t);
    };

    function startTrackProcessing(track) {
      const s = TRACKS.get(track);
      if (s.processing || s.readiness !== 0 || s.mode === 'disabled') return;
      const el = s.el;
      if (!el || !isMedia(el.parentNode)) return;
      s.processing = true;
      s.readiness = 1;
      const fail = () => { s.processing = false; s.readiness = 3; fireTrusted(el, new Event('error')); };
      const src = el.getAttribute('src');
      if (src === null || src === '' || typeof fetchRef !== 'function') { queueTask(fail); return; }
      let p;
      try { p = fetchRef(el.src); } catch { queueTask(fail); return; }
      p.then((r) => (r.ok ? r.text() : Promise.reject(new TypeError('bad status')))).then((text) => {
        const cues = parseWebVTT(text);
        if (!cues) { fail(); return; }
        for (const cue of cues) { CUES.get(cue).track = track; s.cues.push(cue); }
        s.processing = false;
        s.readiness = 2;
        fireTrusted(el, new Event('load'));
      }).catch(() => { if (s.processing) fail(); });
    }

    // ---- WebVTT parser (W3C WebVTT: file parsing)
    function collectTimestamp(str, p) {
      const digits = () => { const m = /^\d+/.exec(str.slice(p)); return m ? m[0] : null; };
      let d = digits();
      if (d === null) return null;
      p += d.length;
      let v1 = parseInt(d, 10);
      const hours = d.length !== 2 || v1 > 59;
      if (str[p] !== ':') return null;
      p++;
      d = digits();
      if (d === null || d.length !== 2) return null;
      let v2 = parseInt(d, 10);
      p += 2;
      let v3;
      if (hours || str[p] === ':') {
        if (str[p] !== ':') return null;
        p++;
        d = digits();
        if (d === null || d.length !== 2) return null;
        v3 = parseInt(d, 10);
        p += 2;
      } else { v3 = v2; v2 = v1; v1 = 0; }
      if (str[p] !== '.') return null;
      p++;
      d = digits();
      if (d === null || d.length !== 3) return null;
      const v4 = parseInt(d, 10);
      p += 3;
      if (v2 > 59 || v3 > 59) return null;
      return { value: v1 * 3600 + v2 * 60 + v3 + v4 / 1000, pos: p };
    }
    const parsePercent = (v) => {
      if (!/^\d+(?:\.\d+)?%$/.test(v)) return null;
      const n = parseFloat(v);
      return n >= 0 && n <= 100 ? n : null;
    };
    function parseCueSettings(input, s, regions) {
      for (const setting of input.split(WS)) {
        const i = setting.indexOf(':');
        if (i <= 0 || i === setting.length - 1) continue;
        const name = setting.slice(0, i), value = setting.slice(i + 1);
        if (name === 'region') {
          let r = null;
          for (let k = regions.length - 1; k >= 0; k--) if (slots.get(regions[k]).id === value) { r = regions[k]; break; }
          s.region = r;
        } else if (name === 'vertical') {
          if (value === 'rl' || value === 'lr') s.vertical = value;
        } else if (name === 'line') {
          const c = value.indexOf(',');
          const linepos = c >= 0 ? value.slice(0, c) : value;
          const linealign = c >= 0 ? value.slice(c + 1) : null;
          if (!/\d/.test(linepos)) continue;
          let number, percent = false;
          if (linepos.endsWith('%')) {
            number = parsePercent(linepos);
            if (number === null) continue;
            percent = true;
          } else {
            if (!/^-?\d*(?:\.\d+)?$/.test(linepos) || /^-?\./.test(linepos) || /\.$/.test(linepos)) continue;
            number = parseFloat(linepos);
            if (!Number.isFinite(number)) continue;
          }
          if (linealign !== null && !LINE_ALIGN.includes(linealign)) continue;
          if (linealign !== null) s.lineAlign = linealign;
          s.line = number;
          s.snapToLines = !percent;
        } else if (name === 'position') {
          const c = value.indexOf(',');
          const colpos = c >= 0 ? value.slice(0, c) : value;
          const colalign = c >= 0 ? value.slice(c + 1) : null;
          const n = parsePercent(colpos);
          if (n === null) continue;
          if (colalign !== null && !['line-left', 'center', 'line-right'].includes(colalign)) continue;
          if (colalign !== null) s.positionAlign = colalign;
          s.position = n;
        } else if (name === 'size') {
          const n = parsePercent(value);
          if (n !== null) s.size = n;
        } else if (name === 'align') {
          if (ALIGN.includes(value)) s.align = value;
        }
      }
    }
    function parseRegionSettings(input, r) {
      for (const setting of input.split(WS)) {
        const i = setting.indexOf(':');
        if (i <= 0 || i === setting.length - 1) continue;
        const name = setting.slice(0, i), value = setting.slice(i + 1);
        if (name === 'id') r.id = value;
        else if (name === 'width') { const n = parsePercent(value); if (n !== null) r.width = n; }
        else if (name === 'lines') { if (/^\d+$/.test(value)) r.lines = Math.min(parseInt(value, 10), 4294967295); }
        else if (name === 'regionanchor' || name === 'viewportanchor') {
          const c = value.indexOf(',');
          if (c < 0) continue;
          const x = parsePercent(value.slice(0, c)), y = parsePercent(value.slice(c + 1));
          if (x === null || y === null) continue;
          if (name === 'regionanchor') { r.regionAnchorX = x; r.regionAnchorY = y; } else { r.viewportAnchorX = x; r.viewportAnchorY = y; }
        } else if (name === 'scroll') { if (value === 'up') r.scroll = 'up'; }
      }
    }
    // Returns the parsed cues, or null when the file is not WebVTT.
    function parseWebVTT(text) {
      let input = String(text).replace(/\r\n?/g, '\n').replace(/\0/g, '�');
      if (input.charCodeAt(0) === 0xFEFF) input = input.slice(1);
      if (!/^WEBVTT(?:$|[ \t\n])/.test(input)) return null;
      const cues = [], regions = [];
      let pos = input.indexOf('\n');
      if (pos < 0) return cues;
      pos++;
      let seenCue = false;
      const collectBlock = (inHeader) => {
        let lineCount = 0, previous = pos, buffer = '', seenEOF = false, seenArrow = false;
        let cue = null, region = null;
        for (;;) {
          const nl = input.indexOf('\n', pos);
          let line;
          if (nl < 0) { line = input.slice(pos); pos = input.length; seenEOF = true; } else { line = input.slice(pos, nl); pos = nl + 1; }
          lineCount++;
          if (line.includes('-->')) {
            if (!inHeader && (lineCount === 1 || (lineCount === 2 && !seenArrow))) {
              seenArrow = true;
              previous = pos;
              cue = newParsedCue();
              const cs = CUES.get(cue);
              cs.id = buffer;
              const t1 = collectTimingLine(line, cs, regions);
              if (!t1) cue = null; else { buffer = ''; seenCue = true; }
            } else { pos = previous; break; }
          } else if (line === '') {
            break;
          } else {
            if (!inHeader && lineCount === 2 && !seenCue) {
              if (/^STYLE[ \t]*$/.test(buffer)) region = null;
              else if (/^REGION[ \t]*$/.test(buffer)) region = new VTTRegion();
            }
            if (buffer !== '') buffer += '\n';
            buffer += line;
            previous = pos;
          }
          if (seenEOF) break;
        }
        if (cue) { CUES.get(cue).text = buffer; return { cue }; }
        if (region) { parseRegionSettings(buffer, slots.get(region)); return { region }; }
        return null;
      };
      if (input[pos] !== '\n') collectBlock(true); else pos++;
      while (input[pos] === '\n') pos++;
      while (pos < input.length) {
        const block = collectBlock(false);
        if (block && block.cue) cues.push(block.cue);
        else if (block && block.region) {
          const id = slots.get(block.region).id;
          for (let k = regions.length - 1; k >= 0; k--) if (slots.get(regions[k]).id === id) regions.splice(k, 1);
          regions.push(block.region);
        }
        while (input[pos] === '\n') pos++;
      }
      return cues;
    }
    function collectTimingLine(line, s, regions) {
      let p = 0;
      const skip = () => { while (p < line.length && '\t\n\f\r '.includes(line[p])) p++; };
      skip();
      let t = collectTimestamp(line, p);
      if (!t) return false;
      s.startTime = t.value;
      p = t.pos;
      skip();
      if (line.slice(p, p + 3) !== '-->') return false;
      p += 3;
      skip();
      t = collectTimestamp(line, p);
      if (!t) return false;
      s.endTime = t.value;
      parseCueSettings(line.slice(t.pos), s, regions);
      return true;
    }

    // ---- cue text: tokenizer + DOM construction (WebVTT cue text parsing rules)
    let refEl = null;
    const decodeRef = (run) => {
      if (!refEl) refEl = G.document.createElement('span');
      refEl.innerHTML = run;
      const out = refEl.textContent;
      refEl.textContent = '';
      return out;
    };
    const REF = /^&(?:#[xX][0-9A-Fa-f]+;?|#\d+;?|[A-Za-z0-9]+;?)/;
    function cueTokens(input) {
      const tokens = [];
      const n = input.length;
      let p = 0;
      const ref = () => {
        const m = REF.exec(input.slice(p));
        if (!m) { p++; return '&'; }
        p += m[0].length;
        return decodeRef(m[0]);
      };
      while (p < n) {
        let state = 'data', result = '', buffer = '', tok = null;
        const classes = [];
        const start = (annotation) => ({ type: 'start', name: result, classes, annotation });
        for (;;) {
          const c = p < n ? input[p] : null;
          if (state === 'data') {
            if (c === '&') { result += ref(); continue; }
            if (c === '<') {
              if (result === '') { state = 'tag'; p++; continue; }
              tok = { type: 'text', value: result };
              break;
            }
            if (c === null) { tok = { type: 'text', value: result }; break; }
            result += c; p++;
          } else if (state === 'tag') {
            if (c === '\t' || c === '\n' || c === '\f' || c === ' ') { state = 'annotation'; p++; }
            else if (c === '.') { state = 'class'; p++; }
            else if (c === '/') { state = 'end'; p++; }
            else if (c !== null && c >= '0' && c <= '9') { buffer = c; state = 'timestamp'; p++; }
            else if (c === '>' || c === null) { if (c) p++; tok = start(''); break; }
            else { result = c; state = 'start'; p++; }
          } else if (state === 'start') {
            if (c === '\t' || c === '\f' || c === ' ') { state = 'annotation'; p++; }
            else if (c === '\n') { buffer = c; state = 'annotation'; p++; }
            else if (c === '.') { state = 'class'; p++; }
            else if (c === '>' || c === null) { if (c) p++; tok = start(''); break; }
            else { result += c; p++; }
          } else if (state === 'class') {
            if (c === '\t' || c === '\f' || c === ' ') { classes.push(buffer); buffer = ''; state = 'annotation'; p++; }
            else if (c === '\n') { classes.push(buffer); buffer = c; state = 'annotation'; p++; }
            else if (c === '.') { classes.push(buffer); buffer = ''; p++; }
            else if (c === '>' || c === null) { if (c) p++; classes.push(buffer); tok = start(''); break; }
            else { buffer += c; p++; }
          } else if (state === 'annotation') {
            if (c === '&') { buffer += ref(); continue; }
            if (c === '>' || c === null) {
              if (c) p++;
              tok = start(buffer.replace(/^[\t\n\f\r ]+|[\t\n\f\r ]+$/g, '').replace(/[\t\n\f\r ]+/g, ' '));
              break;
            }
            buffer += c; p++;
          } else if (state === 'end') {
            if (c === '>' || c === null) { if (c) p++; tok = { type: 'end', name: result }; break; }
            result += c; p++;
          } else { // timestamp
            if (c === '>' || c === null) { if (c) p++; tok = { type: 'timestamp', value: buffer }; break; }
            buffer += c; p++;
          }
        }
        tokens.push(tok);
      }
      return tokens;
    }
    const pad = (v, w) => String(v).padStart(w, '0');
    const formatTimestamp = (sec) => {
      const ms = Math.round(sec * 1000);
      return `${pad(Math.floor(ms / 3600000), 2)}:${pad(Math.floor(ms / 60000) % 60, 2)}:${pad(Math.floor(ms / 1000) % 60, 2)}.${pad(ms % 1000, 3)}`;
    };
    function cueTextToDOM(text) {
      const doc = G.document;
      const frag = doc.createDocumentFragment();
      const kinds = new WeakMap();
      let current = frag;
      for (const tok of cueTokens(text)) {
        if (tok.type === 'text') {
          current.appendChild(doc.createTextNode(tok.value));
        } else if (tok.type === 'start') {
          let el = null;
          switch (tok.name) {
            case 'c': el = doc.createElement('span'); break;
            case 'i': case 'b': case 'u': case 'ruby': el = doc.createElement(tok.name); break;
            case 'rt': if (kinds.get(current) === 'ruby') el = doc.createElement('rt'); break;
            case 'v': el = doc.createElement('span'); el.setAttribute('title', tok.annotation); break;
            case 'lang': el = doc.createElement('span'); el.setAttribute('lang', tok.annotation); break;
          }
          if (!el) continue;
          if (tok.classes.length) el.setAttribute('class', tok.classes.join(' '));
          current.appendChild(el);
          kinds.set(el, tok.name);
          current = el;
        } else if (tok.type === 'end') {
          if (current !== frag && kinds.get(current) === tok.name) current = current.parentNode;
          else if (tok.name === 'ruby' && kinds.get(current) === 'rt') current = current.parentNode.parentNode;
        } else {
          const t = collectTimestamp(tok.value, 0);
          if (t && t.pos === tok.value.length) current.appendChild(doc.createProcessingInstruction('timestamp', formatTimestamp(t.value)));
        }
      }
      return frag;
    }

    defineGlobal('TextTrackCue', TextTrackCue);
    defineGlobal('VTTCue', VTTCue);
    defineGlobal('TextTrackCueList', TextTrackCueList);
    defineGlobal('TextTrack', TextTrack);
    defineGlobal('TextTrackList', TextTrackList);
  }

  // ---------------------------------------------------------------- Chrome's media extras
  // Remote Playback (no remote devices: prompt() is dismissed), the
  // playback quality of a video that decodes no frames, Picture-in-Picture
  // (never entered: no video has metadata) and video frame callbacks (no
  // frame is presented). html_media.go has the plain attributes.
  if (HTMLMediaElement && HTMLVideoElement && typeof N.implementsInterface === 'function') {
    const is = (o, iface, what) => { if (!N.implementsInterface(o, iface)) throw new TypeError('Illegal invocation'); return o; };
    const reject = (e) => Promise.reject(e);
    const members = (proto, obj) => {
      for (const [k, d] of Object.entries(Object.getOwnPropertyDescriptors(obj))) {
        Object.defineProperty(proto, k, d.get ? { get: d.get, set: d.set, enumerable: true, configurable: true } : { value: d.value, writable: true, enumerable: true, configurable: true });
      }
    };
    const hasAttr = Element.prototype.hasAttribute;

    const RP = new WeakMap(); // RemotePlayback -> { el, watchers, next }
    const rpOf = (o) => RP.get(o) || (() => { throw new TypeError('Illegal invocation'); })();
    class RemotePlayback extends EventTarget {
      constructor() { throw new TypeError("Failed to construct 'RemotePlayback': Illegal constructor"); }
    }
    const disabled = (r, method) => hasAttr.call(r.el, 'disableremoteplayback')
      ? new DOMException(`Failed to execute '${method}' on 'RemotePlayback': disableRemotePlayback attribute is present.`, 'InvalidStateError') : null;
    members(RemotePlayback.prototype, {
      get state() { rpOf(this); return 'disconnected'; },
      cancelWatchAvailability(id) {
        let r;
        try { r = rpOf(this); } catch (e) { return reject(e); }
        const e = disabled(r, 'cancelWatchAvailability');
        if (e) return reject(e);
        if (id === undefined) { r.watchers.clear(); return Promise.resolve(); }
        const n = Number(id) | 0;
        if (!r.watchers.delete(n)) return reject(new DOMException("Failed to execute 'cancelWatchAvailability' on 'RemotePlayback': A callback with the given id is not found.", 'NotFoundError'));
        return Promise.resolve();
      },
      prompt() {
        let r;
        try { r = rpOf(this); } catch (e) { return reject(e); }
        return reject(disabled(r, 'prompt') || new DOMException('The prompt was dismissed.', 'NotAllowedError'));
      },
      watchAvailability(callback) {
        let r;
        try { r = rpOf(this); } catch (e) { return reject(e); }
        if (typeof callback !== 'function') return reject(new TypeError("Failed to execute 'watchAvailability' on 'RemotePlayback': The callback provided as parameter 1 is not a function."));
        const e = disabled(r, 'watchAvailability');
        if (e) return reject(e);
        const id = r.next++;
        r.watchers.set(id, callback);
        return Promise.resolve(id);
      },
    });
    if (N.defineHandlerProps) N.defineHandlerProps(RemotePlayback.prototype, ['connecting', 'connect', 'disconnect']);
    tag(RemotePlayback, 'RemotePlayback');
    const remotes = new WeakMap();
    Object.defineProperty(HTMLMediaElement.prototype, 'remote', {
      get: { get remote() {
        is(this, 'HTMLMediaElement');
        let r = remotes.get(this);
        if (!r) {
          r = Object.create(RemotePlayback.prototype);
          RP.set(r, { el: this, watchers: new Map(), next: 1 });
          remotes.set(this, r);
        }
        return r;
      } }.__lookupGetter__('remote'),
      enumerable: true, configurable: true,
    });

    const VQ = new WeakMap();
    const vqOf = (o) => VQ.get(o) || (() => { throw new TypeError('Illegal invocation'); })();
    class VideoPlaybackQuality {
      constructor() { throw new TypeError("Failed to construct 'VideoPlaybackQuality': Illegal constructor"); }
    }
    members(VideoPlaybackQuality.prototype, {
      get creationTime() { return vqOf(this).creationTime; },
      get totalVideoFrames() { vqOf(this); return 0; },
      get droppedVideoFrames() { vqOf(this); return 0; },
      get corruptedVideoFrames() { vqOf(this); return 0; },
    });
    tag(VideoPlaybackQuality, 'VideoPlaybackQuality');

    const frameCallbacks = new WeakMap(); // video -> { next, ids }
    members(HTMLVideoElement.prototype, {
      getVideoPlaybackQuality() {
        is(this, 'HTMLVideoElement');
        const q = Object.create(VideoPlaybackQuality.prototype);
        VQ.set(q, { creationTime: G.performance ? G.performance.now() : 0 });
        return q;
      },
      requestPictureInPicture() {
        try { is(this, 'HTMLVideoElement'); } catch (e) { return reject(e); }
        if (hasAttr.call(this, 'disablepictureinpicture')) {
          return reject(new DOMException("Failed to execute 'requestPictureInPicture' on 'HTMLVideoElement': \"disablePictureInPicture\" attribute is present.", 'InvalidStateError'));
        }
        return reject(new DOMException("Failed to execute 'requestPictureInPicture' on 'HTMLVideoElement': Metadata for the video element are not loaded yet.", 'InvalidStateError'));
      },
      requestVideoFrameCallback(callback) {
        is(this, 'HTMLVideoElement');
        if (typeof callback !== 'function') throw new TypeError("Failed to execute 'requestVideoFrameCallback' on 'HTMLVideoElement': The callback provided as parameter 1 is not a function.");
        let f = frameCallbacks.get(this);
        if (!f) frameCallbacks.set(this, f = { next: 1, ids: new Map() });
        const id = f.next++;
        f.ids.set(id, callback); // runs when a frame is presented: never
        return id;
      },
      cancelVideoFrameCallback(handle) {
        is(this, 'HTMLVideoElement');
        if (arguments.length < 1) throw new TypeError("Failed to execute 'cancelVideoFrameCallback' on 'HTMLVideoElement': 1 argument required, but only 0 present.");
        const f = frameCallbacks.get(this);
        if (f) f.ids.delete(Number(handle) >>> 0);
      },
    });
    for (const k of ['requestPictureInPicture', 'getVideoPlaybackQuality']) {
      Object.defineProperty(HTMLVideoElement.prototype[k], 'length', { value: 0 });
    }
    defineGlobal('RemotePlayback', RemotePlayback);
    defineGlobal('VideoPlaybackQuality', VideoPlaybackQuality);
  }
})
