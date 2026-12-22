// Records what Chrome gives for the pages of this folder:
//   node chrome.mjs [page.html ...]
// Each page has a script, #check, whose result (a string or a promise of
// one) goes to the page's .txt; TestPagesAsChrome compares scout's.
import { createRequire } from 'module';
import fs from 'fs';
import path from 'path';
import { fileURLToPath } from 'url';

const { chromium } = createRequire(process.env.NODE_PATH || '/')('playwright');
const dir = path.dirname(fileURLToPath(import.meta.url));
const pages = process.argv.length > 2 ? process.argv.slice(2).map((p) => path.resolve(p))
  : fs.readdirSync(dir).filter((f) => f.endsWith('.html')).map((f) => path.join(dir, f));
const browser = await chromium.launch();
for (const file of pages) {
  const page = await browser.newPage({ viewport: { width: 1000, height: 600 } });
  await page.goto('file://' + file);
  const got = await page.evaluate("eval(document.getElementById('check').textContent)");
  fs.writeFileSync(file.replace(/\.html$/, '.txt'), got + '\n');
  await page.close();
}
await browser.close();
