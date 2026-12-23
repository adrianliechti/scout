// Writes rules.json, Chrome's results for the shaders in rules.txt:
//   node chrome.mjs
import { createRequire } from 'node:module';
import { readFileSync, writeFileSync } from 'node:fs';
const { chromium } = createRequire(import.meta.url)('playwright');
const here = (name) => new URL(name, import.meta.url);

const rules = readFileSync(here('rules.txt'), 'utf8').split('\n').filter((l) => l && !l.startsWith('#'));
const browser = await chromium.launch({ args: ['--use-angle=swiftshader', '--enable-unsafe-swiftshader', '--ignore-gpu-blocklist'] });
const page = await browser.newPage();
const out = await page.evaluate((rules) => {
  const one = document.createElement('canvas').getContext('webgl');
  for (const n of ['OES_standard_derivatives', 'EXT_shader_texture_lod', 'EXT_frag_depth', 'WEBGL_draw_buffers']) one.getExtension(n);
  const two = document.createElement('canvas').getContext('webgl2');
  const compose = (kind, src) => {
    const lead = /^(?:#.*\n)*/.exec(src)[0];
    return (/[VF]/.test(kind) ? '#version 300 es\n' : '') + lead + { v: '', V: '', f: 'precision mediump float;', F: 'precision mediump float; out vec4 c;' }[kind] + src.slice(lead.length);
  };
  const clean = (log) => (log || '').replace(/\0/g, '').trim();
  return rules.map((line) => {
    const kind = line.split(' ', 1)[0];
    const parts = line.slice(kind.length + 1).replaceAll('\\n', '\n').split(' ~~ ');
    const gl = kind.toLowerCase() === kind ? one : two;
    const sources = parts.map((src, i) => compose(kind[i], src));
    const shaders = sources.map((src, i) => {
      const s = gl.createShader(kind[i].toLowerCase() === 'v' ? gl.VERTEX_SHADER : gl.FRAGMENT_SHADER);
      gl.shaderSource(s, src);
      gl.compileShader(s);
      return s;
    });
    const bad = shaders.find((s) => !gl.getShaderParameter(s, gl.COMPILE_STATUS));
    let ok = !bad, log = clean(gl.getShaderInfoLog(bad || shaders[0]));
    if (parts.length > 1 && ok) {
      const p = gl.createProgram();
      for (const s of shaders) gl.attachShader(p, s);
      gl.linkProgram(p);
      ok = gl.getProgramParameter(p, gl.LINK_STATUS);
      log = clean(gl.getProgramInfoLog(p));
      gl.deleteProgram(p);
    }
    for (const s of shaders) gl.deleteShader(s);
    return { rule: line, sources, ok, log };
  });
}, rules);
writeFileSync(here('rules.json'), JSON.stringify(out, null, 1) + '\n');
await browser.close();
console.log(out.length, 'rules,', out.filter((r) => r.ok).length, 'valid');
