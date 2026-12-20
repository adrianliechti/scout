// Records what Chrome's ICU ships beyond CLDR itself, for cldrgen:
// which locales each Intl service supports and the lists of
// Intl.supportedValuesOf. Run it with Playwright's Chromium:
//
//	NODE_PATH=$(npm root -g) node probe.js CLDR_DIR > chrome.json
//
// CLDR_DIR is the directory of the cldr-json packages (cldr-core).
const { chromium } = require('playwright');
const fs = require('fs');
const path = require('path');

const dir = process.argv[2];
const core = (f) => JSON.parse(fs.readFileSync(path.join(dir, 'cldr-core', f)));
const cldrLocales = [...core('availableLocales.json').availableLocales.full, ...core('defaultContent.json').defaultContent];
// ICU also has alias locales without the script (zh-TW for zh-Hant-TW),
// and the deprecated tags it canonicalizes.
const aliases = cldrLocales.map((l) => l.split('-')).filter((p) => p.length === 3 && /^[A-Z][a-z]{3}$/.test(p[1])).map((p) => p[0] + '-' + p[2]);
const locales = [...new Set([...cldrLocales, ...aliases, 'no-NO', 'iw', 'iw-IL', 'in', 'in-ID', 'tl', 'tl-PH', 'mo', 'sh', 'ji'])].sort();

(async () => {
  const b = await chromium.launch();
  const p = await b.newPage();
  const r = await p.evaluate((locales) => {
    const out = { version: navigator.userAgent.match(/Chrome\/([\d.]+)/)[1], supported: {}, values: {} };
    for (const k of ['NumberFormat', 'DateTimeFormat', 'Collator', 'PluralRules', 'RelativeTimeFormat', 'ListFormat', 'DisplayNames', 'Segmenter']) {
      out.supported[k] = locales.filter((l) => { try { return Intl[k].supportedLocalesOf([l]).length > 0; } catch (e) { return false; } });
    }
    // the locale each one resolves to (its own data, or a fallback)
    out.resolved = {};
    for (const k of ['NumberFormat', 'DateTimeFormat', 'Collator', 'PluralRules', 'RelativeTimeFormat', 'ListFormat', 'DisplayNames']) {
      const m = {};
      for (const l of locales) { const r = new Intl[k](l, k === 'DisplayNames' ? { type: 'language' } : undefined).resolvedOptions().locale; if (r !== l) m[l] = r; }
      out.resolved[k] = m;
    }
    for (const k of ['calendar', 'collation', 'currency', 'numberingSystem', 'timeZone', 'unit']) out.values[k] = Intl.supportedValuesOf(k);
    return out;
  }, locales);
  process.stdout.write(JSON.stringify(r, null, 1) + '\n');
  await b.close();
})();
