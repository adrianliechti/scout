// Records what Chrome sends and stores in the cases of cases.txt:
//   NODE_PATH=$(npm root -g) node chrome.mjs [part of a name] > chrome.txt
import { createRequire } from 'node:module';
import { readFileSync } from 'node:fs';
import http from 'node:http';
import https from 'node:https';
import { execFileSync } from 'node:child_process';
import crypto from 'node:crypto';
const { chromium } = createRequire(import.meta.url)('playwright');
const read = (f) => readFileSync(new URL(f, import.meta.url), 'utf8');
const wait = (ms) => new Promise((r) => setTimeout(r, ms));

const kinds = { strict: 'S', lax: 'L', none: 'N', plain: 'P' };
const letters = (header, prefix = '') => (header || '').split('; ').map((c) => kinds[c.startsWith(prefix) ? c.slice(prefix.length).split('=')[0] : '']).filter(Boolean).join('') || '-';
const each = (prefix) => [`${prefix}strict=1; SameSite=Strict`, `${prefix}lax=1; SameSite=Lax`, `${prefix}none=1; SameSite=None; Secure`, `${prefix}plain=1`];
const log = {};
let A, B, C, D;
const html = (name, run) => `<!DOCTYPE html><title>x</title><body><script>const A = '${A}', B = '${B}', C = '${C}', D = '${D}', N = ${JSON.stringify(name)};\n${read('page.js')}</script><script>${run}</script>`;

function serve(q, r) {
  const u = new URL(q.url, 'http://x'), p = u.searchParams, n = p.get('n');
  const hit = (s) => (log[n] = log[n] || []).push(s);
  const send = (type, body, status = 200) => { r.writeHead(status, { 'content-type': type }); r.end(body); };
  r.setHeader('cache-control', 'no-store');
  if (q.headers.origin) r.setHeader('access-control-allow-origin', q.headers.origin);
  r.setHeader('access-control-allow-credentials', 'true');
  switch (u.pathname) {
    case '/set': r.setHeader('set-cookie', each('')); return send('text/html', 'set');
    case '/page': return send('text/html', html(n, p.get('run') || ''));
    case '/to': r.writeHead(+p.get('s'), { location: p.get('u') }); return r.end();
    case '/says': hit('says ' + p.get('v')); return send('text/plain', '');
    case '/show': log['show ' + n] = q.headers.cookie; return send('text/html', 'show');
    case '/login': hit(q.method + ' ' + letters(q.headers.cookie)); r.setHeader('set-cookie', 'session=1'); r.writeHead(303, { location: '/p?t=page&n=' + encodeURIComponent(n) }); return r.end();
    case '/shared.js': return send('text/javascript', `fetch('/p?t=text&n=${encodeURIComponent(n)}')`);
    case '/sw.js': return send('text/javascript', `addEventListener('fetch', (e) => { if (new URL(e.request.url).pathname === '/p') e.respondWith(fetch(e.request)); })`);
    case '/p': {
      const first = !log[n];
      hit(q.method + ' ' + letters(q.headers.cookie));
      r.setHeader('set-cookie', each('r-'));
      const t = p.get('t');
      const does = { reloads: 'location.reload()', goes: 'history.go(0)', pushes: "history.pushState(0, '', location.href)", replaces: "history.replaceState(0, '', location.href)" }[t];
      if (does) return send('text/html', first ? `<script>onload = () => ${does}</script>` : 'done');
      if (t === 'events') return send('text/plain', '', 204);
      const [type, body] = { image: ['image/svg+xml', '<svg xmlns="http://www.w3.org/2000/svg" width="1" height="1"/>'], script: ['text/javascript', ''], style: ['text/css', ''], video: ['video/mp4', ''], page: ['text/html', 'page'] }[t] || ['text/plain', ''];
      return send(type, body);
    }
  }
  send('text/plain', '', 404);
}
function upgrade(q, socket) {
  const n = new URL(q.url, 'http://x').searchParams.get('n');
  (log[n] = log[n] || []).push(q.method + ' ' + letters(q.headers.cookie));
  const accept = crypto.createHash('sha1').update(q.headers['sec-websocket-key'] + '258EAFA5-E914-47DA-95CA-C5AB0DC85B11').digest('base64');
  socket.write(['HTTP/1.1 101 Switching Protocols', 'Upgrade: websocket', 'Connection: Upgrade', 'Sec-WebSocket-Accept: ' + accept, ...each('r-').map((c) => 'Set-Cookie: ' + c), '', ''].join('\r\n'));
  socket.on('error', () => {});
}
const servers = [0, 1].map(() => http.createServer(serve).on('upgrade', upgrade));
for (const s of servers) await new Promise((r) => s.listen(0, '0.0.0.0', r));
const pem = execFileSync('openssl', ['req', '-x509', '-newkey', 'rsa:2048', '-nodes', '-keyout', '-', '-out', '-', '-days', '1', '-subj', '/CN=localhost'], { stdio: ['ignore', 'pipe', 'ignore'] });
servers.push(https.createServer({ key: pem, cert: pem }, serve));
await new Promise((r) => servers[2].listen(0, '0.0.0.0', r));
const [p1, p2, p3] = servers.map((s) => s.address().port);
A = `http://127.0.0.1:${p1}`; B = `http://localhost:${p1}`; C = `http://localhost:${p2}`; D = `https://localhost:${p3}`;

// Playwright turns the partitioning of storage off, which people's Chrome has.
const features = '--disable-features=AvoidUnnecessaryBeforeUnloadCheckSync,DestroyProfileOnBrowserClose,DialMediaRouteProvider,GlobalMediaControls,HttpsUpgrades,LensOverlay,MediaRouter,PaintHolding,ThirdPartyStoragePartitioning,BlockOriginHeaderModificationOnRedirect,Translate,AutoDeElevate,OptimizationHints,msForceBrowserSignIn,msEdgeUpdateLaunchServicesPreferredVersion';
const browser = await chromium.launch({ ignoreDefaultArgs: [features], args: [features.replace('ThirdPartyStoragePartitioning,', '')] });
const only = process.argv[2] || '';
const cases = read('cases.txt').split('\n').filter((l) => l && l[0] !== '#').map((l) => { const [name, start, run, then] = l.split(' | ').map((f) => (f === '-' ? '' : f)); return { name, start, run, then }; }).filter((c) => c.name.includes(only));

async function run(c) {
  const context = await browser.newContext({ ignoreHTTPSErrors: true }), page = await context.newPage();
  const probe = (t) => B + '/p?t=' + t + '&n=' + encodeURIComponent(c.name);
  const at = (o, run) => o + '/page?n=' + encodeURIComponent(c.name) + '&run=' + encodeURIComponent(run);
  const hits = async (n, ms = 4000) => { for (const end = Date.now() + ms; (log[c.name] || []).length < n && Date.now() < end;) await wait(20); await wait(600); };
  await page.goto(B + '/set');
  if (c.then === 'old') await wait(121000);
  if (c.start) {
    await page.goto(at({ A, B, C, D }[c.start], ''));
    await page.evaluate((code) => { (0, eval)(code); }, c.run).catch(() => {});
    if (c.then !== 'click') await hits(1);
  } else if (!c.then.startsWith('goto')) {
    await page.goto(probe('page'));
    await hits(1);
  }
  switch (c.then) {
    case 'click': await wait(500); await page.mouse.click(100, 80); break;
    case 'reload': await page.reload(); break;
    case 'away back': await page.goto(A + '/page'); await page.goBack(); break;
    case 'goto A': await page.goto(A + '/to?s=302&u=' + encodeURIComponent(probe('page'))); break;
    case 'goto B': await page.goto(B + '/to?s=302&u=' + encodeURIComponent(probe('page'))); break;
    case 'goto-sw': await page.goto(probe('page')); break;
    case 'a-link-sw': await page.goto(at(A, '')); await page.evaluate(() => { link().click(); }); break;
    case 'a-image-sw': await page.goto(at(A, "new Image().src = probe('image')")); break;
    case 'a-frame-sw': await page.goto(at(A, "add('iframe', { src: probe('page') })")); break;
  }
  if (c.then && c.then !== 'old') await hits(c.start && c.then !== 'click' || !c.then.startsWith('goto') ? 2 : 1);
  const last = await context.newPage();
  await last.goto(B + '/show?n=' + encodeURIComponent(c.name));
  await context.close();
  return `${c.name}: ${(log[c.name] || ['nothing']).join(', ')} / stored ${letters(log['show ' + c.name], 'r-')}`;
}
const out = [];
let next = 0;
const slow = cases.filter((c) => c.then === 'old'), fast = cases.filter((c) => c.then !== 'old');
const one = async (c) => { out[cases.indexOf(c)] = await run(c).catch((e) => `${c.name}: failed: ${String(e).split('\n')[0]}`); };
await Promise.all([...slow.map(one), ...Array.from({ length: 6 }, async () => { while (next < fast.length) await one(fast[next++]); })]);
console.log(out.join('\n'));
await browser.close();
process.exit(0);
