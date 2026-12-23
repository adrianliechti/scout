// What every page of the cases has: the origins A, B, C and D and the case's
// name N come before this.
const probe = (type) => B + '/p?t=' + type + '&n=' + encodeURIComponent(N);
const page = (origin, run) => origin + '/page?n=' + encodeURIComponent(N) + '&run=' + encodeURIComponent(run);
const to = (url, origin = B, status = 302) => origin + '/to?s=' + status + '&u=' + encodeURIComponent(url);
function add(tag, attrs = {}) {
  const e = document.createElement(tag);
  for (const k in attrs) e.setAttribute(k === 'crossOrigin' ? 'crossorigin' : k, attrs[k]);
  document.body.append(e);
  return e;
}
const frame = (origin, run) => add('iframe', { src: page(origin, run) });
const link = (attrs) => add('a', { href: probe('page'), ...attrs });
function form(attrs) {
  const f = add('form', { action: probe('page'), ...attrs });
  for (const [name, value] of new URL(f.action).searchParams) {
    const i = document.createElement('input');
    Object.assign(i, { type: 'hidden', name, value });
    f.append(i);
  }
  f.submit();
}
const says = (text) => { new Image().src = B + '/says?n=' + encodeURIComponent(N) + '&v=' + encodeURIComponent(text); };
const sw = () => navigator.serviceWorker.register('/sw.js').then(() => navigator.serviceWorker.ready).then(() => says('ready'));
function cookies() {
  for (const s of ['r-strict=1; SameSite=Strict', 'r-lax=1; SameSite=Lax', 'r-none=1; SameSite=None; Secure', 'r-plain=1']) document.cookie = s;
}
