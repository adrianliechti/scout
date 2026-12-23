// URLs and their parameters, each changing the other.
(() => {
  const out = [];
  const say = (name, f) => { let v; try { v = f(); } catch (e) { v = e.name + ': ' + e.message; } out.push(name + ': ' + JSON.stringify(v)); };
  const all = (u) => [u.href, u.search, u.hash, u.searchParams.toString(), [...u.searchParams], u.searchParams.size];
  const urls = ['http://a.b/c?x=1&y=2#h', 'http://a.b/?', 'http://a.b', 'http://a.b/?a=%C3%A9&b=é+z%20q&&=&c', 'data:text/plain,?q=1#f', 'data:x#f', 'mailto:x@y.z?subject=a b&cc=%zz',
    'http://a.b/?a=%ff%fe&b=%e2%82&c=%f0%9f%98%80&d=%ed%a0%80&e=%c3é&f=%F0%9F%98&g=%e2%28%a1', "http://a.b/?q='\"<>`{}|\\^~!*()", 'http://a.b/?\ud800=\udc00', 'http://ü.example/?ü=ß', 'javascript:x?y=1'];
  for (const s of urls) say('read ' + s, () => all(new URL(s)));
  const edits = {
    append: (u) => { u.searchParams.append('n é', 'v&w=1+2'); u.searchParams.append('x', '9'); },
    set: (u) => { u.searchParams.set('x', 'new'); u.searchParams.set('y', ''); u.searchParams.set('z', '~*-._\'()!'); },
    delete: (u) => { u.searchParams.delete('x'); u.searchParams.delete('y'); u.searchParams.delete('q'); u.searchParams.delete('subject'); u.searchParams.delete('cc'); },
    'delete value': (u) => { u.searchParams.delete('x', '1'); u.searchParams.delete('y', 'no'); },
    sort: (u) => { u.searchParams.append('b', 1); u.searchParams.append('a', 2); u.searchParams.sort(); },
    search: (u) => { const p = u.searchParams; u.search = '?m=1&n=a b'; return p === u.searchParams && p.get('n'); },
    'search with breaks': (u) => { u.search = 'm=1\t2\n&n=3'; return u.searchParams.get('m'); },
    'search emptied': (u) => { u.search = ''; return [u.searchParams.has('x'), u.href]; },
    'search null': (u) => { u.search = null; return u.search; },
    'then hash': (u) => { u.searchParams.append('k', 'v'); u.hash = 'z'; u.searchParams.append('l', 'w'); u.pathname = '/p'; },
    'then search': (u) => { u.searchParams.append('k', 'v'); u.search = 'only=1'; },
    'then href': (u) => { const p = u.searchParams; p.append('k', 'v'); u.href = 'http://q.r/?s=t'; return [...p]; },
    'emptied and filled': (u) => { for (const k of [...u.searchParams.keys()]) u.searchParams.delete(k); u.searchParams.append('k', 'v'); },
  };
  for (const s of [urls[0], urls[2], urls[4], urls[5], urls[6]]) for (const [k, f] of Object.entries(edits)) say(k + ' ' + s, () => { const u = new URL(s); const r = f(u); return [r, JSON.stringify(u), all(u)]; });
  say('iterating while changing', () => { const u = new URL('http://a.b/?a=1&b=2&c=3'), r = []; for (const [k] of u.searchParams) { r.push(k); if (k === 'a') u.searchParams.delete('b'); } return r; });
  say('iterating while replaced', () => { const u = new URL('http://a.b/?a=1&b=2&c=3'), r = []; for (const [k] of u.searchParams) { r.push(k); if (k === 'a') u.search = '?x=1&y=2&z=3&w=4'; } return r; });
  const inits = { undefined: undefined, null: null, empty: '', '?': '?', '??a': '??a=1', '+': 'a+b=c+d&%2B=%2b', number: 12, pairs: [['a', 1], ['b', '\ud83d']], record: { a: 1, 'b c': 'd&e' }, params: new URLSearchParams('q=1&q=2'), 'one item': [['a']], 'no pairs': [1], object: { toString: () => 'x' }, map: new Map([['m', 'n']]) };
  for (const [k, v] of Object.entries(inits)) say('params ' + k, () => { const p = new URLSearchParams(v); return [p.toString(), [...p]]; });
  say('get', () => { const p = new URLSearchParams('a=1&a=2&b='); return [p.get('a'), p.getAll('a'), p.get('b'), p.get('c'), p.has('a', '2'), p.has('a', '3'), p.has('b', undefined)]; });
  say('objects', () => [new URL({ toString: () => 'x?y' }, { toString: () => 'http://b.c/d/' }).href, new URL('?q', new URL('http://a.b/c')).href, URL.canParse('x', undefined), URL.canParse('x', null), URL.parse('x', 'nope')]);
  say('throws', () => new URL({ toString() { throw new RangeError('mine'); } }));
  say('none', () => new URL());
  say('invalid', () => new URL('nope'));
  say('href', () => { const u = new URL('http://a.b/?x=1'); try { u.href = 'nope'; } catch (e) { return [e.message, u.href, [...u.searchParams]]; } });
  const fd = new FormData(); fd.append('a\ud800', 'b\udfff'); say('form data', () => [...fd]);
  return out.join('\n');
})()
