// The window's Settings dialog (scout.js). A change is saved at once
// (settings.go), and an arrow brings a setting back to its default.
const byId = id => document.getElementById(id);
const host = frameElement;
const currentPage = () => host?.currentPage() ?? '';
const page = document.querySelector('main');

if (new URLSearchParams(location.search).has('private')) document.documentElement.style.colorScheme = 'dark';

// h makes an element.
function h(tag, properties = {}, ...children) {
  const e = document.createElement(tag);
  for (const [k, v] of Object.entries(properties)) {
    if (v === undefined) continue;
    if (k in e) e[k] = v;
    else e.setAttribute(k, v);
  }
  e.append(...children.flat().filter(c => c || c === 0));
  return e;
}

async function request(path, body) {
  const options = body && { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) };
  const res = await fetch('/settings' + path, options);
  if (!res.ok) throw Object.assign(Error((await res.text()).trim() || 'Unable to reach Scout.'), { status: res.status });
  return res.status === 204 ? null : res.json();
}

// ---------------------------------------------------------------------------
// The settings

const groups = ['general', 'privacy', 'passwords', 'developer'];
let saved;          // what the app has, with the defaults
let data;           // what the page shows: with the changes on their way
let pending = 0;    // those
let queue = Promise.resolve();
const errors = {};  // by setting, why it was not saved
const updates = []; // bring the page up to date with data

function show() {
  for (const update of updates) update();
}

async function load() {
  const next = await request('');
  // A refresh from another window can finish after a newer edit.
  if (!saved || next.revision >= saved.revision) saved = next;
  if (!pending) data = structuredClone(saved);
}

// change saves an edit of the settings. Another window can change them too:
// the edit then applies to what they are now.
function change(id, edit) {
  delete errors[id];
  edit(data);
  pending++;
  show();
  queue = queue.then(async () => {
    try {
      for (let attempt = 0; ; attempt++) {
        const next = structuredClone(saved);
        edit(next);
        try {
          await request('', Object.fromEntries(['revision', ...groups].map(k => [k, next[k]])));
          // An older edit can have failed while this one was queued.
          if (id === 'restore') {
            for (const key of Object.keys(errors)) delete errors[key];
          } else {
            delete errors[id];
          }
          break;
        } catch (e) {
          if (e.status !== 409 || attempt === 3) throw e;
          await load();
        }
      }
    } catch (e) {
      errors[id] = sentence(e.message);
    }
    pending--;
    await load().catch(e => { errors[id] = sentence(e.message); });
    show();
  });
  return queue;
}

const sentence = text => text[0].toUpperCase() + text.slice(1) + (/[.!?…]$/.test(text) ? '' : '.');

// ---------------------------------------------------------------------------
// Rows and controls

function row(id, title, about, ...control) {
  const error = h('small', { className: 'error', role: 'alert', hidden: true });
  updates.push(() => {
    error.hidden = !errors[id];
    error.textContent = errors[id] ?? '';
  });
  return h('div', { className: 'row' },
    h('div', { className: 'text' }, h('label', { htmlFor: id }, title), about && h('small', {}, about), error),
    h('div', { className: 'control' }, control));
}

// A control is {element, show(value)}, and tells set of new values.
const toggle = (id, label, set) => {
  const element = h('input', { type: 'checkbox', className: 'switch', role: 'switch', id, 'aria-label': label });
  element.onchange = () => set(element.checked);
  return { element, show: value => { element.checked = value; } };
};

const segments = options => (id, label, set) => {
  const buttons = options.map(([value, name]) => h('button', { type: 'button', value, onclick: () => set(value) }, name));
  return {
    element: h('div', { className: 'segments', role: 'group', id, 'aria-label': label }, buttons),
    show: value => { for (const b of buttons) b.setAttribute('aria-pressed', String(b.value === value)); },
  };
};

const select = options => (id, label, set) => {
  const element = h('select', { className: 'field', id, 'aria-label': label },
    options.map(([value, name]) => h('option', { value }, name)));
  element.onchange = () => set(options[element.selectedIndex][0]);
  return { element, show: value => { element.value = value; } };
};

const text = placeholder => (id, label, set) => {
  const element = h('input', { type: 'text', className: 'field', id, 'aria-label': label, placeholder, maxLength: 8192, spellcheck: false, autocapitalize: 'off' });
  element.onchange = () => set(element.value.trim());
  let shown;
  return { element, show: value => {
    element.setAttribute('aria-invalid', String(!!errors[id]));
    // What is wrong, or being typed as another window saves, stays there.
    if (errors[id] || value === shown && element === document.activeElement) return;
    element.value = shown = value;
  } };
};

// setting is the row of a setting. edit changes others along with it.
function setting(path, control, title, about, { edit, extra } = {}) {
  const [group, key] = path.split('.');
  const set = value => change(key, s => {
    s[group][key] = value;
    edit?.(s);
  });
  const c = control(key, title, set);
  const undo = h('button', { type: 'button', className: 'undo', title: 'Use the default', 'aria-label': 'Use the default for ' + title });
  undo.innerHTML = '<svg viewBox="0 0 24 24"><path d="M3 12a9 9 0 1 0 3-6.7L3 8"/><path d="M3 3v5h5"/></svg>';
  undo.onclick = () => set(structuredClone(data.defaults[group][key]));
  updates.push(() => {
    c.show(data[group][key]);
    undo.hidden = !errors[key] && data[group][key] === data.defaults[group][key];
  });
  return row(key, title, about, undo, c.element, extra);
}

const section = title => h('h2', {}, title);
const link = (url, name) => h('a', { href: url, onclick: e => { e.preventDefault(); host.openTab(url); } }, name);

// ---------------------------------------------------------------------------
// General

const opens = [['start', 'Start Page'], ['homepage', 'Homepage'], ['empty', 'Empty Page']];

function generalPage() {
  byId('history-limit').textContent = data.defaults.general.history_days;
  const current = h('button', { type: 'button', className: 'button', id: 'use-current', title: 'Use the page in the current tab' }, 'Use Current Page');
  current.onclick = () => {
    const url = currentPage();
    if (url) change('homepage', s => { s.general.homepage = url; });
  };
  const windows = setting('general.new_windows', segments(opens), 'New windows open with', '');
  const newTabs = setting('general.new_tabs', segments(opens), 'New tabs open with', '');
  updates.push(() => {
    const url = currentPage();
    current.disabled = !url || url === data.general.homepage;
    for (const r of [windows, newTabs]) r.querySelector('[value=homepage]').disabled = !data.general.homepage;
  });
  const path = h('span', { className: 'path' });
  updates.push(() => { path.textContent = data.path ?? 'None'; });
  return [
    windows, newTabs,
    setting('general.homepage', text('None'), 'Homepage', 'The Home button opens this page', {
      extra: current,
      // Without one, nothing opens with it.
      edit: s => {
        if (s.general.homepage) return;
        for (const k of ['new_windows', 'new_tabs']) if (s.general[k] === 'homepage') s.general[k] = 'start';
      },
    }),
    section('Search'),
    setting('general.search', segments(data.searches.map(({ id, name }) => [id, name])), 'Search provider', 'For the address bar, the Start Page and selected text'),
    section('History and downloads'),
    setting('general.history_days', select([[1, 'After one day'], [7, 'After one week'], [14, 'After two weeks'], [30, 'After one month'],
      [90, 'After three months'], [365, 'After one year'], [0, 'Manually']]), 'Remove history items', 'A shorter period removes older visits immediately'),
    setting('general.downloads', segments([['ask', 'Ask'], ['downloads', 'Downloads']]), 'Save downloads to', 'Ask for each file, or use your Downloads folder'),
    section('Settings file'),
    row('restore', path, '', h('button', { type: 'button', className: 'button danger', id: 'restore', onclick: () => dialog.showModal() }, 'Restore Defaults…')),
  ];
}

const dialog = document.querySelector('dialog');
dialog.onclose = () => {
  if (dialog.returnValue === 'restore') change('restore', s => { for (const g of groups) s[g] = structuredClone(s.defaults[g]); });
  dialog.returnValue = '';
};

// ---------------------------------------------------------------------------
// Privacy

// The Annoyance List has the filters of these too.
const included = ['ads', 'cookie_banners', 'social'];
const lists = {
  ads: ['Block ads', 'easylist.txt', 'EasyList', 'https://easylist.to/'],
  trackers: ['Block trackers', 'easyprivacy.txt', 'EasyPrivacy', 'https://easylist.to/'],
  annoyances: ['Block annoyances', 'fanboy-annoyance.txt', 'Fanboy’s Annoyance List', 'https://secure.fanboy.co.nz/'],
  social: ['Hide social widgets', 'fanboy-social.txt', 'Fanboy’s Social List', 'https://easylist.to/'],
  cookie_banners: ['Hide cookie notices', 'fanboy-cookiemonster.txt', 'EasyList Cookie List', 'https://easylist.to/'],
};

function privacyPage() {
  const rows = Object.entries(lists).map(([key, [title, file, name, url]]) => {
    const source = link(url, name);
    const r = setting('privacy.' + key, toggle, title, source);
    const input = r.querySelector('input');
    updates.push(() => {
      const implied = data.privacy.annoyances && included.includes(key);
      input.disabled = implied;
      input.checked = data.privacy[key] || implied;
      if (implied) r.querySelector('.undo').hidden = true;
      const when = data.updated?.[file];
      source.title = when ? 'Updated ' + new Date(when).toLocaleString() : '';
    });
    return r;
  });
  const status = h('span');
  const update = h('button', { type: 'button', className: 'button', id: 'update' }, 'Update Now');
  let updating = false;
  update.onclick = () => {
    updating = true;
    delete errors.update;
    show();
    queue = queue.then(async () => {
      try {
        await request('/update', { revision: saved.revision });
        await load();
      } catch (e) { errors.update = sentence(e.message); }
      updating = false;
      show();
    });
  };
  const chosen = s => Object.keys(lists).map(k => s.privacy[k]).join();
  updates.push(() => {
    const downloading = updating || pending > 0 && chosen(data) !== chosen(saved);
    status.textContent = downloading ? 'Downloading filters…' : 'Filters update automatically. Reload open pages to apply a change.';
    update.disabled = downloading || !Object.keys(lists).some(k => data.privacy[k]);
  });
  return [
    section('Content blocking'),
    ...rows,
    row('update', 'Filter lists', status, update),
    section('Cookies'),
    setting('privacy.cookie_consent', toggle, 'Answer cookie prompts', 'Prefers Reject or Necessary only. It may accept all cookies if neither is available'),
    section('Calls'),
    setting('privacy.webrtc', toggle, 'WebRTC peer connections', 'Reload a page to enable. Turning it off takes effect at once'),
    setting('privacy.media_capture', toggle, 'Camera and microphone', 'Sites can ask to use them'),
  ];
}

// ---------------------------------------------------------------------------
// Passwords

let vaults, vaultsOf = ''; // those of the password manager vaultsOf, once listed
let vaultError = '';

// List the vaults only when the user gets to them: it runs the password
// manager's tool, and takes a moment.
async function listVaults() {
  const { provider } = data.passwords;
  if (provider === vaultsOf) return;
  vaultsOf = provider;
  vaults = undefined;
  vaultError = '';
  if (!provider) return;
  let list, error = '';
  try {
    list = await request('/vaults?provider=' + encodeURIComponent(provider));
  } catch (e) { error = sentence(e.message); }
  if (provider !== vaultsOf) return;
  vaults = list;
  vaultError = error;
  show();
}

function passwordsPage() {
  const all = toggle('all_vaults', 'All vaults', on => {
    const ids = on ? [] : vaults.map(v => v.id);
    change('all_vaults', s => { s.passwords.vaults = ids; });
  });
  const retry = h('button', { type: 'button', className: 'button', id: 'vault-retry', onclick: () => { vaultsOf = ''; listVaults(); show(); } }, 'Try Again');
  const status = h('span'), list = h('div');
  const allRow = row('all_vaults', 'All vaults', status, retry, all.element);
  const more = h('div', {},
    data.can_use_passkeys && setting('passwords.passkeys', toggle, 'Use Proton Pass passkeys',
      'Sign in with a saved passkey from the selected vaults. Sites that require verification will also ask for Touch ID or your Mac password'),
    section('Also fill in'),
    setting('passwords.cards', toggle, 'Credit cards', ''),
    setting('passwords.addresses', toggle, 'Addresses', ''),
    section('Vaults'), allRow, list);
  let listed;
  updates.push(() => {
    const { provider, vaults: ids } = data.passwords;
    more.hidden = !provider;
    if (!provider) vaultsOf = '';
    else if (!pages.passwords.hidden) listVaults();
    all.show(!ids.length);
    all.element.disabled = !vaults?.length;
    retry.hidden = !vaultError;
    status.textContent = vaultError || (vaults ? 'New ones too' : 'Looking for vaults…');
    if (listed !== vaults) {
      listed = vaults;
      list.replaceChildren(...(vaults ?? []).map(({ id, name }) => {
        const c = toggle('vault-' + id, name, on => change('all_vaults', s => {
          s.passwords.vaults = on ? [...s.passwords.vaults, id] : s.passwords.vaults.filter(v => v !== id);
        }));
        c.element.value = id;
        return h('div', { className: 'row' }, h('div', { className: 'text' }, h('label', { htmlFor: 'vault-' + id }, name)),
          h('div', { className: 'control' }, c.element));
      }));
    }
    list.hidden = !ids.length;
    for (const box of list.querySelectorAll('input')) {
      box.checked = ids.includes(box.value);
      // (none would be all)
      box.disabled = box.checked && ids.filter(id => vaults.some(v => v.id === id)).length === 1;
    }
  });
  return [
    setting('passwords.provider', segments([['', 'Off'], ['proton', 'Proton Pass']]), 'Fill in logins from',
      'Click a username or password field to choose a login. Sign in to Proton’s command-line tool, pass-cli, in a terminal first', {
        edit: s => { s.passwords.vaults = []; },
      }),
    more,
  ];
}

// ---------------------------------------------------------------------------
// Developer

const developerPage = () => [
  section('Security'),
  setting('developer.disable_local_file_restrictions', toggle, 'Disable local file restrictions', 'Pages can read files on this computer that they link to'),
  setting('developer.disable_cors', toggle, 'Disable cross-origin restrictions', 'Pages can read what other sites answer. Turn it off after testing'),
];

// ---------------------------------------------------------------------------

const pages = {};
const builders = { general: generalPage, privacy: privacyPage, passwords: passwordsPage, developer: developerPage };
const navigation = [...document.querySelectorAll('nav button')];
const note = h('div', { className: 'note', role: 'alert', hidden: true });

function open(name) {
  for (const b of navigation) {
    if (b.id === name) b.setAttribute('aria-current', 'page');
    else b.removeAttribute('aria-current');
  }
  for (const [k, p] of Object.entries(pages)) p.hidden = k !== name;
  page.scrollTop = 0;
  show();
}

for (const b of navigation) b.onclick = () => open(b.id);
document.querySelector('nav').onkeydown = e => {
  const step = { ArrowUp: -1, ArrowDown: 1, ArrowLeft: -1, ArrowRight: 1 }[e.key];
  const next = navigation[navigation.indexOf(document.activeElement) + step];
  if (!step || !next) return;
  e.preventDefault();
  next.focus();
  next.click();
};

const close = byId('close-settings');
close.onclick = () => host?.dismiss();
window.focusSettings = () => {
  close.focus({ preventScroll: true });
  if (data) show();
};
// Key events inside the frame don't reach the enclosing dialog. Leave
// Restore Defaults in charge of its own Escape key and focus.
addEventListener('keydown', e => {
  if (dialog.open || e.isComposing || e.defaultPrevented) return;
  if (e.key === 'Escape' || (e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'w') {
    e.preventDefault();
    close.click();
  } else if (e.key === 'Tab') {
    const controls = [...document.querySelectorAll('button:enabled, input:enabled, select:enabled, a[href]')]
      .filter(c => !c.closest('[hidden], dialog'));
    const last = controls.at(-1);
    if (document.activeElement === (e.shiftKey ? close : last)) {
      e.preventDefault();
      (e.shiftKey ? last : close).focus();
    }
  }
});

function build() {
  for (const name of groups) {
    pages[name] = h('section', { 'aria-label': byId(name).textContent.trim(), hidden: true });
  }
  for (const name of groups) {
    pages[name].append(h('h1', {}, byId(name).textContent.trim()), ...builders[name]().filter(Boolean));
  }
  updates.push(() => {
    note.hidden = !data.warning;
    note.textContent = data.warning ?? '';
  });
  pages.privacy.querySelector('h1').after(note);
  if (data.temporary) pages.general.querySelector('h1').after(h('p', { className: 'lead' }, 'Changes last until you quit Scout.'));
  page.append(...Object.values(pages));
  open(data.warning ? 'privacy' : 'general');
}

// The window keeps this frame while the dialog is closed. A refresh on
// reopening or after another window saves can be the first successful load.
const loadError = h('div', { className: 'note', role: 'alert' });
window.refresh = async () => {
  if (pending) return; // the last change loads the settings
  try {
    await load();
  } catch (e) {
    loadError.textContent = e.message;
    page.prepend(loadError);
    return;
  }
  loadError.remove();
  if (pages.general) show();
  else build();
};
await window.refresh();
