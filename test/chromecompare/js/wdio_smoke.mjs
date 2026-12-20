import { remote } from 'webdriverio';
import { check, eq, finish, wdioOpts, TARGET, BASE } from './harness.mjs';
const t0 = Date.now();
const browser = await remote(wdioOpts({}, { logLevel: process.env.LL || 'error' }));
const startMs = Date.now() - t0;
const $ = s => browser.$(s), $$ = s => browser.$$(s);
console.log('session', browser.sessionId, 'bidi:', browser.isBidi, Date.now() - t0, 'ms');
await check('url', async () => { await browser.url(BASE + 'index.html'); return eq(await browser.getTitle(), 'Test Page'); });
await check('getUrl', async () => eq(await browser.getUrl(), BASE + 'index.html'));
await check('$ getText', async () => eq(await $('#h').getText(), 'Hello World'));
await check('$$ length', async () => eq((await $$('.para')).length, 2));
await check('click', async () => { await $('#btn').click(); return eq(await $('#out').getText(), 'clicked 1'); });
await check('setValue', async () => { await $('#name').setValue('hello'); return eq(await $('#name').getValue(), 'hello'); });
await check('addValue', async () => { await $('#name').addValue('!'); return eq(await $('#name').getValue(), 'hello!'); });
await check('execute', async () => eq(await browser.execute((a, b) => a + b, 1, 2), 3));
await check('execute element', async () => eq(await browser.execute(el => el.id, await $('#h')), 'h'));
await check('execute promise', async () => eq(await browser.execute(() => new Promise(r => setTimeout(() => r('ok'), 20))), 'ok'));
await check('isDisplayed', async () => eq([await $('#h').isDisplayed(), await $('#hidden').isDisplayed()], [true, false]));
await check('selectByAttribute', async () => { await $('#sel').selectByAttribute('value', 'b'); return eq(await $('#sel').getValue(), 'b'); });
await check('waitForExist', async () => {
  await browser.execute(() => setTimeout(() => { const p = document.createElement('p'); p.id = 'late'; document.body.append(p); }, 200));
  return await $('#late').waitForExist({ timeout: 3000 });
});
await check('frame', async () => {
  const page = await browser.url(BASE + 'index.html');
  const fr = await page.frame({ selector: '#fr' });
  return eq([await fr.$('#fp').getText(), await fr.execute(() => location.pathname)], ['in frame', '/frame.html']);
});
await check('alert', async () => {
  const seen = [];
  const h = d => { seen.push(d.message()); d.accept(); };
  browser.on('dialog', h);
  await $('#al').click();
  await browser.pause(100);
  browser.off('dialog', h);
  return eq(seen, ['hi there']);
});
await check('alert classic', async () => {
  const s2 = await remote(wdioOpts({ 'wdio:enforceWebDriverClassic': true }, { logLevel: 'error' }));
  try {
    await s2.url(BASE + 'index.html');
    await (await s2.$('#al')).click();
    const t = await s2.getAlertText(); await s2.acceptAlert();
    return eq([s2.isBidi, t], [false, 'hi there']);
  } finally { await s2.deleteSession(); }
});
await check('screenshot', async () => (await browser.takeScreenshot()).length > 1000);
await check('cookies', async () => { await browser.url(BASE + 'second.html'); return (await browser.getCookies()).map(c => c.name); });
await check('setCookies', async () => { await browser.setCookies({ name: 'x', value: 'y' }); return eq((await browser.getCookies({ name: 'x' }))[0]?.value, 'y'); });
await check('back', async () => { await browser.url(BASE + 'index.html'); await browser.back(); return eq(await browser.getTitle(), 'Second'); });
await check('newWindow', async () => {
  const first = await browser.getWindowHandle();
  const ctx = await browser.newWindow(BASE + 'index.html');
  const hs = await browser.getWindowHandles();
  await browser.switchToWindow(ctx.contextId ?? hs.find(h => h !== first));
  const t = await browser.getTitle();
  await browser.closeWindow();
  await browser.switchToWindow(first);
  return eq([t, hs.length, await browser.getTitle()], ['Test Page', 2, 'Second']);
});
await check('closed context', async () => {
  const ctx = await browser.newWindow(BASE + 'index.html');
  const id = ctx.contextId;
  await browser.browsingContextClose({ context: id });
  try { await browser.browsingContextNavigate({ context: id, url: BASE + 'index.html', wait: 'complete' }); } catch (e) { return String(e.message).slice(0, 60); }
  throw new Error('navigate to a closed context succeeded');
});
await check('shadow $', async () => { await browser.url(BASE + 'index.html'); return eq(await $('#host').shadow$('#inner').getText(), 'shadow text'); });
await check('deep selector', async () => eq(await $('>>>#inner').getText(), 'shadow text'));
await check('keys', async () => { await browser.url(BASE + 'index.html'); await $('#name').click(); await browser.keys(['a', 'b', 'Backspace']); return eq(await $('#name').getValue(), 'a'); });
await check('console via bidi', async () => {
  if (!browser.isBidi) return 'no bidi';
  const msgs = [];
  await browser.sessionSubscribe({ events: ['log.entryAdded'] });
  browser.on('log.entryAdded', e => msgs.push(e.text));
  await browser.execute(() => console.log('from page'));
  await browser.pause(100);
  return eq(msgs.includes('from page'), true);
});
await check('pageSource', async () => (await browser.getPageSource()).includes('Test Page'));
await browser.deleteSession();
const fails = finish({ version: browser.capabilities.browserVersion, startMs, totalMs: Date.now() - t0 });
console.log('fails:', fails, 'time', Date.now() - t0, 'ms');
process.exit(fails ? 1 : 0);
