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
const run = async (c) => {
  const ctx = await b.newContext({ viewport: { width: 1280, height: 720 } }), p = await ctx.newPage();
  await p.setContent(head.replace('KIND', c.kind) + (c.html || '<input id=i size=40><input id=j size=40><input id=pw type=password><textarea id=t rows=4 cols=20></textarea>'));
  await p.addScriptTag({ content: script });
  await p.evaluate(c.setup);
  await p.waitForTimeout(20);
  await p.evaluate('L.length = 0');
  let s = '## ' + c.name + '\n';
  if (c.kind === 'rich') s += '· ' + await p.evaluate('S()') + '\n';
  for (const k of c.keys) {
    if (k[0] === '!') await p.evaluate(k.slice(1));
    else if (k[0] === '"') await p.keyboard.type(k.slice(1));
    else if (k[0] === '@') await p.mouse.click(...await p.evaluate('AT(' + JSON.stringify(k.slice(1)) + ')'));
    else await p.keyboard.press(k);
    // (select events come with the next frame)
    await p.evaluate('new Promise((done) => requestAnimationFrame(() => setTimeout(done)))');
    s += k + ' → ' + await p.evaluate('S()') + '\n';
  }
  await ctx.close();
  return s;
};
let next = 0; // (one at a time: they share the clipboard)
while (next < cases.length) out.push(await run(cases[next++]));
await b.close();
if (only) console.log(out.join(''));
else fs.writeFileSync(dir + 'chrome.txt', out.join(''));
