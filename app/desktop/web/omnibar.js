const mac = navigator.platform.startsWith('Mac');

// The address field keeps focus while the arrow keys preview a result.
// Enter on the original text always goes through the tab's normal URL or
// search handling. Only the local history receives edits.
export function omnibar(address, { send, current, open, focusPage, cover, reveal }) {
  const list = document.getElementById('suggestions');
  const ghost = document.getElementById('completion');
  let seq = 0, pending = false, step = 0;
  let typed = '', query = '', selected = -1;
  let editing = false;
  let searchProvider;
  let pages = [], completion = ''; // the listed pages, and the address of the one shown as ghost text
  // The field can be in a document of its own (scoutFullScreen).
  const focused = () => address.ownerDocument.activeElement === address;

  function setSearchProvider(name) {
    searchProvider = name;
    address.placeholder = `Search ${name} or enter an address`;
    // Another window can change the provider while the list is open.
    const label = list.querySelector('[data-search]');
    if (label) label.textContent = 'Search ' + name;
  }

  function request(text, direction = 0) {
    typed = address.value;
    query = text.trim();
    selected = -1;
    step = direction;
    pending = true;
    send('suggest', { Seq: ++seq, Text: query });
  }

  function dismiss() {
    seq++; // discard any outstanding reply
    pending = false;
    step = 0;
    selected = -1;
    pages = [];
    complete();
    address.removeAttribute('aria-activedescendant');
    address.setAttribute('aria-expanded', 'false');
    if (!list.hidden) {
      list.hidden = true;
      list.replaceChildren();
      cover?.(0);
    }
  }

  function show({ Seq, Search, Pages }) {
    if (Seq !== seq || !focused()) return;
    pending = false;
    // A completion can be accepted before the reply to the last key.
    const accepted = address.value !== typed && address.value;
    const rows = document.createDocumentFragment();
    if (query) rows.append(option(query, Search ? 'Search ' + searchProvider : 'Go to address', '', Search ? 'search' : 'go'));
    pages = Pages ?? [];
    for (const { URL, Title, Icon } of pages) {
      rows.append(option(Title || URL, Title && Title !== URL ? URL : '', Icon, 'history', URL));
    }
    if (!rows.childElementCount) return dismiss();
    list.replaceChildren(rows);
    list.hidden = false;
    list.scrollTop = 0;
    address.setAttribute('aria-expanded', 'true');
    select(accepted ? rowOf(accepted) : query ? 0 : -1);
    if (step) move(step);
  }

  // rowOf is the row of a listed page: they follow the one for the query.
  const rowOf = url => pages.findIndex(page => page.URL === url) + (query ? 1 : 0);

  // complete shows the rest of the first listed address that starts with the
  // typed text. It is not in the field until it is accepted, so that typing
  // goes on as if it weren't there, and Enter opens what was typed.
  function complete() {
    let rest = '';
    if (selected < 1 && address.value === typed && address.scrollWidth <= address.clientWidth) {
      completion = pages.find(({ URL }) => rest = remainder(URL, typed))?.URL ?? '';
    } else {
      completion = '';
    }
    ghost.hidden = !completion;
    ghost.firstElementChild.textContent = completion && typed;
    ghost.lastElementChild.textContent = rest;
  }

  function accepts(e) {
    if (!completion || address.selectionStart !== address.value.length || e.shiftKey || e.altKey || e.ctrlKey) return false;
    return e.key === 'ArrowRight' || !e.metaKey && (e.key === 'Tab' || e.key === 'End');
  }

  function select(index) {
    const last = list.children[selected];
    if (last) last.setAttribute('aria-selected', 'false');
    selected = index;
    const row = list.children[index];
    if (row) {
      row.id = 'suggestion-' + index;
      row.setAttribute('aria-selected', 'true');
      address.setAttribute('aria-activedescendant', row.id);
      row.scrollIntoView({ block: 'nearest' });
    } else {
      address.removeAttribute('aria-activedescendant');
    }
    const value = row?.dataset.url ?? typed;
    if (address.value !== value) address.value = value;
    complete();
  }

  function move(direction) {
    const first = query ? 0 : -1, last = list.childElementCount - 1;
    const next = selected + direction;
    select(next < first ? last : next > last ? first : next);
  }

  // A new tab focuses the empty field without covering the start page.
  // A click, Open Location or the arrow keys still show recent pages.
  function focus(recent = true) {
    reveal?.();
    address.focus();
    address.select();
    editing = false;
    if (recent) request('');
  }

  // A new tab can learn its homepage after it has already focused the
  // address field. Keep it selected until the user types or picks a row.
  function sync() {
    if (focused() && (editing || pending || !list.hidden)) return;
    const value = current();
    if (address.value === value) return;
    address.value = value;
    if (focused()) address.select();
  }

  address.onfocus = () => address.select();
  address.onclick = () => {
    if (list.hidden && !pending) request(editing ? address.value : '');
  };
  address.onblur = () => {
    dismiss();
    editing = false;
    address.value = current();
  };
  address.oninput = e => {
    editing = true;
    if (e.isComposing) return dismiss();
    // Until the reply, the pages listed now can complete a longer text.
    if (!address.value.startsWith(typed)) pages = [];
    request(address.value);
    complete();
  };
  address.onkeydown = e => {
    if (e.isComposing || e.defaultPrevented) return;
    if (e.key === 'Escape') {
      e.preventDefault();
      if (pending || !list.hidden) {
        address.value = typed;
        dismiss();
      } else {
        focusPage();
      }
    } else if (accepts(e)) {
      e.preventDefault();
      select(rowOf(completion));
    } else if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
      e.preventDefault();
      const direction = e.key === 'ArrowDown' ? 1 : -1;
      if (pending) step = direction;
      else if (list.hidden) request(editing ? address.value : '', direction);
      else move(direction);
    } else if (e.key === 'Enter' && (mac ? e.metaKey : e.altKey)) {
      // in a tab: behind this one on macOS, in front on Windows, as in Chrome
      e.preventDefault();
      submit(address.value.trim(), { tab: true, background: mac });
    }
  };

  function submit(text, { tab = false, background = false } = {}) {
    if (!text) return;
    dismiss();
    open(text, { tab, background });
    focusPage();
  }

  address.form.onsubmit = e => {
    e.preventDefault();
    submit(address.value.trim());
  };
  list.onmousedown = e => e.preventDefault(); // keep focus until click
  list.onclick = list.onauxclick = e => {
    const row = e.target.closest('[role=option]');
    if (!row || pending || e.button > 1) return;
    const background = e.button === 1 || e.metaKey || e.ctrlKey;
    submit(row.dataset.url ?? query, { tab: background, background });
  };

  // Align the rows to the field. The native page sits above the web view
  // and clips this strip out of its surface while the list is visible.
  function layout() {
    list.style.setProperty('--most', Math.round(innerHeight * .6) + 'px');
    const r = address.form.getBoundingClientRect();
    list.style.setProperty('--left', r.left + 'px');
    list.style.setProperty('--right', (address.ownerDocument.defaultView.innerWidth - r.right) + 'px');
    cover?.(list.offsetHeight);
  }
  let resize;
  // moved follows the field to another document.
  function moved() {
    resize?.disconnect();
    resize = new address.ownerDocument.defaultView.ResizeObserver(() => { if (!list.hidden) layout(); });
    resize.observe(address.form);
    resize.observe(list, { box: 'border-box' });
  }
  moved();
  return { focus, focused, show, dismiss, sync, moved, setSearchProvider, get searchProvider() { return searchProvider; } };
}

const paths = {
  search: 'M16 16l5 5 M17 10a7 7 0 1 1-14 0a7 7 0 1 1 14 0',
  go: 'M4 12h16 M13 5l7 7-7 7',
  history: 'M3 12a9 9 0 1 0 3-6.7L3 8 M3 3v5h5 M12 7v5l3 2',
};

// remainder is what follows text in an address, '' if it doesn't start with
// it. The scheme and www. count only once they are typed.
function remainder(url, text) {
  const typed = text.toLowerCase();
  if (!typed) return '';
  let address = url.replace(/^(https?:\/\/[^/?#]*)\/$/i, '$1');
  if (!typed.includes('://')) address = address.replace(/^https?:\/\//i, '');
  if (!typed.startsWith('www.')) address = address.replace(/^www\./i, '');
  return address.toLowerCase().startsWith(typed) ? address.slice(typed.length) : '';
}

function option(title, detail, icon, kind, url) {
  const row = document.createElement('div');
  row.setAttribute('role', 'option');
  row.setAttribute('aria-selected', 'false');
  if (url) row.dataset.url = url;
  if (icon) {
    const img = document.createElement('img');
    img.alt = '';
    img.src = icon;
    row.append(img);
  } else {
    const svg = document.createElementNS('http://www.w3.org/2000/svg', 'svg');
    svg.setAttribute('viewBox', '0 0 24 24');
    svg.setAttribute('aria-hidden', 'true');
    const path = document.createElementNS(svg.namespaceURI, 'path');
    path.setAttribute('d', paths[kind]);
    svg.append(path);
    row.append(svg);
  }
  const label = document.createElement('span');
  label.textContent = title;
  row.append(label);
  if (detail) {
    const description = document.createElement('span');
    if (kind === 'search') description.dataset.search = '';
    description.textContent = detail;
    row.append(description);
  }
  return row;
}
