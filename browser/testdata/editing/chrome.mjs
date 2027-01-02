// Records what Chrome makes of the keys of a cases.json, in the chrome.txt
// beside it: node chrome.mjs [name], which prints just the cases whose name
// starts so. DIR=../focus/ takes those of another directory.
import { createRequire } from 'module';
import fs from 'fs';
const { chromium } = createRequire('/')('playwright');
const here = new URL('.', import.meta.url).pathname, dir = here + (process.env.DIR || ''), only = process.argv[2] || '';
const cases = JSON.parse(fs.readFileSync(dir + 'cases.json')).filter((c) => c.name.startsWith(only));
const script = fs.readFileSync(here + 'page.js', 'utf8'), head = fs.readFileSync(here + 'page.html', 'utf8');
const b = await chromium.launch(), out = [];
// fields fills in the segments of date and time fields: [the focused one],
// and * for a focused picker button. Only a year filled in from the clock is YYYY.
const fields = async (cdp, s, currentYear) => {
  const { root } = await cdp.send('DOM.getDocument', { depth: -1, pierce: true });
  const shadows = {}, walk = (n) => {
    const a = n.attributes || [];
    if (n.shadowRoots) shadows[a[a.indexOf('id') + 1]] = n.shadowRoots[0].nodeId;
    for (const x of n.children || []) walk(x);
  };
  walk(root);
  for (const [id, nodeId] of Object.entries(shadows)) {
    if (!s.includes('§' + id + ' ')) continue;
    const { object } = await cdp.send('DOM.resolveNode', { nodeId });
    const { result } = await cdp.send('Runtime.callFunctionOn', { objectId: object.objectId, returnByValue: true, functionDeclaration: `function() {
      const at = this.activeElement;
      return [...this.querySelectorAll('[role=spinbutton], [pseudo=-webkit-datetime-edit-text]')].map((e) =>
        (e === at ? '[' : e.hasAttribute('disabled') ? '(' : '') + e.textContent + (e === at ? ']' : e.hasAttribute('disabled') ? ')' : '')).join('') + (at && at.id === 'picker' ? '*' : '');
    }` });
    s = s.replace('§' + id + ' ', result.value + ' ');
  }
  return currentYear ? s.replaceAll(new Date().getFullYear(), 'YYYY') : s;
};
const run = async (c) => {
  const ctx = await b.newContext({ viewport: { width: 1280, height: 720 } }), p = await ctx.newPage();
  await p.setContent(head.replace('KIND', c.kind) + (c.html || '<input id=i size=40><input id=j size=40><input id=pw type=password><textarea id=t rows=4 cols=20></textarea>'));
  await p.addScriptTag({ content: script });
  await p.evaluate(c.setup);
  await p.waitForTimeout(20);
  await p.evaluate('L.length = 0');
  const cdp = c.kind === 'date' ? await ctx.newCDPSession(p) : null;
  const state = async () => {
    const s = await p.evaluate('S()');
    return cdp ? fields(cdp, s, c.currentYear) : s;
  };
  let s = '## ' + c.name + '\n';
  if (c.kind === 'rich' || cdp) s += '· ' + await state() + '\n';
  for (const k of c.keys) {
    if (k[0] === '!') await p.evaluate(k.slice(1));
    else if (k[0] === '"') await p.keyboard.type(k.slice(1));
    else if (k[0] === '@') await p.mouse.click(...await p.evaluate('AT(' + JSON.stringify(k.slice(1)) + ')'));
    else await p.keyboard.press(k);
    // (select events come with the next frame)
    await p.evaluate('new Promise((done) => requestAnimationFrame(() => setTimeout(done)))');
    s += k + ' → ' + await state() + '\n';
  }
  await ctx.close();
  return s;
};
let next = 0; // (one at a time: they share the clipboard)
while (next < cases.length) out.push(await run(cases[next++]));
await b.close();
if (only) console.log(out.join(''));
else fs.writeFileSync(dir + 'chrome.txt', out.join(''));
