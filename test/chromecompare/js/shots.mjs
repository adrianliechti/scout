import fs from 'node:fs';
import { pptrBrowser, TARGET, BASE, RESULTS_DIR } from './harness.mjs';
const b = await pptrBrowser();
const page = (await b.pages())[0] || await b.newPage();
await page.setViewport({ width: 1280, height: 800, deviceScaleFactor: 1 });
for (const name of ['index', 'layout']) {
  await page.goto(`${BASE}${name}.html`);
  let shot;
  try { shot = await page.screenshot({ fullPage: true }); } catch (e) { console.log('fullPage failed:', e.message); shot = await page.screenshot(); }
  fs.writeFileSync(`${RESULTS_DIR}/shot-${name}-${TARGET}.png`, shot);
  console.log(TARGET, name, shot.length, 'bytes', await page.evaluate(() => [document.documentElement.scrollHeight, devicePixelRatio]));
}
await b.close();
