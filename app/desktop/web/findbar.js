// The find bar searches the page of the tab in front. Each tab keeps its own
// search (tab.search) till the bar closes or the tab goes to another page.
// What was searched for last is offered the next time, in any tab.
export function findbar(bar, { active }) {
  const input = bar.querySelector('input'), match = bar.querySelector('select');
  const status = bar.querySelector('[role=status]'), clear = bar.querySelector('.clear');
  const steps = bar.querySelectorAll('.steps button');
  let last = '';

  function find() {
    const tab = active();
    tab.search = { ...tab.search, text: last = input.value, starts: match.value === 'starts' };
    if (!last) tab.search.found = null;
    tab.send('find', { Text: last, WordStarts: tab.search.starts });
    sync();
  }

  // sync shows the search of the tab in front.
  function sync() {
    const { search } = active();
    bar.hidden = !search;
    if (!search) return;
    // (the text the user edits is left alone)
    if (input.value !== search.text) input.value = search.text;
    match.value = search.starts ? 'starts' : 'contains';
    const { Count = 0, Index = 0, More } = search.found ?? {};
    status.textContent = !search.text.trim() || !search.found ? '' : !Count ? 'Not found' :
      `${Index} of ${Count.toLocaleString()}${More ? '+' : ''} ${Count === 1 ? 'match' : 'matches'}`;
    clear.hidden = !search.text;
    for (const b of steps) b.disabled = !Count;
  }

  // open shows the bar, and selects its text for the user to type another.
  function open() {
    const tab = active();
    if (!tab.search) {
      tab.search = { text: last, starts: match.value === 'starts' };
      sync();
      if (last) find();
    }
    input.focus();
    input.select();
  }

  function next(back) {
    const { search } = active();
    if (!search?.text) return open();
    active().send('find-next', { Back: back });
  }

  function close() {
    const tab = active();
    if (!tab.search) return;
    tab.search = null;
    tab.send('find-done');
    sync();
    tab.focus();
  }

  // found takes what a tab's page tells of its search.
  function found(tab, result) {
    if (!tab.search) return;
    if (result.Done) end(tab);
    else tab.search.found = result;
    if (tab === active()) sync();
  }

  // end closes the search of a tab whose page is gone.
  function end(tab) {
    if (!tab.search) return;
    tab.search = null;
    if (tab !== active()) return;
    const focused = bar.contains(document.activeElement);
    sync();
    if (focused) tab.focus();
  }

  input.oninput = match.onchange = find;
  input.form.onsubmit = e => e.preventDefault();
  bar.onkeydown = e => {
    if (e.isComposing || e.defaultPrevented) return;
    if (e.key === 'Escape') close();
    else if (e.key === 'Enter' && e.target === input) next(e.shiftKey);
    else return;
    e.preventDefault();
  };
  clear.onclick = () => {
    input.value = '';
    find();
    input.focus();
  };
  steps[0].onclick = () => next(true);
  steps[1].onclick = () => next(false);
  bar.querySelector('.done').onclick = close;
  return { open, next, found, end, sync };
}
