// Same workload on scout and Chrome, both through Puppeteer over BiDi
// (Chrome via chromedriver). Memory is PSS summed over the browser's
// processes: the scout driver process, or every process chromedriver started.
import fs from 'node:fs';
import { execFileSync } from 'node:child_process';
import { pptrBrowser, TARGET, BASE, RESULTS_DIR } from './harness.mjs';

function serverPid() {
  const pat = TARGET === 'scout'
    ? `scout driver --addr 127.0.0.1:${process.env.SCOUT_PORT || 4444}`
    : `chromedriver --port=${process.env.CHROMEDRIVER_PORT || 9515}`;
  try { return +execFileSync('pgrep', ['-o', '-f', pat]).toString().trim(); } catch { return 0; }
}
function pids() {
  const root = serverPid();
  if (!root || TARGET === 'scout') return root ? [root] : [];
  const kids = new Map();
  for (const line of execFileSync('ps', ['-eo', 'pid=,ppid=']).toString().trim().split('\n')) {
    const [pid, ppid] = line.trim().split(/\s+/).map(Number);
    if (!kids.has(ppid)) kids.set(ppid, []);
    kids.get(ppid).push(pid);
  }
  const out = [], stack = [...(kids.get(root) || [])];
  while (stack.length) { const p = stack.pop(); out.push(p); stack.push(...(kids.get(p) || [])); }
  return out;
}
function pssMB() {
  let kb = 0;
  for (const p of pids()) {
    try { kb += +fs.readFileSync(`/proc/${p}/smaps_rollup`, 'utf8').match(/^Pss:\s+(\d+) kB/m)[1]; } catch {}
  }
  return Math.round(kb / 1024);
}
async function timed(n, fn) {
  const ts = [];
  for (let i = 0; i < n; i++) { const t = performance.now(); await fn(i); ts.push(performance.now() - t); }
  ts.sort((a, b) => a - b);
  return { n, median: +ts[n >> 1].toFixed(2), total: +ts.reduce((a, b) => a + b, 0).toFixed(1) };
}

const out = { target: TARGET, ops: {}, memMB: {} };
const sleep = ms => new Promise(r => setTimeout(r, ms));

// Memory first, before any heavy work: idle, then 1 and 5 loaded pages.
out.memMB.idle = pssMB();
{
  const b = await pptrBrowser();
  const p = (await b.pages())[0] || await b.newPage();
  await p.goto(BASE + 'index.html');
  await sleep(500);
  out.memMB['1 page'] = pssMB();
  for (let i = 0; i < 4; i++) { const q = await b.newPage(); await q.goto(BASE + 'index.html'); }
  await sleep(500);
  out.memMB['5 pages'] = pssMB();
  await b.close();
}

// Cold start: new session to first page loaded.
out.ops['session start + first load'] = await timed(5, async () => {
  const b = await pptrBrowser();
  const p = (await b.pages())[0] || await b.newPage();
  await p.goto(BASE + 'index.html');
  await b.close();
});

const browser = await pptrBrowser();
const page = (await browser.pages())[0] || await browser.newPage();
await page.setViewport({ width: 1280, height: 800, deviceScaleFactor: 1 });
await page.goto(BASE + 'index.html');

out.ops['goto (page + iframe)'] = await timed(30, () => page.goto(BASE + 'index.html'));
out.ops['evaluate 1+1'] = await timed(200, () => page.evaluate(() => 1 + 1));
out.ops['$eval textContent'] = await timed(200, () => page.$eval('#h', e => e.textContent));
out.ops['click'] = await timed(100, () => page.click('#btn'));
out.ops['type 10 chars'] = await timed(20, async () => { await page.$eval('#name', e => { e.value = ''; }); await page.type('#name', 'abcdefghij'); });
out.ops['screenshot (viewport)'] = await timed(10, () => page.screenshot());
const rows = Array.from({ length: 2000 }, (_, i) => `<tr><td>${i}</td><td>row ${i}</td><td><a href="#${i}">link</a></td></tr>`).join('');
out.ops['setContent 2000-row table'] = await timed(5, () => page.setContent(`<table>${rows}</table>`));
out.ops['querySelectorAll 6000 cells'] = await timed(20, () => page.evaluate(() => document.querySelectorAll('td').length));
out.ops['screenshot 2000-row table'] = await timed(5, () => page.screenshot());

out.memMB['after workload'] = pssMB();
await browser.close();

fs.writeFileSync(`${RESULTS_DIR}/bench-${TARGET}.json`, JSON.stringify(out, null, 1));
console.log(JSON.stringify(out));
