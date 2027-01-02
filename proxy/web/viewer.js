// The viewer: what the proxy gives the browser in place of a site's page. It
// shows a Scout tab on the proxy, over a socket (viewer.go): page.js paints
// the pixels the tab sends and takes the user's input, and the rest is what a
// browser shows around a page: its address and history, title, menu, dialogs.
//
// Everything the proxy tells is data to show. Nothing of it runs here, and
// the proxy has the last word on what the page gets: the limits are there.
import { Page, zoomLevels } from './page.js';

const byId = id => document.getElementById(id);
const panel = document.body, keys = byId('keys');
const darkMode = matchMedia('(prefers-color-scheme: dark)');
const mac = navigator.platform.startsWith('Mac');

// A document that comes back from the browser's cache has lost its tab.
addEventListener('pageshow', e => { if (e.persisted) location.reload(); });

// ---------------------------------------------------------------------------
// The socket

let socket, ready = false; // the tab shows here
let tab;                   // its ID
let leaving;               // goes to the page's next site
let retry = 0;

function send(Type, data) {
  if (ready) socket.send(JSON.stringify({ Type, ...data }));
}

function connect(reload) {
  const url = new URL('/.scout/socket', location.href);
  url.protocol = url.protocol === 'http:' ? 'ws:' : 'wss:';
  socket = new WebSocket(url);
  socket.binaryType = 'arraybuffer';
  socket.onopen = () => {
    // The browser came back to this entry of its history, or the document
    // is another one in the browser's tab.
    const state = entry();
    page.reset();
    socket.send(JSON.stringify({
      Type: 'open', URL: location.href, Tab: state?.tab ?? remembered(), Entry: state?.entry ?? '', Reload: reload,
      TimeZone: Intl.DateTimeFormat().resolvedOptions().timeZone, Languages: navigator.languages,
      Dark: darkMode.matches, Hidden: document.hidden, ...page.size(),
    }));
  };
  socket.onmessage = e => {
    if (typeof e.data !== 'string') return page.apply(e.data);
    const { Type, Data } = JSON.parse(e.data);
    events[Type]?.(Data);
  };
  socket.onclose = () => {
    ready = false;
    if (leaving || closed) return;
    // The tab waits for a while. What the page shows stays meanwhile.
    if (retry >= 3) offline('The connection to Scout is lost.');
    setTimeout(connect, Math.min(500 * 2 ** retry++, 10000));
  };
}

// The tab that showed last in the browser's tab, at this site.
function remembered() {
  try { return sessionStorage.getItem('scout-tab') ?? ''; } catch { return ''; }
}

const events = {
  tab(id) {
    tab = id;
    ready = true;
    retry = 0;
    offline();
    try { sessionStorage.setItem('scout-tab', id); } catch {}
  },
  location: show,
  hover({ Cursor, Link }) {
    page.view.style.cursor = Cursor;
    byId('link').textContent = Link;
  },
  left() { leaving(); },
  open({ ID, URL: url }) {
    const href = new URL(url).href;
    if (local(href)) return;
    const open = () => {
      send('opening', { Tab: ID, URL: href });
      return window.open(href);
    };
    if (!open()) notice('The page wants to open “' + new URL(href).host + '” in a new tab.', { Open: open });
  },
  notice: text => notice(text),
  clipboard(text) {
    navigator.clipboard?.writeText(text).catch(() => notice('The browser didn’t let Scout copy the text.'));
  },
  menu: showMenu,
  dialog: showDialog,
  find: found,
  exit: () => history.length > 1 ? history.back() : close(),
  closed() {
    closed = true;
    offline('The page stopped working.');
  },
};
let closed = false;

// ---------------------------------------------------------------------------
// The address, and the browser's history

// entry is the state of the browser's entry: the tab, and the entry of its
// own history that this one is for.
function entry() {
  const s = history.state;
  return s && typeof s.tab === 'string' && typeof s.entry === 'string' ? s : null;
}

let site = location.host;
const zooms = new Map(); // site → page zoom

function show(loc) {
  document.title = loc.Title;
  byId('progress').hidden = !loc.Loading;
  byId('warning').hidden = !loc.Unverified;
  const icon = document.querySelector('link[rel=icon]');
  if (loc.Icon !== icon.getAttribute('href')) icon.href = loc.Icon || 'data:,';
  if (!loc.URL || leaving || going) return;
  if (loc.Go) { // (popstate follows, or another document)
    going = setTimeout(() => { going = 0; }, 2000);
    return history.go(loc.Go);
  }
  const url = new URL(loc.URL), state = { tab, entry: loc.Entry };
  // The user may have made the entry, with an address they entered.
  const push = loc.Push && entry();
  if (url.origin === location.origin) {
    if (push) history.pushState(state, '', url);
    else if (url.href !== location.href || entry()?.entry !== loc.Entry) history.replaceState(state, '', url);
    return;
  }
  // The browser shows another site's address for a document of that site
  // only: have it load the viewer there, which gets the tab.
  if (local(url)) return;
  leaving = () => push ? location.assign(url) : location.replace(url);
  send('leave', { URL: url.href });
  ready = false;
}

// local reports whether the browser goes to an address without the proxy, as
// it does for those of its own computer. No page gets to send it there.
function local(url) {
  const host = new URL(url).hostname;
  return /^(?:.+\.)?localhost\.?$|^(?:127|0|169\.254)\.[\d.]+$|^\[(?:::1?|::ffff:.*|fe[89ab].:.*)\]$/.test(host);
}

let going = 0; // the browser's history moves along with the page's

addEventListener('popstate', () => {
  clearTimeout(going);
  going = 0;
  const s = entry();
  if (!s) send('navigate', { URL: location.href }); // (another #fragment in the address bar)
  else if (s.tab !== tab) location.reload(); // (of a tab before this one)
  else send('go', { Entry: s.entry, URL: location.href });
});

// ---------------------------------------------------------------------------
// Input

const page = new Page(panel, send);

// zoom steps the page zoom for a mouse wheel with the Control key. The
// browser's own zoom works as well, and magnifies this, too.
page.onzoom = step => {
  const z = page.zoom, next = step > 0 ? zoomLevels.find(l => l > z + 1e-6) : zoomLevels.findLast(l => l < z - 1e-6);
  if (next === undefined) return;
  page.setZoom(next);
};

let requested = false;
page.onfullscreen = on => {
  if (on && !document.fullscreenElement) {
    requested = true;
    document.documentElement.requestFullscreen().catch(() => { requested = false; });
  } else if (!on && requested && document.fullscreenElement) {
    document.exitFullscreen().catch(() => {});
  }
};
document.addEventListener('fullscreenchange', () => {
  if (requested && !document.fullscreenElement) {
    requested = false;
    send('exit-fullscreen');
  }
});

// The keyboard writes in a field, so that dead keys, input methods and the
// emoji picker work: what page.js doesn't take as a key comes as text.
page.view.addEventListener('focus', () => keys.focus({ preventScroll: true }));
for (const type of ['keydown', 'keyup', 'copy', 'cut', 'paste']) {
  keys.addEventListener(type, e => page.view['on' + type](e));
}
keys.addEventListener('beforeinput', e => { if (e.inputType === 'insertFromPaste' || e.inputType === 'insertFromDrop') e.preventDefault(); });
keys.addEventListener('input', e => { if (!e.isComposing) typed(); });
keys.addEventListener('compositionend', typed);
function typed() {
  const Text = keys.value;
  keys.value = '';
  if (Text) send('insert', { Text });
}

// Keys that are the browser's, not the page's. (It takes some before.)
addEventListener('keydown', e => {
  if (e.target !== keys) return;
  const mod = mac ? e.metaKey : e.ctrlKey, key = e.key.toLowerCase();
  const plain = !e.altKey && !e.ctrlKey && !e.metaKey;
  if (mod && !e.altKey && !e.shiftKey && key === 'f' || plain && e.key === 'F3') {
    e.preventDefault();
    openFind();
  } else if (!(mod && !e.altKey && /^(?:[lrdnptwjh0=+-]|f5)$/.test(key) || mod && e.shiftKey && /^[ijcnt]$/.test(key) ||
      plain && /^F(?:5|6|11|12)$/.test(e.key) || e.shiftKey && e.key === 'F5' ||
      !mac && e.altKey && !e.ctrlKey && /^(?:ArrowLeft|ArrowRight|d|f)$/.test(e.key) || mac && e.metaKey && /^(?:\[|\])$/.test(key) ||
      // A dead key or an input method starts or goes on with a text.
      e.key === 'Dead' || e.key === 'Process' || e.keyCode === 229)) {
    return;
  }
  e.stopImmediatePropagation();
}, true);

// page.js asks for a paste on a trusted event. The proxy takes the text only
// if the user may paste it, or else pastes what they copied in a page.
keys.addEventListener('paste', e => {
  e.preventDefault();
  e.stopImmediatePropagation();
  send('paste', { Text: e.clipboardData?.getData('text/plain') ?? '' });
}, true);

new ResizeObserver(() => { if (ready) page.resized(); }).observe(page.view);
addEventListener('resize', () => { if (ready) page.resized(); });
document.addEventListener('visibilitychange', () => send('hidden', { Hidden: document.hidden }));
darkMode.addEventListener('change', () => send('appearance', { Dark: darkMode.matches }));
addEventListener('pagehide', () => { leaving ??= () => {}; socket.close(); });

// ---------------------------------------------------------------------------
// The context menu

const menu = byId('menu');

function showMenu(m) {
  const items = [];
  if (m.Link) {
    items.push(['Open Link in New Tab', () => send('open-link', { URL: m.Link, Origin: m.Origin })],
               ['Copy Link Address', () => send('copy-text', { Text: m.Link })], null);
  }
  if (m.Editable) items.push(['Cut', m.Selection && (() => send('cut'))]);
  if (m.Editable || m.Selection) items.push(['Copy', m.Selection && (() => send('copy'))]);
  if (m.Editable) items.push(['Paste', () => send('paste', { Text: '' })]);
  if (m.Editable || m.Selection) items.push(['Select All', () => send('selectAll')], null);
  items.push(['Back', m.CanGoBack && (() => send('back'))], ['Forward', m.CanGoForward && (() => send('forward'))], ['Reload', () => send('reload')]);
  menu.replaceChildren(...items.map(item => {
    if (!item) return document.createElement('hr');
    const b = document.createElement('button');
    b.setAttribute('role', 'menuitem');
    b.textContent = item[0];
    b.disabled = !item[1];
    b.onclick = () => { hideMenu(); item[1](); };
    return b;
  }));
  menu.hidden = false;
  const r = page.view.getBoundingClientRect(), k = page.zoom * page.pinch;
  const x = r.left + (m.X - page.visual.x) * k, y = r.top + (m.Y - page.visual.y) * k;
  menu.style.left = Math.max(4, Math.min(x, innerWidth - menu.offsetWidth - 4)) + 'px';
  menu.style.top = Math.max(4, Math.min(y, innerHeight - menu.offsetHeight - 4)) + 'px';
  menu.querySelector('button:enabled')?.focus({ focusVisible: false });
}

function hideMenu() {
  if (menu.hidden) return;
  menu.hidden = true;
  page.view.focus({ preventScroll: true });
}
menu.oncontextmenu = e => e.preventDefault();
menu.onkeydown = e => {
  const all = [...menu.querySelectorAll('button:enabled')], i = all.indexOf(document.activeElement);
  if (e.key === 'Escape') hideMenu();
  else if (e.key === 'ArrowDown') all[(i + 1) % all.length].focus();
  else if (e.key === 'ArrowUp') all.at(i < 1 ? -1 : i - 1).focus();
  else return;
  e.preventDefault();
};
addEventListener('pointerdown', e => { if (!menu.contains(e.target)) hideMenu(); }, true);
addEventListener('blur', hideMenu);
page.view.addEventListener('scroll', hideMenu);

// ---------------------------------------------------------------------------
// Dialogs, and what the user is told in passing

const dialog = byId('dialog');

function showDialog({ Type, Message, Default, URL: url }) {
  let host = '';
  try { host = new URL(url).host; } catch {}
  const input = dialog.querySelector('input');
  dialog.querySelector('h1').textContent = (host || 'The page') + ' says';
  dialog.querySelector('p').textContent = Message;
  dialog.querySelector('[value=cancel]').hidden = Type === 'alert';
  input.hidden = Type !== 'prompt';
  input.value = Default;
  dialog.returnValue = '';
  dialog.showModal();
  if (Type === 'prompt') input.select();
  else dialog.querySelector('[value=ok]').focus({ focusVisible: false });
}
// (Enter in the field is OK, not the first button.)
dialog.querySelector('input').onkeydown = e => {
  if (e.key !== 'Enter' || e.isComposing) return;
  e.preventDefault();
  dialog.close('ok');
};
dialog.onclose = () => {
  send('dialog', { Accept: dialog.returnValue === 'ok', Text: dialog.querySelector('input').value });
  page.view.focus({ preventScroll: true });
};

function notice(text, actions = {}) {
  const box = document.createElement('div');
  box.append(text);
  for (const [label, act] of Object.entries(actions)) {
    const b = document.createElement('button');
    b.textContent = label;
    b.onclick = () => { box.remove(); act(); };
    box.append(b);
  }
  const all = byId('notices');
  for (const old of [...all.children]) if (old.textContent === box.textContent || all.children.length > 2) old.remove();
  all.append(box);
  setTimeout(() => box.remove(), Object.keys(actions).length ? 15000 : 4000);
}

function offline(text) {
  byId('offline').hidden = !text;
  if (text) byId('offline').querySelector('p').textContent = text;
}
byId('offline').querySelector('button').onclick = () => location.reload();

// ---------------------------------------------------------------------------
// Find in page

const find = byId('find'), query = find.querySelector('input'), count = find.querySelector('output');

function openFind() {
  find.hidden = false;
  query.select();
  query.focus();
  if (query.value) send('find', { Text: query.value });
}

function closeFind() {
  find.hidden = true;
  send('find-done');
  page.view.focus({ preventScroll: true });
}

function found({ Count, Index, More, Done }) {
  if (Done && !find.hidden) closeFind();
  count.textContent = !query.value ? '' : !Count ? 'No results' : `${Index}/${Count}${More ? '+' : ''}`;
}

query.oninput = () => send('find', { Text: query.value });
find.onsubmit = e => e.preventDefault();
find.onkeydown = e => {
  if (e.key === 'Escape') closeFind();
  else if (e.key === 'Enter' && e.target === query && !e.isComposing) send('find-next', { Back: e.shiftKey });
  else return;
  e.preventDefault();
};
find.onclick = e => {
  const button = e.target.closest('button');
  if (button?.value === 'done') closeFind();
  else if (button) send('find-next', { Back: button.value === 'back' });
};

connect(performance.getEntriesByType('navigation')[0]?.type === 'reload');
page.view.focus({ preventScroll: true });
