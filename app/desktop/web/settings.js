// Settings belongs to the window. A draft stays here until Save, including
// the individual choices covered by the combined Annoyance List.
export function settingsDialog(currentURL, visibilityChanged) {
  const byId = id => document.getElementById(id);
  const dialog = byId('preferences'), form = byId('settings-form');
  const fields = form.elements, panes = [...dialog.querySelectorAll('[role=tab]')];
  const save = byId('save-settings'), cancel = byId('cancel-settings'), close = byId('dismiss-settings');
  const current = byId('current-page'), status = byId('settings-status'), update = byId('update-lists');
  const included = ['ads', 'cookie_banners', 'social'];
  let saved, privacy, pending, busy = false;

  function select(tab) {
    for (const pane of panes) {
      const active = pane === tab;
      pane.setAttribute('aria-selected', active);
      pane.tabIndex = active ? 0 : -1;
      byId(pane.getAttribute('aria-controls')).hidden = !active;
    }
    dialog.querySelector('h1').textContent = tab.textContent.trim();
  }

  for (const tab of panes) {
    tab.onclick = () => select(tab);
    tab.onkeydown = e => {
      if (!['ArrowLeft', 'ArrowRight', 'Home', 'End'].includes(e.key)) return;
      e.preventDefault();
      const next = e.key === 'Home' ? panes[0] : e.key === 'End' ? panes.at(-1) : panes.find(p => p !== tab);
      select(next);
      next.focus();
    };
  }

  function message(text, error = false) {
    status.textContent = text;
    status.classList.toggle('error', error);
  }

  function lock(on) {
    busy = on;
    form.querySelector('fieldset').disabled = save.disabled = !saved || busy;
    cancel.disabled = close.disabled = busy;
  }

  function filters() {
    for (const [key, checked] of Object.entries(privacy)) {
      const implied = privacy.annoyances && included.includes(key);
      fields[key].disabled = implied;
      fields[key].checked = implied || checked;
    }
    const changed = Object.keys(privacy).some(k => privacy[k] !== saved.privacy[k]);
    update.disabled = changed || !Object.values(privacy).some(Boolean);
    byId('list-status').textContent = changed ? 'Save to apply filters, then reload open pages.' : 'Filter lists update automatically.';
  }

  byId('privacy').onchange = e => {
    privacy[e.target.name] = e.target.checked;
    filters();
  };

  function dismiss() {
    if (!busy) dialog.close();
  }
  cancel.onclick = close.onclick = dismiss;
  dialog.oncancel = e => { if (busy) e.preventDefault(); };
  dialog.onclose = () => {
    if (dialog.open) return;
    pending?.abort();
    visibilityChanged();
  };

  async function open() {
    if (dialog.open) return;
    saved = null;
    form.reset();
    lock(false);
    message('Loading settings…');
    const url = currentURL();
    current.disabled = !/^https?:\/\//i.test(url);
    current.onclick = () => {
      fields.homepage.value = url;
      fields.homepage.focus();
      fields.homepage.select();
    };
    dialog.showModal();
    panes.find(p => p.tabIndex === 0).focus();
    visibilityChanged();
    const request = pending = new AbortController();
    try {
      const res = await fetch('/settings', { signal: request.signal });
      if (!res.ok) throw Error(await res.text());
      const data = await res.json();
      if (pending !== request || !dialog.open) return;
      saved = data;
      for (const [key, value] of Object.entries(saved.general)) fields[key].value = value;
      privacy = { ...saved.privacy };
      filters();
      lock(false);
      message(saved.warning || (saved.temporary ? 'Changes last until you quit Scout.' : ''), !!saved.warning);
      if (saved.warning) select(panes[1]);
    } catch (e) {
      if (!request.signal.aborted) message(e.message, true);
    }
  }

  async function submit(refresh) {
    if (busy || !saved) return;
    const body = { revision: saved.revision };
    if (!refresh) {
      body.general = Object.fromEntries(Object.keys(saved.general).map(key => [key, fields[key].value.trim()]));
      body.privacy = privacy;
    }
    lock(true);
    message(refresh ? 'Updating filter lists…' : 'Saving settings…');
    try {
      const res = await fetch(refresh ? '/settings/update' : '/settings', {
        method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body),
      });
      if (!res.ok) {
        if (res.status === 400) select(panes[0]);
        throw Error(await res.text());
      }
      if (refresh) message('Filter lists updated. Reload open pages.');
      else dialog.close();
    } catch (e) {
      message(e.message, true);
    } finally {
      lock(false);
    }
  }

  form.onsubmit = e => {
    e.preventDefault();
    submit(false);
  };
  update.onclick = () => submit(true);
  return { open, dismiss, get visible() { return dialog.open; } };
}
