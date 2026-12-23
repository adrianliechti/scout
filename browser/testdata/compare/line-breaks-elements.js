// Where lines break around the boundaries of elements: '|' between lines,
// '#' an inline-block, image or control.
(() => {
  const T = `a<b>b</b>c
a-<b>b</b>
a<b>-b</b>
a<b>-</b>b
漢<b>字</b>漢
漢<b>、</b>漢<b>。</b>
「<b>漢</b>」漢
a<b>漢</b>b
漢<b></b>漢
a <b>b</b> c
a<b> b </b>c
a <b> b </b> c
<b>a </b><b>b</b>
word<a>(x)</a>
word<b>?</b>word
word?<b>word</b>
a—<em>b</em>—c
a/<b>b</b>
<b>a</b>/<b>b</b>
$<b>5</b>
<b>5</b>%
1<b>,</b>5
-<b>5</b>
a<i></i>b
a<i></i>
<i></i>a
<i></i><i></i>
<i></i> <i></i>
<i></i>.
(<i></i>)
<i></i>)
“<i></i>”
<i></i>&nbsp;a
a&nbsp;<i></i>
<i></i>&nbsp;<i></i>
<i></i><b>,</b>
<b><i></i></b><b><i></i></b>
<span class=n><i></i><i></i></span><i></i>
<span class=n>a<i></i></span><i></i>
<nobr>a</nobr><nobr>b</nobr>
<nobr>a </nobr><nobr>b</nobr>
<nobr>a </nobr>b
<nobr>a</nobr> b
a <nobr>b c</nobr>d
<nobr>漢字</nobr>漢字
<nobr>漢字</nobr><nobr>漢字</nobr>
漢<nobr>漢字</nobr>漢
<nobr>a-</nobr>b
<nobr>a-</nobr><nobr>b</nobr>
a-<nobr>b-c</nobr>d
<span class=n>a-<span class=w>b-c</span>-d</span>
<span class=n>漢<span class=w>字</span>漢</span>
<span class=n><span class=w>漢</span><span class=w>字</span></span>
漢<span class=iso>字</span>漢
a<span class=iso>[1]</span><span class=iso>[2]</span>
a<span class="iso n">[1]</span><span class="iso n">[2]</span>
a<sup class=n>[1]</sup><sup class=n>[2]</sup>
a<sup>[1]</sup><sup>[2]</sup>
a-<span class=iso>b</span>
a?<span class=iso>b</span>-c
(<span class=iso>漢</span>)
漢<bdi>字</bdi>漢
漢<span dir=rtl>字</span>漢
漢<span class=emb>字</span>漢
漢<span class=pt>字</span>漢
a<bdo dir=ltr>-</bdo>b
a<u>f</u>b
a<s>f</s>b
漢<s>f</s>漢
a-<s>f</s>b
“<s>f</s>漢
a<br>b
a-<br>-b
(<br>漢
a<wbr>b
漢<wbr>、
a<wbr><b>b</b>
a&ZeroWidthSpace;b
a<b>&ZeroWidthSpace;</b>b
a&NoBreak;-b
漢&NoBreak;字
漢<b>&NoBreak;</b>字
漢<b>&#x300;</b>字
<b class=ba>ab</b>cd
ab<b class=ba>cd</b>ef
<b class=ba>ab</b><b class=ba>cd</b>
<b class=ka>漢字</b>漢字
漢字<b class=ka>漢字</b>
<b class=ka>漢</b><b class=ka>漢</b>
<b class=p>a</b><b class=p>b</b>
<b class=p>漢</b><b class=p>字</b>
<b class=p>a-</b><b class=p>b</b>
a <b class=p></b> b
a<b class=p></b>-b
<button>x</button><button>y</button>
<img width=5 height=5><img width=5 height=5>
<img width=5 height=5>a<img width=5 height=5>
<svg width=5 height=5></svg><svg width=5 height=5></svg>
<span class=pre>a b</span> c
<span class=pre>a </span>b
<span class=pre>a</span>-b
<span class=pw>a  </span>b
<span class=pw>a  </span><i></i>
a<span class=pw>  b</span>
a<!-- x -->-<!-- y -->b
漢<!-- x -->、
<ruby>漢<rt>k</rt></ruby>字
<ruby>漢<rt>k</rt></ruby><ruby>字<rt>k</rt></ruby>
<ruby>ab<rt>k</rt></ruby>cd
<ruby>ab<rt>k</rt></ruby><ruby>cd<rt>k</rt></ruby>
ab<ruby>cd<rt>k</rt></ruby>
（<ruby>漢<rt>k</rt></ruby>）
👩<b>‍</b>💻`.split('\n');
  const out = [];
  for (const w of ['0', '30px']) {
    out.push('width ' + w);
    for (const t of T) {
      const d = document.createElement('div');
      d.className = 't';
      d.style.width = w;
      d.innerHTML = t;
      document.body.append(d);
      const r = document.createRange();
      let s = '', last = null;
      const add = (c, top) => {
        if (last != null && top > last + 8) s += '|';
        last = top;
        s += c;
      };
      const walk = n => {
        for (const c of n.childNodes) {
          if (c.nodeType == 3) {
            for (let i = 0; i < c.data.length;) {
              const ch = String.fromCodePoint(c.data.codePointAt(i));
              r.setStart(c, i);
              r.setEnd(c, i += ch.length);
              const q = r.getClientRects();
              if (q.length && !/[\s\u200b\u2060\u200d\u0300]/.test(ch)) add(ch, q[0].top + q[0].height / 2);
              else s += ch == ' ' || ch == '\u200b' || ch == '\u2060' || ch == '\u200d' || ch == '\u0300' ? '' : ch;
            }
          } else if (c.nodeType == 1) {
            if (c.localName == 'u' || c.localName == 's' || c.localName == 'rt') continue;
            if (/^(i|img|input|button|svg)$/.test(c.localName)) {
              const q = c.getBoundingClientRect();
              add('#', q.top + (q.height > 10 ? q.height / 2 : 5));
            } else walk(c);
          }
        }
      };
      walk(d);
      const h = d.getBoundingClientRect().height;
      d.style.width = 'min-content';
      const min = d.getBoundingClientRect().width;
      out.push(`${t}  →  ${s}  (${Math.round(h / 20)} lines, min ${w == '0' ? Math.round(min * 4) / 4 : '-'})`);
      d.remove();
    }
  }
  return out.join('\n');
})()
