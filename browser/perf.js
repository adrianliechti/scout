(function (N) {
  'use strict';
  // Performance Timeline, User Timing, Resource Timing and Navigation
  // Timing, plus PerformanceObserver and EventCounts.
  const G = globalThis;
  if (typeof G.Performance !== 'function' || !G.performance) return;
  const define = (obj, name, value) =>
    Object.defineProperty(obj, name, { value, writable: true, configurable: true, enumerable: false });
  const defineGlobal = (name, value) => define(G, name, value);
  const tag = (cls, name) =>
    Object.defineProperty(cls.prototype, Symbol.toStringTag, { value: name, configurable: true });
  const illegal = () => { throw new TypeError('Illegal constructor'); };
  const isObject = (v) => v !== null && (typeof v === 'object' || typeof v === 'function');
  const perf = G.performance;
  const P = G.Performance.prototype;
  const now = P.now;
  const nowMs = () => now.call(perf);
  const timeOrigin = perf.timeOrigin;
  const setTimeout_ = G.setTimeout;
  const reportError_ = G.reportError;
  const structuredClone_ = G.structuredClone;
  const report = (e) => {
    if (typeof reportError_ === 'function') reportError_.call(G, e);
    else setTimeout_(() => { throw e; }, 0);
  };
  const KEY = Symbol('entry');
  // A worker realm (worker.go) has no navigation entry and no PerformanceTiming.
  const isWindow = !N.isWorker && typeof G.Window === 'function' && G instanceof G.Window;

  // ---------------------------------------------------------------- entries
  const S = new WeakMap(); // entry -> record
  const rec = (o) => S.get(o) || (() => { throw new TypeError('Illegal invocation'); })();
  const getters = (cls, names, fn) => {
    for (const n of names) {
      Object.defineProperty(cls.prototype, n, { get() { return fn(rec(this), n); }, enumerable: true, configurable: true });
    }
  };
  const baseNames = ['name', 'entryType', 'startTime', 'duration', 'navigationId'];
  // the document's navigation, a number that means nothing else
  const navigationId = 100 + Math.floor(Math.random() * 9900);
  class PerformanceEntry {
    constructor(k) { if (k !== KEY) illegal(); }
    get name() { return rec(this).name; }
    get entryType() { return rec(this).entryType; }
    get startTime() { return rec(this).startTime; }
    get duration() { const r = rec(this); return typeof r.duration === 'function' ? r.duration() : r.duration; }
    get navigationId() { rec(this); return navigationId; }
    toJSON() {
      const chain = [];
      for (let p = Object.getPrototypeOf(this); p && p !== Object.prototype; p = Object.getPrototypeOf(p)) chain.unshift(p);
      const out = {};
      for (const n of baseNames) out[n] = this[n];
      for (const p of chain) for (const n of jsonNames.get(p) || []) if (!(n in out)) out[n] = this[n];
      return out;
    }
  }
  const jsonNames = new Map();
  for (const n of baseNames) {
    Object.defineProperty(PerformanceEntry.prototype, n, { enumerable: true });
  }
  tag(PerformanceEntry, 'PerformanceEntry');

  const timingNames = ['navigationStart', 'unloadEventStart', 'unloadEventEnd', 'redirectStart', 'redirectEnd',
    'fetchStart', 'domainLookupStart', 'domainLookupEnd', 'connectStart', 'connectEnd', 'secureConnectionStart',
    'requestStart', 'responseStart', 'responseEnd', 'domLoading', 'domInteractive', 'domContentLoadedEventStart',
    'domContentLoadedEventEnd', 'domComplete', 'loadEventStart', 'loadEventEnd'];
  const isTimingName = (n) => isWindow && timingNames.includes(n);
  const cloneDetail = (d) => (d === undefined || d === null ? null : structuredClone_(d));

  class PerformanceMark extends PerformanceEntry {
    constructor(markName, markOptions = undefined) {
      if (arguments.length < 1) throw new TypeError("Failed to construct 'PerformanceMark': 1 argument required, but only 0 present.");
      super(KEY);
      markName = String(markName);
      if (isTimingName(markName)) throw new DOMException(`Failed to construct 'PerformanceMark': '${markName}' is part of the PerformanceTiming interface, and cannot be used as a mark name.`, 'SyntaxError');
      if (markOptions !== undefined && markOptions !== null && !isObject(markOptions)) throw new TypeError("Failed to construct 'PerformanceMark': The provided value is not of type 'PerformanceMarkOptions'.");
      const o = markOptions || {};
      let startTime;
      if (o.startTime !== undefined) {
        startTime = Number(o.startTime);
        if (!Number.isFinite(startTime)) throw new TypeError("Failed to construct 'PerformanceMark': The provided double value is non-finite.");
        if (startTime < 0) throw new TypeError(`Failed to construct 'PerformanceMark': '${markName}' cannot have a negative start time.`);
      } else startTime = nowMs();
      const detail = cloneDetail(o.detail);
      S.set(this, { name: markName, entryType: 'mark', startTime, duration: 0, detail });
    }
    get detail() { return rec(this).detail; }
  }
  Object.defineProperty(PerformanceMark.prototype, 'detail', { enumerable: true });
  tag(PerformanceMark, 'PerformanceMark');

  class PerformanceMeasure extends PerformanceEntry {
    constructor(k) { if (k !== KEY) illegal(); super(KEY); }
    get detail() { return rec(this).detail; }
  }
  Object.defineProperty(PerformanceMeasure.prototype, 'detail', { enumerable: true });
  tag(PerformanceMeasure, 'PerformanceMeasure');
  const newEntry = (cls, r) => { const e = new cls(KEY); S.set(e, r); return e; };

  // (in the order of toJSON)
  const resourceNames = ['initiatorType', 'deliveryType', 'nextHopProtocol', 'renderBlockingStatus', 'contentType',
    'contentEncoding', 'workerStart', 'workerRouterEvaluationStart', 'workerCacheLookupStart', 'workerMatchedRouterSource',
    'workerFinalRouterSource', 'workerMatchedSourceType', 'workerFinalSourceType', 'redirectStart', 'redirectEnd', 'fetchStart',
    'domainLookupStart', 'domainLookupEnd', 'connectStart', 'secureConnectionStart', 'connectEnd', 'requestStart',
    'responseStart', 'firstInterimResponseStart', 'finalResponseHeadersStart', 'responseEnd', 'transferSize',
    'encodedBodySize', 'decodedBodySize', 'responseStatus', 'serverTiming'];
  // no service worker answers a page of scout's
  const noWorker = { workerMatchedRouterSource: '', workerFinalRouterSource: '', workerMatchedSourceType: '', workerFinalSourceType: '' };
  const ownToJSON = (cls) => Object.defineProperty(cls.prototype, 'toJSON', { value: { toJSON() { rec(this); return PerformanceEntry.prototype.toJSON.call(this); } }.toJSON, writable: true, enumerable: true, configurable: true });
  class PerformanceResourceTiming extends PerformanceEntry {
    constructor(k) { if (k !== KEY) illegal(); super(KEY); }
    get serverTiming() { rec(this); return []; }
  }
  getters(PerformanceResourceTiming, resourceNames.filter((n) => n !== 'serverTiming'),
    (r, n) => (typeof r[n] === 'function' ? r[n]() : r[n] ?? noWorker[n] ?? 0));
  Object.defineProperty(PerformanceResourceTiming.prototype, 'serverTiming', { enumerable: true });
  ownToJSON(PerformanceResourceTiming);
  jsonNames.set(PerformanceResourceTiming.prototype, resourceNames);
  tag(PerformanceResourceTiming, 'PerformanceResourceTiming');

  const navNames = ['unloadEventStart', 'unloadEventEnd', 'domInteractive', 'domContentLoadedEventStart',
    'domContentLoadedEventEnd', 'domComplete', 'loadEventStart', 'loadEventEnd', 'type', 'redirectCount',
    'activationStart', 'criticalCHRestart', 'notRestoredReasons', 'confidence'];
  class PerformanceNavigationTiming extends PerformanceResourceTiming {
    constructor(k) { if (k !== KEY) illegal(); super(KEY); }
  }
  getters(PerformanceNavigationTiming, navNames, (r, n) => (n === 'notRestoredReasons' ? null : n === 'confidence' ? confidence() : r[n] ?? 0));
  ownToJSON(PerformanceNavigationTiming);
  jsonNames.set(PerformanceNavigationTiming.prototype, navNames);
  tag(PerformanceNavigationTiming, 'PerformanceNavigationTiming');

  // ---------------------------------------------------------------- other entry types
  // The interfaces of Chrome's other entry types. A page that a window
  // shows has the paint entries of its first frames (N.painted), any page
  // its visibility-state entries. No largest-contentful-paint, layout-shift,
  // long task or animation frame entry is made (no timing is made up).
  const entryClass = (name, names, parent = PerformanceEntry) => {
    const cls = { [name]: class extends parent { constructor(k) { if (k !== KEY) illegal(); super(KEY); } } }[name];
    getters(cls, names, (r, n) => r[n]);
    if (names.length) {
      jsonNames.set(cls.prototype, names);
      ownToJSON(cls);
    }
    tag(cls, name);
    return cls;
  };
  const plainClass = (name, names) => {
    const cls = { [name]: class { constructor(k) { if (k !== KEY) illegal(); } } }[name];
    for (const n of names) Object.defineProperty(cls.prototype, n, { get: { get [n]() { return rec(this)[n]; } }.__lookupGetter__(n), enumerable: true, configurable: true });
    Object.defineProperty(cls.prototype, 'toJSON', { value: { toJSON() { const o = {}; for (const n of names) o[n] = this[n]; return o; } }.toJSON, writable: true, enumerable: true, configurable: true });
    tag(cls, name);
    return cls;
  };
  const entryClasses = isWindow ? {
    PerformancePaintTiming: entryClass('PerformancePaintTiming', ['paintTime', 'presentationTime']),
    LargestContentfulPaint: entryClass('LargestContentfulPaint', ['renderTime', 'loadTime', 'size', 'id', 'url', 'element', 'paintTime', 'presentationTime']),
    LayoutShift: entryClass('LayoutShift', ['value', 'hadRecentInput', 'lastInputTime', 'sources']),
    LayoutShiftAttribution: plainClass('LayoutShiftAttribution', ['node', 'previousRect', 'currentRect']),
    PerformanceEventTiming: entryClass('PerformanceEventTiming', ['processingStart', 'processingEnd', 'cancelable', 'target', 'interactionId']),
    PerformanceLongTaskTiming: entryClass('PerformanceLongTaskTiming', ['attribution']),
    TaskAttributionTiming: entryClass('TaskAttributionTiming', ['containerType', 'containerSrc', 'containerId', 'containerName']),
    PerformanceLongAnimationFrameTiming: entryClass('PerformanceLongAnimationFrameTiming', ['renderStart', 'styleAndLayoutStart', 'firstUIEventTimestamp', 'blockingDuration', 'scripts', 'styleDuration', 'layoutDuration', 'paintTime', 'presentationTime']),
    PerformanceScriptTiming: entryClass('PerformanceScriptTiming', ['invokerType', 'invoker', 'executionStart', 'forcedStyleAndLayoutDuration', 'pauseDuration', 'sourceURL', 'sourceFunctionName', 'sourceCharPosition', 'forcedStyleDuration', 'forcedLayoutDuration', 'windowAttribution', 'window']),
    PerformanceElementTiming: entryClass('PerformanceElementTiming', ['renderTime', 'loadTime', 'intersectionRect', 'identifier', 'naturalWidth', 'naturalHeight', 'id', 'element', 'url', 'paintTime', 'presentationTime']),
    VisibilityStateEntry: entryClass('VisibilityStateEntry', []),
    PerformanceTimingConfidence: plainClass('PerformanceTimingConfidence', ['randomizedTriggerRate', 'value']),
  } : {};
  // workers time resources too
  entryClasses.PerformanceServerTiming = plainClass('PerformanceServerTiming', ['name', 'duration', 'description']);
  // how far to trust the navigation's times: scout never randomizes them
  let trust = null;
  function confidence() {
    if (!trust) trust = newEntry(entryClasses.PerformanceTimingConfidence, { randomizedTriggerRate: 0, value: 'high' });
    return trust;
  }
  // a frame of the page was shown (compositor.go)
  const paints = [];
  if (isWindow) {
    N.painted = (name, paintTime, presentationTime) => {
      const e = newEntry(entryClasses.PerformancePaintTiming, { name, entryType: 'paint', startTime: presentationTime, duration: 0, paintTime, presentationTime });
      paints.push(e);
      queueEntry(e);
    };
  }
  const visibilityEntry = (startTime) => newEntry(entryClasses.VisibilityStateEntry, { name: G.document.visibilityState, entryType: 'visibility-state', startTime, duration: 0 });
  const visibilities = isWindow ? [visibilityEntry(0)] : [];
  // the page was hidden or shown (rendering.go)
  N.visibilityChanged = () => {
    const e = visibilityEntry(N.now());
    visibilities.push(e);
    queueEntry(e);
  };

  // ---------------------------------------------------------------- navigation entry
  const nav = {
    name: G.location ? G.location.href : '', entryType: 'navigation', startTime: 0,
    initiatorType: 'navigation', deliveryType: '', nextHopProtocol: '', workerStart: 0,
    redirectStart: 0, redirectEnd: 0, fetchStart: 0, domainLookupStart: 0, domainLookupEnd: 0,
    connectStart: 0, connectEnd: 0, secureConnectionStart: 0, requestStart: 0, firstInterimResponseStart: 0,
    finalResponseHeadersStart: 0, responseStart: 0, responseEnd: 0, responseStatus: 200,
    renderBlockingStatus: 'non-blocking', contentType: '', contentEncoding: '',
    type: 'navigate', redirectCount: 0, activationStart: 0, criticalCHRestart: 0,
    unloadEventStart: 0, unloadEventEnd: 0, domInteractive: 0, domContentLoadedEventStart: 0,
    domContentLoadedEventEnd: 0, domComplete: 0, loadEventStart: 0, loadEventEnd: 0,
    duration() { return this.loadEventEnd; },
    size: 0,
    decodedBodySize() {
      if (!this.size) {
        const d = G.document && G.document.documentElement;
        this.size = d ? d.outerHTML.length : 1;
      }
      return this.size;
    },
    encodedBodySize() { return this.decodedBodySize(); },
    transferSize() { return this.decodedBodySize() + 300; },
  };
  {
    const proto = nav.name.slice(0, nav.name.indexOf(':'));
    if (proto === 'http' || proto === 'https') nav.nextHopProtocol = 'http/1.1';
    if (proto === 'https') nav.secureConnectionStart = 0;
    const ct = N.documentContentType ? N.documentContentType() : (G.document && G.document.contentType) || 'text/html';
    nav.contentType = ct === 'application/xhtml+xml' ? ct : ct.toLowerCase();
    // The navigation's fetch timing (perf_nav.go): redirects, fetch, response.
    const t = isWindow && N.navigationTiming ? N.navigationTiming() : null;
    if (t) {
      if (t.redirectCount) {
        nav.redirectCount = t.redirectCount;
        nav.redirectStart = t.redirectStart;
        nav.redirectEnd = t.redirectEnd;
      }
      if (t.type) nav.type = t.type;
      const fs = t.fetchStart;
      for (const k of ['fetchStart', 'domainLookupStart', 'domainLookupEnd', 'connectStart', 'connectEnd', 'requestStart']) nav[k] = fs;
      if (t.responseEnd >= fs) nav.responseStart = nav.responseEnd = t.responseEnd;
    }
  }
  const navEntry = newEntry(PerformanceNavigationTiming, nav);
  // "happened" markers for the legacy PerformanceTiming view (0 = not yet).
  const happened = new Set(['fetchStart', 'domainLookupStart', 'domainLookupEnd', 'connectStart', 'connectEnd',
    'requestStart', 'responseStart', 'responseEnd', 'domLoading']);
  // The document's milestones, as Go passes them (perf_nav.go).
  if (isWindow) {
    N.timingMark = (name, at) => { nav[name] = at; happened.add(name); };
    N.timingMarks();
  }

  // ---------------------------------------------------------------- legacy timing
  class PerformanceTiming {
    constructor(k) { if (k !== KEY) illegal(); }
    toJSON() { const o = {}; for (const n of timingNames) o[n] = this[n]; return o; }
  }
  for (const n of timingNames) {
    Object.defineProperty(PerformanceTiming.prototype, n, {
      get() {
        if (n === 'navigationStart') return Math.floor(timeOrigin);
        if (!happened.has(n)) return 0;
        return Math.floor(timeOrigin + (n === 'domLoading' ? 0 : nav[n]));
      },
      enumerable: true, configurable: true,
    });
  }
  tag(PerformanceTiming, 'PerformanceTiming');
  class PerformanceNavigation {
    constructor(k) { if (k !== KEY) illegal(); }
    get type() { return 0; }
    get redirectCount() { return nav.redirectCount; }
    toJSON() { return { type: this.type, redirectCount: this.redirectCount }; }
  }
  for (const [k, v] of [['TYPE_NAVIGATE', 0], ['TYPE_RELOAD', 1], ['TYPE_BACK_FORWARD', 2], ['TYPE_RESERVED', 255]]) {
    Object.defineProperty(PerformanceNavigation, k, { value: v, enumerable: true });
    Object.defineProperty(PerformanceNavigation.prototype, k, { value: v, enumerable: true });
  }
  tag(PerformanceNavigation, 'PerformanceNavigation');
  const timing = new PerformanceTiming(KEY);
  const navigation = new PerformanceNavigation(KEY);

  // ---------------------------------------------------------------- EventCounts
  const counted = ['auxclick', 'beforeinput', 'click', 'compositionend', 'compositionstart', 'compositionupdate',
    'contextmenu', 'dblclick', 'dragend', 'dragenter', 'dragleave', 'dragover', 'dragstart', 'drop',
    'gotpointercapture', 'input', 'keydown', 'keypress', 'keyup', 'lostpointercapture', 'mousedown',
    'mouseenter', 'mouseleave', 'mouseout', 'mouseover', 'mouseup', 'pointercancel', 'pointerdown',
    'pointerenter', 'pointerleave', 'pointerout', 'pointerover', 'pointerup', 'touchcancel', 'touchend', 'touchstart'];
  const counts = new Map(counted.map((t) => [t, 0]));
  class EventCounts {
    constructor(k) { if (k !== KEY) illegal(); }
    get size() { return counts.size; }
    get(k) { return counts.get(String(k)); }
    has(k) { return counts.has(String(k)); }
    keys() { return counts.keys(); }
    values() { return counts.values(); }
    entries() { return counts.entries(); }
    forEach(cb, thisArg) {
      if (typeof cb !== 'function') throw new TypeError("Failed to execute 'forEach' on 'EventCounts': The callback provided as parameter 1 is not a function.");
      for (const [k, v] of counts) cb.call(thisArg, v, k, this);
    }
    [Symbol.iterator]() { return counts.entries(); }
  }
  tag(EventCounts, 'EventCounts');
  const eventCounts = new EventCounts(KEY);
  N.countEvent = (type) => { if (counts.has(type)) counts.set(type, counts.get(type) + 1); };

  // ---------------------------------------------------------------- buffers
  const userTiming = []; // marks and measures
  let resources = [];
  let resourceLimit = 250;
  let bufferFullPending = false;
  const byStart = (list) => list.map((e, i) => [e, i])
    .sort((a, b) => rec(a[0]).startTime - rec(b[0]).startTime || a[1] - b[1]).map((x) => x[0]);

  // ---------------------------------------------------------------- observers
  const observers = []; // registered, in registration order
  const OS = new WeakMap();
  let taskQueued = false;
  // Chrome's entry types (a worker's are fewer)
  const supported = isWindow
    ? ['element', 'event', 'first-input', 'interaction-contentful-paint', 'largest-contentful-paint', 'layout-shift', 'long-animation-frame',
      'longtask', 'mark', 'measure', 'navigation', 'paint', 'resource', 'soft-navigation', 'visibility-state']
    : ['mark', 'measure', 'resource'];
  const frozenSupported = Object.freeze(supported.slice());
  function queueObserverTask() {
    if (taskQueued) return;
    taskQueued = true;
    setTimeout_(() => {
      taskQueued = false;
      for (const o of observers.slice()) {
        const s = OS.get(o);
        if (!s.buffer.length) continue;
        const entries = s.buffer;
        s.buffer = [];
        const list = new PerformanceObserverEntryList(KEY);
        LS.set(list, entries);
        const dropped = s.dropped;
        s.dropped = undefined;
        try {
          s.cb.call(o, list, o, dropped === undefined ? {} : { droppedEntriesCount: dropped });
        } catch (e) { report(e); }
      }
    }, 0);
  }
  function queueEntry(entry) {
    const type = rec(entry).entryType;
    let any = false;
    for (const o of observers) {
      const s = OS.get(o);
      if (s.types.has(type)) { s.buffer.push(entry); any = true; }
    }
    if (any) queueObserverTask();
  }

  const LS = new WeakMap();
  const filterEntries = (list, name, type) => byStart(list.filter((e) => {
    const r = rec(e);
    return (name === undefined || r.name === name) && (type === undefined || r.entryType === type);
  }));
  class PerformanceObserverEntryList {
    constructor(k) { if (k !== KEY) illegal(); }
    getEntries() { return filterEntries(LS.get(this) || illegal()); }
    getEntriesByType(type) { return filterEntries(LS.get(this) || illegal(), undefined, String(type)); }
    getEntriesByName(name, type) {
      return filterEntries(LS.get(this) || illegal(), String(name), type === undefined ? undefined : String(type));
    }
  }
  tag(PerformanceObserverEntryList, 'PerformanceObserverEntryList');

  const obs = (o) => OS.get(o) || (() => { throw new TypeError('Illegal invocation'); })();
  class PerformanceObserver {
    constructor(callback) {
      if (typeof callback !== 'function') throw new TypeError("Failed to construct 'PerformanceObserver': The callback provided as parameter 1 is not a function.");
      OS.set(this, { cb: callback, buffer: [], types: new Set(), mode: undefined, dropped: undefined });
    }
    observe(options) {
      const s = obs(this);
      if (options !== undefined && options !== null && !isObject(options)) throw new TypeError("Failed to execute 'observe' on 'PerformanceObserver': The provided value is not of type 'PerformanceObserverInit'.");
      const o = options || {};
      const entryTypes = o.entryTypes, type = o.type, buffered = !!o.buffered;
      if (entryTypes === undefined && type === undefined) throw new TypeError("Failed to execute 'observe' on 'PerformanceObserver': An observe() call must include either entryTypes or type arguments.");
      if (entryTypes !== undefined && type !== undefined) throw new TypeError("Failed to execute 'observe' on 'PerformanceObserver': An observe() call must not include both entryTypes and type arguments.");
      if (s.mode === 'multiple' && type !== undefined) throw new DOMException("Failed to execute 'observe' on 'PerformanceObserver': This observer has performed observe({entryTypes:...}, therefore it cannot perform observe({type:...})", 'InvalidModificationError');
      if (s.mode === 'single' && entryTypes !== undefined) throw new DOMException("Failed to execute 'observe' on 'PerformanceObserver': This PerformanceObserver has performed observe({type:...}, therefore it cannot perform observe({entryTypes:...})", 'InvalidModificationError');
      syncResources();
      if (entryTypes !== undefined) {
        if (!isObject(entryTypes) || typeof entryTypes[Symbol.iterator] !== 'function') throw new TypeError("Failed to execute 'observe' on 'PerformanceObserver': The provided value cannot be converted to a sequence.");
        const types = Array.from(entryTypes, String).filter((t) => supported.includes(t));
        if (!types.length) return;
        s.mode = 'multiple';
        s.types = new Set(types);
      } else {
        const t = String(type);
        if (!supported.includes(t)) return;
        s.mode = 'single';
        s.types.add(t);
        if (buffered) {
          const past = entriesOfType(t);
          if (past.length) { s.buffer.push(...past); queueObserverTask(); }
        }
      }
      if (!observers.includes(this)) observers.push(this);
    }
    disconnect() {
      const s = obs(this);
      const i = observers.indexOf(this);
      if (i >= 0) observers.splice(i, 1);
      s.buffer = [];
      s.types = new Set();
      s.mode = undefined;
    }
    takeRecords() {
      const s = obs(this);
      const out = s.buffer;
      s.buffer = [];
      return out;
    }
    static get supportedEntryTypes() { return frozenSupported; }
  }
  tag(PerformanceObserver, 'PerformanceObserver');

  // ---------------------------------------------------------------- resources
  function makeResource(d) {
    const start = d.startTime;
    const r = {
      name: d.name, entryType: 'resource', startTime: start, initiatorType: d.initiatorType,
      deliveryType: '', nextHopProtocol: '', workerStart: 0, redirectStart: 0, redirectEnd: 0,
      fetchStart: start, domainLookupStart: 0, domainLookupEnd: 0, connectStart: 0, connectEnd: 0,
      secureConnectionStart: 0, requestStart: 0, firstInterimResponseStart: 0, finalResponseHeadersStart: 0,
      responseStart: 0, responseEnd: Math.max(d.responseEnd, start), transferSize: 0, encodedBodySize: 0,
      decodedBodySize: 0, responseStatus: 0, renderBlockingStatus: 'non-blocking', contentType: '', contentEncoding: '',
    };
    r.duration = r.responseEnd - start;
    if (!d.failed && d.allowed) {
      r.responseStart = r.finalResponseHeadersStart = Math.min(Math.max(d.responseStart, start), r.responseEnd);
      if (d.interimStart !== undefined) {
        r.responseStart = r.firstInterimResponseStart = Math.min(Math.max(d.interimStart, start), r.finalResponseHeadersStart);
      }
      if (d.redirectEnd !== undefined) {
        r.redirectStart = start;
        r.redirectEnd = r.fetchStart = Math.min(Math.max(d.redirectEnd, start), r.responseStart);
      }
      r.domainLookupStart = r.domainLookupEnd = r.connectStart = r.connectEnd = r.requestStart = r.fetchStart;
      if (d.secure) r.secureConnectionStart = r.fetchStart;
      r.nextHopProtocol = 'http/1.1';
      // Resource Timing uses a fixed estimate for the response headers.
      r.transferSize = 300 + d.encodedSize;
      r.encodedBodySize = d.encodedSize;
      r.decodedBodySize = d.bodySize;
    }
    if (!d.failed && d.status !== undefined) {
      r.responseStatus = d.status;
      r.contentType = d.contentType;
      r.contentEncoding = d.contentEncoding;
    }
    return newEntry(PerformanceResourceTiming, r);
  }
  // https://w3c.github.io/resource-timing/#sec-extensions-performance-interface
  let secondary = [];
  function fireBufferFull() {
    while (secondary.length) {
      const before = secondary.length;
      if (resources.length >= resourceLimit) {
        const ev = new Event('resourcetimingbufferfull');
        if (N.dispatchTrusted) N.dispatchTrusted(perf, ev); else perf.dispatchEvent(ev);
      }
      while (secondary.length && resources.length < resourceLimit) resources.push(secondary.shift());
      if (secondary.length >= before) { secondary = []; break; }
    }
    bufferFullPending = false;
  }
  function addResource(e) {
    queueEntry(e);
    if (resources.length < resourceLimit && !bufferFullPending) { resources.push(e); return; }
    if (!bufferFullPending) { bufferFullPending = true; setTimeout_(fireBufferFull, 0); }
    secondary.push(e);
  }
  function syncResources() {
    if (!N.takeResourceTimings) return;
    for (const d of N.takeResourceTimings()) addResource(makeResource(d));
  }
  N.resourceTimingsReady = syncResources;

  function entriesOfType(t) {
    syncResources();
    if (t === 'navigation') return isWindow ? [navEntry] : [];
    if (t === 'resource') return resources.slice();
    if (t === 'mark' || t === 'measure') return userTiming.filter((e) => rec(e).entryType === t);
    if (t === 'visibility-state') return visibilities.slice();
    if (t === 'paint') return paints.slice();
    return [];
  }

  // ---------------------------------------------------------------- Performance methods
  const toTimestamp = (m, what) => {
    if (typeof m === 'number') {
      if (m < 0) throw new TypeError(`Failed to execute 'measure' on 'Performance': '${what}' cannot be negative.`);
      return m;
    }
    m = String(m);
    if (isTimingName(m)) {
      const v = timing[m];
      if (v === 0) throw new DOMException(`Failed to execute 'measure' on 'Performance': '${m}' is empty: either the event hasn't happened yet, or it would provide cross-origin timing information.`, 'InvalidAccessError');
      return v - timing.navigationStart;
    }
    for (let i = userTiming.length - 1; i >= 0; i--) {
      const r = rec(userTiming[i]);
      if (r.entryType === 'mark' && r.name === m) return r.startTime;
    }
    // Outside a Window, a timing attribute name only resolves to a mark.
    if (!isWindow && timingNames.includes(m)) throw new TypeError(`Failed to execute 'measure' on 'Performance': '${m}' is a PerformanceTiming attribute, which is only available in a Window.`);
    throw new DOMException(`Failed to execute 'measure' on 'Performance': The mark '${m}' does not exist.`, 'SyntaxError');
  };
  const markOrNumber = (v) => (typeof v === 'number' ? v : (isObject(v) ? Number(v) : String(v)));
  const methods = {
    mark(markName, markOptions) {
      if (arguments.length < 1) throw new TypeError("Failed to execute 'mark' on 'Performance': 1 argument required, but only 0 present.");
      const m = new PerformanceMark(markName, markOptions);
      queueEntry(m);
      userTiming.push(m);
      return m;
    },
    measure(measureName, startOrMeasureOptions, endMark) {
      if (arguments.length < 1) throw new TypeError("Failed to execute 'measure' on 'Performance': 1 argument required, but only 0 present.");
      measureName = String(measureName);
      const so = startOrMeasureOptions;
      let opts = null;
      if (isObject(so)) {
        opts = { start: so.start, end: so.end, duration: so.duration, detail: so.detail };
        if (opts.start === undefined && opts.end === undefined && opts.duration === undefined && opts.detail === undefined) opts = null;
      }
      if (opts) {
        if (endMark !== undefined) throw new TypeError("Failed to execute 'measure' on 'Performance': If a non-empty PerformanceMeasureOptions object was passed, |end_mark| must not be passed.");
        if (opts.start === undefined && opts.end === undefined) throw new TypeError("Failed to execute 'measure' on 'Performance': If a non-empty PerformanceMeasureOptions object was passed, at least one of its 'start' or 'end' properties must be present.");
        if (opts.start !== undefined && opts.end !== undefined && opts.duration !== undefined) throw new TypeError("Failed to execute 'measure' on 'Performance': If a non-empty PerformanceMeasureOptions object was passed, it must not have all of its 'start', 'duration', and 'end' properties defined");
        for (const k of ['start', 'end']) if (opts[k] !== undefined) opts[k] = markOrNumber(opts[k]);
        if (opts.duration !== undefined) opts.duration = Number(opts.duration);
      }
      let end;
      if (endMark !== undefined) end = toTimestamp(String(endMark), 'end');
      else if (opts && opts.end !== undefined) end = toTimestamp(opts.end, 'end');
      else if (opts && opts.start !== undefined && opts.duration !== undefined) end = toTimestamp(opts.start, 'start') + opts.duration;
      else end = nowMs();
      let start;
      if (opts && opts.start !== undefined) start = toTimestamp(opts.start, 'start');
      else if (opts && opts.duration !== undefined && opts.end !== undefined) start = end - opts.duration;
      else if (so !== undefined && so !== null && !isObject(so)) start = toTimestamp(String(so), 'start');
      else start = 0;
      const detail = opts ? cloneDetail(opts.detail) : null;
      const m = newEntry(PerformanceMeasure, { name: measureName, entryType: 'measure', startTime: start, duration: end - start, detail });
      queueEntry(m);
      userTiming.push(m);
      return m;
    },
    clearMarks(name) {
      for (let i = userTiming.length - 1; i >= 0; i--) {
        const r = rec(userTiming[i]);
        if (r.entryType === 'mark' && (name === undefined || r.name === String(name))) userTiming.splice(i, 1);
      }
    },
    clearMeasures(name) {
      for (let i = userTiming.length - 1; i >= 0; i--) {
        const r = rec(userTiming[i]);
        if (r.entryType === 'measure' && (name === undefined || r.name === String(name))) userTiming.splice(i, 1);
      }
    },
    getEntries() {
      syncResources();
      return byStart([...(isWindow ? [navEntry, ...visibilities, ...paints] : []), ...userTiming, ...resources]);
    },
    getEntriesByType(type) {
      return byStart(entriesOfType(String(type)));
    },
    getEntriesByName(name, type) {
      name = String(name);
      const list = type === undefined ? this.getEntries() : entriesOfType(String(type));
      return byStart(list.filter((e) => rec(e).name === name));
    },
    clearResourceTimings() { syncResources(); resources = []; },
    setResourceTimingBufferSize(n) {
      syncResources();
      n = Number(n) >>> 0;
      resourceLimit = n;
      if (resources.length > n) resources = resources.slice(0, n);
    },
  };
  for (const [k, fn] of Object.entries(methods)) define(P, k, fn);
  const accessor = (name, get) => Object.defineProperty(P, name, { get, enumerable: true, configurable: true });
  if (isWindow) {
    accessor('timing', function () { return timing; });
    accessor('navigation', function () { return navigation; });
    accessor('eventCounts', function () { return eventCounts; });
  }
  // performance.memory: a new MemoryInfo per read, with Chrome's quantized
  // values (no --enable-precise-memory-info). MemoryInfo has no interface
  // object: its prototype has no constructor and inherits Object.prototype.
  {
    const own = new WeakSet();
    const check = (o) => { if (!own.has(o)) throw new TypeError('Illegal invocation'); };
    const MP = Object.create(Object.prototype, Object.getOwnPropertyDescriptors({
      get totalJSHeapSize() { check(this); return 10000000; },
      get usedJSHeapSize() { check(this); return 10000000; },
      get jsHeapSizeLimit() { check(this); return 3760000000; },
    }));
    for (const k of Object.getOwnPropertyNames(MP)) Object.defineProperty(MP, k, { enumerable: true });
    Object.defineProperty(MP, Symbol.toStringTag, { value: 'MemoryInfo', configurable: true });
    accessor('memory', function () { const m = Object.create(MP); own.add(m); return m; });
  }
  if (N.defineEventHandler) N.defineEventHandler(P, 'resourcetimingbufferfull');

  defineGlobal('PerformanceEntry', PerformanceEntry);
  defineGlobal('PerformanceMark', PerformanceMark);
  defineGlobal('PerformanceMeasure', PerformanceMeasure);
  defineGlobal('PerformanceResourceTiming', PerformanceResourceTiming);
  defineGlobal('PerformanceNavigationTiming', PerformanceNavigationTiming);
  defineGlobal('PerformanceTiming', PerformanceTiming);
  defineGlobal('PerformanceNavigation', PerformanceNavigation);
  defineGlobal('EventCounts', EventCounts);
  defineGlobal('PerformanceObserver', PerformanceObserver);
  defineGlobal('PerformanceObserverEntryList', PerformanceObserverEntryList);
  for (const [n, c] of Object.entries(entryClasses)) defineGlobal(n, c);
})
