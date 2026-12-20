// Shared by the smoke suites: TARGET=scout|chrome picks the browser,
// RESULTS=<file> receives every check's outcome and timing as JSON.
import fs from 'node:fs';
import puppeteer from 'puppeteer-core';

export const TARGET = process.env.TARGET || 'scout';
export const CHROME = process.env.CHROME_BIN || '/opt/pw-browsers/chromium';
export const BASE = `http://127.0.0.1:${process.env.SITE_PORT || 8765}/`;
export const RESULTS_DIR = process.env.RESULTS_DIR || 'results';
const SCOUT_PORT = process.env.SCOUT_PORT || 4444;
const DRIVER_PORT = process.env.CHROMEDRIVER_PORT || 9515;
const CHROME_ARGS = ['--headless=new', '--no-sandbox', '--window-size=1280,800', ...(process.env.NO_BFCACHE ? ['--disable-features=BackForwardCache'] : [])];
const results = [];
let fails = 0;

export async function check(name, fn) {
  const t = performance.now();
  try {
    const r = await fn();
    const ms = performance.now() - t;
    const value = r === undefined ? null : JSON.stringify(r)?.slice(0, 120);
    results.push({ name, ok: true, value, ms });
    console.log('ok  ', name, value ?? '');
  } catch (e) {
    const ms = performance.now() - t;
    fails++;
    const error = String(e && e.message || e).split('\n')[0].slice(0, 300);
    results.push({ name, ok: false, error, ms });
    console.log('FAIL', name, error);
  }
}

export const eq = (a, b) => { if (JSON.stringify(a) !== JSON.stringify(b)) throw new Error(`${JSON.stringify(a)} != ${JSON.stringify(b)}`); return a; };

// Puppeteer over WebDriver BiDi on both sides.
// TARGET=chrome goes through chromedriver's BiDi endpoint, as scout's does;
// TARGET=chrome-launch uses puppeteer.launch and its in-process BiDi mapper.
export async function pptrBrowser() {
  if (TARGET === 'chrome-launch') {
    return puppeteer.launch({ executablePath: CHROME, protocol: 'webDriverBiDi', headless: true, args: ['--no-sandbox'], protocolTimeout: 15000 });
  }
  if (TARGET === 'chrome') {
    return puppeteer.connect({
      browserWSEndpoint: `ws://127.0.0.1:${DRIVER_PORT}/session`, protocol: 'webDriverBiDi', protocolTimeout: 15000,
      capabilities: { alwaysMatch: { 'goog:chromeOptions': { binary: CHROME, args: CHROME_ARGS } } },
    });
  }
  return puppeteer.connect({ browserWSEndpoint: `ws://127.0.0.1:${SCOUT_PORT}/session`, protocol: 'webDriverBiDi', protocolTimeout: 15000 });
}

// WebdriverIO remote() options: scout driver or chromedriver.
export function wdioOpts(caps = {}, extra = {}) {
  if (TARGET === 'chrome') {
    return { hostname: '127.0.0.1', port: +DRIVER_PORT, ...extra, capabilities: { browserName: 'chrome', ...caps, 'goog:chromeOptions': { binary: CHROME, args: CHROME_ARGS } } };
  }
  return { hostname: '127.0.0.1', port: +SCOUT_PORT, ...extra, capabilities: { browserName: 'chrome', ...caps } };
}

export function finish(extra = {}) {
  if (process.env.RESULTS) fs.writeFileSync(process.env.RESULTS, JSON.stringify({ target: TARGET, ...extra, results }, null, 1));
  return fails;
}
