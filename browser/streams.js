(function (N) {
  'use strict';
  // WHATWG Streams: ReadableStream (default and byte controllers, default and
  // BYOB readers, tee, pipes, async iteration), WritableStream,
  // TransformStream, queuing strategies, TextEncoderStream /
  // TextDecoderStream and CompressionStream / DecompressionStream.
  const G = globalThis;
  const define = (obj, name, value) =>
    Object.defineProperty(obj, name, { value, writable: true, configurable: true, enumerable: false });
  const defineGlobal = (name, value) => define(G, name, value);
  const tag = (cls, name) =>
    Object.defineProperty(cls.prototype, Symbol.toStringTag, { value: name, configurable: true });

  // ------------------------------------------------------------ promises
  const Pthen = Promise.prototype.then;
  const noop = () => {};
  const resolvedWith = (v) => Promise.resolve(v);
  const rejectedWith = (e) => { const p = Promise.reject(e); setHandled(p); return p; };
  const setHandled = (p) => { Pthen.call(p, undefined, noop); };
  // "Upon fulfillment/rejection": a reaction whose own failure is ignored.
  const upon = (p, onF, onR) => { setHandled(Pthen.call(p, onF, onR)); };
  const transformP = (p, onF, onR) => Pthen.call(p, onF, onR);
  // A deferred promise that knows its state.
  const deferred = () => {
    const d = { state: 'pending' };
    d.promise = new Promise((res, rej) => {
      d.resolve = (v) => { if (d.state === 'pending') { d.state = 'fulfilled'; res(v); } };
      d.reject = (e) => { if (d.state === 'pending') { d.state = 'rejected'; rej(e); } };
    });
    return d;
  };
  const resolvedDeferred = (v) => { const d = deferred(); d.resolve(v); return d; };
  const rejectedDeferred = (e) => { const d = deferred(); d.reject(e); setHandled(d.promise); return d; };
  // The streams of a realm whose document is gone (its frame navigated away)
  // stop working: their underlying sources, sinks and transformers aren't
  // called anymore, their controllers ignore calls, reads stay pending, and
  // writes, closes, cancels and aborts reject with an InvalidStateError.
  const realmGone = typeof N.realmGone === 'function' ? N.realmGone : () => false;
  const goneRejection = (what) => rejectedWith(new DOMException(`Failed to execute '${what}': The document is not fully active.`, 'InvalidStateError'));
  // Calls a user callback, turning a throw into a rejected promise (a
  // promise that never settles once the realm is gone).
  const promiseCall = (fn, thisArg, ...args) => {
    if (realmGone()) return new Promise(noop);
    try { return resolvedWith(fn.apply(thisArg, args)); } catch (e) { return rejectedWith(e); }
  };
  const microtask = (fn) => { Pthen.call(resolvedWith(), fn); };

  const typeError = (msg) => new TypeError(msg);
  const isObject = (x) => (typeof x === 'object' && x !== null) || typeof x === 'function';

  // ------------------------------------------------------------ queue with sizes
  class Queue {
    constructor() { this.items = []; this.head = 0; }
    get length() { return this.items.length - this.head; }
    push(v) { this.items.push(v); }
    shift() {
      const v = this.items[this.head];
      this.items[this.head++] = undefined;
      if (this.head > 1024 && this.head * 2 > this.items.length) { this.items = this.items.slice(this.head); this.head = 0; }
      return v;
    }
    peek() { return this.items[this.head]; }
    clear() { this.items = []; this.head = 0; }
  }
  const resetQueue = (c) => { c.queue = new Queue(); c.queueTotalSize = 0; };
  const enqueueValueWithSize = (c, value, size) => {
    size = Number(size);
    if (!(size >= 0) || size === Infinity) throw new RangeError('The return value of a queuing strategy size function must be a finite, non-NaN, non-negative number');
    c.queue.push({ value, size });
    c.queueTotalSize += size;
  };
  const dequeueValue = (c) => {
    const pair = c.queue.shift();
    c.queueTotalSize -= pair.size;
    if (c.queueTotalSize < 0) c.queueTotalSize = 0;
    return pair.value;
  };

  // ------------------------------------------------------------ strategies
  const extractHighWaterMark = (strategy, def) => {
    if (strategy === undefined || strategy === null) return def;
    const hwm = strategy.highWaterMark;
    if (hwm === undefined) return def;
    const n = Number(hwm);
    if (Number.isNaN(n) || n < 0) throw new RangeError('Invalid highWaterMark');
    return n;
  };
  const extractSizeAlgorithm = (strategy) => {
    if (strategy === undefined || strategy === null) return () => 1;
    const size = strategy.size;
    if (size === undefined) return () => 1;
    if (typeof size !== 'function') throw typeError('size must be a function');
    return (chunk) => size(chunk);
  };
  const checkStrategy = (s, what) => {
    if (s !== undefined && s !== null && !isObject(s)) throw typeError(`Failed to construct '${what}': strategy is not an object.`);
  };

  const byteLengthSize = function size(chunk) {
    if (chunk === undefined || chunk === null) throw typeError("Cannot read properties of " + chunk + " (reading 'byteLength')");
    return chunk.byteLength;
  };
  const countSize = function size() { return 1; };
  const strategyInit = (init, what) => {
    if (!isObject(init)) throw typeError(`Failed to construct '${what}': 1 argument required, but only 0 present.`);
    if (init.highWaterMark === undefined) throw typeError(`Failed to construct '${what}': Failed to read the 'highWaterMark' property from 'QueuingStrategyInit': Required member is undefined.`);
    return Number(init.highWaterMark);
  };
  class ByteLengthQueuingStrategy {
    #hwm;
    constructor(init) { this.#hwm = strategyInit(init, 'ByteLengthQueuingStrategy'); }
    get highWaterMark() { return this.#hwm; }
    get size() { return byteLengthSize; }
  }
  class CountQueuingStrategy {
    #hwm;
    constructor(init) { this.#hwm = strategyInit(init, 'CountQueuingStrategy'); }
    get highWaterMark() { return this.#hwm; }
    get size() { return countSize; }
  }
  tag(ByteLengthQueuingStrategy, 'ByteLengthQueuingStrategy');
  tag(CountQueuingStrategy, 'CountQueuingStrategy');

  // ------------------------------------------------------------ internal slots
  // Public objects map to internal records; the spec algorithms below work on
  // the records.
  const slots = new WeakMap();
  const internal = (obj, kind) => {
    const r = isObject(obj) ? slots.get(obj) : undefined;
    return r && r.kind === kind ? r : undefined;
  };
  const brand = (obj, kind, iface, member) => {
    const r = internal(obj, kind);
    if (!r) throw typeError(`Failed to execute '${member}' on '${iface}': Illegal invocation`);
    return r;
  };
  const make = (cls, rec) => {
    const obj = Object.create(cls.prototype);
    rec.pub = obj;
    slots.set(obj, rec);
    return rec;
  };

  // ============================================================ ReadableStream
  const newReadableRecord = (pub) => ({ kind: 'RS', pub, state: 'readable', reader: undefined, storedError: undefined, disturbed: false, controller: undefined });

  const isLocked = (s) => s.reader !== undefined;
  const numReadRequests = (s) => s.reader.readRequests.length;
  const numReadIntoRequests = (s) => s.reader.readIntoRequests.length;
  const hasDefaultReader = (s) => s.reader !== undefined && s.reader.kind === 'RSDR';
  const hasBYOBReader = (s) => s.reader !== undefined && s.reader.kind === 'RSBR';

  function readableStreamClose(s) {
    s.state = 'closed';
    const r = s.reader;
    if (!r) return;
    r.closed.resolve(undefined);
    if (r.kind === 'RSDR') {
      const reqs = r.readRequests; r.readRequests = [];
      for (const req of reqs) req.close();
    }
  }
  function readableStreamError(s, e) {
    s.state = 'errored';
    s.storedError = e;
    const r = s.reader;
    if (!r) return;
    r.closed.reject(e);
    setHandled(r.closed.promise);
    if (r.kind === 'RSDR') defaultReaderErrorReadRequests(r, e);
    else byobReaderErrorReadIntoRequests(r, e);
  }
  function readableStreamCancel(s, reason) {
    if (realmGone()) return goneRejection('cancel');
    s.disturbed = true;
    if (s.state === 'closed') return resolvedWith(undefined);
    if (s.state === 'errored') return rejectedWith(s.storedError);
    readableStreamClose(s);
    const r = s.reader;
    if (r && r.kind === 'RSBR') {
      const reqs = r.readIntoRequests; r.readIntoRequests = [];
      for (const req of reqs) req.close(undefined);
    }
    const p = s.controller.cancelSteps(reason);
    return transformP(p, () => undefined);
  }
  function fulfillReadRequest(s, chunk, done) {
    const req = s.reader.readRequests.shift();
    if (done) req.close(); else req.chunk(chunk);
  }
  function addReadRequest(s, req) { s.reader.readRequests.push(req); }

  // ------------------------------------------------------------ readers
  function readerGenericInitialize(r, s) {
    r.stream = s;
    s.reader = r;
    if (s.state === 'readable') r.closed = deferred();
    else if (s.state === 'closed') r.closed = resolvedDeferred(undefined);
    else r.closed = rejectedDeferred(s.storedError);
  }
  function readerGenericRelease(r) {
    const s = r.stream;
    const err = typeError('Releasing reader');
    if (s.state === 'readable') r.closed.reject(err);
    else r.closed = rejectedDeferred(err);
    setHandled(r.closed.promise);
    s.controller.releaseSteps();
    s.reader = undefined;
    r.stream = undefined;
  }
  function readerGenericCancel(r, reason) { return readableStreamCancel(r.stream, reason); }

  function defaultReaderErrorReadRequests(r, e) {
    const reqs = r.readRequests; r.readRequests = [];
    for (const req of reqs) req.error(e);
  }
  function defaultReaderRelease(r) {
    readerGenericRelease(r);
    defaultReaderErrorReadRequests(r, typeError('Releasing reader'));
  }
  function setUpDefaultReader(r, s) {
    if (isLocked(s)) throw typeError("Failed to construct 'ReadableStreamDefaultReader': ReadableStream is locked");
    readerGenericInitialize(r, s);
    r.readRequests = [];
  }
  function acquireDefaultReader(s) {
    const r = make(ReadableStreamDefaultReader, { kind: 'RSDR' });
    setUpDefaultReader(r, s);
    return r;
  }
  function defaultReaderRead(r, req) {
    if (realmGone()) return; // no chunk comes anymore
    const s = r.stream;
    s.disturbed = true;
    if (s.state === 'closed') req.close();
    else if (s.state === 'errored') req.error(s.storedError);
    else s.controller.pullSteps(req);
  }
  const readResult = (value, done) => ({ value, done });

  class ReadableStreamDefaultReader {
    constructor(stream) {
      const s = internal(stream, 'RS');
      if (!s) throw typeError("Failed to construct 'ReadableStreamDefaultReader': parameter 1 is not of type 'ReadableStream'.");
      const r = { kind: 'RSDR', pub: this };
      slots.set(this, r);
      setUpDefaultReader(r, s);
    }
    get closed() {
      const r = internal(this, 'RSDR');
      if (!r) return rejectedWith(typeError('Illegal invocation'));
      return r.closed.promise;
    }
    read() {
      const r = internal(this, 'RSDR');
      if (!r) return rejectedWith(typeError('Illegal invocation'));
      if (!r.stream) return rejectedWith(typeError("Failed to execute 'read' on 'ReadableStreamDefaultReader': This readable stream reader has been released and cannot be used to read from its previous owner stream"));
      const d = deferred();
      defaultReaderRead(r, {
        chunk: (c) => d.resolve(readResult(c, false)),
        close: () => d.resolve(readResult(undefined, true)),
        error: (e) => d.reject(e),
      });
      return d.promise;
    }
    releaseLock() {
      const r = brand(this, 'RSDR', 'ReadableStreamDefaultReader', 'releaseLock');
      if (!r.stream) return;
      defaultReaderRelease(r);
    }
    cancel(reason) {
      const r = internal(this, 'RSDR');
      if (!r) return rejectedWith(typeError('Illegal invocation'));
      if (!r.stream) return rejectedWith(typeError('This readable stream reader has been released and cannot be used to cancel its previous owner stream'));
      return readerGenericCancel(r, reason);
    }
  }
  tag(ReadableStreamDefaultReader, 'ReadableStreamDefaultReader');

  // BYOB reader
  function byobReaderErrorReadIntoRequests(r, e) {
    const reqs = r.readIntoRequests; r.readIntoRequests = [];
    for (const req of reqs) req.error(e);
  }
  function byobReaderRelease(r) {
    readerGenericRelease(r);
    byobReaderErrorReadIntoRequests(r, typeError('Releasing reader'));
  }
  function setUpBYOBReader(r, s) {
    if (isLocked(s)) throw typeError("Failed to construct 'ReadableStreamBYOBReader': ReadableStream is locked");
    if (!s.controller || s.controller.kind !== 'RBSC') throw typeError("Failed to construct 'ReadableStreamBYOBReader': Cannot construct a ReadableStreamBYOBReader for a stream not constructed with a byte source");
    readerGenericInitialize(r, s);
    r.readIntoRequests = [];
  }
  function acquireBYOBReader(s) {
    const r = make(ReadableStreamBYOBReader, { kind: 'RSBR' });
    setUpBYOBReader(r, s);
    return r;
  }
  class ReadableStreamBYOBReader {
    constructor(stream) {
      const s = internal(stream, 'RS');
      if (!s) throw typeError("Failed to construct 'ReadableStreamBYOBReader': parameter 1 is not of type 'ReadableStream'.");
      const r = { kind: 'RSBR', pub: this };
      slots.set(this, r);
      setUpBYOBReader(r, s);
    }
    get closed() {
      const r = internal(this, 'RSBR');
      if (!r) return rejectedWith(typeError('Illegal invocation'));
      return r.closed.promise;
    }
    read(view, options) {
      const r = internal(this, 'RSBR');
      if (!r) return rejectedWith(typeError('Illegal invocation'));
      if (!ArrayBuffer.isView(view)) return rejectedWith(typeError("Failed to execute 'read' on 'ReadableStreamBYOBReader': parameter 1 is not of type 'ArrayBufferView'."));
      if (view.byteLength === 0) return rejectedWith(typeError('This readable stream reader cannot be used to read as the view has byte length equal to 0'));
      if (view.buffer.byteLength === 0 || view.buffer.detached) return rejectedWith(typeError("This readable stream reader cannot be used to read as the view's buffer has a byte length equal to 0"));
      let min = 1;
      if (options !== undefined && options !== null) {
        if (!isObject(options)) return rejectedWith(typeError('options is not an object'));
        if (options.min !== undefined) min = Number(options.min);
      }
      if (!(min > 0)) return rejectedWith(typeError('min must be greater than 0'));
      const elemSize = view.BYTES_PER_ELEMENT || 1;
      const len = view instanceof DataView ? view.byteLength : view.length;
      if (min > len) return rejectedWith(new RangeError('min must not be greater than view length'));
      if (!r.stream) return rejectedWith(typeError("Failed to execute 'read' on 'ReadableStreamBYOBReader': This readable stream reader has been released and cannot be used to read from its previous owner stream"));
      const d = deferred();
      byobReaderRead(r, view, min * elemSize, {
        chunk: (c) => d.resolve(readResult(c, false)),
        close: (c) => d.resolve(readResult(c, true)),
        error: (e) => d.reject(e),
      });
      return d.promise;
    }
    releaseLock() {
      const r = brand(this, 'RSBR', 'ReadableStreamBYOBReader', 'releaseLock');
      if (!r.stream) return;
      byobReaderRelease(r);
    }
    cancel(reason) {
      const r = internal(this, 'RSBR');
      if (!r) return rejectedWith(typeError('Illegal invocation'));
      if (!r.stream) return rejectedWith(typeError('This readable stream reader has been released and cannot be used to cancel its previous owner stream'));
      return readerGenericCancel(r, reason);
    }
  }
  tag(ReadableStreamBYOBReader, 'ReadableStreamBYOBReader');
  function byobReaderRead(r, view, minBytes, req) {
    if (realmGone()) return;
    const s = r.stream;
    s.disturbed = true;
    if (s.state === 'errored') req.error(s.storedError);
    else byteControllerPullInto(s.controller, view, minBytes, req);
  }

  // ------------------------------------------------------------ default controller
  function rsdcCanCloseOrEnqueue(c) { return !c.closeRequested && c.stream.state === 'readable'; }
  function rsdcGetDesiredSize(c) {
    const st = c.stream.state;
    if (st === 'errored') return null;
    if (st === 'closed') return 0;
    return c.strategyHWM - c.queueTotalSize;
  }
  function rsdcHasBackpressure(c) { return !rsdcShouldCallPull(c); }
  function rsdcShouldCallPull(c) {
    const s = c.stream;
    if (!rsdcCanCloseOrEnqueue(c)) return false;
    if (!c.started) return false;
    if (isLocked(s) && numReadRequests(s) > 0) return true;
    return rsdcGetDesiredSize(c) > 0;
  }
  function rsdcClearAlgorithms(c) { c.pullAlgorithm = undefined; c.cancelAlgorithm = undefined; c.sizeAlgorithm = undefined; }
  function rsdcCallPullIfNeeded(c) {
    if (!rsdcShouldCallPull(c)) return;
    if (c.pulling) { c.pullAgain = true; return; }
    c.pulling = true;
    upon(c.pullAlgorithm(), () => {
      c.pulling = false;
      if (c.pullAgain) { c.pullAgain = false; rsdcCallPullIfNeeded(c); }
    }, (e) => rsdcError(c, e));
  }
  function rsdcClose(c) {
    if (!rsdcCanCloseOrEnqueue(c)) return;
    c.closeRequested = true;
    if (c.queue.length === 0) { rsdcClearAlgorithms(c); readableStreamClose(c.stream); }
  }
  function rsdcEnqueue(c, chunk) {
    if (!rsdcCanCloseOrEnqueue(c)) return;
    const s = c.stream;
    if (isLocked(s) && numReadRequests(s) > 0) fulfillReadRequest(s, chunk, false);
    else {
      let size;
      try { size = c.sizeAlgorithm(chunk); } catch (e) { rsdcError(c, e); throw e; }
      try { enqueueValueWithSize(c, chunk, size); } catch (e) { rsdcError(c, e); throw e; }
    }
    rsdcCallPullIfNeeded(c);
  }
  function rsdcError(c, e) {
    if (c.stream.state !== 'readable') return;
    resetQueue(c);
    rsdcClearAlgorithms(c);
    readableStreamError(c.stream, e);
  }
  function setUpRSDC(s, c, startAlgorithm, pullAlgorithm, cancelAlgorithm, hwm, sizeAlgorithm) {
    c.stream = s;
    resetQueue(c);
    c.started = c.closeRequested = c.pullAgain = c.pulling = false;
    c.sizeAlgorithm = sizeAlgorithm;
    c.strategyHWM = hwm;
    c.pullAlgorithm = pullAlgorithm;
    c.cancelAlgorithm = cancelAlgorithm;
    c.cancelSteps = (reason) => {
      resetQueue(c);
      const result = c.cancelAlgorithm(reason);
      rsdcClearAlgorithms(c);
      return result;
    };
    c.pullSteps = (req) => {
      if (c.queue.length > 0) {
        const chunk = dequeueValue(c);
        if (c.closeRequested && c.queue.length === 0) { rsdcClearAlgorithms(c); readableStreamClose(s); }
        else rsdcCallPullIfNeeded(c);
        req.chunk(chunk);
      } else {
        addReadRequest(s, req);
        rsdcCallPullIfNeeded(c);
      }
    };
    c.releaseSteps = noop;
    s.controller = c;
    const startResult = startAlgorithm();
    upon(resolvedWith(startResult), () => {
      c.started = true;
      rsdcCallPullIfNeeded(c);
    }, (r) => rsdcError(c, r));
  }

  class ReadableStreamDefaultController {
    constructor() { throw typeError('Illegal constructor'); }
    get desiredSize() { return rsdcGetDesiredSize(brand(this, 'RSDC', 'ReadableStreamDefaultController', 'desiredSize')); }
    close() {
      const c = brand(this, 'RSDC', 'ReadableStreamDefaultController', 'close');
      if (realmGone()) return;
      if (!rsdcCanCloseOrEnqueue(c)) throw typeError("Failed to execute 'close' on 'ReadableStreamDefaultController': Cannot close a readable stream that has already been requested to be closed");
      rsdcClose(c);
    }
    enqueue(chunk) {
      const c = brand(this, 'RSDC', 'ReadableStreamDefaultController', 'enqueue');
      if (realmGone()) return;
      if (!rsdcCanCloseOrEnqueue(c)) throw typeError("Failed to execute 'enqueue' on 'ReadableStreamDefaultController': Cannot enqueue a chunk into a readable stream that is closed or has been requested to be closed");
      rsdcEnqueue(c, chunk);
    }
    error(e) {
      const c = brand(this, 'RSDC', 'ReadableStreamDefaultController', 'error');
      if (!realmGone()) rsdcError(c, e);
    }
  }
  tag(ReadableStreamDefaultController, 'ReadableStreamDefaultController');

  // ------------------------------------------------------------ byte controller
  // Chunks are transferred into the queue as {buffer, byteOffset, byteLength};
  // BYOB reads fill pull-into descriptors.
  const transferBuffer = (buf) => {
    if (buf.detached) throw typeError('The ArrayBuffer is detached');
    try { return buf.transfer(); } catch (e) { return buf.slice(0); }
  };
  function rbscGetDesiredSize(c) {
    const st = c.stream.state;
    if (st === 'errored') return null;
    if (st === 'closed') return 0;
    return c.strategyHWM - c.queueTotalSize;
  }
  function rbscClearAlgorithms(c) { c.pullAlgorithm = undefined; c.cancelAlgorithm = undefined; }
  function rbscShouldCallPull(c) {
    const s = c.stream;
    if (s.state !== 'readable' || c.closeRequested || !c.started) return false;
    if (hasDefaultReader(s) && numReadRequests(s) > 0) return true;
    if (hasBYOBReader(s) && numReadIntoRequests(s) > 0) return true;
    return rbscGetDesiredSize(c) > 0;
  }
  function rbscCallPullIfNeeded(c) {
    if (!rbscShouldCallPull(c)) return;
    if (c.pulling) { c.pullAgain = true; return; }
    c.pulling = true;
    upon(c.pullAlgorithm(), () => {
      c.pulling = false;
      if (c.pullAgain) { c.pullAgain = false; rbscCallPullIfNeeded(c); }
    }, (e) => rbscError(c, e));
  }
  function rbscInvalidateBYOBRequest(c) {
    if (!c.byobRequest) return;
    c.byobRequest.controller = undefined;
    c.byobRequest.view = null;
    c.byobRequest = null;
  }
  function rbscClearPendingPullIntos(c) { rbscInvalidateBYOBRequest(c); c.pendingPullIntos = []; }
  function rbscError(c, e) {
    const s = c.stream;
    if (s.state !== 'readable') return;
    rbscClearPendingPullIntos(c);
    resetQueue(c);
    rbscClearAlgorithms(c);
    readableStreamError(s, e);
  }
  function rbscClose(c) {
    const s = c.stream;
    if (c.closeRequested || s.state !== 'readable') return;
    if (c.queueTotalSize > 0) { c.closeRequested = true; return; }
    if (c.pendingPullIntos.length > 0) {
      const first = c.pendingPullIntos[0];
      if (first.bytesFilled % first.elementSize !== 0) {
        const e = typeError('Insufficient bytes to fill elements in the given buffer');
        rbscError(c, e);
        throw e;
      }
    }
    rbscClearAlgorithms(c);
    readableStreamClose(s);
  }
  function rbscEnqueueChunkToQueue(c, buffer, byteOffset, byteLength) {
    c.queue.push({ buffer, byteOffset, byteLength });
    c.queueTotalSize += byteLength;
  }
  function convertPullIntoDescriptor(pd) {
    const filled = pd.bytesFilled;
    const ctor = pd.viewConstructor;
    return new ctor(pd.buffer, pd.byteOffset, filled / pd.elementSize);
  }
  function commitPullIntoDescriptor(s, pd) {
    let done = false;
    if (s.state === 'closed') done = true;
    const view = convertPullIntoDescriptor(pd);
    if (pd.readerType === 'default') {
      fulfillReadRequest(s, view, done);
    } else {
      const req = s.reader.readIntoRequests.shift();
      if (done) req.close(view); else req.chunk(view);
    }
  }
  function fillPullIntoFromQueue(c, pd) {
    const maxBytesToCopy = Math.min(c.queueTotalSize, pd.byteLength - pd.bytesFilled);
    const maxBytesFilled = pd.bytesFilled + maxBytesToCopy;
    let totalBytesToCopyRemaining = maxBytesToCopy;
    let ready = false;
    const remainderBytes = maxBytesFilled % pd.elementSize;
    const maxAlignedBytes = maxBytesFilled - remainderBytes;
    if (maxAlignedBytes >= pd.minimumFill) {
      totalBytesToCopyRemaining = maxAlignedBytes - pd.bytesFilled;
      ready = true;
    }
    while (totalBytesToCopyRemaining > 0) {
      const head = c.queue.peek();
      const n = Math.min(totalBytesToCopyRemaining, head.byteLength);
      const destStart = pd.byteOffset + pd.bytesFilled;
      new Uint8Array(pd.buffer, destStart, n).set(new Uint8Array(head.buffer, head.byteOffset, n));
      if (head.byteLength === n) c.queue.shift();
      else { head.byteOffset += n; head.byteLength -= n; }
      c.queueTotalSize -= n;
      pd.bytesFilled += n;
      totalBytesToCopyRemaining -= n;
    }
    return ready;
  }
  function rbscHandleQueueDrain(c) {
    if (c.queueTotalSize === 0 && c.closeRequested) { rbscClearAlgorithms(c); readableStreamClose(c.stream); }
    else rbscCallPullIfNeeded(c);
  }
  function processPullIntosUsingQueue(c) {
    const out = [];
    while (c.pendingPullIntos.length > 0) {
      if (c.queueTotalSize === 0) break;
      const pd = c.pendingPullIntos[0];
      if (fillPullIntoFromQueue(c, pd)) { c.pendingPullIntos.shift(); out.push(pd); }
    }
    return out;
  }
  function processReadRequestsUsingQueue(c) {
    const r = c.stream.reader;
    while (r.readRequests.length > 0) {
      if (c.queueTotalSize === 0) return;
      const req = r.readRequests.shift();
      fillReadRequestFromQueue(c, req);
    }
  }
  function fillReadRequestFromQueue(c, req) {
    const entry = c.queue.shift();
    c.queueTotalSize -= entry.byteLength;
    rbscHandleQueueDrain(c);
    req.chunk(new Uint8Array(entry.buffer, entry.byteOffset, entry.byteLength));
  }
  function rbscEnqueue(c, chunk) {
    const s = c.stream;
    if (c.closeRequested || s.state !== 'readable') return;
    const buffer = chunk.buffer, byteOffset = chunk.byteOffset, byteLength = chunk.byteLength;
    if (buffer.detached) throw typeError("Failed to execute 'enqueue' on 'ReadableByteStreamController': The chunk's buffer is detached");
    const transferred = transferBuffer(buffer);
    if (c.pendingPullIntos.length > 0) {
      const first = c.pendingPullIntos[0];
      if (first.buffer.detached) throw typeError('The BYOB request buffer is detached');
      rbscInvalidateBYOBRequest(c);
      first.buffer = transferBuffer(first.buffer);
      if (first.readerType === 'none') enqueueDetachedPullIntoToQueue(c, first);
    }
    if (hasDefaultReader(s)) {
      processReadRequestsUsingQueue(c);
      if (numReadRequests(s) === 0) rbscEnqueueChunkToQueue(c, transferred, byteOffset, byteLength);
      else {
        if (c.pendingPullIntos.length > 0) c.pendingPullIntos.shift();
        fulfillReadRequest(s, new Uint8Array(transferred, byteOffset, byteLength), false);
      }
    } else if (hasBYOBReader(s)) {
      rbscEnqueueChunkToQueue(c, transferred, byteOffset, byteLength);
      for (const pd of processPullIntosUsingQueue(c)) commitPullIntoDescriptor(s, pd);
    } else {
      rbscEnqueueChunkToQueue(c, transferred, byteOffset, byteLength);
    }
    rbscCallPullIfNeeded(c);
  }
  function enqueueDetachedPullIntoToQueue(c, pd) {
    if (pd.bytesFilled > 0) rbscEnqueueChunkToQueue(c, pd.buffer.slice(pd.byteOffset, pd.byteOffset + pd.bytesFilled), 0, pd.bytesFilled);
    c.pendingPullIntos.shift();
  }
  function byteControllerPullInto(c, view, minBytes, req) {
    const s = c.stream;
    const elementSize = view.BYTES_PER_ELEMENT || 1;
    const ctor = view.constructor === DataView || view instanceof DataView ? DataView : view.constructor;
    const byteOffset = view.byteOffset, byteLength = view.byteLength;
    let buffer;
    try { buffer = transferBuffer(view.buffer); } catch (e) { req.error(e); return; }
    const pd = { buffer, bufferByteLength: buffer.byteLength, byteOffset, byteLength, bytesFilled: 0, minimumFill: minBytes, elementSize, viewConstructor: ctor, readerType: 'byob' };
    if (c.pendingPullIntos.length > 0) {
      c.pendingPullIntos.push(pd);
      s.reader.readIntoRequests.push(req);
      return;
    }
    if (s.state === 'closed') {
      req.close(new ctor(pd.buffer, pd.byteOffset, 0));
      return;
    }
    if (c.queueTotalSize > 0) {
      if (fillPullIntoFromQueue(c, pd)) {
        const filled = convertPullIntoDescriptor(pd);
        rbscHandleQueueDrain(c);
        req.chunk(filled);
        return;
      }
      if (c.closeRequested) {
        const e = typeError('Insufficient bytes to fill elements in the given buffer');
        rbscError(c, e);
        req.error(e);
        return;
      }
    }
    c.pendingPullIntos.push(pd);
    s.reader.readIntoRequests.push(req);
    rbscCallPullIfNeeded(c);
  }
  function rbscRespondInternal(c, bytesWritten) {
    const first = c.pendingPullIntos[0];
    const s = c.stream;
    rbscInvalidateBYOBRequest(c);
    first.buffer = transferBuffer(first.buffer);
    if (s.state === 'closed') {
      if (first.readerType === 'none') c.pendingPullIntos.shift();
      if (hasBYOBReader(s)) {
        while (numReadIntoRequests(s) > 0) commitPullIntoDescriptor(s, c.pendingPullIntos.shift());
      }
    } else {
      first.bytesFilled += bytesWritten;
      if (first.readerType === 'none') {
        enqueueDetachedPullIntoToQueue(c, first);
        for (const pd of processPullIntosUsingQueue(c)) commitPullIntoDescriptor(s, pd);
      } else if (first.bytesFilled >= first.minimumFill) {
        c.pendingPullIntos.shift();
        const remainder = first.bytesFilled % first.elementSize;
        if (remainder > 0) {
          const end = first.byteOffset + first.bytesFilled;
          rbscEnqueueChunkToQueue(c, first.buffer.slice(end - remainder, end), 0, remainder);
        }
        first.bytesFilled -= remainder;
        const ready = processPullIntosUsingQueue(c);
        commitPullIntoDescriptor(s, first);
        for (const pd of ready) commitPullIntoDescriptor(s, pd);
      }
    }
    rbscCallPullIfNeeded(c);
  }
  function rbscGetBYOBRequest(c) {
    if (c.byobRequest === null && c.pendingPullIntos.length > 0) {
      const first = c.pendingPullIntos[0];
      const view = new Uint8Array(first.buffer, first.byteOffset + first.bytesFilled, first.byteLength - first.bytesFilled);
      const req = make(ReadableStreamBYOBRequest, { kind: 'RSBYOBR', controller: c, view });
      c.byobRequest = req;
    }
    return c.byobRequest ? c.byobRequest.pub : null;
  }
  function setUpRBSC(s, c, startAlgorithm, pullAlgorithm, cancelAlgorithm, hwm, autoAllocateChunkSize) {
    c.stream = s;
    c.pullAgain = c.pulling = false;
    c.byobRequest = null;
    resetQueue(c);
    c.closeRequested = c.started = false;
    c.strategyHWM = hwm;
    c.pullAlgorithm = pullAlgorithm;
    c.cancelAlgorithm = cancelAlgorithm;
    c.autoAllocateChunkSize = autoAllocateChunkSize;
    c.pendingPullIntos = [];
    c.cancelSteps = (reason) => {
      rbscClearPendingPullIntos(c);
      resetQueue(c);
      const result = c.cancelAlgorithm(reason);
      rbscClearAlgorithms(c);
      return result;
    };
    c.pullSteps = (req) => {
      if (c.queueTotalSize > 0) { fillReadRequestFromQueue(c, req); return; }
      const size = c.autoAllocateChunkSize;
      if (size !== undefined) {
        let buffer;
        try { buffer = new ArrayBuffer(size); } catch (e) { req.error(e); return; }
        c.pendingPullIntos.push({ buffer, bufferByteLength: size, byteOffset: 0, byteLength: size, bytesFilled: 0, minimumFill: 1, elementSize: 1, viewConstructor: Uint8Array, readerType: 'default' });
      }
      addReadRequest(s, req);
      rbscCallPullIfNeeded(c);
    };
    c.releaseSteps = () => {
      if (c.pendingPullIntos.length > 0) {
        const first = c.pendingPullIntos[0];
        first.readerType = 'none';
        c.pendingPullIntos = [first];
      }
    };
    s.controller = c;
    const startResult = startAlgorithm();
    upon(resolvedWith(startResult), () => {
      c.started = true;
      rbscCallPullIfNeeded(c);
    }, (r) => rbscError(c, r));
  }

  class ReadableByteStreamController {
    constructor() { throw typeError('Illegal constructor'); }
    get byobRequest() { return rbscGetBYOBRequest(brand(this, 'RBSC', 'ReadableByteStreamController', 'byobRequest')); }
    get desiredSize() { return rbscGetDesiredSize(brand(this, 'RBSC', 'ReadableByteStreamController', 'desiredSize')); }
    close() {
      const c = brand(this, 'RBSC', 'ReadableByteStreamController', 'close');
      if (realmGone()) return;
      if (c.closeRequested) throw typeError("Failed to execute 'close' on 'ReadableByteStreamController': The stream has already been closed.");
      if (c.stream.state !== 'readable') throw typeError("Failed to execute 'close' on 'ReadableByteStreamController': The stream is not in a readable state.");
      rbscClose(c);
    }
    enqueue(chunk) {
      const c = brand(this, 'RBSC', 'ReadableByteStreamController', 'enqueue');
      if (realmGone()) return;
      if (!ArrayBuffer.isView(chunk)) throw typeError("Failed to execute 'enqueue' on 'ReadableByteStreamController': parameter 1 is not of type 'ArrayBufferView'.");
      if (chunk.byteLength === 0) throw typeError("Failed to execute 'enqueue' on 'ReadableByteStreamController': chunk is empty");
      if (chunk.buffer.byteLength === 0) throw typeError("Failed to execute 'enqueue' on 'ReadableByteStreamController': chunk's buffer is detached or empty");
      if (c.closeRequested) throw typeError("Failed to execute 'enqueue' on 'ReadableByteStreamController': stream is closed or draining");
      if (c.stream.state !== 'readable') throw typeError("Failed to execute 'enqueue' on 'ReadableByteStreamController': stream is not in a readable state");
      rbscEnqueue(c, chunk);
    }
    error(e) {
      const c = brand(this, 'RBSC', 'ReadableByteStreamController', 'error');
      if (!realmGone()) rbscError(c, e);
    }
  }
  tag(ReadableByteStreamController, 'ReadableByteStreamController');

  class ReadableStreamBYOBRequest {
    constructor() { throw typeError('Illegal constructor'); }
    get view() { return brand(this, 'RSBYOBR', 'ReadableStreamBYOBRequest', 'view').view; }
    respond(bytesWritten) {
      const r = brand(this, 'RSBYOBR', 'ReadableStreamBYOBRequest', 'respond');
      if (realmGone()) return;
      const c = r.controller;
      if (!c) throw typeError('This BYOB request has been invalidated');
      if (r.view.buffer.detached) throw typeError('The BYOB request view is detached');
      bytesWritten = Number(bytesWritten);
      if (!(bytesWritten >= 0)) throw typeError('bytesWritten must be a non-negative number');
      const first = c.pendingPullIntos[0];
      if (c.stream.state === 'closed') {
        if (bytesWritten !== 0) throw typeError('bytesWritten must be 0 when calling respond() on a closed stream');
      } else {
        if (bytesWritten === 0) throw typeError('bytesWritten must be greater than 0 when calling respond() on a readable stream');
        if (first.bytesFilled + bytesWritten > first.byteLength) throw new RangeError('bytesWritten out of range');
      }
      rbscRespondInternal(c, bytesWritten);
    }
    respondWithNewView(view) {
      const r = brand(this, 'RSBYOBR', 'ReadableStreamBYOBRequest', 'respondWithNewView');
      if (realmGone()) return;
      const c = r.controller;
      if (!c) throw typeError('This BYOB request has been invalidated');
      if (!ArrayBuffer.isView(view)) throw typeError('parameter 1 is not of type ArrayBufferView');
      const first = c.pendingPullIntos[0];
      if (c.stream.state === 'closed') { if (view.byteLength !== 0) throw typeError('The view must have zero length on a closed stream'); }
      else if (view.byteLength === 0) throw typeError('The view must have non-zero length');
      if (first.byteOffset + first.bytesFilled !== view.byteOffset) throw new RangeError('The region specified by view does not match byobRequest');
      if (first.bufferByteLength !== view.buffer.byteLength) throw new RangeError('The buffer of view has different capacity than byobRequest');
      if (first.bytesFilled + view.byteLength > first.byteLength) throw new RangeError('The region specified by view is larger than byobRequest');
      const n = view.byteLength;
      first.buffer = transferBuffer(view.buffer);
      rbscRespondInternal(c, n);
    }
  }
  tag(ReadableStreamBYOBRequest, 'ReadableStreamBYOBRequest');

  // ------------------------------------------------------------ ReadableStream
  function createReadableStream(startAlgorithm, pullAlgorithm, cancelAlgorithm, hwm = 1, sizeAlgorithm = () => 1) {
    const s = make(ReadableStream, newReadableRecord());
    const c = make(ReadableStreamDefaultController, { kind: 'RSDC' });
    setUpRSDC(s, c, startAlgorithm, pullAlgorithm, cancelAlgorithm, hwm, sizeAlgorithm);
    return s;
  }
  function createReadableByteStream(startAlgorithm, pullAlgorithm, cancelAlgorithm) {
    const s = make(ReadableStream, newReadableRecord());
    const c = make(ReadableByteStreamController, { kind: 'RBSC' });
    setUpRBSC(s, c, startAlgorithm, pullAlgorithm, cancelAlgorithm, 0, undefined);
    return s;
  }

  const readSourceDict = (src) => {
    if (src === undefined || src === null) return {};
    if (!isObject(src)) throw typeError("Failed to construct 'ReadableStream': The provided value is not of type 'UnderlyingSource'.");
    const d = {};
    const fn = (k) => {
      const v = src[k];
      if (v !== undefined && typeof v !== 'function') throw typeError(`Failed to construct 'ReadableStream': Failed to read the '${k}' property from 'UnderlyingSource': The provided value is not a function.`);
      return v;
    };
    const aacs = src.autoAllocateChunkSize;
    if (aacs !== undefined) d.autoAllocateChunkSize = Number(aacs);
    d.cancel = fn('cancel');
    d.pull = fn('pull');
    d.start = fn('start');
    const type = src.type;
    if (type !== undefined) {
      d.type = String(type);
      if (d.type !== 'bytes') throw typeError(`Failed to construct 'ReadableStream': The provided value '${d.type}' is not a valid enum value of type ReadableStreamType.`);
    }
    return d;
  };

  class ReadableStream {
    constructor(underlyingSource = undefined, strategy = undefined) {
      const src = readSourceDict(underlyingSource);
      checkStrategy(strategy, 'ReadableStream');
      const s = newReadableRecord(this);
      slots.set(this, s);
      const startAlgorithm = src.start ? () => src.start.call(underlyingSource, c.pub) : () => undefined;
      const pullAlgorithm = src.pull ? () => promiseCall(src.pull, underlyingSource, c.pub) : () => resolvedWith(undefined);
      const cancelAlgorithm = src.cancel ? (reason) => promiseCall(src.cancel, underlyingSource, reason) : () => resolvedWith(undefined);
      let c;
      if (src.type === 'bytes') {
        if (strategy && strategy.size !== undefined) throw new RangeError("Failed to construct 'ReadableStream': The strategy for a byte stream cannot have a size function");
        const hwm = extractHighWaterMark(strategy, 0);
        let aacs = src.autoAllocateChunkSize;
        if (aacs !== undefined) {
          aacs = Math.trunc(aacs);
          if (!(aacs > 0)) throw typeError("Failed to construct 'ReadableStream': autoAllocateChunkSize must be greater than 0");
        }
        c = make(ReadableByteStreamController, { kind: 'RBSC' });
        setUpRBSC(s, c, startAlgorithm, pullAlgorithm, cancelAlgorithm, hwm, aacs);
      } else {
        const sizeAlgorithm = extractSizeAlgorithm(strategy);
        const hwm = extractHighWaterMark(strategy, 1);
        c = make(ReadableStreamDefaultController, { kind: 'RSDC' });
        setUpRSDC(s, c, startAlgorithm, pullAlgorithm, cancelAlgorithm, hwm, sizeAlgorithm);
      }
    }
    get locked() { return isLocked(brand(this, 'RS', 'ReadableStream', 'locked')); }
    cancel(reason) {
      const s = internal(this, 'RS');
      if (!s) return rejectedWith(typeError('Illegal invocation'));
      if (isLocked(s)) return rejectedWith(typeError("Failed to execute 'cancel' on 'ReadableStream': Cannot cancel a locked stream"));
      return readableStreamCancel(s, reason);
    }
    getReader(options = undefined) {
      const s = brand(this, 'RS', 'ReadableStream', 'getReader');
      let mode;
      if (options !== undefined && options !== null) {
        if (!isObject(options)) throw typeError("Failed to execute 'getReader' on 'ReadableStream': The provided value is not of type 'ReadableStreamGetReaderOptions'.");
        if (options.mode !== undefined) {
          mode = String(options.mode);
          if (mode !== 'byob') throw typeError(`Failed to execute 'getReader' on 'ReadableStream': The provided value '${mode}' is not a valid enum value of type ReadableStreamReaderMode.`);
        }
      }
      if (mode === undefined) {
        if (isLocked(s)) throw typeError("Failed to execute 'getReader' on 'ReadableStream': ReadableStreamDefaultReader constructor can only accept readable streams that are not yet locked to a reader");
        return acquireDefaultReader(s).pub;
      }
      if (isLocked(s)) throw typeError("Failed to execute 'getReader' on 'ReadableStream': ReadableStreamBYOBReader constructor can only accept readable streams that are not yet locked to a reader");
      return acquireBYOBReader(s).pub;
    }
    pipeThrough(transform, options = undefined) {
      const s = brand(this, 'RS', 'ReadableStream', 'pipeThrough');
      if (!isObject(transform)) throw typeError("Failed to execute 'pipeThrough' on 'ReadableStream': parameter 1 is not of type 'ReadableWritablePair'.");
      const readable = transform.readable;
      const rs = internal(readable, 'RS');
      if (!rs) throw typeError("Failed to execute 'pipeThrough' on 'ReadableStream': Failed to read the 'readable' property from 'ReadableWritablePair': parameter is not of type 'ReadableStream'.");
      const writable = transform.writable;
      const ws = internal(writable, 'WS');
      if (!ws) throw typeError("Failed to execute 'pipeThrough' on 'ReadableStream': Failed to read the 'writable' property from 'ReadableWritablePair': parameter is not of type 'WritableStream'.");
      const o = readPipeOptions(options);
      if (isLocked(s)) throw typeError("Failed to execute 'pipeThrough' on 'ReadableStream': Cannot pipe a locked stream");
      if (ws.writer !== undefined) throw typeError("Failed to execute 'pipeThrough' on 'ReadableStream': Cannot pipe to a locked stream");
      const p = readableStreamPipeTo(s, ws, o.preventClose, o.preventAbort, o.preventCancel, o.signal);
      setHandled(p);
      return readable;
    }
    pipeTo(destination, options = undefined) {
      const s = internal(this, 'RS');
      if (!s) return rejectedWith(typeError('Illegal invocation'));
      const ws = internal(destination, 'WS');
      if (!ws) return rejectedWith(typeError("Failed to execute 'pipeTo' on 'ReadableStream': parameter 1 is not of type 'WritableStream'."));
      let o;
      try { o = readPipeOptions(options); } catch (e) { return rejectedWith(e); }
      if (isLocked(s)) return rejectedWith(typeError("Failed to execute 'pipeTo' on 'ReadableStream': Cannot pipe a locked stream"));
      if (ws.writer !== undefined) return rejectedWith(typeError("Failed to execute 'pipeTo' on 'ReadableStream': Cannot pipe to a locked stream"));
      return readableStreamPipeTo(s, ws, o.preventClose, o.preventAbort, o.preventCancel, o.signal);
    }
    tee() {
      const s = brand(this, 'RS', 'ReadableStream', 'tee');
      return readableStreamTee(s).map((b) => b.pub);
    }
    values(options = undefined) {
      const s = brand(this, 'RS', 'ReadableStream', 'values');
      let preventCancel = false;
      if (options !== undefined && options !== null) {
        if (!isObject(options)) throw typeError("Failed to execute 'values' on 'ReadableStream': The provided value is not of type 'ReadableStreamIteratorOptions'.");
        preventCancel = !!options.preventCancel;
      }
      const reader = acquireDefaultReader(s);
      const it = Object.create(ReadableStreamAsyncIteratorPrototype);
      slots.set(it, { kind: 'RSAI', reader, preventCancel, finished: false, ongoing: undefined });
      return it;
    }
  }
  define(ReadableStream.prototype, Symbol.asyncIterator, ReadableStream.prototype.values);
  tag(ReadableStream, 'ReadableStream');

  const readPipeOptions = (options) => {
    const o = { preventAbort: false, preventCancel: false, preventClose: false, signal: undefined };
    if (options === undefined || options === null) return o;
    if (!isObject(options)) throw typeError('The provided value is not of type StreamPipeOptions.');
    o.preventAbort = !!options.preventAbort;
    o.preventCancel = !!options.preventCancel;
    o.preventClose = !!options.preventClose;
    const signal = options.signal;
    if (signal !== undefined) {
      if (!(typeof AbortSignal === 'function' && signal instanceof AbortSignal)) throw typeError("Failed to read the 'signal' property from 'StreamPipeOptions': Failed to convert value to 'AbortSignal'.");
      o.signal = signal;
    }
    return o;
  };

  // ------------------------------------------------------------ async iteration
  // goja has no async generators, hence no %AsyncIteratorPrototype%: an
  // equivalent shared prototype stands in for it.
  const AsyncIteratorPrototype = {};
  define(AsyncIteratorPrototype, Symbol.asyncIterator, function () { return this; });
  const ReadableStreamAsyncIteratorPrototype = Object.create(AsyncIteratorPrototype);
  const iterNextSteps = (it) => {
    if (it.finished) return resolvedWith(readResult(undefined, true));
    const r = it.reader;
    if (!r.stream) return rejectedWith(typeError('The reader was released'));
    const d = deferred();
    defaultReaderRead(r, {
      chunk: (c) => d.resolve(readResult(c, false)),
      close: () => { it.finished = true; defaultReaderRelease(r); d.resolve(readResult(undefined, true)); },
      error: (e) => { it.finished = true; defaultReaderRelease(r); d.reject(e); },
    });
    return d.promise;
  };
  const iterReturnSteps = (it, value) => {
    if (it.finished) return resolvedWith(readResult(value, true));
    it.finished = true;
    const r = it.reader;
    if (!r.stream) return resolvedWith(readResult(value, true));
    if (!it.preventCancel) {
      const result = readerGenericCancel(r, value);
      defaultReaderRelease(r);
      return transformP(result, () => readResult(value, true));
    }
    defaultReaderRelease(r);
    return resolvedWith(readResult(value, true));
  };
  define(ReadableStreamAsyncIteratorPrototype, 'next', function next() {
    const it = internal(this, 'RSAI');
    if (!it) return rejectedWith(typeError('Illegal invocation'));
    const steps = () => iterNextSteps(it);
    it.ongoing = it.ongoing ? transformP(it.ongoing, steps, steps) : steps();
    return it.ongoing;
  });
  define(ReadableStreamAsyncIteratorPrototype, 'return', function (value) {
    const it = internal(this, 'RSAI');
    if (!it) return rejectedWith(typeError('Illegal invocation'));
    const steps = () => iterReturnSteps(it, value);
    it.ongoing = it.ongoing ? transformP(it.ongoing, steps, steps) : steps();
    return it.ongoing;
  });
  Object.defineProperty(ReadableStreamAsyncIteratorPrototype, Symbol.toStringTag, { value: 'ReadableStream AsyncIterator', configurable: true });

  // ------------------------------------------------------------ tee
  const cloneChunk = G.structuredClone;
  function readableStreamTee(s, cloneForBranch2 = false) {
    if (isLocked(s)) throw typeError("Failed to execute 'tee' on 'ReadableStream': Cannot tee a stream that already has a reader");
    const bytes = s.controller.kind === 'RBSC';
    const reader = acquireDefaultReader(s);
    let reading = false, readAgain = false, canceled1 = false, canceled2 = false;
    let reason1, reason2, branch1, branch2;
    const cancelPromise = deferred();
    const enqueue = (b, chunk) => {
      if (bytes) {
        try { rbscEnqueue(b.controller, chunk); } catch (e) { rbscError(b.controller, e); }
      } else rsdcEnqueue(b.controller, chunk);
    };
    const close = (b) => {
      if (bytes) {
        rbscClose(b.controller);
        const c = b.controller;
        if (c.pendingPullIntos.length > 0) rbscRespondInternal(c, 0);
      } else rsdcClose(b.controller);
    };
    const pullAlgorithm = () => {
      if (reading) { readAgain = true; return resolvedWith(undefined); }
      reading = true;
      defaultReaderRead(reader, {
        chunk: (chunk) => microtask(() => {
          readAgain = false;
          let chunk1 = chunk, chunk2 = chunk;
          if (bytes && !canceled1 && !canceled2) chunk2 = new Uint8Array(chunk);
          if (cloneForBranch2 && !bytes && !canceled2) {
            try { chunk2 = cloneChunk(chunk); } catch (e) {
              rsdcError(branch1.controller, e);
              rsdcError(branch2.controller, e);
              cancelPromise.resolve(readableStreamCancel(s, e));
              return;
            }
          }
          if (!canceled1) enqueue(branch1, chunk1);
          if (!canceled2) enqueue(branch2, chunk2);
          reading = false;
          if (readAgain) pullAlgorithm();
        }),
        close: () => {
          reading = false;
          if (!canceled1) close(branch1);
          if (!canceled2) close(branch2);
          if (!canceled1 || !canceled2) cancelPromise.resolve(undefined);
        },
        error: () => { reading = false; },
      });
      return resolvedWith(undefined);
    };
    const cancel1 = (reason) => {
      canceled1 = true; reason1 = reason;
      if (canceled2) cancelPromise.resolve(readableStreamCancel(s, [reason1, reason2]));
      return cancelPromise.promise;
    };
    const cancel2 = (reason) => {
      canceled2 = true; reason2 = reason;
      if (canceled1) cancelPromise.resolve(readableStreamCancel(s, [reason1, reason2]));
      return cancelPromise.promise;
    };
    const start = () => undefined;
    if (bytes) {
      branch1 = createReadableByteStream(start, pullAlgorithm, cancel1);
      branch2 = createReadableByteStream(start, pullAlgorithm, cancel2);
    } else {
      branch1 = createReadableStream(start, pullAlgorithm, cancel1);
      branch2 = createReadableStream(start, pullAlgorithm, cancel2);
    }
    upon(reader.closed.promise, undefined, (r) => {
      if (bytes) { rbscError(branch1.controller, r); rbscError(branch2.controller, r); }
      else { rsdcError(branch1.controller, r); rsdcError(branch2.controller, r); }
      if (!canceled1 || !canceled2) cancelPromise.resolve(undefined);
    });
    return [branch1, branch2];
  }

  // ------------------------------------------------------------ pipeTo
  function readableStreamPipeTo(source, dest, preventClose, preventAbort, preventCancel, signal) {
    const reader = acquireDefaultReader(source);
    const writer = acquireWriter(dest);
    source.disturbed = true;
    let shuttingDown = false;
    let currentWrite = resolvedWith(undefined);
    const promise = deferred();
    let abortAlgorithm;

    const finalize = (isError, error) => {
      writerRelease(writer);
      defaultReaderRelease(reader);
      if (signal && abortAlgorithm) signal.removeEventListener('abort', abortAlgorithm);
      if (isError) promise.reject(error); else promise.resolve(undefined);
    };
    const waitForWrites = (then) => {
      const old = currentWrite;
      upon(old, () => (old === currentWrite ? then() : waitForWrites(then)), () => (old === currentWrite ? then() : waitForWrites(then)));
    };
    const shutdownWithAction = (action, originalIsError, originalError) => {
      if (shuttingDown) return;
      shuttingDown = true;
      const doTheRest = () => {
        let p;
        try { p = resolvedWith(action()); } catch (e) { p = rejectedWith(e); }
        upon(p, () => finalize(originalIsError, originalError), (newError) => finalize(true, newError));
      };
      if (dest.state === 'writable' && !closeQueuedOrInFlight(dest)) waitForWrites(doTheRest);
      else doTheRest();
    };
    const shutdown = (isError, error) => {
      if (shuttingDown) return;
      shuttingDown = true;
      if (dest.state === 'writable' && !closeQueuedOrInFlight(dest)) waitForWrites(() => finalize(isError, error));
      else finalize(isError, error);
    };

    if (signal) {
      abortAlgorithm = () => {
        const error = signal.reason;
        const actions = [];
        if (!preventAbort) actions.push(() => (dest.state === 'writable' ? writableStreamAbort(dest, error) : resolvedWith(undefined)));
        if (!preventCancel) actions.push(() => (source.state === 'readable' ? readableStreamCancel(source, error) : resolvedWith(undefined)));
        shutdownWithAction(() => Promise.all(actions.map((a) => a())), true, error);
      };
      if (signal.aborted) { abortAlgorithm(); return promise.promise; }
      signal.addEventListener('abort', abortAlgorithm);
    }

    // Error and close propagation.
    const sourceErrored = () => {
      const e = source.storedError;
      if (!preventAbort) shutdownWithAction(() => writableStreamAbort(dest, e), true, e);
      else shutdown(true, e);
    };
    const destErrored = () => {
      const e = dest.storedError;
      if (!preventCancel) shutdownWithAction(() => readableStreamCancel(source, e), true, e);
      else shutdown(true, e);
    };
    const sourceClosed = () => {
      if (!preventClose) shutdownWithAction(() => writerCloseWithErrorPropagation(writer));
      else shutdown();
    };
    const destClosed = () => {
      const e = typeError('the destination writable stream closed before all data could be piped to it');
      if (!preventCancel) shutdownWithAction(() => readableStreamCancel(source, e), true, e);
      else shutdown(true, e);
    };
    const checkStates = () => {
      if (shuttingDown) return true;
      if (source.state === 'errored') { sourceErrored(); return true; }
      if (dest.state === 'errored' || dest.state === 'erroring') { destErrored(); return true; }
      if (source.state === 'closed') { sourceClosed(); return true; }
      if (closeQueuedOrInFlight(dest) || dest.state === 'closed') { destClosed(); return true; }
      return false;
    };
    upon(reader.closed.promise, () => { if (!shuttingDown) sourceClosed(); }, () => { if (!shuttingDown) sourceErrored(); });
    upon(writer.closed.promise, undefined, () => { if (!shuttingDown) destErrored(); });

    const step = () => {
      if (checkStates()) return;
      if (writer.ready.state !== 'fulfilled') {
        upon(writer.ready.promise, step, () => { if (!shuttingDown) checkStates(); });
        return;
      }
      defaultReaderRead(reader, {
        chunk: (chunk) => {
          currentWrite = writerWrite(writer, chunk);
          setHandled(currentWrite);
          microtask(step);
        },
        close: noop,
        error: noop,
      });
    };
    step();
    return promise.promise;
  }

  // ============================================================ WritableStream
  const closeSentinel = {};
  const newWritableRecord = (pub) => ({
    kind: 'WS', pub, state: 'writable', storedError: undefined, writer: undefined, controller: undefined,
    inFlightWriteRequest: undefined, closeRequest: undefined, inFlightCloseRequest: undefined,
    pendingAbortRequest: undefined, writeRequests: [], backpressure: false,
  });
  const closeQueuedOrInFlight = (s) => s.closeRequest !== undefined || s.inFlightCloseRequest !== undefined;
  const hasOperationMarkedInFlight = (s) => s.inFlightWriteRequest !== undefined || s.inFlightCloseRequest !== undefined;

  function writableStreamAbort(s, reason) {
    if (realmGone()) return goneRejection('abort');
    if (s.state === 'closed' || s.state === 'errored') return resolvedWith(undefined);
    s.controller.abortController.abort(reason);
    const state = s.state;
    if (state === 'closed' || state === 'errored') return resolvedWith(undefined);
    if (s.pendingAbortRequest !== undefined) return s.pendingAbortRequest.promise.promise;
    let wasAlreadyErroring = false;
    if (state === 'erroring') { wasAlreadyErroring = true; reason = undefined; }
    const d = deferred();
    s.pendingAbortRequest = { promise: d, reason, wasAlreadyErroring };
    if (!wasAlreadyErroring) writableStreamStartErroring(s, reason);
    return d.promise;
  }
  function writableStreamClose(s) {
    if (realmGone()) return goneRejection('close');
    const state = s.state;
    if (state === 'closed' || state === 'errored') return rejectedWith(typeError(state === 'closed' ? 'Cannot close a CLOSED writable stream' : 'Cannot close an ERRORED writable stream'));
    const d = deferred();
    s.closeRequest = d;
    const w = s.writer;
    if (w && s.backpressure && state === 'writable') w.ready.resolve(undefined);
    wsdcClose(s.controller);
    return d.promise;
  }
  function writableStreamAddWriteRequest(s) {
    const d = deferred();
    s.writeRequests.push(d);
    return d.promise;
  }
  function writableStreamDealWithRejection(s, error) {
    if (s.state === 'writable') { writableStreamStartErroring(s, error); return; }
    writableStreamFinishErroring(s);
  }
  function writableStreamStartErroring(s, reason) {
    const c = s.controller;
    s.state = 'erroring';
    s.storedError = reason;
    const w = s.writer;
    if (w) writerEnsureReadyPromiseRejected(w, reason);
    if (!hasOperationMarkedInFlight(s) && c.started) writableStreamFinishErroring(s);
  }
  function writableStreamFinishErroring(s) {
    s.state = 'errored';
    resetQueue(s.controller);
    const storedError = s.storedError;
    for (const req of s.writeRequests) req.reject(storedError);
    s.writeRequests = [];
    if (s.pendingAbortRequest === undefined) { rejectCloseAndClosedPromiseIfNeeded(s); return; }
    const abortRequest = s.pendingAbortRequest;
    s.pendingAbortRequest = undefined;
    if (abortRequest.wasAlreadyErroring) {
      abortRequest.promise.reject(storedError);
      rejectCloseAndClosedPromiseIfNeeded(s);
      return;
    }
    const p = s.controller.abortSteps(abortRequest.reason);
    upon(p, () => { abortRequest.promise.resolve(undefined); rejectCloseAndClosedPromiseIfNeeded(s); },
      (r) => { abortRequest.promise.reject(r); rejectCloseAndClosedPromiseIfNeeded(s); });
  }
  function finishInFlightWrite(s) { s.inFlightWriteRequest.resolve(undefined); s.inFlightWriteRequest = undefined; }
  function finishInFlightWriteWithError(s, error) {
    s.inFlightWriteRequest.reject(error);
    s.inFlightWriteRequest = undefined;
    writableStreamDealWithRejection(s, error);
  }
  function finishInFlightClose(s) {
    s.inFlightCloseRequest.resolve(undefined);
    s.inFlightCloseRequest = undefined;
    if (s.state === 'erroring') {
      s.storedError = undefined;
      if (s.pendingAbortRequest !== undefined) { s.pendingAbortRequest.promise.resolve(undefined); s.pendingAbortRequest = undefined; }
    }
    s.state = 'closed';
    const w = s.writer;
    if (w) w.closed.resolve(undefined);
  }
  function finishInFlightCloseWithError(s, error) {
    s.inFlightCloseRequest.reject(error);
    s.inFlightCloseRequest = undefined;
    if (s.pendingAbortRequest !== undefined) { s.pendingAbortRequest.promise.reject(error); s.pendingAbortRequest = undefined; }
    writableStreamDealWithRejection(s, error);
  }
  function rejectCloseAndClosedPromiseIfNeeded(s) {
    if (s.closeRequest !== undefined) { s.closeRequest.reject(s.storedError); s.closeRequest = undefined; }
    const w = s.writer;
    if (w) { w.closed.reject(s.storedError); setHandled(w.closed.promise); }
  }
  function writableStreamUpdateBackpressure(s, backpressure) {
    const w = s.writer;
    if (w && backpressure !== s.backpressure) {
      if (backpressure) w.ready = deferred();
      else w.ready.resolve(undefined);
    }
    s.backpressure = backpressure;
  }

  // ------------------------------------------------------------ writer
  function setUpWriter(w, s, context = "Failed to construct 'WritableStreamDefaultWriter': ") {
    if (s.writer !== undefined) throw typeError(context + 'Cannot create writer when WritableStream is locked');
    w.stream = s;
    s.writer = w;
    const state = s.state;
    if (state === 'writable') {
      w.ready = !closeQueuedOrInFlight(s) && s.backpressure ? deferred() : resolvedDeferred(undefined);
      w.closed = deferred();
    } else if (state === 'erroring') {
      w.ready = rejectedDeferred(s.storedError);
      w.closed = deferred();
    } else if (state === 'closed') {
      w.ready = resolvedDeferred(undefined);
      w.closed = resolvedDeferred(undefined);
    } else {
      w.ready = rejectedDeferred(s.storedError);
      w.closed = rejectedDeferred(s.storedError);
    }
  }
  function acquireWriter(s) {
    const w = make(WritableStreamDefaultWriter, { kind: 'WSDW' });
    setUpWriter(w, s, "Failed to execute 'getWriter' on 'WritableStream': ");
    return w;
  }
  function writerEnsureClosedPromiseRejected(w, error) {
    if (w.closed.state === 'pending') w.closed.reject(error);
    else w.closed = rejectedDeferred(error);
    setHandled(w.closed.promise);
  }
  function writerEnsureReadyPromiseRejected(w, error) {
    if (w.ready.state === 'pending') w.ready.reject(error);
    else w.ready = rejectedDeferred(error);
    setHandled(w.ready.promise);
  }
  function writerGetDesiredSize(w) {
    const s = w.stream;
    if (s.state === 'errored' || s.state === 'erroring') return null;
    if (s.state === 'closed') return 0;
    return s.controller.strategyHWM - s.controller.queueTotalSize;
  }
  function writerRelease(w) {
    const s = w.stream;
    const err = typeError('This writable stream writer has been released and cannot be used to monitor the stream\'s state');
    writerEnsureReadyPromiseRejected(w, err);
    writerEnsureClosedPromiseRejected(w, err);
    s.writer = undefined;
    w.stream = undefined;
  }
  function writerWrite(w, chunk) {
    if (realmGone()) return goneRejection('write');
    const s = w.stream;
    const c = s.controller;
    const chunkSize = wsdcGetChunkSize(c, chunk);
    if (s !== w.stream) return rejectedWith(typeError('This writable stream writer has been released'));
    const state = s.state;
    if (state === 'errored') return rejectedWith(s.storedError);
    if (state === 'closed') return rejectedWith(typeError('Cannot write to a CLOSED writable stream'));
    if (closeQueuedOrInFlight(s)) return rejectedWith(typeError('Cannot write to a closing writable stream'));
    if (state === 'erroring') return rejectedWith(s.storedError);
    const p = writableStreamAddWriteRequest(s);
    wsdcWrite(c, chunk, chunkSize);
    return p;
  }
  function writerCloseWithErrorPropagation(w) {
    const s = w.stream;
    const state = s.state;
    if (closeQueuedOrInFlight(s) || state === 'closed') return resolvedWith(undefined);
    if (state === 'errored') return rejectedWith(s.storedError);
    return writableStreamClose(s);
  }

  class WritableStreamDefaultWriter {
    constructor(stream) {
      const s = internal(stream, 'WS');
      if (!s) throw typeError("Failed to construct 'WritableStreamDefaultWriter': parameter 1 is not of type 'WritableStream'.");
      const w = { kind: 'WSDW', pub: this };
      slots.set(this, w);
      setUpWriter(w, s);
    }
    get closed() {
      const w = internal(this, 'WSDW');
      if (!w) return rejectedWith(typeError('Illegal invocation'));
      return w.closed.promise;
    }
    get desiredSize() {
      const w = brand(this, 'WSDW', 'WritableStreamDefaultWriter', 'desiredSize');
      if (!w.stream) throw typeError('This writable stream writer has been released and cannot be used to monitor the stream\'s state');
      return writerGetDesiredSize(w);
    }
    get ready() {
      const w = internal(this, 'WSDW');
      if (!w) return rejectedWith(typeError('Illegal invocation'));
      return w.ready.promise;
    }
    abort(reason) {
      const w = internal(this, 'WSDW');
      if (!w) return rejectedWith(typeError('Illegal invocation'));
      if (!w.stream) return rejectedWith(typeError('This writable stream writer has been released and cannot be used to abort its previous owner stream'));
      return writableStreamAbort(w.stream, reason);
    }
    close() {
      const w = internal(this, 'WSDW');
      if (!w) return rejectedWith(typeError('Illegal invocation'));
      const s = w.stream;
      if (!s) return rejectedWith(typeError("Failed to execute 'close' on 'WritableStreamDefaultWriter': This writable stream writer has been released and cannot be closed"));
      if (closeQueuedOrInFlight(s)) return rejectedWith(typeError("Failed to execute 'close' on 'WritableStreamDefaultWriter': Cannot close a writable stream that has already been requested to be closed"));
      return writableStreamClose(s);
    }
    releaseLock() {
      const w = brand(this, 'WSDW', 'WritableStreamDefaultWriter', 'releaseLock');
      if (!w.stream) return;
      writerRelease(w);
    }
    write(chunk = undefined) {
      const w = internal(this, 'WSDW');
      if (!w) return rejectedWith(typeError('Illegal invocation'));
      if (!w.stream) return rejectedWith(typeError("Failed to execute 'write' on 'WritableStreamDefaultWriter': This writable stream writer has been released and cannot be written to"));
      return writerWrite(w, chunk);
    }
  }
  tag(WritableStreamDefaultWriter, 'WritableStreamDefaultWriter');

  // ------------------------------------------------------------ writable controller
  function wsdcClose(c) { enqueueValueWithSize(c, closeSentinel, 0); wsdcAdvanceQueueIfNeeded(c); }
  function wsdcGetChunkSize(c, chunk) {
    if (c.sizeAlgorithm === undefined) return 1;
    try { return c.sizeAlgorithm(chunk); } catch (e) { wsdcErrorIfNeeded(c, e); return 1; }
  }
  function wsdcGetDesiredSize(c) { return c.strategyHWM - c.queueTotalSize; }
  function wsdcWrite(c, chunk, chunkSize) {
    try { enqueueValueWithSize(c, chunk, chunkSize); } catch (e) { wsdcErrorIfNeeded(c, e); return; }
    const s = c.stream;
    if (!closeQueuedOrInFlight(s) && s.state === 'writable') writableStreamUpdateBackpressure(s, wsdcGetDesiredSize(c) <= 0);
    wsdcAdvanceQueueIfNeeded(c);
  }
  function wsdcAdvanceQueueIfNeeded(c) {
    const s = c.stream;
    if (!c.started) return;
    if (s.inFlightWriteRequest !== undefined) return;
    if (s.state === 'erroring') { writableStreamFinishErroring(s); return; }
    if (c.queue.length === 0) return;
    const value = c.queue.peek().value;
    if (value === closeSentinel) wsdcProcessClose(c);
    else wsdcProcessWrite(c, value);
  }
  function wsdcErrorIfNeeded(c, error) { if (c.stream.state === 'writable') wsdcError(c, error); }
  function wsdcProcessClose(c) {
    const s = c.stream;
    s.inFlightCloseRequest = s.closeRequest;
    s.closeRequest = undefined;
    dequeueValue(c);
    const p = c.closeAlgorithm();
    wsdcClearAlgorithms(c);
    upon(p, () => finishInFlightClose(s), (r) => finishInFlightCloseWithError(s, r));
  }
  function wsdcProcessWrite(c, chunk) {
    const s = c.stream;
    s.inFlightWriteRequest = s.writeRequests.shift();
    const p = c.writeAlgorithm(chunk);
    upon(p, () => {
      finishInFlightWrite(s);
      const state = s.state;
      dequeueValue(c);
      if (!closeQueuedOrInFlight(s) && state === 'writable') writableStreamUpdateBackpressure(s, wsdcGetDesiredSize(c) <= 0);
      wsdcAdvanceQueueIfNeeded(c);
    }, (reason) => {
      if (s.state === 'writable') wsdcClearAlgorithms(c);
      finishInFlightWriteWithError(s, reason);
    });
  }
  function wsdcError(c, error) {
    wsdcClearAlgorithms(c);
    writableStreamStartErroring(c.stream, error);
  }
  function wsdcClearAlgorithms(c) { c.writeAlgorithm = undefined; c.closeAlgorithm = undefined; c.abortAlgorithm = undefined; c.sizeAlgorithm = undefined; }
  function setUpWSDC(s, c, startAlgorithm, writeAlgorithm, closeAlgorithm, abortAlgorithm, hwm, sizeAlgorithm) {
    c.stream = s;
    s.controller = c;
    resetQueue(c);
    c.abortController = new AbortController();
    c.started = false;
    c.sizeAlgorithm = sizeAlgorithm;
    c.strategyHWM = hwm;
    c.writeAlgorithm = writeAlgorithm;
    c.closeAlgorithm = closeAlgorithm;
    c.abortAlgorithm = abortAlgorithm;
    c.abortSteps = (reason) => {
      const result = c.abortAlgorithm(reason);
      wsdcClearAlgorithms(c);
      return result;
    };
    writableStreamUpdateBackpressure(s, wsdcGetDesiredSize(c) <= 0);
    const startResult = startAlgorithm();
    upon(resolvedWith(startResult), () => {
      c.started = true;
      wsdcAdvanceQueueIfNeeded(c);
    }, (r) => {
      c.started = true;
      writableStreamDealWithRejection(s, r);
    });
  }

  class WritableStreamDefaultController {
    constructor() { throw typeError('Illegal constructor'); }
    get signal() { return brand(this, 'WSDC', 'WritableStreamDefaultController', 'signal').abortController.signal; }
    error(e = undefined) {
      const c = brand(this, 'WSDC', 'WritableStreamDefaultController', 'error');
      if (c.stream.state !== 'writable' || realmGone()) return;
      wsdcError(c, e);
    }
  }
  tag(WritableStreamDefaultController, 'WritableStreamDefaultController');

  function createWritableStream(startAlgorithm, writeAlgorithm, closeAlgorithm, abortAlgorithm, hwm = 1, sizeAlgorithm = () => 1) {
    const s = make(WritableStream, newWritableRecord());
    const c = make(WritableStreamDefaultController, { kind: 'WSDC' });
    setUpWSDC(s, c, startAlgorithm, writeAlgorithm, closeAlgorithm, abortAlgorithm, hwm, sizeAlgorithm);
    return s;
  }

  class WritableStream {
    constructor(underlyingSink = undefined, strategy = undefined) {
      let sink = {};
      if (underlyingSink !== undefined && underlyingSink !== null) {
        if (!isObject(underlyingSink)) throw typeError("Failed to construct 'WritableStream': The provided value is not of type 'UnderlyingSink'.");
        const fn = (k) => {
          const v = underlyingSink[k];
          if (v !== undefined && typeof v !== 'function') throw typeError(`Failed to construct 'WritableStream': Failed to read the '${k}' property from 'UnderlyingSink': The provided value is not a function.`);
          return v;
        };
        sink = { abort: fn('abort'), close: fn('close'), start: fn('start'), type: underlyingSink.type, write: fn('write') };
      }
      checkStrategy(strategy, 'WritableStream');
      if (sink.type !== undefined) throw new RangeError("Failed to construct 'WritableStream': Invalid type is specified");
      const sizeAlgorithm = extractSizeAlgorithm(strategy);
      const hwm = extractHighWaterMark(strategy, 1);
      const s = newWritableRecord(this);
      slots.set(this, s);
      const c = make(WritableStreamDefaultController, { kind: 'WSDC' });
      const startAlgorithm = sink.start ? () => sink.start.call(underlyingSink, c.pub) : () => undefined;
      const writeAlgorithm = sink.write ? (chunk) => promiseCall(sink.write, underlyingSink, chunk, c.pub) : () => resolvedWith(undefined);
      const closeAlgorithm = sink.close ? () => promiseCall(sink.close, underlyingSink) : () => resolvedWith(undefined);
      const abortAlgorithm = sink.abort ? (reason) => promiseCall(sink.abort, underlyingSink, reason) : () => resolvedWith(undefined);
      setUpWSDC(s, c, startAlgorithm, writeAlgorithm, closeAlgorithm, abortAlgorithm, hwm, sizeAlgorithm);
    }
    get locked() { return brand(this, 'WS', 'WritableStream', 'locked').writer !== undefined; }
    abort(reason) {
      const s = internal(this, 'WS');
      if (!s) return rejectedWith(typeError('Illegal invocation'));
      if (s.writer !== undefined) return rejectedWith(typeError("Failed to execute 'abort' on 'WritableStream': Cannot abort a locked stream"));
      return writableStreamAbort(s, reason);
    }
    close() {
      const s = internal(this, 'WS');
      if (!s) return rejectedWith(typeError('Illegal invocation'));
      if (s.writer !== undefined) return rejectedWith(typeError("Failed to execute 'close' on 'WritableStream': Cannot close a locked stream"));
      if (closeQueuedOrInFlight(s)) return rejectedWith(typeError("Failed to execute 'close' on 'WritableStream': Cannot close a stream that has already been requested to be closed"));
      return writableStreamClose(s);
    }
    getWriter() { return acquireWriter(brand(this, 'WS', 'WritableStream', 'getWriter')).pub; }
  }
  tag(WritableStream, 'WritableStream');

  // ============================================================ TransformStream
  function initializeTransformStream(t, startPromise, wHWM, wSize, rHWM, rSize) {
    const startAlgorithm = () => startPromise.promise;
    t.writable = createWritableStream(startAlgorithm,
      (chunk) => tsSinkWrite(t, chunk),
      () => tsSinkClose(t),
      (reason) => tsSinkAbort(t, reason), wHWM, wSize);
    t.readable = createReadableStream(startAlgorithm,
      () => tsSourcePull(t),
      (reason) => tsSourceCancel(t, reason), rHWM, rSize);
    t.backpressure = undefined;
    t.backpressureChangePromise = undefined;
    tsSetBackpressure(t, true);
    t.controller = undefined;
  }
  function tsError(t, e) {
    rsdcError(t.readable.controller, e);
    tsErrorWritableAndUnblockWrite(t, e);
  }
  function tsErrorWritableAndUnblockWrite(t, e) {
    tsdcClearAlgorithms(t.controller);
    wsdcErrorIfNeeded(t.writable.controller, e);
    tsUnblockWrite(t);
  }
  function tsUnblockWrite(t) { if (t.backpressure) tsSetBackpressure(t, false); }
  function tsSetBackpressure(t, backpressure) {
    if (t.backpressureChangePromise !== undefined) t.backpressureChangePromise.resolve(undefined);
    t.backpressureChangePromise = deferred();
    t.backpressure = backpressure;
  }
  function tsdcClearAlgorithms(c) { c.transformAlgorithm = undefined; c.flushAlgorithm = undefined; c.cancelAlgorithm = undefined; }
  function tsdcEnqueue(c, chunk) {
    const t = c.stream;
    const rc = t.readable.controller;
    if (!rsdcCanCloseOrEnqueue(rc)) throw typeError('Readable side is not in a state that permits enqueue');
    try { rsdcEnqueue(rc, chunk); } catch (e) {
      tsErrorWritableAndUnblockWrite(t, e);
      throw t.readable.storedError;
    }
    const backpressure = rsdcHasBackpressure(rc);
    if (backpressure !== t.backpressure) tsSetBackpressure(t, true);
  }
  function tsdcError(c, e) { tsError(c.stream, e); }
  function tsdcPerformTransform(c, chunk) {
    const p = c.transformAlgorithm(chunk);
    return transformP(p, undefined, (r) => { tsError(c.stream, r); throw r; });
  }
  function tsdcTerminate(c) {
    const t = c.stream;
    rsdcClose(t.readable.controller);
    tsErrorWritableAndUnblockWrite(t, typeError('TransformStream terminated'));
  }
  function tsSinkWrite(t, chunk) {
    const c = t.controller;
    if (t.backpressure) {
      return transformP(t.backpressureChangePromise.promise, () => {
        const w = t.writable;
        if (w.state === 'erroring') throw w.storedError;
        return tsdcPerformTransform(c, chunk);
      });
    }
    return tsdcPerformTransform(c, chunk);
  }
  function tsSinkAbort(t, reason) {
    const c = t.controller;
    if (c.finishPromise !== undefined) return c.finishPromise.promise;
    const readable = t.readable;
    c.finishPromise = deferred();
    const cancelPromise = c.cancelAlgorithm(reason);
    tsdcClearAlgorithms(c);
    upon(cancelPromise, () => {
      if (readable.state === 'errored') c.finishPromise.reject(readable.storedError);
      else { rsdcError(readable.controller, reason); c.finishPromise.resolve(undefined); }
    }, (r) => { rsdcError(readable.controller, r); c.finishPromise.reject(r); });
    return c.finishPromise.promise;
  }
  function tsSinkClose(t) {
    const c = t.controller;
    if (c.finishPromise !== undefined) return c.finishPromise.promise;
    const readable = t.readable;
    c.finishPromise = deferred();
    const flushPromise = c.flushAlgorithm();
    tsdcClearAlgorithms(c);
    upon(flushPromise, () => {
      if (readable.state === 'errored') c.finishPromise.reject(readable.storedError);
      else { rsdcClose(readable.controller); c.finishPromise.resolve(undefined); }
    }, (r) => { rsdcError(readable.controller, r); c.finishPromise.reject(r); });
    return c.finishPromise.promise;
  }
  function tsSourcePull(t) {
    tsSetBackpressure(t, false);
    return t.backpressureChangePromise.promise;
  }
  function tsSourceCancel(t, reason) {
    const c = t.controller;
    if (c.finishPromise !== undefined) return c.finishPromise.promise;
    const writable = t.writable;
    c.finishPromise = deferred();
    const cancelPromise = c.cancelAlgorithm(reason);
    tsdcClearAlgorithms(c);
    upon(cancelPromise, () => {
      if (writable.state === 'errored') c.finishPromise.reject(writable.storedError);
      else {
        wsdcErrorIfNeeded(writable.controller, reason);
        tsUnblockWrite(t);
        c.finishPromise.resolve(undefined);
      }
    }, (r) => {
      wsdcErrorIfNeeded(writable.controller, r);
      tsUnblockWrite(t);
      c.finishPromise.reject(r);
    });
    return c.finishPromise.promise;
  }
  function setUpTSDC(t, c, transformAlgorithm, flushAlgorithm, cancelAlgorithm) {
    c.stream = t;
    t.controller = c;
    c.transformAlgorithm = transformAlgorithm;
    c.flushAlgorithm = flushAlgorithm;
    c.cancelAlgorithm = cancelAlgorithm;
    c.finishPromise = undefined;
  }

  class TransformStreamDefaultController {
    constructor() { throw typeError('Illegal constructor'); }
    get desiredSize() {
      const c = brand(this, 'TSDC', 'TransformStreamDefaultController', 'desiredSize');
      return rsdcGetDesiredSize(c.stream.readable.controller);
    }
    enqueue(chunk = undefined) {
      const c = brand(this, 'TSDC', 'TransformStreamDefaultController', 'enqueue');
      if (!realmGone()) tsdcEnqueue(c, chunk);
    }
    error(reason = undefined) {
      const c = brand(this, 'TSDC', 'TransformStreamDefaultController', 'error');
      if (!realmGone()) tsdcError(c, reason);
    }
    terminate() {
      const c = brand(this, 'TSDC', 'TransformStreamDefaultController', 'terminate');
      if (!realmGone()) tsdcTerminate(c);
    }
  }
  tag(TransformStreamDefaultController, 'TransformStreamDefaultController');

  class TransformStream {
    constructor(transformer = undefined, writableStrategy = undefined, readableStrategy = undefined) {
      let tr = {};
      if (transformer !== undefined && transformer !== null) {
        if (!isObject(transformer)) throw typeError("Failed to construct 'TransformStream': The provided value is not of type 'Transformer'.");
        const fn = (k) => {
          const v = transformer[k];
          if (v !== undefined && typeof v !== 'function') throw typeError(`Failed to construct 'TransformStream': Failed to read the '${k}' property from 'Transformer': The provided value is not a function.`);
          return v;
        };
        tr = { cancel: fn('cancel'), flush: fn('flush'), readableType: transformer.readableType, start: fn('start'), transform: fn('transform'), writableType: transformer.writableType };
      }
      checkStrategy(writableStrategy, 'TransformStream');
      checkStrategy(readableStrategy, 'TransformStream');
      if (tr.readableType !== undefined) throw new RangeError("Failed to construct 'TransformStream': Invalid readableType specified");
      if (tr.writableType !== undefined) throw new RangeError("Failed to construct 'TransformStream': Invalid writableType specified");
      const rHWM = extractHighWaterMark(readableStrategy, 0);
      const rSize = extractSizeAlgorithm(readableStrategy);
      const wHWM = extractHighWaterMark(writableStrategy, 1);
      const wSize = extractSizeAlgorithm(writableStrategy);
      const startPromise = deferred();
      const t = { kind: 'TS', pub: this };
      slots.set(this, t);
      initializeTransformStream(t, startPromise, wHWM, wSize, rHWM, rSize);
      const c = make(TransformStreamDefaultController, { kind: 'TSDC' });
      const transformAlgorithm = tr.transform
        ? (chunk) => promiseCall(tr.transform, transformer, chunk, c.pub)
        : (chunk) => { try { tsdcEnqueue(c, chunk); return resolvedWith(undefined); } catch (e) { return rejectedWith(e); } };
      const flushAlgorithm = tr.flush ? () => promiseCall(tr.flush, transformer, c.pub) : () => resolvedWith(undefined);
      const cancelAlgorithm = tr.cancel ? (reason) => promiseCall(tr.cancel, transformer, reason) : () => resolvedWith(undefined);
      setUpTSDC(t, c, transformAlgorithm, flushAlgorithm, cancelAlgorithm);
      if (tr.start) startPromise.resolve(tr.start.call(transformer, c.pub));
      else startPromise.resolve(undefined);
    }
    get readable() { return brand(this, 'TS', 'TransformStream', 'readable').readable.pub; }
    get writable() { return brand(this, 'TS', 'TransformStream', 'writable').writable.pub; }
  }
  tag(TransformStream, 'TransformStream');

  // A platform transform stream: transform/flush are internal functions that
  // get the internal controller record.
  function createPlatformTransform(transform, flush) {
    const pub = Object.create(TransformStream.prototype);
    const t = { kind: 'TS', pub };
    slots.set(pub, t);
    const startPromise = resolvedDeferred(undefined);
    initializeTransformStream(t, startPromise, 1, () => 1, 0, () => 1);
    const c = make(TransformStreamDefaultController, { kind: 'TSDC' });
    const wrap = (fn) => (...args) => { try { return resolvedWith(fn(c, ...args)); } catch (e) { return rejectedWith(e); } };
    setUpTSDC(t, c, wrap(transform), wrap(flush), () => resolvedWith(undefined));
    return t;
  }

  // ------------------------------------------------------------ BufferSource helpers
  const isBufferSource = (x) => x instanceof ArrayBuffer || ArrayBuffer.isView(x) ||
    (typeof SharedArrayBuffer === 'function' && x instanceof SharedArrayBuffer);
  const bufferSourceBytes = (x) => {
    if (ArrayBuffer.isView(x)) {
      if (x.buffer.detached) return new Uint8Array(0);
      return new Uint8Array(x.buffer, x.byteOffset, x.byteLength);
    }
    if (x.detached) return new Uint8Array(0);
    return new Uint8Array(x);
  };

  // ------------------------------------------------------------ TextEncoderStream / TextDecoderStream
  class TextEncoderStream {
    #t;
    constructor() {
      let pendingHigh = null;
      this.#t = createPlatformTransform((c, chunk) => {
        let s = String(chunk);
        if (pendingHigh !== null) { s = pendingHigh + s; pendingHigh = null; }
        if (s.length === 0) return;
        const last = s.charCodeAt(s.length - 1);
        if (last >= 0xD800 && last <= 0xDBFF) { pendingHigh = s[s.length - 1]; s = s.slice(0, -1); }
        if (s.length === 0) return;
        tsdcEnqueue(c, new TextEncoder().encode(s));
      }, (c) => {
        if (pendingHigh !== null) tsdcEnqueue(c, new Uint8Array([0xEF, 0xBF, 0xBD]));
      });
    }
    get encoding() { return 'utf-8'; }
    get readable() { return this.#t.readable.pub; }
    get writable() { return this.#t.writable.pub; }
  }
  tag(TextEncoderStream, 'TextEncoderStream');

  class TextDecoderStream {
    #t; #decoder;
    constructor(label = 'utf-8', options = undefined) {
      const opts = {};
      if (options !== undefined && options !== null) {
        if (!isObject(options)) throw typeError("Failed to construct 'TextDecoderStream': The provided value is not of type 'TextDecoderOptions'.");
        opts.fatal = !!options.fatal;
        opts.ignoreBOM = !!options.ignoreBOM;
      }
      const name = N.encodingName(String(label));
      if (!name) throw new RangeError(`Failed to construct 'TextDecoderStream': The encoding label provided ('${label}') is invalid.`);
      const decoder = new TextDecoder(name, opts);
      this.#decoder = decoder;
      this.#t = createPlatformTransform((c, chunk) => {
        if (!isBufferSource(chunk)) throw typeError("Failed to execute 'transform' on 'TextDecoderStream': The provided value is not of type '(ArrayBuffer or ArrayBufferView)'.");
        const out = decoder.decode(chunk, { stream: true });
        if (out !== '') tsdcEnqueue(c, out);
      }, (c) => {
        const out = decoder.decode();
        if (out !== '') tsdcEnqueue(c, out);
      });
    }
    get encoding() { return this.#decoder.encoding; }
    get fatal() { return this.#decoder.fatal; }
    get ignoreBOM() { return this.#decoder.ignoreBOM; }
    get readable() { return this.#t.readable.pub; }
    get writable() { return this.#t.writable.pub; }
  }
  tag(TextDecoderStream, 'TextDecoderStream');

  // ------------------------------------------------------------ CompressionStream / DecompressionStream
  const compressionFormat = (format, what) => {
    const f = String(format);
    if (f !== 'gzip' && f !== 'deflate' && f !== 'deflate-raw') {
      throw typeError(`Failed to construct '${what}': The provided value '${f}' is not a valid enum value of type CompressionFormat.`);
    }
    return f;
  };
  const enqueueChunks = (c, chunks) => {
    for (const b of chunks) if (b.byteLength > 0) tsdcEnqueue(c, new Uint8Array(b));
  };
  class CompressionStream {
    #t;
    constructor(format) {
      if (arguments.length < 1) throw typeError("Failed to construct 'CompressionStream': 1 argument required, but only 0 present.");
      const f = compressionFormat(format, 'CompressionStream');
      const z = N.compressor(f);
      this.#t = createPlatformTransform((c, chunk) => {
        if (!isBufferSource(chunk)) throw typeError("Failed to execute 'transform' on 'CompressionStream': The provided value is not of type '(ArrayBuffer or ArrayBufferView)'.");
        enqueueChunks(c, z.write(bufferSourceBytes(chunk)));
      }, (c) => {
        enqueueChunks(c, z.finish());
      });
    }
    get readable() { return this.#t.readable.pub; }
    get writable() { return this.#t.writable.pub; }
  }
  tag(CompressionStream, 'CompressionStream');
  class DecompressionStream {
    #t;
    constructor(format) {
      if (arguments.length < 1) throw typeError("Failed to construct 'DecompressionStream': 1 argument required, but only 0 present.");
      const f = compressionFormat(format, 'DecompressionStream');
      const z = N.decompressor(f);
      const handle = (c, r) => {
        enqueueChunks(c, r.chunks);
        if (r.error !== null) throw typeError(r.error);
      };
      this.#t = createPlatformTransform((c, chunk) => {
        if (!isBufferSource(chunk)) throw typeError("Failed to execute 'transform' on 'DecompressionStream': The provided value is not of type '(ArrayBuffer or ArrayBufferView)'.");
        handle(c, z.write(bufferSourceBytes(chunk)));
      }, (c) => {
        handle(c, z.finish());
      });
    }
    get readable() { return this.#t.readable.pub; }
    get writable() { return this.#t.writable.pub; }
  }
  tag(DecompressionStream, 'DecompressionStream');

  for (const [name, cls] of Object.entries({
    ReadableStream, ReadableStreamDefaultReader, ReadableStreamBYOBReader, ReadableStreamDefaultController,
    ReadableByteStreamController, ReadableStreamBYOBRequest, WritableStream, WritableStreamDefaultWriter,
    WritableStreamDefaultController, TransformStream, TransformStreamDefaultController,
    ByteLengthQueuingStrategy, CountQueuingStrategy, TextEncoderStream, TextDecoderStream,
    CompressionStream, DecompressionStream,
  })) defineGlobal(name, cls);

  // ------------------------------------------------------------ hooks for other platform code
  const rs = (x) => internal(x, 'RS');
  // A readable byte stream holding `bytes` (Uint8Array) and closed.
  define(N, 'streamFromBytes', (bytes) => {
    const s = createReadableByteStream(() => undefined, () => resolvedWith(undefined), () => resolvedWith(undefined));
    if (bytes && bytes.byteLength > 0) rbscEnqueue(s.controller, new Uint8Array(bytes));
    rbscClose(s.controller);
    return s.pub;
  });
  // A stream of this realm reading another realm's ReadableStream through
  // that stream's own (proxied) reader, for platform code that consumes
  // streams (a body made of another realm's stream). The reader is taken on
  // the first read; that realm's Uint8Array chunks are copied in.
  define(N, 'streamFromForeign', (x) => {
    let reader, stream;
    const localChunk = (v) => {
      if (isObject(v) && !(v instanceof Uint8Array) && N.foreignBrand(v) === 'Uint8Array') {
        const b = N.foreignBytes(v);
        if (b) return new Uint8Array(b);
      }
      return v;
    };
    const pullAlgorithm = () => {
      let p;
      try {
        if (!reader) reader = x.getReader();
        p = resolvedWith(reader.read());
      } catch (e) { return rejectedWith(e); }
      return transformP(p, (r) => {
        if (r.done) rsdcClose(stream.controller);
        else rsdcEnqueue(stream.controller, localChunk(r.value));
      });
    };
    const cancelAlgorithm = (reason) => {
      try { return transformP(resolvedWith(reader ? reader.cancel(reason) : x.cancel(reason)), () => undefined); } catch (e) { return rejectedWith(e); }
    };
    stream = createReadableStream(() => undefined, pullAlgorithm, cancelAlgorithm, 0);
    return stream.pub;
  });
  define(N, 'isReadableStream', (x) => !!rs(x));
  define(N, 'streamIsDisturbed', (x) => { const s = rs(x); return !!s && s.disturbed; });
  define(N, 'streamIsErrored', (x) => { const s = rs(x); return !!s && s.state === 'errored'; });
  define(N, 'streamIsClosed', (x) => { const s = rs(x); return !!s && s.state === 'closed'; });
  define(N, 'streamIsLocked', (x) => { const s = rs(x); return !!s && isLocked(s); });
  // Reads a whole stream of Uint8Array chunks: Promise<Uint8Array>. A chunk
  // that isn't a Uint8Array rejects with a TypeError (and cancels the stream).
  // Callback form (no promise is resolved with a chunk, so a `then` on
  // Object.prototype can't interfere): ok(Uint8Array) or fail(error).
  const readAllBytesCb = (x, ok, fail) => {
    const s = rs(x);
    if (!s) { fail(typeError('not a ReadableStream')); return; }
    let reader;
    try { reader = acquireDefaultReader(s); } catch (e) { fail(e); return; }
    const chunks = [];
    let total = 0;
    const next = () => {
      defaultReaderRead(reader, {
        chunk: (c) => {
          if (!(c instanceof Uint8Array)) {
            const e = typeError('Received non-Uint8Array chunk');
            readerGenericCancel(reader, e);
            fail(e);
            return;
          }
          chunks.push(c.slice());
          total += c.byteLength;
          microtask(next);
        },
        close: () => {
          const out = new Uint8Array(total);
          let o = 0;
          for (const c of chunks) { out.set(c, o); o += c.byteLength; }
          ok(out);
        },
        error: fail,
      });
    };
    next();
  };
  define(N, 'streamReadAllBytesCb', readAllBytesCb);
  define(N, 'streamReadAllBytes', (x) => new Promise((resolve, reject) => readAllBytesCb(x, resolve, reject)));
  // Fetch clones the chunks for the second branch, unlike public tee().
  define(N, 'streamTee', (x) => readableStreamTee(rs(x), true).map((b) => b.pub));
  // A Request constructed from another Request proxies its body through
  // an identity transform, disturbing and locking the source immediately.
  define(N, 'streamProxy', (x) => {
    const t = createPlatformTransform((c, chunk) => tsdcEnqueue(c, chunk), noop);
    setHandled(readableStreamPipeTo(rs(x), t.writable, false, false, false, undefined));
    return t.readable.pub;
  });
  define(N, 'streamCancel', (x, reason) => setHandled(readableStreamCancel(rs(x), reason)));
  // A Fetch body backed by bytes supports both default and BYOB readers.
  define(N, 'bodyByteStream', (start, pull, cancel) => {
    const s = createReadableByteStream(noop, () => {
      if (pull) pull(controller);
      return resolvedWith(undefined);
    }, () => {
      if (cancel) cancel();
      return resolvedWith(undefined);
    });
    const c = s.controller;
    const controller = {
      enqueue(chunk) { if (chunk.length) rbscEnqueue(c, chunk); },
      error(reason) { rbscError(c, reason); },
      close() {
        rbscClose(c);
        if (c.pendingPullIntos.length > 0) rbscRespondInternal(c, 0);
      },
    };
    start(controller);
    return s.pub;
  });
})
