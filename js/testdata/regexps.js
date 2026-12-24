// What regular expressions do around the matching, often enough for them to
// be compiled, with ASCII strings and others.
var out = [], show = m => m === null ? 'null' : JSON.stringify(m) + '@' + m.index + ':' + m.input.length + (m.groups ? JSON.stringify(m.groups) : '') + (m.indices ? JSON.stringify(m.indices) : '');
var strings = ['', 'a', 'foo@bar.com baz@qux.org', 'let x = foo(bar, 1);', '  hello  world  ', 'aXbxc', 'grüße, ÄÖÜ äöü ÿŸ', '日本語 text 日本', 'a\u2028b\r\nc\n', 'x\u{1F600}y\ud83dz', 'ſKkS', '12.5px;3em', '"a\\"b" \'c\'', 'aaaaaaaaaaaaaaaaaaaaab'];
var make = [() => /(\w+)@(\w+)\.(com|org)/g, () => /\s+|\w+|./y, () => /^\s+|\s+$/g, () => /x/gi, () => /[^a-z]+/i, () => /[ä-ü]+/g, () => /(?<year>\d+)(?:\.(?<rest>\d+))?/d, () => /./gu, () => /[日-本]+|語/, () => /\bw|\Bl/g, () => /^.*$/gm,
  () => /(["'])((?:\\.|(?!\1).)*)\1/g, () => /(a+)+b/, () => /(?:)/g, () => /(?<=\s)\S/g, () => /\u{1F600}/u, () => /[\s\S]{3}/g, () => /(z)|(a)|(b)/g, () => /[k-s]/gi, () => /é|\u2028|K/, () => /$/];
for (let round = 0; round < 80; round++) {
  if (round < 79) out = []; else out = [];
  for (const f of make) {
    const re = f();
    for (const s of strings) {
      const line = [String(re)];
      line.push(show(re.exec(s)), re.lastIndex, show(re.exec(s)), re.lastIndex, re.test(s), re.lastIndex);
      re.lastIndex = 1; line.push(re.test(s), re.lastIndex);
      re.lastIndex = 50; line.push(re.test(s), re.lastIndex);
      const m = s.match(re); line.push(re.global || m === null ? JSON.stringify(m) : show(m), re.lastIndex, s.search(re));
      line.push(s.replace(re, '[$&$1$<year>$`]'), s.replace(re, (...a) => '<' + a.length + a[0] + '>'), JSON.stringify(s.split(re)), JSON.stringify(s.split(re, 2)));
      if (re.global) line.push([...s.matchAll(re)].map(show).join('/'));
      if (re.test(s)) line.push(RegExp.lastMatch, RegExp.$1, RegExp.leftContext, RegExp['$+']);
      out.push(line.join(' '));
    }
  }
}
// what a script can change
{ const re = /b/g; re.lastIndex = { valueOf() { out.push('valueOf'); return 1; } }; out.push(re.test('abab'), re.lastIndex); }
{ const re = Object.freeze(/b/g); try { re.test('ab'); } catch (e) { out.push(e.name); } const no = Object.freeze(/b/); out.push(no.test('ab')); }
{ const re = /b/; re.exec = s => ({ index: 7, 0: 'own' }); out.push('ab'.replace(re, 'x'), re.test('zz'), 'ab'.match(re)[0]); }
{ class R extends RegExp { exec(s) { const m = super.exec(s); if (m) m[0] = m[0].toUpperCase(); return m; } } out.push('abcb'.replace(new R('b', 'g'), '$&!'), new R('b').test('ab'), 'abcb'.split(new R('b')).join()); }
{ const re = /a/g; const text = { toString() { RegExp.prototype.exec = function () { return null; }; return 'x'; } }; const exec = RegExp.prototype.exec; out.push('aaa'.replace(re, text)); out.push(re.test('a'), 'a'.match(re)); RegExp.prototype.exec = exec; out.push('aaa'.replace(re, 'y')); }
{ const replace = RegExp.prototype[Symbol.replace]; RegExp.prototype[Symbol.replace] = function (s, v) { return 'mine ' + s; }; out.push('aaa'.replace(/a/, 'b')); RegExp.prototype[Symbol.replace] = replace; }
{ const old = Object.getOwnPropertyDescriptor(RegExp, Symbol.species); Object.defineProperty(RegExp, Symbol.species, { get() { return class extends RegExp { exec(s) { out.push('species'); return null; } }; }, configurable: true }); out.push('a,b'.split(/,/).length, 'a,b'.match(/,/)[0], 'a,b'.replace(/,/, '')); Object.defineProperty(RegExp, Symbol.species, old); out.push('a,b'.split(/,/).length); }
{ const m = /(a)(b)?(c)(d)(e)?/.exec('xacd'); m.push(1); m.index = 9; m.extra = 2; out.push(JSON.stringify(m), Object.keys(m).join(), m.length, 2 in m, Object.keys(/a/.exec('a')).join(), Array.isArray(m)); }
{ const re = /a(b)?/; let s = 0; for (let i = 0; i < 300; i++) { const m = re.exec(i % 3 ? 'xab' : 'é' + 'a'.repeat(i + 1)); s += m.index + (m[1] === undefined ? 1 : 0) + m.input.length; } out.push(s); }
{ let s = 'ab'.repeat(20000); out.push(s.replace(/(a)(b)/g, '$2$1').length, /^(?:a|b)*$/.test(s), /^(?:(a)|b)*c/.test(s), (s + 'é').match(/(?:ab)+/)[0].length, (s + 'é').search(/é/)); }
out.map(String).join('\n').replace(/[^\n -~]/g, c => '\\u' + c.charCodeAt().toString(16));
