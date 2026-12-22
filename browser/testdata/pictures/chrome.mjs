// Takes Chrome's pictures of the pages of this folder:
//   node chrome.mjs [page.html ...]
// data-size on a page's html element is the size of its picture, the page's
// .png; TestPicturesAsChrome compares scout's: up to data-differ pixels may
// differ (antialiased edges).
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
  const [width, height] = fs.readFileSync(file, 'utf8').match(/data-size=(\d+)x(\d+)/).slice(1).map(Number);
  const page = await browser.newPage({ viewport: { width, height } });
  await page.goto('file://' + file);
  await page.screenshot({ path: file.replace(/\.html$/, '.png') });
  await page.close();
}
await browser.close();
