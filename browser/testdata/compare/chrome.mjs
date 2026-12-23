// Records what Chrome says to the pages of this folder:
//   node chrome.mjs [name ...]
// name.js is evaluated in name.html and its value, a text of lines, is
// name.txt. TestAsChrome (compare_test.go) asks scout the same. The lines
// scout answers otherwise are in name.scout.txt (written with
// UPDATE_COMPARE=1), each with its number: gaps, and differences meant to be
// there (scout has a Mac's text fields; the recording Chrome runs on Linux).
import { createRequire } from 'module';
import fs from 'fs';
import http from 'http';
import path from 'path';
import { fileURLToPath } from 'url';

const { chromium } = createRequire(process.env.NODE_PATH || '/')('playwright');
const dir = path.dirname(fileURLToPath(import.meta.url));
const names = process.argv.length > 2 ? process.argv.slice(2)
  : fs.readdirSync(dir).filter((f) => f.endsWith('.html')).map((f) => f.slice(0, -5));
// the web fonts of font-faces.html (those of font-features.html are below /ot/)
const fonts = ['/good.woff2', '/lazy.woff2'];
const font = fs.readFileSync(path.join(dir, '../../../layout/font/testdata/woff/notoserif-latin.woff2'));
const pixel = Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==', 'base64');
const server = http.createServer((q, r) => {
  const url = q.url.split('?')[0];
  if (url === '/pixel') { // image-origins.html's: ?cors=who may read it&to=where it is
    const { searchParams: p } = new URL(q.url, 'http://host');
    if (p.has('cors')) r.setHeader('access-control-allow-origin', p.get('cors'));
    if (p.has('credentials')) r.setHeader('access-control-allow-credentials', 'true');
    if (p.has('to')) return r.writeHead(302, { location: p.get('to') }).end();
    return r.writeHead(200, { 'content-type': 'image/png' }).end(pixel);
  }
  if (fonts.includes(url)) return r.writeHead(200, { 'content-type': 'font/woff2' }).end(font);
  if (url.startsWith('/ot/')) return r.writeHead(200, { 'content-type': 'font/ttf' }).end(fs.readFileSync(path.join(dir, '../../../layout/font/testdata/ot', path.basename(url))));
  const file = path.join(dir, path.basename(url));
  if (!fs.existsSync(file) || !file.endsWith('.html')) return r.writeHead(404).end();
  r.writeHead(200, { 'content-type': 'text/html' }).end(fs.readFileSync(file));
});
await new Promise((done) => server.listen(0, '127.0.0.1', done));
const origin = `http://127.0.0.1:${server.address().port}`;
const browser = await chromium.launch();
await Promise.all(names.map(async (name) => {
  const page = await (await browser.newContext({ viewport: { width: 1280, height: 720 } })).newPage();
  await page.goto(`${origin}/${name}.html`);
  const text = await page.evaluate(fs.readFileSync(path.join(dir, name + '.js'), 'utf8'));
  fs.writeFileSync(path.join(dir, name + '.txt'), text.replaceAll(origin, 'http://host').replaceAll(origin.replace('127.0.0.1', 'localhost'), 'http://other').trimEnd() + '\n');
}));
await browser.close();
server.close();
