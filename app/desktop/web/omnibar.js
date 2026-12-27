const mac = navigator.platform.startsWith('Mac');

// The address field keeps focus while the arrow keys preview a result.
// Enter on the original text always goes through the tab's normal URL or
// search handling. Only the local history receives edits.
export function omnibar(address, { send, current, open, focusPage, cover }) {
  const list = document.getElementById('suggestions');
  let seq = 0, pending = false, step = 0;
  let typed = '', query = '', selected = -1;
  let editing = false;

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
    address.removeAttribute('aria-activedescendant');
    address.setAttribute('aria-expanded', 'false');
    if (!list.hidden) {
      list.hidden = true;
      list.replaceChildren();
      cover?.(0);
    }
  }

  function show({ Seq, Search, Pages }) {
    if (Seq !== seq || document.activeElement !== address) return;
    pending = false;
    const rows = document.createDocumentFragment();
    if (query) rows.append(option(query, Search ? 'Search DuckDuckGo' : 'Go to address', '', Search ? 'search' : 'go'));
    for (const { URL, Title, Icon } of Pages ?? []) {
      rows.append(option(Title || URL, Title && Title !== URL ? URL : '', Icon, 'history', URL));
    }
    if (!rows.childElementCount) return dismiss();
    list.replaceChildren(rows);
    list.hidden = false;
    list.scrollTop = 0;
    address.setAttribute('aria-expanded', 'true');
    select(query ? 0 : -1);
    if (step) move(step);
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
  }

  function move(direction) {
    const first = query ? 0 : -1, last = list.childElementCount - 1;
    const next = selected + direction;
    select(next < first ? last : next > last ? first : next);
  }

  // A new tab focuses the empty field without covering the start page.
  // A click, Open Location or the arrow keys still show recent pages.
  function focus(recent = true) {
    address.focus();
    address.select();
    editing = false;
    if (recent) request('');
  }

  // A new tab can learn its homepage after it has already focused the
  // address field. Keep it selected until the user types or picks a row.
  function sync() {
    const focused = document.activeElement === address;
    if (focused && (editing || pending || !list.hidden)) return;
    const value = current();
    if (address.value === value) return;
    address.value = value;
    if (focused) address.select();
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
    if (e.isComposing) dismiss();
    else request(address.value);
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
  const resize = new ResizeObserver(() => {
    if (list.hidden) return;
    const r = address.form.getBoundingClientRect();
    list.style.setProperty('--left', r.left + 'px');
    list.style.setProperty('--right', (innerWidth - r.right) + 'px');
    cover?.(list.offsetHeight);
  });
  resize.observe(address.form);
  resize.observe(list, { box: 'border-box' });
  return { focus, show, dismiss, sync };
}

const paths = {
  search: 'M16 16l5 5 M17 10a7 7 0 1 1-14 0a7 7 0 1 1 14 0',
  go: 'M4 12h16 M13 5l7 7-7 7',
  history: 'M3 12a9 9 0 1 0 3-6.7L3 8 M3 3v5h5 M12 7v5l3 2',
};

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
    description.textContent = detail;
    row.append(description);
  }
  return row;
}
