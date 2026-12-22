// node record.mjs: Chrome's selection after mouse input, for
// TestSelectWithMouse. Each case starts with the page anew.
import { createRequire } from 'module';
import fs from 'fs';
const { chromium } = createRequire('/')('playwright');
const cases = {
  'click text': ['click a@brave'], 'click right of line': ['click a+490'], 'click below': ['click 600,650'], 'click left margin': ['click 2,20'], 'click between': ['click k1+150'],
  drag: ['drag a@brave a@world'], 'drag back': ['drag a@world a@brave'], 'drag across': ['drag a@new b@line'], 'drag across back': ['drag b@line a@new'], 'drag to below': ['drag b@line 600,650'], 'drag to above': ['drag b@line 300,1'], 'drag past right': ['drag a@brave 900,20'], 'drag wrap': ['drag c@long 100,95'],
  'dbl word': ['dbl a@brave'], 'dbl space': ['dbl a@_brave'], 'dbl dont': ["dbl b@don't"], 'dbl foobar': ['dbl b@foo'], 'dbl a_b': ['dbl b@a_b'], 'dbl num': ['dbl b@3.14'], 'dbl url': ['dbl b@example'], 'dbl paren': ['dbl b@(x'], 'dbl comma': ['dbl b@, don'], 'dbl right of line': ['dbl a+490'], 'dbl bold': ['dbl bb@bold'], 'dbl below': ['dbl 600,650'],
  'dbl drag': ['dbldrag a@brave a@world'], 'dbl drag back': ['dbldrag a@world a@brave'], 'dbl drag across': ['dbldrag a@brave b@line'],
  'triple': ['triple a@brave'], 'triple br': ['triple br@second'], 'triple cell': ['triple t1@cell'], 'triple flex': ['triple k1@flex'], 'triple drag': ['tripledrag a@brave b@line'], 'triple drag back': ['tripledrag b@line a@brave'],
  'shift': ['click a@brave', 'shift a@world'], 'shift back': ['click a@world', 'shift a@brave'], 'shift twice': ['click a@brave', 'shift b@line', 'shift a@new'], 'shift after dbl': ['dbl a@brave', 'shift a@world'], 'shift after dbl back': ['dbl a@new', 'shift a@Hello'], 'shift from nothing': ['shift a@brave'],
  'press in selection': ['drag a@brave a@world', 'down a@new', 'up'], 'dbl then click': ['dbl a@brave', 'wait', 'click a@world'], 'dbl then click inside': ['dbl a@brave', 'wait', 'click a@rave'],
  none: ['drag a@brave a@world', 'click n@select'], 'none drag': ['drag n@select b@line'], 'into none': ['drag c@long n@select'], 'over none': ['drag a@brave l@and'], all: ['click al@or'], 'all drag': ['drag a@brave al@or'],
  'pd mousedown': ['drag a@brave a@world', 'pd mousedown', 'click b@line'], 'pd selectstart': ['pd selectstart', 'drag b@line b@foo'], 'pd selectstart dbl': ['pd selectstart', 'dbl b@line'],
  button: ['drag a@brave a@world', 'click bt'], input: ['drag a@brave a@world', 'click in+20'], link: ['drag a@brave a@world', 'click ln+10'], 'link drag': ['drag ln+10 b@line'], image: ['click im'], 'image drag': ['drag im+10 b@line'], 'over image': ['drag l@and l@image'], 'over controls': ['drag l@image l@end'], 'dbl image': ['dbl im+10'],
  right: ['drag a@brave a@world', 'right a@new'], 'right outside': ['drag a@brave a@world', 'right b@line'], cells: ['drag t1@one t2@two'], 'cells down': ['drag t1@one t3@three'], 'below left': ['click 30,650'], 'above right': ['click 300,1'], 'above left': ['click 40,1'], 'drag above left': ['drag b@line 60,1'], 'drag below left': ['drag b@line 30,650'], 'dbl link': ['dbl ln+10'], 'triple link': ['triple ln+10'], 'shift link': ['click a@brave', 'shift ln+10'], 'dbl button': ['dbl bt+10'], 'dbl none': ['dbl n@select'], 'triple ce': ['triple ce@words'], 'all dbl': ['dbl al@or'], 'dbl sel': ['drag a@brave a@world', 'dbl a@new'], 'dbl over control': ['dbldrag l@and l@end'], 'drag outside top': ['drag b@line 60,-20'], 'drag outside bottom': ['drag b@line 60,740'], 'drag outside left': ['drag b@line -5,20'],
  editable: ['click ce@words'], 'editable drag': ['drag ce@words ce@here'], 'editable drag out': ['drag ce@words a@brave'], 'into editable': ['drag br@part ce@words'], 'dbl editable': ['dbl ce@words'],
};
// where the ends of a selection are: next to a text's start and end
const ends = {};
for (const n of ['br', 'br2', 'img', 'ws', 'com', 'block', 'abs', 'span', 'after', 'space', 'space2', 'nested', 'hid', 'btn', 'td', 'ib', 'pre']) {
  const [a, z, i, j] = [n + '-a:0', n + '-z:$', n + '-i:0', n + '-i:$'];
  for (const q of [[a, i], [i, z], [i, a], [j, z], [a, j], [z, j], [z, i]]) ends[n + ' ' + q.map((s) => s.slice(n.length + 1)).join(' ')] = ['drag ' + q.join(' ')];
  ends[n + ' press at end'] = ['drag ' + a + ' ' + i, 'drag ' + i + ' ' + z];
}
const b = await chromium.launch(), ctx = await b.newContext({ viewport: { width: 1280, height: 720 } });
const run = async (html, [name, steps]) => {
  const p = await ctx.newPage(), m = p.mouse, k = p.keyboard;
  await m.move(1200, 700);
  await p.setContent(html);
  let out = name + ':';
  for (const s of steps) {
    const [op, ...rest] = s.split(' '), args = /drag|pd|down|up|wait/.test(op) ? rest : [rest.join(' ')], q = [];
    if (op !== 'pd') for (const a of args) if (a) q.push(await p.evaluate((a) => at(a), a));
    const press = async (n, opt = {}) => { await m.move(...q[0]); for (let i = 1; i <= n; i++) { await m.down({ clickCount: i, ...opt }); if (i < n || !q[1]) await m.up({ clickCount: i, ...opt }); } if (q[1]) { await m.move((q[0][0] + q[1][0]) / 2, (q[0][1] + q[1][1]) / 2); await m.move(...q[1]); await m.up({ clickCount: n }); } };
    switch (op) {
      case 'click': case 'drag': await press(1); break;
      case 'dbl': case 'dbldrag': await press(2); break;
      case 'triple': case 'tripledrag': await press(3); break;
      case 'right': await press(1, { button: 'right' }); break;
      case 'shift': await k.down('Shift'); await press(1); await k.up('Shift'); break;
      case 'down': await m.move(...q[0]); await m.down(); break;
      case 'up': await m.up(); break;
      case 'wait': await p.waitForTimeout(600); break;
      case 'pd': await p.evaluate((t) => { pd = t; }, rest[0]);
    }
    out += '\n\t' + s + ': ' + await p.evaluate('S() + " " + L.splice(0).join()');
  }
  await p.close();
  return out;
};
for (const [page, list] of Object.entries({ selection: cases, ends })) {
  const html = fs.readFileSync(new URL(page + '.html', import.meta.url), 'utf8'), out = [];
  for (const c of Object.entries(list)) out.push(await run(html, c)); // (one page has the focus at a time)
  fs.writeFileSync(new URL(page + '.txt', import.meta.url), out.join('\n') + '\n');
}
await b.close();
