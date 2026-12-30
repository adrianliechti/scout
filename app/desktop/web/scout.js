import { Page, zoomLevels } from './page.js';
import { omnibar } from './omnibar.js';
import { findbar } from './findbar.js';

const byId = id => document.getElementById(id);
const clone = id => byId(id).content.firstElementChild.cloneNode(true);
const strip = byId('tabs'), address = byId('address');
const windowID = document.body.dataset.window;
// A private window's pages keep nothing on disk and stay out of History.
const privateWindow = document.body.dataset.private === 'true';
const mac = navigator.platform.startsWith('Mac');
// The History page shows in place of the page of a tab at this address.
const historyURL = 'scout://history';
const tabs = [];
const closed = []; // the tabs closed, to reopen: { url, sandbox, at }
const darkMode = matchMedia('(prefers-color-scheme: dark)');
darkMode.addEventListener('change', e => {
  for (const tab of tabs) tab.send('appearance', { Dark: e.matches });
});
let active, dragging, serial = 0;
// The page zoom of each site (host) other than 100%, which its tabs share,
// as browsers keep it.
const zooms = new Map();
const site = url => { try { return new URL(url).host; } catch { return ''; } };

class Tab {
  constructor(text, useNewTabPage, origin, sandbox) {
    this.origin = origin; // of the page that opens it, '' for the user
    this.sandbox = sandbox; // from that page: the tab keeps it, whatever it shows
    this.item = clone('tab');
    this.button = this.item.querySelector('[role=tab]');
    this.panel = clone('panel');
    this.panel.id = 'page-' + ++serial;
    this.button.id = 'tab-' + serial;
    this.button.setAttribute('aria-controls', this.panel.id);
    this.panel.setAttribute('aria-labelledby', this.button.id);
    this.panel.inert = true; // until activated
    this.button.setAttribute('aria-selected', 'false');
    this.button.tabIndex = -1;
    this.button.onclick = () => activate(this);
    this.closeButton = this.item.querySelector('.close');
    this.closeButton.onclick = () => closeTab(this);
    this.item.onauxclick = e => { if (e.button === 1) closeTab(this); };
    this.button.onkeydown = e => {
      let i = tabs.indexOf(this);
      switch (e.key) {
        case 'ArrowLeft': i--; break;
        case 'ArrowRight': i++; break;
        case 'Home': i = 0; break;
        case 'End': i = tabs.length - 1; break;
        case 'Delete': closeTab(this); active.button.focus(); return;
        default: return;
      }
      e.preventDefault();
      activate(tabs[(i + tabs.length) % tabs.length]);
      active.button.focus();
    };
    this.item.ondragstart = e => {
      dragging = this;
      e.dataTransfer.setData('text/plain', this.button.id);
      e.dataTransfer.effectAllowed = 'move';
      this.item.classList.add('dragging');
    };
    this.item.ondragend = () => {
      dragging = null;
      this.item.classList.remove('dragging');
    };
    this.page = new Page(this.panel, (type, data) => this.send(type, data));
    this.page.onzoom = step => zoom(this, step);
    this.page.onfullscreen = on => {
      if (this !== active) return;
      document.body.classList.toggle('fullscreen', on);
      if (on) {
        bar.dismiss();
        this.page.view.focus({ preventScroll: true });
      }
    };
    // The start page needs no load, so a new tab is free for the History
    // page at once.
    this.location({ URL: text, Title: '', Loading: !!text });
    this.connect(text, useNewTabPage);
  }

  // open shows a URL that the tab's page opens: in the tab that it opened
  // for the same window before, or in a new one. Only the tab in front
  // brings another there.
  open({ URL: url, Background: background, Origin: origin, Sandbox: sandbox, Window: number }) {
    const shown = number && tabs.find(t => t.opener === this && t.number === number);
    if (!shown) {
      newTab(url, { background, opener: this, origin, sandbox }).number = number;
      return;
    }
    shown.send('open-here', { Text: url, Origin: origin, Sandbox: sandbox });
    if (this === active) activate(shown);
  }

  connect(text, useNewTabPage = false) {
    for (const t of tabs) if (t.opener === this) t.number = 0; // (a new page counts its windows anew)
    this.retryURL = null;
    this.panel.querySelector('[role=alert]').hidden = true;
    finder.end(this);
    this.page.reset();
    const ws = this.socket = new WebSocket('ws://' + location.host + '/tab?window=' + encodeURIComponent(windowID));
    ws.binaryType = 'arraybuffer';
    const pending = this.pending = [];
    ws.onopen = () => {
      this.send('open', { Text: text, NewTab: useNewTabPage, Origin: this.origin, Sandbox: this.sandbox, Dark: darkMode.matches, Hidden: this.hidden(), ...this.page.size() });
      for (const msg of pending) ws.send(msg);
      this.pending = null;
    };
    ws.onmessage = e => {
      if (typeof e.data !== 'string') return this.page.apply(e.data);
      const { Type, Data } = JSON.parse(e.data);
      switch (Type) {
        case 'location': this.location(Data); break;
        case 'suggestions': if (this === active) bar.show(Data); break;
        case 'open': this.open(Data); break;
        case 'command': command(Data); break;
        case 'history-page-menu': this.history?.contentWindow.menuCommand?.(Data); break;
        case 'inspect': if (!this.inspector) this.toggleInspector(); break;
        case 'hover':
          this.page.view.style.cursor = Data.Cursor;
          this.panel.querySelector('output').textContent = Data.Link;
          break;
        case 'devtools': this.inspector?.contentWindow.receive?.(Data); break;
        case 'highlight': this.page.highlight(Data); break;
        case 'find': finder.found(this, Data); break;
        case 'picking': this.page.view.classList.toggle('picking', Data); break;
      }
    };
    ws.onclose = () => {
      if (ws !== this.socket) return;
      this.page.setFullscreen(false);
      if (this === active) bar.dismiss();
      if (this.inspector) this.toggleInspector();
      finder.end(this);
      this.retryURL = this.submitted ?? this.loc.URL;
      this.location({ ...this.loc, Back: false, Forward: false, Loading: false });
      this.showHistory(false);
      const error = this.panel.querySelector('[role=alert]');
      error.hidden = false;
      error.querySelector('button').onclick = () => this.send('reload');
    };
  }

  // hidden reports whether the tab's page is out of sight: in a tab not
  // shown, or one that shows the History page in its place.
  hidden() {
    return this !== active || document.hidden || !!this.history;
  }

  // (Before the socket, open tells the page what it needs.)
  send(Type, data) {
    if (this.socket?.readyState === WebSocket.CLOSED && ['reload', 'navigate', 'home'].includes(Type)) {
      const text = Type === 'reload' ? this.retryURL ?? this.submitted ?? this.loc.URL : data?.Text ?? '';
      this.origin = '';
      this.location({ URL: text, Title: '', Loading: !!text });
      this.connect(text);
      // The desktop resolves the configured home page on the new socket.
      if (Type !== 'home') return;
    }
    const msg = JSON.stringify({ Type, ...data });
    if (this.socket?.readyState === WebSocket.OPEN) this.socket.send(msg);
    else if (this.socket?.readyState === WebSocket.CONNECTING) this.pending.push(msg);
  }

  location(loc) {
    if (loc.URL !== this.loc?.URL || !loc.Loading) this.submitted = null;
    this.loc = loc;
    this.title = loc.Title || loc.URL || 'New Tab';
    this.button.title = this.title;
    this.button.querySelector('span').textContent = this.title;
    this.item.classList.toggle('loading', loc.Loading);
    const img = this.button.querySelector('img');
    img.hidden = !loc.Icon;
    if (loc.Icon) img.src = loc.Icon;
    this.button.querySelector('svg').style.display = loc.Icon ? 'none' : '';
    const loaded = this.loading && !loc.Loading;
    this.loading = loc.Loading;
    if (loc.URL === historyURL) {
      if (!this.history) this.showHistory(true);
      else if (loaded) this.history.contentWindow.refresh?.();
    } else if (this.history && (loc.URL || !loc.Loading)) {
      // (a new tab's page is blank until the History page's address shows)
      this.showHistory(false);
    }
    // Another document ends the pinch; another site has its own zoom.
    const doc = loc.URL.split('#')[0];
    if (doc !== this.doc) {
      this.doc = doc;
      this.site = site(loc.URL);
      this.page.unpinch();
      this.page.setZoom(zooms.get(this.site) ?? 1);
    }
    if (this === active) toolbar();
  }

  // showHistory shows the History page in place of the tab's page, or the
  // page again. The page stops painting meanwhile.
  showHistory(on) {
    if (on === !!this.history) return;
    if (on) {
      finder.end(this); // (it has a search of its own)
      const frame = this.history = document.createElement('iframe');
      frame.className = 'history';
      frame.title = 'History';
      frame.src = '/history.html' + (privateWindow ? '?private' : '');
      // Its links open here, or with background in a tab behind this one.
      frame.open = (url, background) => {
        if (background) newTab(url, { background: true, opener: this });
        else this.send('navigate', { Text: url });
      };
      // The native menu of its rows: for the pages at urls, or for days.
      // The choice comes back as a history-page-menu message.
      frame.menu = urls => this.send('history-page-menu', { Text: urls.join('\n') });
      frame.onload = () => {
        frame.contentWindow.addEventListener('keydown', shortcut, true);
        if (this.clearing) this.clearHistory();
        if (this === active && document.activeElement !== address) this.focus();
      };
      this.panel.querySelector('.viewport').after(frame);
    } else {
      this.history.remove();
      this.history = null;
      this.clearing = false;
    }
    this.panel.classList.toggle('showing-history', on);
    this.send('hidden', { Hidden: this.hidden() });
    if (this === active && document.activeElement !== address) this.focus();
  }

  // focus focuses what the tab shows: its page, or the History page.
  // Until the History page has loaded its frame holds the focus, and passes
  // it to the search field once it has.
  focus() {
    const search = this.history?.contentWindow?.focusSearch;
    if (search) search();
    else (this.history ?? this.page.view).focus({ preventScroll: true });
  }

  // clearHistory has the History page ask whether to, once it has loaded.
  clearHistory() {
    const clear = this.history?.contentWindow.clearHistory;
    this.clearing = !clear;
    clear?.();
  }

  // The console is a panel of the inspector.
  openConsole() {
    if (this.inspector) this.inspector.contentWindow.focusConsole?.();
    else this.toggleInspector('console');
  }

  toggleInspector(panel) {
    if (this.inspector) {
      this.send('disconnect');
      this.inspector.remove();
      this.inspector = null;
      this.page.highlight(null);
      this.page.view.classList.remove('picking');
    } else {
      const frame = this.inspector = document.createElement('iframe');
      frame.className = 'inspector';
      frame.title = 'Scout Web Inspector';
      frame.post = text => this.send('devtools', { Text: text });
      frame.src = '/inspector' + (panel ? '#' + panel : '');
      frame.onload = () => {
        frame.contentWindow.addEventListener('keydown', shortcut, true);
        if (panel === 'console') this.openConsole();
      };
      this.send('connect');
      this.panel.append(frame);
    }
    if (this === active) toolbar();
  }
}

// A tab a page opens goes after its opener and the tabs opened from it
// before, as in Chrome. A background tab opens without switching to it.
function newTab(text, { background = false, opener = null, origin = '', sandbox = '', at = tabs.length } = {}) {
  // A window's first tab and restored tabs already know what to show,
  // including an explicit empty string for the Start Page.
  const tab = new Tab(text ?? '', text == null, origin, sandbox);
  let i = Math.min(at, tabs.length);
  if (opener && tabs.includes(opener)) {
    tab.opener = opener;
    i = tabs.indexOf(opener) + 1;
    while (i < tabs.length && tabs[i].opener === opener) i++;
  }
  strip.insertBefore(tab.item, tabs[i]?.item ?? null);
  tabs.splice(i, 0, tab);
  document.querySelector('main').append(tab.panel);
  if (background) {
    updateCloseButtons();
    return tab;
  }
  activate(tab);
  if (!text) bar.focus(false);
  return tab;
}

function activate(tab) {
  if (active !== tab) {
    if (active) {
      active.page.setFullscreen(false);
      address.blur(); // dismiss suggestions and uncover the old tab
      active.button.setAttribute('aria-selected', 'false');
      active.button.tabIndex = -1;
      active.panel.inert = true;
      active.send('hidden', { Hidden: true });
      resize.disconnect();
    }
    active = tab;
    tab.button.setAttribute('aria-selected', 'true');
    tab.button.tabIndex = 0;
    tab.panel.inert = false;
    tab.send('hidden', { Hidden: tab.hidden() });
    resize.observe(tab.page.view);
  }
  tab.button.scrollIntoView({ block: 'nearest', inline: 'nearest' });
  finder.sync();
  tab.focus();
  toolbar();
}

// openHistory shows the History page: in the tab that shows it already,
// or in place of the start page, or in a new tab, as Chrome does.
function openHistory() {
  const shown = tabs.find(t => t.loc.URL === historyURL);
  if (shown) return activate(shown);
  if (!active.loc.URL && !active.loc.Loading) {
    active.focus(); // out of the address field, which then shows the page
    active.send('navigate', { Text: historyURL });
    return;
  }
  newTab(historyURL);
}

// zoom steps the page zoom of a tab's site through zoomLevels: in (1), out
// (-1), or to the actual size (0), which also ends a pinch.
function zoom(tab, step) {
  const z = tab.page.zoom;
  const next = step === 0 ? 1 : step > 0 ? zoomLevels.find(l => l > z + 1e-6) : zoomLevels.findLast(l => l < z - 1e-6);
  if (step === 0) tab.page.unpinch();
  if (next === undefined || next === z) return;
  if (next === 1) zooms.delete(tab.site);
  else zooms.set(tab.site, next);
  for (const t of tabs) {
    if (t.site === tab.site) t.page.setZoom(next);
  }
  toolbar();
}

// Closing the only start page would just replace it with another one.
// The engine shows an empty address for both it and about:blank.
function canClose(tab) {
  return tabs.length > 1 || !!tab.loc.URL;
}

function updateCloseButtons() {
  for (const tab of tabs) tab.closeButton.hidden = !canClose(tab);
  dispatchEvent(new CustomEvent('shell:command-state', { detail: { command: 'close', enabled: canClose(active) } }));
}

function closeTab(tab) {
  const i = tabs.indexOf(tab);
  if (i < 0 || !canClose(tab)) return;
  if (tab.loc.URL && !privateWindow) {
    closed.push({ url: tab.loc.URL, sandbox: tab.sandbox, at: i });
    if (closed.length > 25) closed.shift();
    updateReopen();
  }
  tabs.splice(i, 1);
  tab.socket.onopen = tab.socket.onmessage = tab.socket.onclose = null;
  tab.socket.close();
  tab.item.remove();
  tab.panel.remove();
  if (active !== tab) return updateCloseButtons();
  if (tabs.length) activate(tabs[i] ?? tabs[i - 1]);
  else newTab('');
}

// reopenTab brings back the tab closed last, where it was. (A private window
// keeps none, as in Chrome.)
function reopenTab() {
  const tab = closed.pop();
  if (!tab) return;
  updateReopen();
  newTab(tab.url, tab);
}

function updateReopen() {
  dispatchEvent(new CustomEvent('shell:command-state', { detail: { command: 'reopen', enabled: closed.length > 0 } }));
}

strip.ondragover = e => {
  if (!dragging) return;
  e.preventDefault();
  e.dataTransfer.dropEffect = 'move';
  const before = tabs.find(t => {
    const r = t.item.getBoundingClientRect();
    return t !== dragging && e.clientX < r.left + r.width / 2;
  });
  tabs.splice(tabs.indexOf(dragging), 1);
  tabs.splice(before ? tabs.indexOf(before) : tabs.length, 0, dragging);
  const next = before?.item ?? null;
  if (dragging.item.nextElementSibling !== next) strip.insertBefore(dragging.item, next);
};
strip.ondrop = e => e.preventDefault();

function toolbar() {
  const loc = active.loc;
  updateCloseButtons();
  const app = privateWindow ? 'Scout Private' : 'Scout';
  document.title = active.title === 'Scout' ? app : active.title + ' – ' + app;
  bar.sync();
  byId('certificate-warning').hidden = !loc.UnverifiedTLS;
  for (const [command, enabled] of [['back', !!loc.Back], ['forward', !!loc.Forward]]) {
    byId(command).disabled = !enabled;
    dispatchEvent(new CustomEvent('shell:command-state', { detail: { command, enabled } }));
  }
  const reload = byId('reload');
  reload.classList.toggle('loading', loc.Loading);
  reload.title = loc.Loading ? 'Stop' : 'Reload';
  reload.setAttribute('aria-label', reload.title);
  byId('inspect').setAttribute('aria-pressed', !!active.inspector);
  const level = byId('zoom'), percent = Math.round(active.page.zoom * 100) + '%';
  level.hidden = active.page.zoom === 1;
  level.textContent = percent;
  level.setAttribute('aria-label', 'Zoom ' + percent + ', reset to actual size');
}

const bar = omnibar(address, {
  send: (type, data) => active.send(type, data),
  current: () => active.submitted ?? active.loc.URL,
  focusPage: () => active.focus(),
  cover: Height => active.send('cover', { Height }),
  open(Text, { tab, background }) {
    if (/^scout:\/\/(settings|preferences)\/?$/i.test(Text)) return command('settings');
    if (tab) return newTab(Text, { background, opener: active });
    active.submitted = Text;
    // A busy page can still be finishing its last task. Acknowledge
    // Enter in this window's turn, before the page receives the request.
    active.location({ ...active.loc, Loading: true });
    active.send('navigate', { Text });
  },
});

const finder = findbar(byId('find'), { active: () => active });

function command(name) {
  switch (name) {
    case 'new': return newTab();
    case 'window': return fetch('/window', { method: 'POST' });
    case 'private-window': return fetch('/window?private', { method: 'POST' });
    case 'close': return closeTab(active);
    case 'reopen': return reopenTab();
    case 'next-tab': case 'previous-tab': {
      const i = tabs.indexOf(active) + (name === 'next-tab' ? 1 : -1);
      return activate(tabs[(i + tabs.length) % tabs.length]);
    }
    case 'address':
      if (active.page.fullscreen) exitFullscreen();
      return bar.focus();
    case 'open-pdf':
      if (!privateWindow) active.send('open-pdf');
      return;
    case 'find': case 'find-next': case 'find-previous':
      if (active.history) return active.focus(); // (its search field)
      if (active.page.fullscreen) exitFullscreen();
      return name === 'find' ? finder.open() : finder.next(name === 'find-previous');
    case 'inspect': return active.toggleInspector();
    case 'console': return active.openConsole();
    case 'history': return openHistory();
    case 'clear-history':
      openHistory();
      return active.clearHistory();
    case 'settings':
      return fetch('/settings/window?window=' + encodeURIComponent(windowID), {
        method: 'POST', body: !privateWindow && /^https?:\/\//i.test(active.loc.URL) ? active.loc.URL : '',
      }).then(async r => { if (!r.ok) alert(await r.text()); });
    case 'zoom-in': return zoom(active, 1);
    case 'zoom-out': return zoom(active, -1);
    case 'actual-size': return zoom(active, 0);
    case 'export-pdf': case 'export-image':
      // (the History page is the window's, not a page to export)
      if (!active.history) active.send('export', { Text: name === 'export-pdf' ? 'pdf' : 'image' });
      return;
    case 'back': case 'forward': case 'reload': case 'stop': case 'home':
      active.send(name);
      active.focus();
      return;
  }
  const tab = /^tab-([1-9])$/.exec(name)?.[1];
  if (tab) activate((tab === '9' ? tabs.at(-1) : tabs[tab - 1]) ?? active);
}

function exitFullscreen() {
  if (!active?.page.fullscreen) return;
  active.send('exit-fullscreen');
  active.page.setFullscreen(false);
}
addEventListener('scout:exit-fullscreen', exitFullscreen);

// The keys are Chrome's, on macOS and on Windows.
function shortcutOf(e) {
  const { altKey: alt, shiftKey: shift, ctrlKey: ctrl, metaKey: meta } = e;
  // (Option with a letter types another character)
  const key = mac && alt && /^Key[A-Z]$/.test(e.code) ? e.code[3].toLowerCase() : e.key.toLowerCase();
  if (ctrl && !meta && !alt) {
    if (key === 'tab') return shift ? 'previous-tab' : 'next-tab';
    if (!shift && key === 'pagedown') return 'next-tab';
    if (!shift && key === 'pageup') return 'previous-tab';
  }
  // On macOS Control with a letter is for the caret in a text field.
  const command = mac ? meta && !ctrl : ctrl && !meta;
  if (!command) {
    if (ctrl || meta) return;
    if (!mac && alt && !shift) return { arrowleft: 'back', arrowright: 'forward', home: 'home', d: 'address' }[key];
    if (alt) return;
    return { f3: shift ? 'find-previous' : 'find-next', f5: 'reload', f6: 'address', f12: 'inspect' }[key];
  }
  if (alt) return mac && !shift ? { arrowleft: 'previous-tab', arrowright: 'next-tab', i: 'inspect', j: 'console', f: 'address' }[key] : undefined;
  if (['=', '+', '-', '0'].includes(key)) return key === '0' ? 'actual-size' : key === '-' ? 'zoom-out' : 'zoom-in';
  if (shift) {
    return { n: 'private-window', t: 'reopen', s: 'export-image', g: 'find-previous', delete: 'clear-history',
      ...(mac ? { h: 'home', backspace: 'clear-history', '[': 'previous-tab', '{': 'previous-tab', ']': 'next-tab', '}': 'next-tab' }
        : { i: 'inspect', j: 'console' }) }[key];
  }
  if (/^[1-9]$/.test(key)) return 'tab-' + key;
  return { t: 'new', n: 'window', w: 'close', l: 'address', o: 'open-pdf', r: 'reload', '[': 'back', ']': 'forward', p: 'export-pdf',
    ',': 'settings', f: 'find', g: 'find-next', ...(mac ? { y: 'history' } : { h: 'history', k: 'address', e: 'address', f4: 'close' }) }[key];
}

function shortcut(e) {
  if (e.key === 'Escape' && active?.page.fullscreen) {
    e.preventDefault();
    exitFullscreen();
    return;
  }
  const name = shortcutOf(e);
  // (the inspector searches its elements)
  if (!name || name.startsWith('find') && e.view !== window && e.view === active?.inspector?.contentWindow) return;
  e.preventDefault();
  command(name);
}

for (const button of document.querySelectorAll('header > button, nav > button')) {
  button.onclick = () => command(button.id === 'reload' && active.loc.Loading ? 'stop' : button.id);
}
byId('zoom').onclick = () => command('actual-size');

// Back and Forward list where they go on a right-click or a long press,
// as in Chrome; a long press takes the click that ends it.
for (const id of ['back', 'forward']) {
  const button = byId(id);
  let timer, pressed = false;
  const menu = () => active.send('history-menu', { Text: id });
  button.oncontextmenu = e => {
    e.preventDefault();
    if (!button.disabled) menu();
  };
  button.onpointerdown = e => {
    if (e.button !== 0) return;
    pressed = false;
    clearTimeout(timer);
    timer = setTimeout(() => { pressed = true; menu(); }, 500);
  };
  button.onpointerup = button.onpointerleave = () => clearTimeout(timer);
  button.addEventListener('click', e => {
    if (!pressed) return;
    pressed = false;
    e.stopImmediatePropagation();
  }, true);
}
addEventListener('shell:command', e => command(e.detail));
dispatchEvent(new CustomEvent('shell:command-state', { detail: { command: 'open-pdf', enabled: !privateWindow } }));
addEventListener('keydown', shortcut, true);
document.addEventListener('visibilitychange', () => {
  if (document.hidden) active.page.setFullscreen(false);
  active.send('hidden', { Hidden: active.hidden() });
});
const resize = new ResizeObserver(() => active.page.resized());
addEventListener('resize', () => active.page.resized());

// The native View menu can reload the entire window. Keep the open
// addresses and zoom levels for that reload, scoped to this window's
// session.
addEventListener('pagehide', () => {
  sessionStorage.setItem('tabs', JSON.stringify({ urls: tabs.map(t => t.loc.URL), sandboxes: tabs.map(t => t.sandbox), selected: tabs.indexOf(active), zooms: [...zooms], closed }));
});
const saved = JSON.parse(sessionStorage.getItem('tabs'));
if (saved) {
  sessionStorage.removeItem('tabs');
  for (const [s, z] of saved.zooms ?? []) zooms.set(s, z);
  closed.push(...saved.closed ?? []);
  updateReopen();
  saved.urls.forEach((url, i) => newTab(url, { sandbox: saved.sandboxes?.[i] }));
  activate(tabs[saved.selected]);
} else {
  newTab(document.body.dataset.start, { origin: document.body.dataset.origin });
}

// Links opened from another app belong to a regular window. The OS can
// send several at once, even while this window is loading.
if (!privateWindow) {
  let links, retry;
  function connect() {
    links = new WebSocket('ws://' + location.host + '/open-urls?window=' + encodeURIComponent(windowID));
    links.onmessage = e => {
      for (const url of JSON.parse(e.data)) newTab(url);
    };
    links.onclose = () => { retry = setTimeout(connect, 1000); };
  }
  connect();
  addEventListener('pagehide', () => {
    clearTimeout(retry);
    links.onclose = links.onmessage = null;
    links.close();
  });
}
