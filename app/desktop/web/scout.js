import { Page, zoomLevels } from './page.js';
import { omnibar } from './omnibar.js';
import { findbar } from './findbar.js';

// (kept, as some move to another document: scoutFullScreen)
const elements = Object.fromEntries([...document.querySelectorAll('[id]')].map(e => [e.id, e]));
const byId = id => elements[id];
const clone = id => byId(id).content.firstElementChild.cloneNode(true);
const header = document.querySelector('header'), nav = document.querySelector('nav');
const strip = byId('tabs'), address = byId('address'), dropMark = byId('mark');
const windowID = document.body.dataset.window;
const here = '?window=' + encodeURIComponent(windowID);
// A private window's pages keep nothing on disk and stay out of History.
const privateWindow = document.body.dataset.private === 'true';
const mac = navigator.platform.startsWith('Mac');
const historyURL = 'scout://history';
const tabs = [];
const closed = []; // the tabs closed, to reopen: { url, sandbox, at }
const darkMode = matchMedia('(prefers-color-scheme: dark)');
darkMode.addEventListener('change', e => {
  for (const tab of tabs) tab.send('appearance', { Dark: e.matches });
});
let active, dragged, serial = 0;
let titleBar = []; // in macOS full screen, the windows that show the tabs and the toolbar
let tell; // sends the app a message, once the window listens to its own
// The page zoom of each site (host) other than 100%, which its tabs share,
// as browsers keep it.
const zooms = new Map();
const site = url => { try { return new URL(url).host; } catch { return ''; } };

class Tab {
  constructor(text, { useNewTabPage, origin, sandbox, moved }) {
    this.origin = moved?.Origin ?? origin; // of the page that opens it, '' for the user
    this.sandbox = moved?.Sandbox ?? sandbox; // from that page: the tab keeps it, whatever it shows
    this.item = clone('tab');
    this.button = this.item.querySelector('[role=tab]');
    this.panel = clone('panel');
    this.id = String(++serial);
    this.panel.id = 'page-' + this.id;
    this.button.id = 'tab-' + this.id;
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
    this.item.ondragstart = e => startDrag(this, e);
    this.item.ondragend = e => endDrag(this, e);
    this.item.oncontextmenu = e => {
      e.preventDefault();
      tabMenu(this);
    };
    this.page = new Page(this.panel, (type, data) => this.send(type, data));
    this.page.onzoom = step => zoom(this, step);
    this.page.onfullscreen = on => {
      if (this !== active) return;
      document.body.classList.toggle('fullscreen', on);
      nativeBar?.postMessage(on ? 'hide' : 'show');
      if (on) {
        bar.dismiss();
        this.page.view.focus({ preventScroll: true });
      }
    };
    // The start page needs no load, so a new tab is free for the History
    // page at once.
    this.location(moved?.Location ?? { URL: text, Title: '', Loading: !!text });
    this.connect(text, useNewTabPage, moved?.Tab);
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

  // connect opens text in a page of its own, or shows the page of moved, a
  // tab that another window let go of.
  connect(text, useNewTabPage = false, moved = '') {
    for (const t of tabs) if (t.opener === this) t.number = 0; // (a new page counts its windows anew)
    this.retryURL = null;
    this.panel.querySelector('[role=alert]').hidden = true;
    finder.end(this);
    this.page.reset();
    const ws = this.socket = new WebSocket('ws://' + location.host + '/tab' + here);
    ws.binaryType = 'arraybuffer';
    const pending = this.pending = [];
    ws.onopen = () => {
      this.send('open', { Text: text, NewTab: useNewTabPage, Tab: moved, Origin: this.origin, Sandbox: this.sandbox, Dark: darkMode.matches, Hidden: this.hidden(), ...this.page.size() });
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
        case 'left': this.left(Data); break;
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

  // leave lets go of the tab's page for another window to show it, and
  // resolves to what that needs to know (movedTab in windows.go): the ID of
  // the page, and in case there is none, or no longer, its address.
  async leave() {
    const state = { Tab: '', Zoom: this.page.zoom, Origin: this.origin, Sandbox: this.sandbox, Inspector: !!this.inspector };
    finder.end(this);
    this.page.setFullscreen(false);
    if (this.inspector) this.toggleInspector();
    const ws = this.socket;
    if (ws.readyState <= WebSocket.OPEN) {
      state.Tab = await new Promise(resolve => {
        this.left = resolve;
        ws.addEventListener('close', () => resolve(''));
        this.send('leave');
      });
    }
    ws.onclose = ws.onmessage = null;
    state.Location = state.Tab ? this.loc : { URL: this.retryURL ?? this.loc.URL, Title: this.loc.Title, Loading: true };
    return state;
  }

  // hidden reports whether the tab's page is out of sight: in a tab not
  // shown, or one that shows a page of the window in its place.
  hidden() {
    return this !== active || document.hidden || !!this.history;
  }

  // (Before the socket, open tells the page what it needs.)
  send(Type, data) {
    if ((this.moving || this.socket?.readyState === WebSocket.CLOSED) && ['reload', 'navigate', 'home'].includes(Type)) {
      const text = Type === 'reload' ? this.retryURL ?? this.submitted ?? this.loc.URL : data?.Text ?? '';
      // The page already belongs to the other window. Keep a navigation
      // here in a new tab, so it survives the move.
      if (this.moving) {
        const tab = newTab(text, { sandbox: this.sandbox, background: this !== active });
        if (Type === 'home') tab.send('home');
        return;
      }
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
        if (this === active && !bar.focused()) this.focus();
      };
      this.panel.querySelector('.viewport').after(frame);
    } else {
      this.history.remove();
      this.history = null;
      this.clearing = false;
    }
    this.panel.classList.toggle('showing-history', on);
    this.send('hidden', { Hidden: this.hidden() });
    if (this === active && !bar.focused()) this.focus();
  }

  // focus focuses what the tab shows: its page, or the History page.
  // Until the History page has loaded its frame holds the focus, and passes
  // it to the search field once it has.
  focus() {
    if (settings.open) return;
    if (titleBar.length) {
      if (bar.focused()) address.blur(); // (another document's focus doesn't take it)
      nativeBar.postMessage('focus');
    }
    const focus = this.history?.contentWindow?.focusSearch;
    if (focus) focus();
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
// moved is one of another window (Tab.leave).
function newTab(text, { background = false, opener = null, origin = '', sandbox = '', at = tabs.length, moved = null } = {}) {
  if (moved && moved.Zoom !== 1) {
    // Its site keeps the zoom it has in this window, if it has one.
    const host = site(moved.Location.URL);
    if (!zooms.has(host) && !tabs.some(t => t.site === host)) zooms.set(host, moved.Zoom);
  }
  // A window's first tab and restored tabs already know what to show,
  // including an explicit empty string for the Start Page.
  const tab = new Tab(text ?? '', { useNewTabPage: text == null, origin, sandbox, moved });
  let i = Math.min(at, tabs.length);
  if (opener && tabs.includes(opener)) {
    tab.opener = opener;
    i = tabs.indexOf(opener) + 1;
    while (i < tabs.length && tabs[i].opener === opener) i++;
  }
  strip.insertBefore(tab.item, tabs[i]?.item ?? null);
  tabs.splice(i, 0, tab);
  document.querySelector('main').append(tab.panel);
  if (moved?.Inspector) tab.toggleInspector();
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
    if (settings.open) closeSettings(); // e.g. a link opened from another app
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

// Settings belongs to the window. Keep its frame alive between visits so
// closing the dialog cannot cancel a save already in progress.
const settings = byId('settings');
const settingsAddress = /^scout:\/\/(settings|preferences)\/?$/i;
let settingsFrame;

function openSettings() {
  if (settings.open) return;
  exitFullscreen();
  bar.dismiss();
  if (bar.focused()) active.focus();
  if (!settingsFrame) {
    const frame = settingsFrame = document.createElement('iframe');
    frame.title = 'Settings';
    frame.src = '/settings.html' + (privateWindow ? '?private' : '');
    frame.currentPage = currentPage;
    frame.dismiss = closeSettings;
    frame.openTab = url => {
      closeSettings();
      newTab(url, { opener: active });
    };
    frame.onload = () => { if (settings.open) frame.contentWindow.focusSettings?.(); };
    settings.append(frame);
  } else {
    settingsFrame.contentWindow.refresh?.();
  }
  settings.showModal();
  // In macOS full screen these live in separate documents, outside the
  // reach of showModal. Give the keyboard back to the main web view.
  header.inert = nav.inert = true;
  if (titleBar.length) nativeBar.postMessage('focus');
  active.send('cover', { Modal: true });
  updateCloseButtons();
  settingsFrame.contentWindow.focusSettings?.();
}

function closeSettings() {
  if (!settings.open) return;
  const doc = settingsFrame.contentDocument;
  doc?.querySelector('dialog[open]')?.close('cancel');
  doc?.activeElement?.blur(); // commit a homepage edit before hiding the field
  header.inert = nav.inert = false;
  settings.close();
  active.send('cover', { Modal: false });
  updateCloseButtons();
  // close() normally restores focus, for example to an open Find field.
  if (document.activeElement === document.body || document.activeElement === settingsFrame) active.focus();
}

settings.oncancel = e => { e.preventDefault(); closeSettings(); };
settings.onmousedown = e => {
  if (e.target === settings && e.button === 0) {
    e.preventDefault();
    closeSettings();
  }
};

// A private page or a URL containing credentials must never be offered as
// the homepage. Only the page behind this dialog is the current one.
function currentPage() {
  if (privateWindow) return '';
  const url = active.loc.URL;
  try {
    const { protocol, username, password } = new URL(url);
    if (['http:', 'https:'].includes(protocol) && !username && !password) return url;
  } catch {}
  return '';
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
  dispatchEvent(new CustomEvent('shell:command-state', { detail: { command: 'close', enabled: settings.open || canClose(active) } }));
}

function closeTab(tab) {
  const i = tabs.indexOf(tab);
  if (i < 0 || !canClose(tab)) return;
  if (tab.loc.URL && !privateWindow) {
    closed.push({ url: tab.loc.URL, sandbox: tab.sandbox, at: i });
    if (closed.length > 25) closed.shift();
    updateReopen();
  }
  remove(tab);
}

// remove takes a tab out of the window. Another one comes to the front, a new
// one if it was the last.
function remove(tab) {
  const i = tabs.indexOf(tab);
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

// The system drags tabs, also outside of the window. Another window sees one
// come, and if the user drops it there, asks this one for it (give). A tab
// that nobody takes gets a window of its own, where the user dropped it.
const tabType = 'application/x-scout-' + (privateWindow ? 'private-' : '') + 'tab';

// dropPlace returns where among the tabs the one dragged would go, or -1 away
// from the strip. A little below it is close enough.
function dropPlace(e) {
  if (e.target.ownerDocument !== header.ownerDocument || e.clientY > header.offsetHeight + 16) return -1;
  const others = tabs.filter(t => t !== dragged?.tab);
  const at = others.findIndex(t => {
    const r = t.item.getBoundingClientRect();
    return e.clientX < r.left + r.width / 2;
  });
  return at < 0 ? others.length : at;
}

// markPlace shows where a tab of another window would go, or nothing for -1.
function markPlace(at) {
  dropMark.hidden = at < 0;
  if (at < 0) return;
  const next = tabs[at]?.item.getBoundingClientRect(), last = tabs.at(-1).item.getBoundingClientRect();
  dropMark.style.left = (next?.left ?? last.right) + 'px';
}

function listenForTabs(doc) {
  doc.addEventListener('dragover', e => {
    if (!dragged && !e.dataTransfer.types.includes(tabType)) return;
    const at = dropPlace(e);
    if (dragged) dragged.over = at >= 0;
    markPlace(dragged ? -1 : at);
    if (at < 0) return;
    e.preventDefault();
    e.dataTransfer.dropEffect = 'move';
    const from = tabs.indexOf(dragged?.tab);
    if (from < 0 || from === at) return; // (it can close meanwhile)
    tabs.splice(from, 1);
    tabs.splice(at, 0, dragged.tab);
    strip.insertBefore(dragged.tab.item, tabs[at + 1]?.item ?? null);
  });
  doc.addEventListener('dragleave', () => {
    if (dragged) dragged.over = false;
    markPlace(-1);
  });
  doc.addEventListener('drop', e => {
    markPlace(-1);
    const data = e.dataTransfer.getData(tabType);
    if (dragged) e.preventDefault();
    if (dragged || !data) return;
    e.preventDefault();
    const { host, window: from, tab } = JSON.parse(data), at = dropPlace(e);
    // (another Scout has pages of its own)
    if (host !== location.host || from === windowID || at < 0) return;
    request('/give?' + new URLSearchParams({ from, tab, to: windowID, at })).catch(notMoved);
  });
}
listenForTabs(document);

function startDrag(tab, e) {
  const box = tab.item.getBoundingClientRect();
  // A new window has its first tab where this one has its own.
  const first = tabs[0].item.getBoundingClientRect().left + strip.scrollLeft;
  dragged = { tab, left: first + Math.min(e.clientX - box.left, 200), top: e.clientY };
  e.dataTransfer.effectAllowed = 'move';
  e.dataTransfer.setData(tabType, JSON.stringify({ host: location.host, window: windowID, tab: tab.id }));
  // go-shell lets go of it at once outside of all windows, without the
  // system's animation back to the strip.
  e.dataTransfer.setData('application/x-shell-tear-off', '1');
  setTimeout(() => tab.item.classList.toggle('dragging', dragged?.tab === tab)); // (after its picture was taken)
}

async function endDrag(tab, e) {
  tab.item.classList.remove('dragging');
  if (dragged?.tab !== tab) return;
  const { left, top, over } = dragged;
  // WebKit does not tell that this window took it if the mouse was quick.
  const back = over || e.clientX > 0 && e.clientX < header.offsetWidth && e.clientY > 0 && dropPlace(e) >= 0;
  dragged = undefined;
  if (back || e.dataTransfer.dropEffect !== 'none' || tabs.length < 2) return;
  // With the button still down it was the Escape key that ended this.
  const at = await fetch('/pointer').then(r => r.ok ? r.json() : null).catch(() => null);
  if (at && !at.Down && tabs.includes(tab)) detach(tab, { x: Math.round(at.X - left * at.Scale), y: Math.round(at.Y - top * at.Scale) });
}

async function request(path, body) {
  const r = await fetch(path, { method: 'POST', body });
  if (!r.ok) throw new Error((await r.text()).trim());
  return r;
}

const notMoved = e => alert('The tab did not move: ' + e.message);

// move takes a tab out of this window, while its page goes on, and has
// another one show it: to hands it over. The tab comes back if that fails.
async function move(tab, to) {
  if (tab.moving) return;
  tab.moving = true;
  if (dragged?.tab === tab) dragged = undefined;
  const state = await tab.leave(), at = tabs.indexOf(tab);
  if (at < 0) return; // (closed meanwhile)
  const last = tabs.length === 1, background = tab !== active;
  if (!last) remove(tab);
  try {
    await to(JSON.stringify(state));
  } catch (e) {
    if (last && !tabs.includes(tab)) return;
    newTab(state.Location.URL, { moved: state, at, background: last ? tab !== active : background });
    if (last) remove(tab);
    notMoved(e);
    return;
  }
  // The user can open or close tabs while the other window takes this one.
  if (!last || !tabs.includes(tab)) return;
  if (tabs.length > 1) return remove(tab);
  const closed = await fetch('/window' + here, { method: 'DELETE' }).catch(() => null);
  if (!closed?.ok) remove(tab);
}

// detach gives a tab a window of its own, at a place on the screen if there
// is one.
const detach = (tab, at) => move(tab, state => request('/window?' + new URLSearchParams({ from: windowID, ...at }), state));

// give moves a tab to another window, to a place among its tabs if there is
// one.
const give = (tab, to, at = '') => move(tab, state => request('/move?' + new URLSearchParams({ from: windowID, to, at }), state));

function take(state, at) {
  newTab(state.Location.URL, { moved: state, at: at ?? undefined });
  request('/front' + here).catch(() => {});
}

async function tabMenu(tab) {
  const state = JSON.stringify({ At: tabs.indexOf(tab), Tabs: tabs.length, Closable: canClose(tab) });
  const command = await request('/tab-menu' + here, state).then(r => r.text(), () => '');
  const i = tabs.indexOf(tab);
  if (i < 0) return;
  if (command.startsWith('move:')) return give(tab, command.slice(5));
  switch (command) {
    case 'new-right': return newTab(null, { at: i + 1 });
    case 'reload': return tab.send('reload');
    case 'duplicate': return newTab(tab.loc.URL, { at: i + 1, sandbox: tab.sandbox });
    case 'move-new': return detach(tab);
    case 'close': return closeTab(tab);
    case 'close-others': return tabs.filter(t => t !== tab).forEach(closeTab);
    case 'close-right': return tabs.slice(i + 1).forEach(closeTab);
  }
}

function toolbar() {
  const loc = active.loc;
  updateCloseButtons();
  const app = privateWindow ? 'Scout Private' : 'Scout';
  document.title = active.title === 'Scout' ? app : active.title + ' – ' + app;
  tell?.({ Title: active.title });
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
  cover(Height) {
    if (titleBar.length) nativeBar.postMessage(nav.offsetHeight + Height);
    else active.send('cover', { Height });
  },
  reveal() { if (titleBar.length) nativeBar.postMessage('edit'); },
  open(Text, { tab, background }) {
    if (settingsAddress.test(Text)) return openSettings();
    if (tab) return newTab(Text, { background, opener: active });
    active.submitted = Text;
    // A busy page can still be finishing its last task. Acknowledge
    // Enter in this window's turn, before the page receives the request.
    active.location({ ...active.loc, Loading: true });
    active.send('navigate', { Text });
  },
});

bar.setSearchProvider(document.body.dataset.search);

const finder = findbar(byId('find'), { active: () => active });

function command(name) {
  if (settings.open) {
    if (name === 'close') closeSettings();
    return;
  }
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
    case 'open-file':
      if (!privateWindow) active.send('open-file');
      return;
    case 'find': case 'find-next': case 'find-previous':
      if (active.history) return active.focus(); // (History's search field)
      if (active.page.fullscreen) exitFullscreen();
      return name === 'find' ? finder.open() : finder.next(name === 'find-previous');
    case 'inspect': return active.toggleInspector();
    case 'console': return active.openConsole();
    case 'history': return openHistory();
    case 'clear-history':
      openHistory();
      return active.clearHistory();
    case 'settings': return openSettings();
    case 'zoom-in': return zoom(active, 1);
    case 'zoom-out': return zoom(active, -1);
    case 'actual-size': return zoom(active, 0);
    case 'export-pdf': case 'export-image':
      // (the History page belongs to the window)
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
  return { t: 'new', n: 'window', w: 'close', l: 'address', o: 'open-file', r: 'reload', '[': 'back', ']': 'forward', p: 'export-pdf',
    ',': 'settings', f: 'find', g: 'find-next', ...(mac ? { y: 'history' } : { h: 'history', k: 'address', e: 'address', f4: 'close' }) }[key];
}

function shortcut(e) {
  if (settings.open && e.key === 'Escape' && !e.isComposing) {
    e.preventDefault();
    closeSettings();
    return;
  }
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
dispatchEvent(new CustomEvent('shell:command-state', { detail: { command: 'open-file', enabled: !privateWindow } }));
addEventListener('keydown', shortcut, true);

// In macOS full screen the tabs and the toolbar are in the title bar, which
// shows once the mouse is at the top of the screen, and the page has all of
// it. The title bar has web views of its own (titlebar_darwin.m): move the
// elements there, with all their listeners, and back.
const nativeBar = window.webkit?.messageHandlers?.scoutTitleBar;
window.scoutFullScreen = full => {
  if (full === titleBar.length > 0) return;
  const editing = bar.focused();
  address.blur();
  if (full) {
    const windows = [window.open('', '_blank'), window.open('', '_blank')];
    if (windows.includes(null)) return windows.forEach(w => w?.close());
    titleBar = windows;
    [header, nav].forEach((element, i) => {
      const doc = windows[i].document;
      doc.title = element === header ? 'Tabs' : 'Toolbar';
      doc.documentElement.lang = document.documentElement.lang;
      doc.documentElement.className = 'title-bar';
      doc.head.append(...[...document.querySelectorAll('link[rel=stylesheet]')].map(({ href }) => {
        const link = doc.createElement('link');
        link.rel = 'stylesheet';
        link.href = href;
        link.onload = barChanged;
        return link;
      }));
      doc.body.className = privateWindow ? 'private' : '';
      doc.body.append(element);
      windows[i].addEventListener('keydown', shortcut, true);
    });
    listenForTabs(windows[0].document);
    // WebKit gives the keyboard to the first window it opened.
    windows[0].addEventListener('focus', () => { if (!bar.focused()) active.focus(); }, { once: true });
    // Once the page has the keyboard, the field no longer does.
    windows[1].addEventListener('blur', () => address.blur());
    if (active.page.fullscreen) nativeBar.postMessage('hide');
  } else {
    document.body.prepend(header, nav);
    titleBar.forEach(w => w.close());
    titleBar = [];
  }
  bar.moved();
  barChanged();
  if (settings.open) settingsFrame.contentWindow.focusSettings?.();
  else if (editing) bar.focus(false);
  else active.focus();
};
// barChanged lays the bars out: also once their style sheets have loaded.
function barChanged() {
  active.button.scrollIntoView({ block: 'nearest', inline: 'nearest' });
  if (titleBar.length) nativeBar.postMessage(nav.offsetHeight);
}
nativeBar?.postMessage('ready');

// Windows draws its caption buttons on the tab strip.
function showCaption() {
  if (window.shell?.platform !== 'windows') return;
  const color = getComputedStyle(header).backgroundColor.match(/\d+/g).slice(0, 3);
  const detail = '#' + color.map(v => Number(v).toString(16).padStart(2, '0')).join('');
  dispatchEvent(new CustomEvent('shell:titlebar-background', { detail }));
}
showCaption();
darkMode.addEventListener('change', showCaption);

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
} else if (document.body.dataset.tab) {
  const moved = JSON.parse(document.body.dataset.tab);
  newTab(moved.Location.URL, { moved });
} else if (!document.body.dataset.origin && settingsAddress.test(document.body.dataset.start)) {
  newTab('');
  openSettings();
} else {
  newTab(document.body.dataset.start, { origin: document.body.dataset.origin });
}

// subscribe listens to what the app sends this window, whatever its tabs do,
// for as long as its page lives.
function subscribe(path, receive, opened = null) {
  let socket, retry;
  function connect() {
    socket = new WebSocket('ws://' + location.host + path + here);
    socket.onopen = opened;
    socket.onmessage = e => receive(JSON.parse(e.data));
    socket.onclose = () => { retry = setTimeout(connect, 1000); };
  }
  connect();
  addEventListener('pagehide', () => {
    clearTimeout(retry);
    socket.onclose = socket.onmessage = null;
    socket.close();
  });
  return data => { if (socket.readyState === WebSocket.OPEN) socket.send(JSON.stringify(data)); };
}

// Links opened from another app belong to a regular window. The OS can
// send several at once, even while this window is loading.
if (!privateWindow) subscribe('/open-urls', urls => {
  for (const url of urls) {
    if (settingsAddress.test(url)) openSettings();
    else newTab(url);
  }
});

// Messages of other windows (windows.go).
tell = subscribe('/messages', ({ Type, Data }) => {
  switch (Type) {
    case 'take': return take(Data.Tab, Data.At);
    case 'give': {
      const tab = tabs.find(t => t.id === Data.Tab);
      if (tab) give(tab, Data.To, Data.At);
      return;
    }
    case 'settings':
      if (bar.searchProvider !== Data.Search) {
        bar.setSearchProvider(Data.Search);
        for (const t of tabs) if (!t.loc.URL) t.send('search-provider');
      }
      if (settings.open) settingsFrame.contentWindow.refresh?.();
      return;
  }
}, () => tell({ Title: active.title })); // (for the tab menus of other windows)
