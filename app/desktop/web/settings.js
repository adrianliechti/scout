const $ = id => document.getElementById(id);
const form = document.querySelector('form');
const tabs = [...document.querySelectorAll('[role=tab]')];
const included = ['ads', 'cookie_banners', 'social'];
let saved, privacy, currentURL, busy;
let sizing = Promise.resolve();

function select(tab) {
  const compact = tab.id === 'developer';
  const wasCompact = !$('developer-panel').hidden;
  for (const button of tabs) {
    const on = button === tab;
    button.setAttribute('aria-selected', String(on));
    button.tabIndex = on ? 0 : -1;
    $(button.getAttribute('aria-controls')).hidden = !on;
  }
  document.querySelector('h1').textContent = tab.textContent.trim();
  if (compact !== wasCompact) {
    // Preserve the order of quick keyboard switches between tabs.
    sizing = sizing.then(() => request(compact ? '/size?compact' : '/size', {})).catch(() => {});
  }
}

for (const tab of tabs) {
  tab.onclick = () => select(tab);
  tab.onkeydown = e => {
    if (!['ArrowLeft', 'ArrowRight', 'Home', 'End'].includes(e.key)) return;
    e.preventDefault();
    const index = (tabs.indexOf(tab) + (e.key === 'ArrowLeft' ? -1 : 1) + tabs.length) % tabs.length;
    const next = e.key === 'Home' ? tabs[0] : e.key === 'End' ? tabs.at(-1) : tabs[index];
    select(next);
    next.focus();
  };
}

async function request(path, body) {
  const options = body === undefined ? {} : {
    method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body),
  };
  const res = await fetch('/settings' + path, options);
  if (!res.ok) throw Object.assign(Error((await res.text()).trim() || 'Unable to reach Scout.'), { status: res.status });
  return res.status === 204 ? null : res.json();
}

function message(text, error = false) {
  $('message').classList.toggle('error', error);
  $('message').textContent = text;
}

// Keep the individual choices in the draft, even when the combined
// Annoyance List supplies the same filters.
function filters() {
  for (const [key, checked] of Object.entries(privacy)) {
    const implied = privacy.annoyances && included.includes(key);
    $(key).disabled = implied;
    $(key).checked = checked || implied;
  }
  const lists = Object.keys(privacy).filter(k => k !== 'cookie_consent');
  const changed = lists.some(k => privacy[k] !== saved.privacy[k]);
  $('update').disabled = changed || !lists.some(k => privacy[k]);
  for (const link of document.querySelectorAll('[data-source]')) {
    const when = saved.updated?.[link.dataset.source];
    link.title = when ? 'Updated ' + new Date(when).toLocaleString() : '';
  }
  $('list-status').textContent = changed ? 'Save to apply filters, then reload open pages.'
    : 'Filters update automatically. Reload open pages after changes.';
}

$('privacy-panel').onchange = e => {
  privacy[e.target.id] = e.target.checked;
  filters();
};

async function currentPage() {
  try {
    currentURL = await request('/current');
  } catch {
    currentURL = '';
  }
  $('use-current').disabled = !currentURL;
}

$('use-current').onclick = () => {
  $('homepage').value = currentURL;
  $('homepage').focus();
  $('homepage').select();
};
addEventListener('focus', currentPage);

function dismiss() {
  if (!busy) request('/close', {}).catch(e => message(e.message, true));
}

function lock(on) {
  busy = on;
  form.querySelector('fieldset').disabled = $('save').disabled = !saved || on;
  $('cancel').disabled = on;
}

async function submit(refresh) {
  if (!saved || busy) return;
  const body = { revision: saved.revision };
  if (!refresh) {
    body.privacy = privacy;
    body.developer = Object.fromEntries(Object.keys(saved.developer).map(key => [key, $(key).checked]));
    body.general = Object.fromEntries(Object.keys(saved.general).map(key => [key, $(key).value.trim()]));
    body.general.history_days = Number(body.general.history_days);
  }
  lock(true);
  message(refresh ? 'Updating filters…' : 'Saving settings…');
  try {
    await request(refresh ? '/update' : '', body);
    if (refresh) {
      saved = await request('');
      filters();
      message('Filters updated. Reload open pages.');
    } else await request('/close', {});
  } catch (e) {
    if (e.status === 400) {
      select($('general'));
      $('homepage').focus();
    } else if (e.status === 502) select($('privacy'));
    message(e.message, true);
  } finally {
    lock(false);
  }
}

$('cancel').onclick = dismiss;
$('update').onclick = () => submit(true);
form.onsubmit = e => { e.preventDefault(); submit(false); };
addEventListener('keydown', e => {
  if (e.key === 'Escape' || ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'w')) {
    e.preventDefault();
    dismiss();
  }
});
addEventListener('shell:command', e => {
  if (e.detail === 'close') dismiss();
  if (['window', 'private-window'].includes(e.detail)) {
    fetch('/window' + (e.detail === 'private-window' ? '?private' : ''), { method: 'POST' });
  }
});
for (const command of ['close', 'new', 'address', 'reload', 'inspect', 'history', 'export-pdf', 'export-image']) {
  dispatchEvent(new CustomEvent('shell:command-state', { detail: { command, enabled: command === 'close' } }));
}

try {
  await Promise.all([request('/ready', {}), currentPage()]);
  saved = await request('');
  for (const [key, value] of Object.entries(saved.general)) $(key).value = value;
  for (const [key, value] of Object.entries(saved.developer)) $(key).checked = value;
  privacy = { ...saved.privacy };
  filters();
  lock(false);
  message(saved.warning || (saved.temporary ? 'Changes last until you quit Scout.' : ''), !!saved.warning);
  if (saved.warning) select($('privacy'));
} catch (e) {
  message(e.message, true);
}
