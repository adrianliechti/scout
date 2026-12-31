// Scout in a web page: a toolbar over one tab, whose page the desktop
// app's page.js shows. Scout runs in a worker (worker.js, main.go), which
// takes the place of the desktop app's socket: it gets page.js's input as
// JSON, and posts frames (ArrayBuffers) and events (JSON) back.
import { Page, zoomLevels } from './page.js';
import { omnibar } from './omnibar.js';

const byId = id => document.getElementById(id);
const address = byId('address'), reload = byId('reload'), status = byId('status');
const panel = document.querySelector('section'), output = panel.querySelector('output');
const darkMode = matchMedia('(prefers-color-scheme: dark)');
const mac = navigator.platform.startsWith('Mac');

let worker, ready = false, pending = [];
let loc = { URL: '' }, doc, pasted = '';
const zooms = new Map(); // site → page zoom

// (Before the worker listens, open tells it what it needs.)
function send(Type, data) {
  if (Type === 'paste') data = { Text: pasted }; // (the worker has no clipboard)
  const msg = JSON.stringify({ Type, ...data });
  if (ready) worker.postMessage(msg);
  else pending.push(msg);
}

const page = new Page(panel, send);
page.onzoom = zoom;
// The browser hosting Scout can decline a request (for example in an
// embed). The player can still use the whole area available to Scout.
let requested = false;
page.onfullscreen = on => {
  document.body.classList.toggle('fullscreen', on);
  if (on) {
    page.view.focus({ preventScroll: true });
    if (!document.fullscreenElement && document.fullscreenEnabled) {
      requested = true;
      document.documentElement.requestFullscreen().catch(() => { requested = false; });
    }
  } else if (requested && document.fullscreenElement) {
    requested = false;
    document.exitFullscreen().catch(() => {});
  }
};
document.addEventListener('fullscreenchange', () => {
  if (requested && !document.fullscreenElement) {
    requested = false;
    send('exit-fullscreen');
  } else if (requested && !page.fullscreen) {
    requested = false;
    document.exitFullscreen().catch(() => {});
  }
});

async function start() {
  const proxy = await findProxy();
  byId('direct').hidden = !!proxy;
  const module = await compile();
  status.textContent = 'Starting Scout…';
  worker = new Worker('worker.js');
  worker.onerror = e => fail(e.message);
  worker.onmessage = e => {
    if (typeof e.data !== 'string') return page.apply(e.data);
    const { Type, Data } = JSON.parse(e.data);
    switch (Type) {
      case 'ready': {
        bar.setSearchProvider(Data.Search);
        const Text = new URLSearchParams(location.search).get('url') ?? '';
        worker.postMessage(JSON.stringify({
          Type: 'open', Text, Proxy: proxy, Dark: darkMode.matches, Hidden: document.hidden, ...page.size(),
        }));
        ready = true;
        for (const msg of pending) worker.postMessage(msg);
        pending = [];
        status.hidden = true;
        if (!Text) page.view.focus();
        break;
      }
      case 'location': showLocation(Data); break;
      case 'suggestions': bar.show(Data); break;
      case 'hover':
        page.view.style.cursor = Data.Cursor;
        output.textContent = Data.Link;
        break;
      case 'clipboard': navigator.clipboard?.writeText(Data.Text).catch(() => {}); break;
      case 'exit': fail(Data ? 'Scout failed: ' + Data : 'Scout stopped. Reload the page to start it again.'); break;
    }
  };
  worker.postMessage(module);
}

// findProxy returns the URL of the proxy that serves Scout's requests (see
// serve), or '' when this page is served without one.
async function findProxy() {
  const url = new URL('proxy', location.href).href;
  try {
    return (await fetch(url, { method: 'HEAD', cache: 'no-store' })).status === 204 ? url : '';
  } catch {
    return '';
  }
}

// compile compiles scout.wasm as it downloads, telling how far it got.
async function compile() {
  const response = await fetch('scout.wasm', { cache: 'no-cache' }); // (a new build at once)
  if (!response.ok) throw new Error(`scout.wasm: ${response.status} ${response.statusText}`);
  // (A compressed download's length is not that of the module.)
  const total = response.headers.has('Content-Encoding') ? 0 : +response.headers.get('Content-Length');
  const mb = n => (n / 1e6).toFixed(1) + ' MB';
  let loaded = 0;
  const counted = response.body.pipeThrough(new TransformStream({
    transform(chunk, controller) {
      loaded += chunk.byteLength;
      status.textContent = 'Loading Scout… ' + mb(loaded) + (total ? ' of ' + mb(total) : '');
      controller.enqueue(chunk);
    },
  }));
  return WebAssembly.compileStreaming(new Response(counted, { headers: { 'Content-Type': 'application/wasm' } }));
}

function fail(message) {
  page.setFullscreen(false);
  status.hidden = false;
  status.classList.add('error');
  status.textContent = message;
}

function showLocation(next) {
  loc = next;
  document.title = loc.Title ? loc.Title + ' – Scout' : 'Scout';
  if (document.activeElement !== address) address.value = loc.URL;
  byId('back').disabled = !loc.Back;
  byId('forward').disabled = !loc.Forward;
  reload.classList.toggle('loading', loc.Loading);
  reload.title = loc.Loading ? 'Stop' : 'Reload';
  reload.setAttribute('aria-label', reload.title);
  document.querySelector('link[rel=icon]').href = loc.Icon || 'data:,';
  // Another document ends the pinch; another site has its own zoom.
  const d = loc.URL.split('#')[0];
  if (d !== doc) {
    doc = d;
    page.unpinch();
    page.setZoom(zooms.get(site(loc.URL)) ?? 1);
    showZoom();
  }
  // This page's address opens the page again.
  const url = new URL(location.href);
  if (loc.URL && !loc.URL.startsWith('data:')) url.searchParams.set('url', loc.URL);
  else url.searchParams.delete('url');
  history.replaceState(null, '', url);
}

function site(url) {
  try {
    return new URL(url).host;
  } catch {
    return '';
  }
}

// zoom steps the page zoom of the site through zoomLevels: in (1), out
// (-1), or to the actual size (0), which also ends a pinch.
function zoom(step) {
  const z = page.zoom;
  const next = step === 0 ? 1 : step > 0 ? zoomLevels.find(l => l > z + 1e-6) : zoomLevels.findLast(l => l < z - 1e-6);
  if (step === 0) page.unpinch();
  if (next === undefined || next === z) return;
  if (next === 1) zooms.delete(site(loc.URL));
  else zooms.set(site(loc.URL), next);
  page.setZoom(next);
  showZoom();
}

function showZoom() {
  const level = byId('zoom'), percent = Math.round(page.zoom * 100) + '%';
  level.hidden = page.zoom === 1;
  level.textContent = percent;
  level.setAttribute('aria-label', 'Zoom ' + percent + ', reset to actual size');
}

byId('back').onclick = () => send('back');
byId('forward').onclick = () => send('forward');
reload.onclick = () => send(loc.Loading ? 'stop' : 'reload');
byId('home').onclick = () => send('home');
byId('zoom').onclick = () => zoom(0);
const bar = omnibar(address, {
  send,
  current: () => loc.URL,
  focusPage: () => page.view.focus(),
  open: Text => send('navigate', { Text }),
});

// The browser's shortcuts for the page go to Scout's page (reloading this
// one would restart Scout).
addEventListener('keydown', e => {
  const mod = mac ? e.metaKey : e.ctrlKey;
  let action;
  if (mod && !e.altKey && !e.shiftKey) {
    action = {
      l: () => bar.focus(),
      r: () => send('reload'),
      '=': () => zoom(1), '+': () => zoom(1), '-': () => zoom(-1), '0': () => zoom(0),
      '[': () => send('back'), ']': () => send('forward'),
    }[e.key.toLowerCase()];
  } else if (e.altKey && !e.ctrlKey && !e.metaKey && !mac) {
    action = { ArrowLeft: () => send('back'), ArrowRight: () => send('forward') }[e.key];
  } else if (e.key === 'F5' && !mod) {
    action = () => send('reload');
  }
  if (!action) return;
  e.preventDefault();
  e.stopPropagation();
  action();
}, true);

// page.js asks for a paste on a trusted paste event: keep its text.
panel.addEventListener('paste', e => { pasted = e.clipboardData?.getData('text/plain') ?? ''; }, true);
new ResizeObserver(() => page.resized()).observe(page.view);
addEventListener('resize', () => page.resized());
document.addEventListener('visibilitychange', () => send('hidden', { Hidden: document.hidden }));
darkMode.addEventListener('change', () => send('appearance', { Dark: darkMode.matches }));

start().catch(err => fail(String(err)));
