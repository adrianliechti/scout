// The History page: the pages the profile's tabs visited, as Safari's
// History lists them: a row for each day, newest first, that opens to list
// the day's pages, each by its title, its address and its site's favicon.
// A click selects rows, a double click or Return opens a page, Delete
// removes rows, and the context menu (the app's) offers the rest. It runs
// in the window's web view, in place of a tab's page (scout.js), and asks
// the app for the days and their pages (history.go).
const byId = id => document.getElementById(id);
const clone = id => byId(id).content.firstElementChild.cloneNode(true);
const table = byId('table'), rows = byId('rows'), search = byId('search'), empty = byId('empty');
const tab = frameElement; // the tab's frame: open(url, background), menu(urls)
const mac = navigator.platform.startsWith('Mac');

if (new URLSearchParams(location.search).has('private')) {
  byId('private').hidden = false;
  document.documentElement.style.colorScheme = 'dark';
}

const dayFormat = new Intl.DateTimeFormat(undefined, { weekday: 'long', year: 'numeric', month: 'long', day: 'numeric' });
const timeFormat = new Intl.DateTimeFormat(undefined, { hour: 'numeric', minute: '2-digit' });

let query = '';
let days = [];             // [{day, count}] that match the query
const pages = new Map();   // day → [{url, title, time, icon}] that match it
const expanded = new Set(); // the days open without a query
let found = new Set();      // and with it
let fresh = false;          // (a new query opens the days it finds)
let started = false;        // (at first the newest day opens)
let selected = new Set();   // the rows' keys
let anchor = null, current = null; // where a range starts, the row the keys move
let generation = 0;

const opened = () => (query ? found : expanded);
const list = () => [...rows.children];
const command = e => (mac ? e.metaKey : e.ctrlKey);

function pad(n) {
  return String(n).padStart(2, '0');
}

function dayTitle(day) {
  const now = new Date();
  if (day === now.getFullYear() + '-' + pad(now.getMonth() + 1) + '-' + pad(now.getDate())) return 'Last Visited Today';
  const [y, m, d] = day.split('-').map(Number);
  return dayFormat.format(new Date(y, m - 1, d));
}

async function get(path, params) {
  const res = await fetch(path + '?' + new URLSearchParams(params));
  if (!res.ok) throw new Error(res.statusText || String(res.status));
  return res.json();
}

function post(path, body) {
  return fetch(path, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) });
}

// load reads the days again, and the pages of those open: for another
// query, or for what changed.
async function load() {
  const gen = ++generation, q = query;
  try {
    const all = (await get('/history/days', { q })).days;
    if (gen !== generation) return;
    if (q && fresh) {
      fresh = false;
      found = new Set(all.slice(0, 20).map(d => d.day));
    }
    if (!q && !started && all.length) {
      started = true;
      expanded.add(all[0].day);
    }
    const open = all.filter(d => opened().has(d.day));
    const lists = await Promise.all(open.map(d => get('/history/pages', { day: d.day, q })));
    if (gen !== generation) return;
    days = all;
    pages.clear();
    open.forEach((d, i) => pages.set(d.day, lists[i].pages));
    render();
  } catch (e) {
    if (gen !== generation) return;
    days = [];
    rows.replaceChildren();
    empty.hidden = false;
    empty.textContent = 'History could not be read: ' + e.message;
  }
}

// toggle opens or closes a day.
async function toggle(day, on = !opened().has(day)) {
  if (on === opened().has(day)) return;
  if (!on) {
    opened().delete(day);
    return render();
  }
  opened().add(day);
  if (!pages.has(day)) {
    const gen = generation, open = opened();
    try {
      const list = (await get('/history/pages', { day, q: query })).pages;
      if (gen !== generation || open !== opened() || !open.has(day)) return;
      pages.set(day, list);
    } catch {
      open.delete(day);
      return;
    }
  }
  render();
}

function render() {
  const frag = document.createDocumentFragment();
  for (const d of days) {
    frag.append(dayRow(d));
    if (opened().has(d.day)) for (const p of pages.get(d.day) ?? []) frag.append(pageRow(d.day, p));
  }
  rows.replaceChildren(frag);
  // Rows gone are no longer selected; a page closed in its day leaves the
  // keys at the day.
  const keys = new Set(list().map(r => r.dataset.key));
  for (const k of selected) if (!keys.has(k)) selected.delete(k);
  if (current && !keys.has(current)) {
    const day = 'd ' + current.split(' ')[1];
    current = keys.has(day) ? day : null;
  }
  if (anchor && !keys.has(anchor)) anchor = current;
  paint();
  empty.hidden = days.length > 0;
  empty.textContent = query ? 'No pages in History match your search.' : 'The pages you visit appear here.';
}

function dayRow(d) {
  const row = clone('day');
  row.dataset.key = 'd ' + d.day;
  row.dataset.day = d.day;
  row.setAttribute('aria-expanded', opened().has(d.day));
  row.querySelector('.label').textContent = dayTitle(d.day);
  row.querySelector('.address').textContent = d.count === 1 ? '1 item' : d.count.toLocaleString() + ' items';
  return row;
}

function pageRow(day, p) {
  const row = clone('page');
  row.dataset.key = 'p ' + day + ' ' + p.url;
  row.dataset.day = day;
  row.dataset.url = p.url;
  const icon = row.querySelector('.icon');
  if (p.icon) {
    const img = new Image(16, 16);
    img.alt = '';
    img.src = '/history/icon?' + new URLSearchParams({ site: p.icon });
    img.onerror = () => img.replaceWith(clone('globe'));
    icon.append(img);
  } else {
    icon.append(clone('globe'));
  }
  row.querySelector('.label').textContent = p.title || p.url;
  address(row.querySelector('.address'), p.url);
  row.title = (p.title ? p.title + '\n' : '') + p.url + '\nVisited at ' + timeFormat.format(new Date(p.time));
  return row;
}

// address shows a page's address, a long one cut in its middle as Safari
// does: its end tells the pages of a site apart.
function address(cell, url) {
  const head = document.createElement('span');
  head.className = 'head';
  if (url.length <= 48) {
    head.textContent = url;
    return cell.append(head);
  }
  let cut = url.length - Math.min(40, Math.floor(url.length / 3));
  if (/[\uDC00-\uDFFF]/.test(url[cut])) cut--;
  const tail = document.createElement('span');
  tail.className = 'tail';
  head.textContent = url.slice(0, cut);
  tail.textContent = url.slice(cut);
  cell.append(head, tail);
}

function paint() {
  for (const row of list()) {
    const on = selected.has(row.dataset.key);
    row.classList.toggle('selected', on);
    row.setAttribute('aria-selected', on);
    if (row.dataset.key === current) row.id = 'current';
    else row.removeAttribute('id');
  }
  if (current) table.setAttribute('aria-activedescendant', 'current');
  else table.removeAttribute('aria-activedescendant');
}

// select selects a row; with extend, the rows from the anchor to it; with
// add, it as well (or no longer).
function select(row, { extend = false, add = false } = {}) {
  const key = row.dataset.key;
  const keys = list().map(r => r.dataset.key);
  const from = extend && anchor ? keys.indexOf(anchor) : -1;
  if (from >= 0) {
    const to = keys.indexOf(key);
    selected = new Set(keys.slice(Math.min(from, to), Math.max(from, to) + 1));
  } else if (add) {
    if (!selected.delete(key)) selected.add(key);
    anchor = key;
  } else {
    selected = new Set([key]);
    anchor = key;
  }
  current = key;
  paint();
  row.scrollIntoView({ block: 'nearest' });
}

// The addresses of the pages selected, once each, in their order.
function selectedURLs() {
  return [...new Set(list().filter(r => r.dataset.url && selected.has(r.dataset.key)).map(r => r.dataset.url))];
}

// openSelected opens the page selected in the tab, or with background or
// pages selected, each in a tab behind it.
function openSelected(background) {
  const urls = selectedURLs();
  if (urls.length === 1 && !background) return tab.open(urls[0], false);
  for (const url of urls) tab.open(url, true);
}

// deleteSelected removes the rows selected from History: a day's row, the
// day (with a query, the pages of the day that match it).
async function deleteSelected() {
  const all = list();
  const gone = all.filter(r => selected.has(r.dataset.key));
  if (!gone.length) return;
  const dayRows = new Set(gone.filter(r => !r.dataset.url).map(r => r.dataset.day));
  const remove = { pages: [], days: [] };
  for (const r of gone) if (r.dataset.url && !dayRows.has(r.dataset.day)) remove.pages.push({ url: r.dataset.url, day: r.dataset.day });
  try {
    for (const day of dayRows) {
      if (!query) {
        remove.days.push(day);
        continue;
      }
      const list = pages.get(day) ?? (await get('/history/pages', { day, q: query })).pages;
      for (const p of list) remove.pages.push({ url: p.url, day });
    }
    if (!(await post('/history/remove', remove)).ok) return;
  } catch {
    return;
  }
  // The row after them takes the selection.
  const stays = r => !selected.has(r.dataset.key) && !dayRows.has(r.dataset.day);
  const next = all.slice(all.indexOf(gone.at(-1)) + 1).find(stays) ?? all.slice(0, all.indexOf(gone[0])).findLast(stays);
  current = anchor = next?.dataset.key ?? null;
  selected = new Set(current ? [current] : []);
  await load();
}

rows.onmousedown = e => {
  const row = e.target.closest('.row');
  if (!row || e.button !== 0 || (mac && e.ctrlKey)) return;
  e.preventDefault();
  table.focus({ preventScroll: true });
  if (e.target.closest('.disclosure')) return toggle(row.dataset.day);
  select(row, { extend: e.shiftKey, add: command(e) });
};
table.onmousedown = e => {
  if (e.target !== table && e.target !== empty) return;
  selected.clear();
  paint();
};
rows.ondblclick = e => {
  const row = e.target.closest('.row');
  if (!row || e.target.closest('.disclosure')) return;
  if (row.dataset.url) tab.open(row.dataset.url, command(e));
  else toggle(row.dataset.day);
};
rows.onauxclick = e => {
  const row = e.target.closest('.row');
  if (e.button !== 1 || !row?.dataset.url) return;
  e.preventDefault();
  tab.open(row.dataset.url, true);
};
// The app's menu, for the row clicked and the others selected with it.
rows.oncontextmenu = e => {
  const row = e.target.closest('.row');
  if (!row) return;
  table.focus({ preventScroll: true });
  if (!selected.has(row.dataset.key)) select(row);
  tab.menu(selectedURLs());
};
document.oncontextmenu = e => {
  if (!e.target.closest('input')) e.preventDefault(); // (no menu of the web view's)
};
window.menuCommand = choice => {
  switch (choice) {
    case 'open': return openSelected(false);
    case 'tab': return openSelected(true);
    case 'delete': return deleteSelected();
  }
};

table.onkeydown = e => {
  const all = list();
  const i = all.findIndex(r => r.dataset.key === current);
  const row = all[i];
  const go = j => {
    const r = all[Math.max(0, Math.min(all.length - 1, j))];
    if (r) select(r, { extend: e.shiftKey });
  };
  const page = Math.max(1, Math.floor(table.clientHeight / 24) - 2);
  switch (e.key) {
    case 'ArrowDown': go(i < 0 ? 0 : i + 1); break;
    case 'ArrowUp': go(i < 0 ? all.length - 1 : i - 1); break;
    case 'PageDown': go(i + page); break;
    case 'PageUp': go(i - page); break;
    case 'Home': go(0); break;
    case 'End': go(all.length - 1); break;
    case 'ArrowRight':
      if (row && !row.dataset.url) {
        if (opened().has(row.dataset.day)) go(i + 1);
        else toggle(row.dataset.day, true);
      }
      break;
    case 'ArrowLeft':
      if (row?.dataset.url) {
        const day = all.find(r => r.dataset.key === 'd ' + row.dataset.day);
        if (day) select(day);
      } else if (row) {
        toggle(row.dataset.day, false);
      }
      break;
    case 'Enter':
      if (selectedURLs().length) openSelected(command(e));
      else if (row) toggle(row.dataset.day);
      break;
    case 'Backspace':
    case 'Delete':
      deleteSelected();
      break;
    case 'Escape':
      if (!selected.size) return;
      selected.clear();
      paint();
      break;
    default:
      if (!command(e) || e.key.toLowerCase() !== 'a') return;
      selected = new Set(all.map(r => r.dataset.key));
      paint();
  }
  e.preventDefault();
};

let typing;
search.oninput = () => {
  clearTimeout(typing);
  typing = setTimeout(() => {
    if (query === search.value.trim()) return;
    query = search.value.trim();
    found = new Set();
    fresh = true;
    selected.clear();
    current = anchor = null;
    load();
  }, 150);
};
search.onkeydown = e => {
  if (e.key === 'Escape' && search.value) {
    e.preventDefault();
    search.value = '';
    search.oninput();
  } else if (e.key === 'ArrowDown' || e.key === 'Enter') {
    // on to the pages found
    e.preventDefault();
    table.focus({ preventScroll: true });
    const first = list().find(r => r.dataset.url) ?? rows.firstElementChild;
    if (first) select(first);
  }
};
search.form.onsubmit = e => e.preventDefault();
document.addEventListener('keydown', e => {
  if (command(e) && !e.altKey && e.key.toLowerCase() === 'f') {
    e.preventDefault();
    search.focus();
    search.select();
  }
});

// The divider between the columns' titles resizes them; a double click
// gives them their widths again.
const divider = byId('divider');
try {
  const width = localStorage.getItem('history.website');
  if (width) table.style.setProperty('--website', width);
} catch {}
divider.onpointerdown = e => {
  e.preventDefault();
  divider.setPointerCapture(e.pointerId);
  const box = divider.parentElement.getBoundingClientRect();
  divider.onpointermove = m => table.style.setProperty('--website', Math.round(((m.clientX - box.left) / box.width) * 1000) / 10 + '%');
  divider.onpointerup = divider.onpointercancel = () => {
    divider.onpointermove = divider.onpointerup = divider.onpointercancel = null;
    try {
      localStorage.setItem('history.website', table.style.getPropertyValue('--website'));
    } catch {}
  };
};
divider.ondblclick = () => {
  table.style.removeProperty('--website');
  try {
    localStorage.removeItem('history.website');
  } catch {}
};

const confirm = byId('confirm');
byId('clear').onclick = () => confirm.showModal();
confirm.onclose = async () => {
  if (confirm.returnValue !== 'clear') return;
  await post('/history/clear', {});
  selected.clear();
  current = anchor = null;
  load();
};

// The tab calls these: to show what changed since (it reloaded), and to
// focus the page.
window.refresh = () => load();
window.clearHistory = () => { if (!confirm.open) confirm.showModal(); };
window.focusSearch = () => search.focus({ preventScroll: true });

load();
