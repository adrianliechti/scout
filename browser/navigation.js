(function (N) {
  'use strict';
  // The Navigation API (HTML "Navigation API"): window.navigation, its
  // entries, the navigate event and the API method trackers. Session history
  // itself lives in Go (navigation.go), which calls N.navFire and
  // N.navEntriesChanged at the points the HTML algorithms do.
  if (N.isWorker || typeof N.navEntries !== 'function') return;
  const G = globalThis;
  const define = (obj, name, value) =>
    Object.defineProperty(obj, name, { value, writable: true, configurable: true, enumerable: false });
  const tag = (cls, name) =>
    Object.defineProperty(cls.prototype, Symbol.toStringTag, { value: name, configurable: true });
  const KEY = Symbol('navigation');
  const illegal = () => { throw new TypeError('Illegal constructor'); };
  const isObject = (v) => v !== null && (typeof v === 'object' || typeof v === 'function');
  const clone = G.structuredClone;
  const DOMException_ = G.DOMException;
  const ErrorEvent_ = G.ErrorEvent;
  const AbortController_ = G.AbortController;
  const AbortSignal_ = G.AbortSignal;
  const FormData_ = G.FormData;
  const Event_ = G.Event;
  const queueMicrotask_ = G.queueMicrotask;
  const domErr = (msg, name) => new DOMException_(msg, name);
  const fire = (target, ev) => N.dispatchTrusted(target, ev);
  const handlers = (proto, names) => { if (typeof N.defineEventHandler === 'function') for (const n of names) N.defineEventHandler(proto, n); };
  const navTypes = ['push', 'replace', 'reload', 'traverse'];

  // ---------------------------------------------------------------- NavigationHistoryEntry
  const entryInfo = new WeakMap(); // entry -> {id, key, url, sameDocument}
  const entryOf = (e, what) => {
    const i = entryInfo.get(e);
    if (!i) throw new TypeError(`Failed to ${what} on 'NavigationHistoryEntry': Illegal invocation`);
    return i;
  };
  class NavigationHistoryEntry extends EventTarget {
    constructor(k, info) {
      if (k !== KEY) illegal();
      super();
      entryInfo.set(this, info);
    }
    get url() { const i = entryOf(this, "read 'url'"); return N.navActive() ? i.url : ''; }
    get key() { const i = entryOf(this, "read 'key'"); return N.navActive() ? i.key : ''; }
    get id() { const i = entryOf(this, "read 'id'"); return N.navActive() ? i.id : ''; }
    get index() { const i = entryOf(this, "read 'index'"); return N.navActive() ? N.navIndexOf(i.id) : -1; }
    get sameDocument() { const i = entryOf(this, "read 'sameDocument'"); return N.navActive() ? i.sameDocument : false; }
    getState() {
      const i = entryOf(this, "execute 'getState'");
      if (!N.navActive()) return undefined;
      const v = N.navGetState(i.id);
      return v === undefined ? undefined : clone(v);
    }
  }
  handlers(NavigationHistoryEntry.prototype, ['dispose']);
  tag(NavigationHistoryEntry, 'NavigationHistoryEntry');

  // ---------------------------------------------------------------- NavigationDestination
  const destInfo = new WeakMap(); // destination -> {url, entry, sameDocument, state, hasState}
  const destOf = (d) => {
    const i = destInfo.get(d);
    if (!i) throw new TypeError("Illegal invocation");
    return i;
  };
  class NavigationDestination {
    constructor(k, info) {
      if (k !== KEY) illegal();
      destInfo.set(this, info);
    }
    get url() { return destOf(this).url; }
    get key() { const e = destOf(this).entry; return e ? e.key : ''; }
    get id() { const e = destOf(this).entry; return e ? e.id : ''; }
    get index() { const e = destOf(this).entry; return e ? e.index : -1; }
    get sameDocument() { return destOf(this).sameDocument; }
    getState() {
      const i = destOf(this);
      if (i.entry) return i.entry.getState();
      return i.hasState ? clone(i.state) : undefined;
    }
  }
  tag(NavigationDestination, 'NavigationDestination');

  // ---------------------------------------------------------------- NavigateEvent
  const evState = new WeakMap(); // NavigateEvent -> internal state
  const evOf = (e, what) => {
    const s = evState.get(e);
    if (!s) throw new TypeError(`Failed to ${what} on 'NavigateEvent': Illegal invocation`);
    return s;
  };
  const enumMember = (v, allowed, member, dict) => {
    if (v === undefined) return undefined;
    const s = String(v);
    if (!allowed.includes(s)) throw new TypeError(`Failed to read the '${member}' property from '${dict}': The provided value '${s}' is not a valid enum value of type ${member === 'navigationType' ? 'NavigationType' : 'NavigationFocusReset'}.`);
    return s;
  };
  class NavigateEvent extends Event_ {
    constructor(type, init) {
      if (arguments.length < 2) throw new TypeError(`Failed to construct 'NavigateEvent': 2 arguments required, but only ${arguments.length} present.`);
      if (!isObject(init)) throw new TypeError("Failed to construct 'NavigateEvent': The provided value is not of type 'NavigateEventInit'.");
      const destination = init.destination;
      if (!destInfo.has(destination)) throw new TypeError("Failed to construct 'NavigateEvent': Failed to read the 'destination' property from 'NavigateEventInit': Required member is undefined or not a NavigationDestination.");
      const signal = init.signal;
      if (!(signal instanceof AbortSignal_)) throw new TypeError("Failed to construct 'NavigateEvent': Failed to read the 'signal' property from 'NavigateEventInit': Required member is undefined or not an AbortSignal.");
      const navigationType = enumMember(init.navigationType, navTypes, 'navigationType', 'NavigateEventInit') || 'push';
      const formData = init.formData === undefined || init.formData === null ? null : init.formData;
      if (formData !== null && !(formData instanceof FormData_)) throw new TypeError("Failed to construct 'NavigateEvent': Failed to read the 'formData' property from 'NavigateEventInit': The provided value is not of type 'FormData'.");
      super(type, init);
      evState.set(this, {
        navigationType, destination, signal, formData,
        canIntercept: !!init.canIntercept,
        userInitiated: !!init.userInitiated,
        hashChange: !!init.hashChange,
        downloadRequest: init.downloadRequest === undefined || init.downloadRequest === null ? null : String(init.downloadRequest),
        info: init.info,
        hasUAVisualTransition: !!init.hasUAVisualTransition,
        sourceElement: init.sourceElement === undefined ? null : init.sourceElement,
        interception: 'none', handlers: [], dispatching: false, controller: null,
        beforeCommit: null, afterCommit: null, redirected: false,
        focusReset: null, scroll: null,
      });
    }
    get navigationType() { return evOf(this, "read 'navigationType'").navigationType; }
    get destination() { return evOf(this, "read 'destination'").destination; }
    get canIntercept() { return evOf(this, "read 'canIntercept'").canIntercept; }
    get userInitiated() { return evOf(this, "read 'userInitiated'").userInitiated; }
    get hashChange() { return evOf(this, "read 'hashChange'").hashChange; }
    get signal() { return evOf(this, "read 'signal'").signal; }
    get formData() { return evOf(this, "read 'formData'").formData; }
    get downloadRequest() { return evOf(this, "read 'downloadRequest'").downloadRequest; }
    get info() { return evOf(this, "read 'info'").info; }
    get hasUAVisualTransition() { return evOf(this, "read 'hasUAVisualTransition'").hasUAVisualTransition; }
    get sourceElement() { return evOf(this, "read 'sourceElement'").sourceElement; }
    intercept(options = undefined) {
      const s = evOf(this, "execute 'intercept'");
      const what = "Failed to execute 'intercept' on 'NavigateEvent': ";
      let handler, precommit, focusReset, scroll;
      if (options !== undefined && options !== null) {
        if (!isObject(options)) throw new TypeError(what + "The provided value is not of type 'NavigationInterceptOptions'.");
        focusReset = enumMember(options.focusReset, ['after-transition', 'manual'], 'focusReset', 'NavigationInterceptOptions');
        handler = options.handler;
        if (handler !== undefined && typeof handler !== 'function') throw new TypeError(what + "Failed to read the 'handler' property from 'NavigationInterceptOptions': The provided value is not a function.");
        precommit = options.precommitHandler;
        if (precommit !== undefined && typeof precommit !== 'function') throw new TypeError(what + "precommitHandler is not a function.");
        scroll = options.scroll;
        if (scroll !== undefined) {
          scroll = String(scroll);
          if (scroll !== 'after-transition' && scroll !== 'manual') throw new TypeError(what + `Failed to read the 'scroll' property from 'NavigationInterceptOptions': The provided value '${scroll}' is not a valid enum value of type NavigationScrollBehavior.`);
        }
      }
      sharedChecks(this, s, 'intercept');
      if (!s.canIntercept) throw domErr(what + 'A navigation with URL \'' + s.destination.url + '\' cannot be intercepted by in a window with origin \'' + G.location.origin + '\'.', 'SecurityError');
      if (!s.dispatching) throw domErr('intercept() may only be called while the navigate event is being dispatched.', 'InvalidStateError');
      if (precommit && !this.cancelable) throw domErr('A precommit handler requires a cancelable navigation.', 'InvalidStateError');
      s.interception = 'intercepted';
      if (precommit) (s.beforeCommit ||= []).push(precommit);
      if (handler) s.handlers.push(handler);
      if (focusReset !== undefined) s.focusReset = focusReset;
      if (scroll !== undefined) s.scroll = scroll;
    }
    scroll() {
      const s = evOf(this, "execute 'scroll'");
      sharedChecks(this, s, 'scroll');
      if (s.interception === 'none') throw domErr('intercept() must be called before scroll()', 'InvalidStateError');
      if (s.interception === 'intercepted') throw domErr('scroll() may only be called once the navigation has committed', 'InvalidStateError');
      if (s.interception === 'scrolled' || s.interception === 'finished') throw domErr('The navigation already finished scrolling.', 'InvalidStateError');
      processScroll(this, s);
    }
  }
  function sharedChecks(ev, s, what) {
    if (!N.navActive()) throw domErr(`Failed to execute '${what}' on 'NavigateEvent': The document is not fully active.`, 'InvalidStateError');
    if (!ev.isTrusted) throw domErr(`Failed to execute '${what}' on 'NavigateEvent': The event is not trusted.`, 'SecurityError');
    if (ev.defaultPrevented) throw domErr(`Failed to execute '${what}' on 'NavigateEvent': The navigation was already canceled.`, 'InvalidStateError');
  }
  const precommitEvents = new WeakMap();
  function pendingEvent(controller, method) {
    const event = precommitEvents.get(controller);
    if (!event) throw new TypeError('Illegal invocation');
    const s = evState.get(event);
    sharedChecks(event, s, method);
    if (s.interception !== 'intercepted') throw domErr('The navigation is no longer awaiting commit.', 'InvalidStateError');
    return s;
  }
  class NavigationPrecommitController {
    constructor(k, event) {
      if (k !== KEY) illegal();
      precommitEvents.set(this, event);
    }
    addHandler(handler) {
      if (typeof handler !== 'function') throw new TypeError('A navigation handler must be a function.');
      pendingEvent(this, 'addHandler').handlers.push(handler);
    }
    redirect(url, options = undefined) {
      if (arguments.length < 1) throw new TypeError('A redirect URL is required.');
      const raw = String(url);
      options = optionsDict(options, 'redirect');
      const history = enumMember(options.history, ['auto', 'push', 'replace'], 'history', 'NavigationNavigateOptions');
      const info = options.info, state = options.state;
      const s = pendingEvent(this, 'redirect');
      if (s.navigationType !== 'push' && s.navigationType !== 'replace') throw domErr('Only push and replace navigations can redirect.', 'InvalidStateError');
      const target = N.navRedirectURL(raw);
      if (history === 'push' || history === 'replace') s.navigationType = history;
      const dest = destOf(s.destination);
      if (state !== undefined) {
        dest.state = clone(state);
        dest.hasState = true;
        if (nav.ongoingTracker) {
          nav.ongoingTracker.state = dest.state;
          nav.ongoingTracker.hasState = true;
        }
      }
      dest.url = target;
      s.redirected = true;
      if (info !== undefined) s.info = info;
    }
  }
  tag(NavigationPrecommitController, 'NavigationPrecommitController');

  // "process scroll behavior": scroll to the fragment, or to the top.
  function processScroll(ev, s) {
    s.interception = 'scrolled';
    if (s.navigationType === 'traverse' || s.navigationType === 'reload') return;
    const url = s.destination.url;
    const hash = url.indexOf('#');
    const id = hash >= 0 ? decodeURIComponent(url.slice(hash + 1)) : '';
    const el = id && (G.document.getElementById(id) || G.document.getElementsByName(id)[0]);
    if (el && typeof el.scrollIntoView === 'function') el.scrollIntoView();
    else if (!id && typeof G.scrollTo === 'function') G.scrollTo(0, 0);
  }
  // "potentially process scroll behavior" and "finish" a NavigateEvent.
  function finishEvent(ev, didFulfill) {
    const s = evState.get(ev);
    if (s.interception === 'intercepted' || s.interception === 'none') return;
    if (s.interception === 'committed' && didFulfill && s.scroll !== 'manual') processScroll(ev, s);
    s.interception = 'finished';
  }
  tag(NavigateEvent, 'NavigateEvent');

  // ---------------------------------------------------------------- NavigationCurrentEntryChangeEvent
  const cecState = new WeakMap();
  class NavigationCurrentEntryChangeEvent extends Event_ {
    constructor(type, init) {
      if (arguments.length < 2) throw new TypeError(`Failed to construct 'NavigationCurrentEntryChangeEvent': 2 arguments required, but only ${arguments.length} present.`);
      if (!isObject(init) || !entryInfo.has(init.from)) throw new TypeError("Failed to construct 'NavigationCurrentEntryChangeEvent': Failed to read the 'from' property from 'NavigationCurrentEntryChangeEventInit': Required member is undefined or not a NavigationHistoryEntry.");
      const t = init.navigationType;
      const navigationType = t === undefined || t === null ? null : enumMember(t, navTypes, 'navigationType', 'NavigationCurrentEntryChangeEventInit');
      super(type, init);
      cecState.set(this, { from: init.from, navigationType });
    }
    get navigationType() { const s = cecState.get(this); if (!s) throw new TypeError('Illegal invocation'); return s.navigationType; }
    get from() { const s = cecState.get(this); if (!s) throw new TypeError('Illegal invocation'); return s.from; }
  }
  tag(NavigationCurrentEntryChangeEvent, 'NavigationCurrentEntryChangeEvent');

  // ---------------------------------------------------------------- NavigationTransition, NavigationActivation
  const transState = new WeakMap();
  class NavigationTransition {
    constructor(k, s) { if (k !== KEY) illegal(); transState.set(this, s); }
    get navigationType() { return transState.get(this).navigationType; }
    get from() { return transState.get(this).from; }
    get finished() { return transState.get(this).finished; }
    get committed() { return transState.get(this).committed; }
  }
  tag(NavigationTransition, 'NavigationTransition');
  const actState = new WeakMap();
  class NavigationActivation {
    constructor(k, s) { if (k !== KEY) illegal(); actState.set(this, s); }
    get from() { return actState.get(this).from; }
    get entry() { return actState.get(this).entry; }
    get navigationType() { return actState.get(this).navigationType; }
  }
  tag(NavigationActivation, 'NavigationActivation');

  // ---------------------------------------------------------------- Navigation
  const nav = {
    cache: new Map(), // entry id -> NavigationHistoryEntry
    ongoingEvent: null,
    ongoingTracker: null,
    upcomingNonTraverse: null,
    upcomingTraverse: new Map(), // key -> tracker
    transition: null,
    activation: undefined,
  };
  const entryFor = (info) => {
    if (!info) return null;
    let e = nav.cache.get(info.id);
    if (!e) {
      e = new NavigationHistoryEntry(KEY, info);
      nav.cache.set(info.id, e);
    }
    return e;
  };
  const entryById = (id) => (id === null || id === undefined ? null : nav.cache.get(id) || entryFor(N.navEntry(id)));
  const currentEntry = () => entryById(N.navCurrentId());

  // API method trackers
  function makeTracker(info, state, hasState) {
    const t = { key: null, info, state, hasState, committedTo: null };
    t.committed = new Promise((res, rej) => { t.cRes = res; t.cRej = rej; });
    t.finished = new Promise((res, rej) => { t.fRes = res; t.fRej = rej; });
    t.finished.catch(() => {}); // mark as handled
    return t;
  }
  function cleanUp(t) {
    if (nav.ongoingTracker === t) nav.ongoingTracker = null;
    else if (t.key !== null && nav.upcomingTraverse.get(t.key) === t) nav.upcomingTraverse.delete(t.key);
  }
  function notifyCommitted(t, nhe) {
    t.committedTo = nhe;
    if (t.hasState && nhe) N.navSetState(entryInfo.get(nhe).id, t.state);
    t.cRes(nhe);
  }
  function resolveFinished(t) { t.fRes(t.committedTo); cleanUp(t); }
  function rejectFinished(t, e) { t.cRej(e); t.fRej(e); cleanUp(t); }
  const result = (t) => ({ committed: t.committed, finished: t.finished });
  function earlyError(e) {
    const committed = Promise.reject(e), finished = Promise.reject(e);
    finished.catch(() => {});
    return { committed, finished };
  }

  function errorEvent(error) {
    let stack = '', message = '';
    try { message = String(error); } catch (_) {}
    try {
      const value = isObject(error) && error.stack;
      if (typeof value === 'string') stack = value;
    } catch (_) {}
    return new ErrorEvent_('navigateerror', { ...N.navErrorInit(stack), error, message });
  }

  // A History API call can be observed for the first time *after*
  // pushState or replaceState returns. Preserve both reaction turns of
  // Promise.all(...).then(...), without constructing the event graph.
  let unobserved;
  function startUnobserved(sameDocument) {
    const token = unobserved = {};
    if (sameDocument) queueMicrotask_(() => {
      if (unobserved !== token) return;
      queueMicrotask_(() => {
        if (unobserved !== token) return;
        unobserved = null;
        if (N.navObserved && N.navActive()) fire(navigation, new Event_('navigatesuccess'));
      });
    });
  }

  // "abort the ongoing navigation"
  function abortOngoing(error) {
    if (unobserved) {
      unobserved = null;
      if (N.navObserved) fire(navigation, errorEvent(domErr('Navigation was aborted', 'AbortError')));
      return;
    }
    const ev = nav.ongoingEvent;
    if (!ev) return;
    const s = evState.get(ev);
    // An explicitly rejected undefined is the rejection reason.
    if (arguments.length === 0) error = domErr('Navigation was aborted', 'AbortError');
    if (s.dispatching) {
      s.abortedInDispatch = true;
      N.navCancelEvent(ev);
    }
    const tracker = nav.ongoingTracker, transition = nav.transition;
    nav.ongoingEvent = nav.ongoingTracker = null;
    s.interception = 'finished';
    s.beforeCommit = s.afterCommit = null;
    s.controller.abort(error);
    fire(navigation, errorEvent(error));
    if (tracker) rejectFinished(tracker, error);
    if (transition) {
      const t = transState.get(transition);
      t.rejectCommitted(error);
      t.rejectFinished(error);
      if (transition === nav.transition) nav.transition = null;
    }
  }

  // Reserve the incoming call before firing any abort handlers. A
  // listener starting a different navigation must not claim its promises.
  function takeTracker(destKey) {
    if (destKey !== null) {
      const t = nav.upcomingTraverse.get(destKey);
      if (t) {
        nav.upcomingTraverse.delete(destKey);
        t.key = null;
      }
      return t || null;
    }
    const t = nav.upcomingNonTraverse;
    nav.upcomingNonTraverse = null;
    return t;
  }

  // Invoke all callbacks now, even if an earlier one throws. Only
  // commit waits for their results. A controller is passed solely to
  // precommit handlers.
  function invokeHandlers(handlers, controller) {
    const promises = [];
    for (const handler of handlers) {
      try {
        promises.push(Promise.resolve(controller ? handler(controller) : handler()));
      } catch (e) {
        promises.push(Promise.reject(e));
      }
    }
    if (!promises.length) promises.push(Promise.resolve());
    return Promise.all(promises);
  }

  // N.navFire(p) is the "inner navigate event firing algorithm". p comes
  // from navigation.go (fireNavigate). It returns whether the navigation
  // goes on as usual.
  N.navFire = function (p) {
    if (typeof p === 'boolean') {
      startUnobserved(p);
      return true;
    }
    const destEntry = p.type === 'traverse' ? entryById(p.destId) : null;
    const tracker = takeTracker(destEntry ? destEntry.key : null);
    while (unobserved || nav.ongoingEvent) abortOngoing();
    nav.ongoingTracker = tracker;
    const destination = new NavigationDestination(KEY, {
      url: p.url, entry: destEntry, sameDocument: !!p.sameDocument, state: p.state, hasState: !!p.hasState,
    });
    const controller = new AbortController_();
    let formData = null;
    if (p.formData) {
      formData = new FormData_();
      for (const [name, value] of p.formData) formData.append(name, value);
    }
    const event = new NavigateEvent('navigate', {
      cancelable: !!p.cancelable, navigationType: p.type, destination, signal: controller.signal,
      canIntercept: !!p.canIntercept, userInitiated: !!p.userInitiated, hashChange: !!p.hashChange,
      formData, info: tracker ? tracker.info : undefined, sourceElement: p.source || null,
    });
    const s = evState.get(event);
    s.controller = controller;
    nav.ongoingEvent = event;
    s.dispatching = true;
    let notCanceled;
    try {
      notCanceled = fire(navigation, event);
    } finally {
      s.dispatching = false;
    }
    if (!notCanceled || s.abortedInDispatch || event.defaultPrevented) {
      if (!controller.signal.aborted && nav.ongoingEvent === event) abortOngoing();
      return false;
    }
    const intercepted = s.interception !== 'none';
    if (!intercepted && !p.sameDocument) {
      if (tracker) cleanUp(tracker);
      return true;
    }

    let transition, t;
    function active() {
      return nav.ongoingEvent === event && !controller.signal.aborted && N.navActive();
    }
    function fail(reason) {
      if (!active()) return;
      finishEvent(event, false);
      abortOngoing(reason);
    }
    function afterCommit() {
      s.afterCommit = null;
      const handlers = s.handlers;
      s.handlers = null;
      invokeHandlers(handlers).then(() => {
        if (!active()) return;
        nav.ongoingEvent = null;
        finishEvent(event, true);
        if (tracker) resolveFinished(tracker);
        fire(navigation, new Event_('navigatesuccess'));
        if (transition) {
          t.resolveFinished();
          if (nav.transition === transition) nav.transition = null;
        }
      }, fail);
    }
    if (!intercepted) {
      afterCommit();
      return true;
    }

    t = { navigationType: p.type, from: currentEntry() };
    t.finished = new Promise((res, rej) => { t.resolveFinished = res; t.rejectFinished = rej; });
    t.committed = new Promise((res, rej) => { t.resolveCommitted = res; t.rejectCommitted = rej; });
    t.finished.catch(() => {});
    t.committed.catch(() => {});
    nav.transition = transition = new NavigationTransition(KEY, t);

    function commit() {
      if (!active()) return;
      s.interception = 'committed';
      // History notifies us after currententrychange, before popstate.
      s.afterCommit = afterCommit;
      const dest = destOf(destination);
      const ok = s.redirected ? p.commit(dest.url, s.navigationType, dest.state, tracker && dest.hasState) : p.commit();
      if (!ok) {
        if (active()) abortOngoing();
        return;
      }
      t.resolveCommitted();
      if (s.afterCommit && active()) afterCommit();
    }

    if (s.beforeCommit) {
      const handlers = s.beforeCommit;
      s.beforeCommit = null;
      invokeHandlers(handlers, new NavigationPrecommitController(KEY, event)).then(commit, fail);
    } else {
      commit();
    }
    return false;
  };

  // N.navEntriesChanged(type, fromInfo, disposedIds) is "update the
  // navigation API entries for a same-document navigation", after Go
  // changed the entry list.
  N.navEntriesChanged = function (type, fromInfo, disposedIds) {
    const event = nav.ongoingEvent;
    if (type === 'dispose') {
      // A push in another frame can remove a destination while a
      // traversal is waiting on its precommit handlers.
      if (event && event.navigationType === 'traverse' && disposedIds.includes(event.destination.id)) abortOngoing();
    } else {
      const from = fromInfo ? entryFor(fromInfo) : null;
      if (nav.ongoingTracker) notifyCommitted(nav.ongoingTracker, currentEntry());
      if (from) {
        fire(navigation, new NavigationCurrentEntryChangeEvent('currententrychange', { navigationType: type, from }));
      }
      if (event && event === nav.ongoingEvent) evState.get(event).afterCommit?.();
    }
    for (const id of disposedIds || []) {
      const e = nav.cache.get(id);
      if (e) {
        nav.cache.delete(id);
        fire(e, new Event_('dispose'));
      }
    }
  };

  N.navAbortOngoing = function (onlyIntercepted, disposing) {
    if (disposing) {
      // The traversal task will be discarded along with its document.
      // Reject both promises without firing an event that never started.
      for (const tracker of nav.upcomingTraverse.values()) {
        rejectFinished(tracker, domErr('Navigation was aborted', 'AbortError'));
      }
    }
    if (!onlyIntercepted || (nav.ongoingEvent && evState.get(nav.ongoingEvent).interception !== 'none')) abortOngoing();
  };

  const optionsDict = (options, method) => {
    if (options === undefined || options === null) return {};
    if (!isObject(options)) throw new TypeError(`Failed to execute '${method}' on 'Navigation': The provided value is not of type 'Navigation${method === 'reload' ? 'Reload' : method === 'navigate' ? 'Navigate' : ''}Options'.`);
    return options;
  };

  class Navigation extends EventTarget {
    constructor(k) {
      if (k !== KEY) illegal();
      super();
    }
    entries() {
      if (!N.navActive()) return [];
      return N.navEntries().map(entryFor);
    }
    get currentEntry() { return N.navActive() ? currentEntry() : null; }
    updateCurrentEntry(options) {
      const what = "Failed to execute 'updateCurrentEntry' on 'Navigation': ";
      if (!isObject(options)) throw new TypeError(what + "1 argument required, but only 0 present.");
      if (options.state === undefined) throw new TypeError(what + "Failed to read the 'state' property from 'NavigationUpdateCurrentEntryOptions': Required member is undefined.");
      const current = currentEntry();
      if (!current) throw domErr(what + 'There is no current entry.', 'InvalidStateError');
      const serialized = clone(options.state);
      N.navSetState(entryInfo.get(current).id, serialized);
      fire(this, new NavigationCurrentEntryChangeEvent('currententrychange', { navigationType: null, from: current }));
    }
    get transition() { return nav.transition; }
    get activation() {
      if (nav.activation === undefined) {
        const entry = currentEntry();
        nav.activation = entry ? new NavigationActivation(KEY, { entry, from: null, navigationType: loadType }) : null;
      }
      return nav.activation;
    }
    get canGoBack() { return N.navActive() && N.navCanGo(-1); }
    get canGoForward() { return N.navActive() && N.navCanGo(1); }
    navigate(url, options = undefined) {
      options = optionsDict(options, 'navigate');
      const history = options.history === undefined ? 'auto' : String(options.history);
      if (!['auto', 'push', 'replace'].includes(history)) throw new TypeError(`Failed to execute 'navigate' on 'Navigation': Failed to read the 'history' property from 'NavigationNavigateOptions': The provided value '${history}' is not a valid enum value of type NavigationHistoryBehavior.`);
      let target;
      try {
        target = new URL(String(url), G.document.baseURI);
      } catch (e) {
        return earlyError(domErr(`Failed to execute 'navigate' on 'Navigation': Invalid URL '${url}'.`, 'SyntaxError'));
      }
      if (target.protocol === 'javascript:') {
        return earlyError(domErr("Navigation.navigate() does not support javascript: URLs.", 'NotSupportedError'));
      }
      if (history === 'push' && G.document.URL === 'about:blank' && N.navEntries().length === 0) {
        return earlyError(domErr("The initial about:blank document only allows a replace navigation.", 'NotSupportedError'));
      }
      let state, hasState = false;
      if ('state' in options && options.state !== undefined) {
        try {
          state = clone(options.state);
          hasState = true;
        } catch (e) {
          return earlyError(e);
        }
      }
      if (!N.navActive()) return earlyError(domErr("Failed to execute 'navigate' on 'Navigation': The document is not fully active.", 'InvalidStateError'));
      const tracker = makeTracker(options.info, state, hasState);
      nav.upcomingNonTraverse = tracker;
      let href = target.href;
      if (String(url).trim().endsWith('#') && !href.endsWith('#')) href += '#';
      const disabled = N.navNavigate(href, history, state, hasState);
      if (nav.upcomingNonTraverse === tracker) {
        nav.upcomingNonTraverse = null;
        if (disabled) return result(tracker);
        return earlyError(domErr('Navigation was aborted', 'AbortError'));
      }
      return result(tracker);
    }
    reload(options = undefined) {
      options = optionsDict(options, 'reload');
      let state, hasState = false;
      if ('state' in options && options.state !== undefined) {
        try {
          state = clone(options.state);
          hasState = true;
        } catch (e) {
          return earlyError(e);
        }
      }
      if (!N.navActive()) return earlyError(domErr("Failed to execute 'reload' on 'Navigation': The document is not fully active.", 'InvalidStateError'));
      const tracker = makeTracker(options.info, state, hasState);
      nav.upcomingNonTraverse = tracker;
      N.navReload(state, hasState);
      if (nav.upcomingNonTraverse === tracker) {
        nav.upcomingNonTraverse = null;
        return earlyError(domErr('Navigation was aborted', 'AbortError'));
      }
      return result(tracker);
    }
    traverseTo(key, options = undefined) {
      options = optionsDict(options, 'traverseTo');
      key = String(key);
      if (!N.navActive()) return earlyError(domErr("Failed to execute 'traverseTo' on 'Navigation': The document is not fully active.", 'InvalidStateError'));
      const current = currentEntry();
      if (!current) return earlyError(domErr("Failed to execute 'traverseTo' on 'Navigation': There is no current entry.", 'InvalidStateError'));
      return performTraversal(key, options.info, current);
    }
    back(options = undefined) {
      options = optionsDict(options, 'back');
      const current = N.navActive() ? currentEntry() : null;
      if (!current || current.index <= 0) return earlyError(domErr("Failed to execute 'back' on 'Navigation': Cannot go back.", 'InvalidStateError'));
      return performTraversal(this.entries()[current.index - 1].key, options.info, current);
    }
    forward(options = undefined) {
      options = optionsDict(options, 'forward');
      const current = N.navActive() ? currentEntry() : null;
      const list = this.entries();
      if (!current || current.index < 0 || current.index >= list.length - 1) return earlyError(domErr("Failed to execute 'forward' on 'Navigation': Cannot go forward.", 'InvalidStateError'));
      return performTraversal(list[current.index + 1].key, options.info, current);
    }
  }
  function performTraversal(key, info, current) {
    if (current.key === key) {
      return { committed: Promise.resolve(current), finished: Promise.resolve(current) };
    }
    const existing = nav.upcomingTraverse.get(key);
    if (existing) return result(existing);
    if (!N.navEntries().some((e) => e.key === key)) {
      return earlyError(domErr('Invalid key', 'InvalidStateError'));
    }
    const tracker = makeTracker(info, undefined, false);
    tracker.key = key;
    nav.upcomingTraverse.set(key, tracker);
    N.navTraverseTo(key, () => {
      if (nav.upcomingTraverse.get(key) !== tracker) return;
      const entry = currentEntry();
      if (entry && entry.key === key) {
        notifyCommitted(tracker, entry);
        resolveFinished(tracker);
      } else {
        rejectFinished(tracker, domErr('The entry is no longer in the history.', 'AbortError'));
      }
    });
    return result(tracker);
  }
  handlers(Navigation.prototype, ['navigate', 'navigatesuccess', 'navigateerror', 'currententrychange']);
  tag(Navigation, 'Navigation');

  const loadType = N.navLoadType();
  const navigation = new Navigation(KEY);
  let replaced;
  N.navObserved = false;
  Object.defineProperty(G, 'navigation', {
    get: function navigation_() {
      if (replaced !== undefined) return replaced.v;
      if (!N.navObserved) N.navObserved = true;
      return navigation;
    },
    set: function navigation_(v) { replaced = { v }; },
    configurable: true, enumerable: true,
  });
  for (const [name, cls] of [['Navigation', Navigation], ['NavigationHistoryEntry', NavigationHistoryEntry],
    ['NavigationPrecommitController', NavigationPrecommitController],
    ['NavigationDestination', NavigationDestination], ['NavigateEvent', NavigateEvent],
    ['NavigationTransition', NavigationTransition], ['NavigationActivation', NavigationActivation],
    ['NavigationCurrentEntryChangeEvent', NavigationCurrentEntryChangeEvent]]) {
    define(G, name, cls);
  }
})
