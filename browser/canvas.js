(function (N) {
  'use strict';
  // The 2D context: state, paths and argument checks live here; the bitmap
  // and the drawing model (paint, shadows, compositing, clipping, images,
  // pixel access) are in canvas2d.go, reached through the N.cv* natives;
  // fonts, text metrics and text drawing in canvas_text.go. WebGL and
  // WebGPU use the same surfaces. Their interfaces are in gpu.js.
  // The bitmaprenderer context shows ImageBitmaps.
  const G = globalThis;
  if (typeof EventTarget !== 'function') return;
  const define = (obj, name, value) =>
    Object.defineProperty(obj, name, { value, writable: true, configurable: true, enumerable: false });
  const defineGlobal = (name, value) => define(G, name, value);
  const tag = (cls, name) =>
    Object.defineProperty(cls.prototype, Symbol.toStringTag, { value: name, configurable: true });
  const KEY = {};
  const illegal = () => { throw new TypeError('Illegal constructor'); };
  const isObject = (v) => v !== null && (typeof v === 'object' || typeof v === 'function');
  const domErr = (msg, name) => new DOMException(msg, name);
  // An element of any document's realm.
  const isElement = (v, iface) => typeof N.implementsInterface === 'function' && N.implementsInterface(v, iface);
  // The image of a VideoFrame: null of a closed one, undefined for anything
  // else. There is none before media.js has run.
  const frameImage = (v) => (N.hasRun('media.js') ? N.videoFrameImage(v) : undefined);
  const indexSize = () => domErr('Index or size is negative or greater than the allowed amount', 'IndexSizeError');
  // imageDataSettings reads an ImageDataSettings dictionary for a context's
  // createImageData() or getImageData(): the color space defaults to the
  // context's.
  const imageDataSettings = (o, c) => {
    if (o !== undefined && o !== null && typeof o !== 'object' && typeof o !== 'function') throw new TypeError("The provided value is not of type 'ImageDataSettings'.");
    const colorSpace = o && o.colorSpace !== undefined ? String(o.colorSpace) : c.settings.colorSpace;
    if (!COLOR_SPACES.includes(colorSpace)) throw new TypeError(`The provided value '${colorSpace}' is not a valid enum value of type PredefinedColorSpace.`);
    const pixelFormat = o && o.pixelFormat !== undefined ? String(o.pixelFormat) : 'rgba-unorm8';
    if (pixelFormat !== 'rgba-unorm8' && pixelFormat !== 'rgba-float16') throw new TypeError(`The provided value '${pixelFormat}' is not a valid enum value of type ImageDataPixelFormat.`);
    return { colorSpace, pixelFormat };
  };
  const need = (have, n, method, iface) => {
    if (have < n) throw new TypeError(`Failed to execute '${method}' on '${iface}': ${n} argument${n > 1 ? 's' : ''} required, but only ${have} present.`);
  };
  const { isFinite } = Number;
  const finiteAll = (...xs) => xs.every((x) => isFinite(x));
  const finite2 = (a, b) => isFinite(a) && isFinite(b);
  const finite4 = (a, b, c, d) => isFinite(a) && isFinite(b) && isFinite(c) && isFinite(d);
  const parseColor = (s) => (typeof N.canvasColor === 'function' ? N.canvasColor(String(s)) : null);
  const setTimeoutRef = setTimeout;

  // [EnforceRange] unsigned long long
  const enforceULL = (v, what) => {
    let n = Number(v);
    if (!Number.isFinite(n) || (n = Math.trunc(n)) < 0 || n > Number.MAX_SAFE_INTEGER) {
      throw new TypeError(`${what}: Value is outside the 'unsigned long long' value range.`);
    }
    return n;
  };
  // WebIDL long (ToInt32-like truncation, non-finite values are 0).
  const long = (v) => { const n = Number(v); return Number.isFinite(n) ? Math.max(-2147483648, Math.min(2147483647, Math.trunc(n))) : 0; };

  // ---------------------------------------------------------------- CanvasGradient / CanvasPattern
  // Their records are what canvas2d.go reads: {type, coords, stops} and
  // {image, rep, matrix}.
  const GRADIENTS = new WeakMap();
  class CanvasGradient {
    constructor(k, rec) { if (k !== KEY) illegal(); GRADIENTS.set(this, rec); }
    addColorStop(offset, color) {
      const rec = GRADIENTS.get(this);
      if (!rec) throw new TypeError('Illegal invocation');
      need(arguments.length, 2, 'addColorStop', 'CanvasGradient');
      const o = Number(offset);
      if (!Number.isFinite(o)) throw new TypeError("Failed to execute 'addColorStop' on 'CanvasGradient': The provided double value is non-finite.");
      if (o < 0 || o > 1) throw domErr(`Failed to execute 'addColorStop' on 'CanvasGradient': The provided value (${o}) is outside the range (0.0, 1.0).`, 'IndexSizeError');
      const c = parseColor(color);
      if (c === null) throw domErr(`Failed to execute 'addColorStop' on 'CanvasGradient': The value provided ('${String(color)}') could not be parsed as a color.`, 'SyntaxError');
      rec.stops.push([o, c]);
    }
  }
  tag(CanvasGradient, 'CanvasGradient');

  const PATTERNS = new WeakMap();
  class CanvasPattern {
    constructor(k, rec) { if (k !== KEY) illegal(); PATTERNS.set(this, rec); }
    setTransform(transform = undefined) {
      const rec = PATTERNS.get(this);
      if (!rec) throw new TypeError('Illegal invocation');
      if (transform === undefined || transform === null) { rec.matrix = [1, 0, 0, 1, 0, 0]; return; }
      if (DOMMatrix && typeof DOMMatrix.fromMatrix === 'function') {
        const m = DOMMatrix.fromMatrix(transform);
        const v = [m.a, m.b, m.c, m.d, m.e, m.f];
        if (finiteAll(...v)) rec.matrix = v;
      }
    }
  }
  tag(CanvasPattern, 'CanvasPattern');
  const isPaint = (v) => typeof v === 'object' && v !== null && (GRADIENTS.has(v) || PATTERNS.has(v));
  const paintOf = (style) => (typeof style === 'string' ? style : GRADIENTS.get(style) || PATTERNS.get(style));

  // ---------------------------------------------------------------- TextMetrics
  const METRICS = new WeakMap();
  class TextMetrics {
    constructor(k) { if (k !== KEY) illegal(); }
  }
  for (const k of ['width', 'actualBoundingBoxLeft', 'actualBoundingBoxRight', 'fontBoundingBoxAscent', 'fontBoundingBoxDescent',
    'actualBoundingBoxAscent', 'actualBoundingBoxDescent', 'hangingBaseline',
    'alphabeticBaseline', 'ideographicBaseline']) {
    Object.defineProperty(TextMetrics.prototype, k, {
      get: Object.getOwnPropertyDescriptor({ get [k]() { const m = METRICS.get(this); if (!m) throw new TypeError('Illegal invocation'); return m[k]; } }, k).get,
      enumerable: true, configurable: true,
    });
  }
  tag(TextMetrics, 'TextMetrics');

  // ---------------------------------------------------------------- fonts
  // The font attribute is parsed and serialized in canvas_text.go (cvFont):
  // [serialization, size in px, font-stretch keyword, small-caps].
  const parseFont = (value, canvas, smallCaps) => (typeof N.cvFont === 'function' ? N.cvFont(String(value), canvas, smallCaps) : null);

  // ---------------------------------------------------------------- paths
  // A path is a list of commands canvas2d.go decodes: 0 moveTo x y,
  // 1 lineTo x y, 2 cubic x1 y1 x2 y2 x y, 3 close. A context's current path
  // holds device coordinates (points are transformed as they are added); a
  // Path2D's are its own, transformed when it is drawn.
  class PathData {
    constructor() { this.d = []; this.sx = 0; this.sy = 0; this.lx = 0; this.ly = 0; this.has = false; }
    clear() { this.d.length = 0; this.sx = this.sy = this.lx = this.ly = 0; this.has = false; }
    move(x, y) { this.d.push(0, x, y); this.sx = this.lx = x; this.sy = this.ly = y; this.has = true; }
    line(x, y) { if (!this.has) { this.move(x, y); return; } this.d.push(1, x, y); this.lx = x; this.ly = y; }
    cubic(x1, y1, x2, y2, x, y) { this.d.push(2, x1, y1, x2, y2, x, y); this.lx = x; this.ly = y; }
    // Closing starts a new subpath at the closed one's first point.
    close() { if (!this.has) return; this.d.push(3, 0, this.sx, this.sy); this.lx = this.sx; this.ly = this.sy; }
    copy() { const p = new PathData(); Object.assign(p, this); p.d = this.d.slice(); return p; }
  }
  // The point x, y transformed by m (null: not).
  const tx = (m, x, y) => (m ? m[0] * x + m[2] * y + m[4] : x);
  const ty = (m, x, y) => (m ? m[1] * x + m[3] * y + m[5] : y);
  const invert = (m) => {
    const d = m[0] * m[3] - m[1] * m[2];
    if (!d || !Number.isFinite(d)) return null;
    return [m[3] / d, -m[1] / d, -m[2] / d, m[0] / d, (m[2] * m[5] - m[3] * m[4]) / d, (m[1] * m[4] - m[0] * m[5]) / d];
  };
  const TAU = 2 * Math.PI;
  // arcSweep adds an elliptical arc as cubic Béziers of at most 90 degrees.
  function arcSweep(pd, m, x, y, rx, ry, rot, a0, sweep) {
    if (!sweep) return;
    const cr = Math.cos(rot), sr = Math.sin(rot);
    // The unit circle's points u, v are at ox + ax u + bx v, oy + ay u + by v.
    let ax = rx * cr, ay = rx * sr, bx = -ry * sr, by = ry * cr, ox = x, oy = y;
    if (m) {
      const a = m[0], b = m[1], c = m[2], d = m[3];
      const ux = ax, vx = bx;
      ax = a * ux + c * ay; ay = b * ux + d * ay;
      bx = a * vx + c * by; by = b * vx + d * by;
      ox = a * x + c * y + m[4]; oy = b * x + d * y + m[5];
    }
    const n = Math.max(1, Math.ceil(Math.abs(sweep) / (Math.PI / 2) - 1e-9));
    const step = sweep / n;
    const k = 4 / 3 * Math.tan(step / 4);
    let c0 = Math.cos(a0), s0 = Math.sin(a0);
    for (let i = 1; i <= n; i++) {
      const t = i === n ? a0 + sweep : a0 + step * i, c1 = Math.cos(t), s1 = Math.sin(t);
      const u0 = c0 - k * s0, v0 = s0 + k * c0, u1 = c1 + k * s1, v1 = s1 - k * c1;
      pd.cubic(ox + ax * u0 + bx * v0, oy + ay * u0 + by * v0, ox + ax * u1 + bx * v1, oy + ay * u1 + by * v1, ox + ax * c1 + bx * s1, oy + ay * c1 + by * s1);
      c0 = c1; s0 = s1;
    }
  }
  // ellipseTo is the arc()/ellipse() steps: a line to the arc's start, then
  // the arc, never more than a full turn.
  function ellipseTo(pd, m, x, y, rx, ry, rot, a0, a1, ccw) {
    let sweep;
    if (!ccw) { const d = a1 - a0; sweep = d >= TAU ? TAU : ((d % TAU) + TAU) % TAU; } else { const d = a0 - a1; sweep = d >= TAU ? -TAU : -(((d % TAU) + TAU) % TAU); }
    const cr = Math.cos(rot), sr = Math.sin(rot);
    const ex = rx * Math.cos(a0), ey = ry * Math.sin(a0);
    const px = x + ex * cr - ey * sr, py = y + ex * sr + ey * cr;
    pd.line(tx(m, px, py), ty(m, px, py));
    arcSweep(pd, m, x, y, rx, ry, rot, a0, sweep);
  }
  // SVG path data (the Path2D constructor), up to the first error.
  function parseSVGPath(pd, s) {
    let i = 0;
    const n = s.length;
    const ws = () => { while (i < n && ' \t\n\r\f,'.includes(s[i])) i++; };
    const NUM = /[+-]?(?:\d+\.?\d*|\.\d+)(?:[eE][+-]?\d+)?/y;
    const num = () => { ws(); NUM.lastIndex = i; const m = NUM.exec(s); if (!m) return NaN; i = NUM.lastIndex; return parseFloat(m[0]); };
    const flag = () => { ws(); const c = s[i]; if (c === '0' || c === '1') { i++; return c === '1'; } return null; };
    const nums = (k) => { const out = []; for (let j = 0; j < k; j++) { const v = num(); if (Number.isNaN(v)) return null; out.push(v); } return out; };
    const numberNext = () => { ws(); return i < n && '+-.0123456789'.includes(s[i]); };
    let x = 0, y = 0, x0 = 0, y0 = 0, cx = 0, cy = 0, qx = 0, qy = 0, prev = '';
    ws();
    let first = true;
    while (i < n) {
      const c = s[i];
      if (!'MmZzLlHhVvCcSsQqTtAa'.includes(c)) return;
      i++;
      if (first && c !== 'M' && c !== 'm') return;
      first = false;
      const C = c.toUpperCase(), rel = c !== C;
      if (C === 'Z') { pd.close(); x = x0; y = y0; prev = 'Z'; ws(); continue; }
      let k = 0;
      do {
        const ox = rel ? x : 0, oy = rel ? y : 0;
        let a;
        switch (C) {
          case 'M': case 'L':
            if (!(a = nums(2))) return;
            if (C === 'M' && k === 0) { pd.move(a[0] + ox, a[1] + oy); x0 = a[0] + ox; y0 = a[1] + oy; } else pd.line(a[0] + ox, a[1] + oy);
            x = a[0] + ox; y = a[1] + oy;
            break;
          case 'H':
            if (!(a = nums(1))) return;
            x = a[0] + ox; pd.line(x, y);
            break;
          case 'V':
            if (!(a = nums(1))) return;
            y = a[0] + oy; pd.line(x, y);
            break;
          case 'C':
            if (!(a = nums(6))) return;
            pd.cubic(a[0] + ox, a[1] + oy, a[2] + ox, a[3] + oy, a[4] + ox, a[5] + oy);
            cx = a[2] + ox; cy = a[3] + oy; x = a[4] + ox; y = a[5] + oy;
            break;
          case 'S': {
            if (!(a = nums(4))) return;
            const r = prev === 'C' || prev === 'S';
            const c1x = r ? 2 * x - cx : x, c1y = r ? 2 * y - cy : y;
            pd.cubic(c1x, c1y, a[0] + ox, a[1] + oy, a[2] + ox, a[3] + oy);
            cx = a[0] + ox; cy = a[1] + oy; x = a[2] + ox; y = a[3] + oy;
            break;
          }
          case 'Q': case 'T': {
            let px, py, ex, ey;
            if (C === 'Q') {
              if (!(a = nums(4))) return;
              px = a[0] + ox; py = a[1] + oy; ex = a[2] + ox; ey = a[3] + oy;
            } else {
              if (!(a = nums(2))) return;
              const r = prev === 'Q' || prev === 'T';
              px = r ? 2 * x - qx : x; py = r ? 2 * y - qy : y; ex = a[0] + ox; ey = a[1] + oy;
            }
            pd.cubic(x + 2 / 3 * (px - x), y + 2 / 3 * (py - y), ex + 2 / 3 * (px - ex), ey + 2 / 3 * (py - ey), ex, ey);
            qx = px; qy = py; x = ex; y = ey;
            break;
          }
          case 'A': {
            const r = nums(3);
            if (!r) return;
            const fa = flag(), fs = flag();
            if (fa === null || fs === null) return;
            const e = nums(2);
            if (!e) return;
            svgArc(pd, x, y, r[0], r[1], r[2], fa, fs, e[0] + ox, e[1] + oy);
            x = e[0] + ox; y = e[1] + oy;
            break;
          }
        }
        prev = C;
        k++;
      } while (numberNext());
    }
  }
  // svgArc adds an SVG endpoint arc (SVG 1.1 F.6.5).
  function svgArc(pd, x1, y1, rx, ry, deg, fa, fs, x2, y2) {
    if (x1 === x2 && y1 === y2) return;
    rx = Math.abs(rx); ry = Math.abs(ry);
    if (!rx || !ry) { pd.line(x2, y2); return; }
    const phi = deg * Math.PI / 180, cp = Math.cos(phi), sp = Math.sin(phi);
    const dx = (x1 - x2) / 2, dy = (y1 - y2) / 2;
    const x1p = cp * dx + sp * dy, y1p = -sp * dx + cp * dy;
    const lam = (x1p * x1p) / (rx * rx) + (y1p * y1p) / (ry * ry);
    if (lam > 1) { const k = Math.sqrt(lam); rx *= k; ry *= k; }
    const num = rx * rx * ry * ry - rx * rx * y1p * y1p - ry * ry * x1p * x1p;
    const den = rx * rx * y1p * y1p + ry * ry * x1p * x1p;
    let co = Math.sqrt(Math.max(0, num / den));
    if (fa === fs) co = -co;
    const cxp = co * rx * y1p / ry, cyp = -co * ry * x1p / rx;
    const cx = cp * cxp - sp * cyp + (x1 + x2) / 2, cy = sp * cxp + cp * cyp + (y1 + y2) / 2;
    const ang = (ux, uy, vx, vy) => Math.atan2(ux * vy - uy * vx, ux * vx + uy * vy);
    const t1 = ang(1, 0, (x1p - cxp) / rx, (y1p - cyp) / ry);
    let dt = ang((x1p - cxp) / rx, (y1p - cyp) / ry, (-x1p - cxp) / rx, (-y1p - cyp) / ry);
    if (!fs && dt > 0) dt -= TAU; else if (fs && dt < 0) dt += TAU;
    arcSweep(pd, null, cx, cy, rx, ry, phi, t1, dt);
  }
  // appendPath is addPath(): b's subpaths transformed by m, then a new
  // subpath at b's last point.
  function appendPath(a, b, m) {
    if (!b.has) return;
    const d = b.d;
    for (let i = 0; i < d.length;) {
      const op = d[i];
      const x = d[i + 1], y = d[i + 2];
      if (op === 0 || op === 1) { a.d.push(op, tx(m, x, y), ty(m, x, y)); i += 3; } else if (op === 2) {
        const x2 = d[i + 3], y2 = d[i + 4], x3 = d[i + 5], y3 = d[i + 6];
        a.d.push(2, tx(m, x, y), ty(m, x, y), tx(m, x2, y2), ty(m, x2, y2), tx(m, x3, y3), ty(m, x3, y3));
        i += 7;
      } else { a.d.push(3); i++; }
    }
    a.move(tx(m, b.lx, b.ly), ty(m, b.lx, b.ly));
  }

  // The CanvasPath methods; target(this) has the path data and the state whose
  // matrix its points go through, or throws. (Charts call these methods
  // hundreds of thousands of times.)
  const pathMethods = (iface, target) => ({
    closePath() { target(this).path.close(); },
    moveTo(x, y) {
      const { path: pd, state: { matrix: m } } = target(this);
      need(arguments.length, 2, 'moveTo', iface);
      x = +x; y = +y;
      if (finite2(x, y)) pd.move(tx(m, x, y), ty(m, x, y));
    },
    lineTo(x, y) {
      const { path: pd, state: { matrix: m } } = target(this);
      need(arguments.length, 2, 'lineTo', iface);
      x = +x; y = +y;
      if (finite2(x, y)) pd.line(tx(m, x, y), ty(m, x, y));
    },
    quadraticCurveTo(cpx, cpy, x, y) {
      const { path: pd, state: { matrix: m } } = target(this);
      need(arguments.length, 4, 'quadraticCurveTo', iface);
      cpx = +cpx; cpy = +cpy; x = +x; y = +y;
      if (!finite4(cpx, cpy, x, y)) return;
      const px = tx(m, cpx, cpy), py = ty(m, cpx, cpy), ex = tx(m, x, y), ey = ty(m, x, y);
      if (!pd.has) pd.move(px, py);
      const lx = pd.lx, ly = pd.ly;
      pd.cubic(lx + 2 / 3 * (px - lx), ly + 2 / 3 * (py - ly), ex + 2 / 3 * (px - ex), ey + 2 / 3 * (py - ey), ex, ey);
    },
    bezierCurveTo(cp1x, cp1y, cp2x, cp2y, x, y) {
      const { path: pd, state: { matrix: m } } = target(this);
      need(arguments.length, 6, 'bezierCurveTo', iface);
      cp1x = +cp1x; cp1y = +cp1y; cp2x = +cp2x; cp2y = +cp2y; x = +x; y = +y;
      if (!finite4(cp1x, cp1y, cp2x, cp2y) || !finite2(x, y)) return;
      const px = tx(m, cp1x, cp1y), py = ty(m, cp1x, cp1y);
      if (!pd.has) pd.move(px, py);
      pd.cubic(px, py, tx(m, cp2x, cp2y), ty(m, cp2x, cp2y), tx(m, x, y), ty(m, x, y));
    },
    arcTo(x1, y1, x2, y2, radius) {
      const { path: pd, state: { matrix: m } } = target(this);
      need(arguments.length, 5, 'arcTo', iface);
      x1 = +x1; y1 = +y1; x2 = +x2; y2 = +y2;
      const r = Number(radius);
      if (!finiteAll(x1, y1, x2, y2, r)) return;
      if (r < 0) throw domErr(`Failed to execute 'arcTo' on '${iface}': The radius provided (${r}) is negative.`, 'IndexSizeError');
      if (!pd.has) pd.move(tx(m, x1, y1), ty(m, x1, y1));
      const inv = m ? invert(m) : null;
      const x0 = tx(inv, pd.lx, pd.ly), y0 = ty(inv, pd.lx, pd.ly);
      const v1x = x0 - x1, v1y = y0 - y1, v2x = x2 - x1, v2y = y2 - y1;
      const l1 = Math.hypot(v1x, v1y), l2 = Math.hypot(v2x, v2y);
      const cross = v1x * v2y - v1y * v2x;
      if ((x0 === x1 && y0 === y1) || (x1 === x2 && y1 === y2) || r === 0 || !l1 || !l2 || Math.abs(cross) <= 1e-12 * l1 * l2) {
        pd.line(tx(m, x1, y1), ty(m, x1, y1));
        return;
      }
      const cos = Math.max(-1, Math.min(1, (v1x * v2x + v1y * v2y) / (l1 * l2)));
      const angle = Math.acos(cos);
      const d = r / Math.tan(angle / 2);
      const t1x = x1 + v1x / l1 * d, t1y = y1 + v1y / l1 * d, t2x = x1 + v2x / l2 * d, t2y = y1 + v2y / l2 * d;
      const bx = v1x / l1 + v2x / l2, by = v1y / l1 + v2y / l2, bl = Math.hypot(bx, by);
      const h = r / Math.sin(angle / 2);
      const cx = x1 + bx / bl * h, cy = y1 + by / bl * h;
      const a0 = Math.atan2(t1y - cy, t1x - cx), a1 = Math.atan2(t2y - cy, t2x - cx);
      const turn = (x1 - x0) * (y2 - y1) - (y1 - y0) * (x2 - x1);
      ellipseTo(pd, m, cx, cy, r, r, 0, a0, a1, turn < 0);
    },
    rect(x, y, w, h) {
      const { path: pd, state: { matrix: m } } = target(this);
      need(arguments.length, 4, 'rect', iface);
      x = +x; y = +y; w = +w; h = +h;
      if (!finite4(x, y, w, h)) return;
      const r = x + w, b = y + h;
      pd.move(tx(m, x, y), ty(m, x, y)); pd.line(tx(m, r, y), ty(m, r, y)); pd.line(tx(m, r, b), ty(m, r, b)); pd.line(tx(m, x, b), ty(m, x, b));
      pd.close();
    },
    roundRect(x, y, w, h, radii = 0) {
      const { path: pd, state: { matrix: m } } = target(this);
      need(arguments.length, 4, 'roundRect', iface);
      const list = isObject(radii) && typeof radii[Symbol.iterator] === 'function' ? Array.from(radii) : [radii];
      const conv = list.map((r) => (isObject(r) ? { x: Number(r.x === undefined ? 0 : r.x), y: Number(r.y === undefined ? 0 : r.y) } : Number(r)));
      x = +x; y = +y; w = +w; h = +h;
      if (!finite4(x, y, w, h)) return;
      if (list.length < 1 || list.length > 4) throw new RangeError(`Failed to execute 'roundRect' on '${iface}': ${list.length} radii provided. Between one and four radii are necessary.`);
      const norm = [];
      for (const r of conv) {
        const p = typeof r === 'number' ? { x: r, y: r } : r;
        if (!finite2(p.x, p.y)) return;
        if (p.x < 0 || p.y < 0) throw new RangeError(`Failed to execute 'roundRect' on '${iface}': Radius value ${p.x < 0 ? p.x : p.y} is negative.`);
        norm.push({ x: p.x, y: p.y });
      }
      let ul, ur, lr, ll;
      switch (norm.length) {
        case 4: [ul, ur, lr, ll] = norm; break;
        case 3: ul = norm[0]; ur = norm[1]; lr = norm[2]; ll = { ...norm[1] }; break;
        case 2: ul = norm[0]; ur = norm[1]; lr = { ...norm[0] }; ll = { ...norm[1] }; break;
        default: ul = norm[0]; ur = { ...ul }; lr = { ...ul }; ll = { ...ul };
      }
      const aw = Math.abs(w), ah = Math.abs(h);
      const ratio = (len, sum) => (sum > 0 ? len / sum : Infinity);
      const scale = Math.min(ratio(aw, ul.x + ur.x), ratio(ah, ur.y + lr.y), ratio(aw, lr.x + ll.x), ratio(ah, ul.y + ll.y));
      if (scale < 1) for (const p of [ul, ur, lr, ll]) { p.x *= scale; p.y *= scale; }
      const sx = w < 0 ? -1 : 1, sy = h < 0 ? -1 : 1;
      const move = (px, py) => pd.move(tx(m, px, py), ty(m, px, py)), line = (px, py) => pd.line(tx(m, px, py), ty(m, px, py));
      const K = 0.5522847498307936;
      // A quarter ellipse from a to b about the corner k.
      const corner = (ax, ay, kx, ky, bx, by) => {
        const cx = ax + (kx - ax) * K, cy = ay + (ky - ay) * K, dx = bx + (kx - bx) * K, dy = by + (ky - by) * K;
        pd.cubic(tx(m, cx, cy), ty(m, cx, cy), tx(m, dx, dy), ty(m, dx, dy), tx(m, bx, by), ty(m, bx, by));
      };
      move(x + sx * ul.x, y);
      line(x + w - sx * ur.x, y);
      corner(x + w - sx * ur.x, y, x + w, y, x + w, y + sy * ur.y);
      line(x + w, y + h - sy * lr.y);
      corner(x + w, y + h - sy * lr.y, x + w, y + h, x + w - sx * lr.x, y + h);
      line(x + sx * ll.x, y + h);
      corner(x + sx * ll.x, y + h, x, y + h, x, y + h - sy * ll.y);
      line(x, y + sy * ul.y);
      corner(x, y + sy * ul.y, x, y, x + sx * ul.x, y);
      pd.close();
      move(x, y);
    },
    arc(x, y, radius, startAngle, endAngle, counterclockwise = false) {
      const { path: pd, state: { matrix: m } } = target(this);
      need(arguments.length, 5, 'arc', iface);
      x = +x; y = +y; radius = +radius; startAngle = +startAngle; endAngle = +endAngle;
      if (!finite4(x, y, radius, startAngle) || !isFinite(endAngle)) return;
      if (radius < 0) throw domErr(`Failed to execute 'arc' on '${iface}': The radius provided (${radius}) is negative.`, 'IndexSizeError');
      ellipseTo(pd, m, x, y, radius, radius, 0, startAngle, endAngle, !!counterclockwise);
    },
    ellipse(x, y, radiusX, radiusY, rotation, startAngle, endAngle, counterclockwise = false) {
      const { path: pd, state: { matrix: m } } = target(this);
      need(arguments.length, 7, 'ellipse', iface);
      const a = [x, y, radiusX, radiusY, rotation, startAngle, endAngle].map(Number);
      if (!finiteAll(...a)) return;
      if (a[2] < 0) throw domErr(`Failed to execute 'ellipse' on '${iface}': The major-axis radius provided (${a[2]}) is negative.`, 'IndexSizeError');
      if (a[3] < 0) throw domErr(`Failed to execute 'ellipse' on '${iface}': The minor-axis radius provided (${a[3]}) is negative.`, 'IndexSizeError');
      ellipseTo(pd, m, a[0], a[1], a[2], a[3], a[4], a[5], a[6], !!counterclockwise);
    },
  });
  // Every method throws for a this that isn't of its interface.
  const installMethods = (proto, methods) => {
    for (const name of Object.keys(methods)) define(proto, name, methods[name]);
  };

  const PATHS = new WeakMap();
  class Path2D {
    constructor(path = undefined) {
      let pd = new PathData();
      if (path !== undefined && PATHS.has(path)) pd = PATHS.get(path).copy();
      else if (path !== undefined) parseSVGPath(pd, String(path)); // invalid data ends the path
      PATHS.set(this, pd);
    }
    addPath(path, transform = undefined) {
      const pd = PATHS.get(this);
      if (!pd) throw new TypeError('Illegal invocation');
      need(arguments.length, 1, 'addPath', 'Path2D');
      const src = PATHS.get(path);
      if (!src) throw new TypeError("Failed to execute 'addPath' on 'Path2D': parameter 1 is not of type 'Path2D'.");
      let m = null;
      if (transform !== undefined && transform !== null) {
        if (!isObject(transform)) throw new TypeError("Failed to execute 'addPath' on 'Path2D': parameter 2 is not of type 'DOMMatrix2DInit'.");
        const dm = DOMMatrix.fromMatrix(transform);
        m = [dm.a, dm.b, dm.c, dm.d, dm.e, dm.f];
        if (!finiteAll(...m)) return;
      }
      appendPath(pd, src === pd ? src.copy() : src, m);
    }
  }
  const OWN = { matrix: null };
  installMethods(Path2D.prototype, pathMethods('Path2D', (o) => {
    const path = PATHS.get(o);
    if (!path) throw new TypeError('Illegal invocation');
    return { path, state: OWN };
  }));
  tag(Path2D, 'Path2D');

  // ---------------------------------------------------------------- 2D context state
  const COMPOSITE = ['clear', 'source-over', 'source-in', 'source-out', 'source-atop', 'destination-over', 'destination-in', 'destination-out',
    'destination-atop', 'lighter', 'copy', 'xor', 'multiply', 'screen', 'overlay', 'darken', 'lighten', 'color-dodge', 'color-burn',
    'hard-light', 'soft-light', 'difference', 'exclusion', 'hue', 'saturation', 'color', 'luminosity'];
  const ENUMS = {
    lineCap: ['butt', 'round', 'square'],
    lineJoin: ['round', 'bevel', 'miter'],
    textAlign: ['start', 'end', 'left', 'right', 'center'],
    textBaseline: ['top', 'hanging', 'middle', 'alphabetic', 'ideographic', 'bottom'],
    direction: ['ltr', 'rtl', 'inherit'],
    fontKerning: ['auto', 'normal', 'none'],
    fontStretch: ['ultra-condensed', 'extra-condensed', 'condensed', 'semi-condensed', 'normal', 'semi-expanded', 'expanded', 'extra-expanded', 'ultra-expanded'],
    fontVariantCaps: ['normal', 'small-caps', 'all-small-caps', 'petite-caps', 'all-petite-caps', 'unicase', 'titling-caps'],
    textRendering: ['auto', 'optimizeSpeed', 'optimizeLegibility', 'geometricPrecision'],
    imageSmoothingQuality: ['low', 'medium', 'high'],
  };
  // canvas2d.go reads the state object as it is (cvReadState). Its arrays
  // are replaced, never changed: save() copies the object only.
  const defaultState = () => ({
    fillStyle: '#000000', strokeStyle: '#000000', globalAlpha: 1, globalCompositeOperation: 'source-over',
    imageSmoothingEnabled: true, imageSmoothingQuality: 'low', lineWidth: 1, lineCap: 'butt', lineJoin: 'miter',
    miterLimit: 10, lineDash: [], lineDashOffset: 0, shadowOffsetX: 0, shadowOffsetY: 0, shadowBlur: 0,
    shadowColor: 'rgba(0, 0, 0, 0)', filter: 'none', font: '10px sans-serif', fontPx: 10, textAlign: 'start',
    textBaseline: 'alphabetic', direction: 'inherit', letterSpacing: '0px', wordSpacing: '0px', fontKerning: 'auto',
    fontStretch: 'normal', fontVariantCaps: 'normal', textRendering: 'auto', lang: 'inherit', matrix: [1, 0, 0, 1, 0, 0], clip: null,
  });

  const CTX = new WeakMap();
  const ctxOf = (o) => { const c = CTX.get(o); if (!c) throw new TypeError('Illegal invocation'); return c; };
  const isImageSource = (v) => isObject(v) && (
    isElement(v, 'HTMLImageElement') || isElement(v, 'HTMLCanvasElement') ||
    isElement(v, 'HTMLVideoElement') || isElement(v, 'SVGImageElement') ||
    BITMAPS.has(v) || OFFSCREEN.has(v) || frameImage(v) !== undefined);
  // ImageBitmap state: { handle (canvas2d.go cvImage), width, height, closed }.
  const BITMAPS = new WeakMap();
  // The handle canvas2d.go reads an image source's pixels from.
  const sourceOf = (v) => {
    if (OFFSCREEN.has(v)) return OFFSCREEN.get(v).surface;
    if (BITMAPS.has(v)) return BITMAPS.get(v).handle;
    const im = frameImage(v);
    return im === undefined ? v : im;
  };
  const closedFrame = (v) => frameImage(v) === null;
  // An image of another origin taints what it is drawn on: scripts can show
  // it, but not read it.
  const checkClean = (v, what, why = 'Tainted canvases may not be exported.') => {
    if (N.cvTainted(v)) throw domErr(`Failed to execute ${what}: ${why}`, 'SecurityError');
  };
  // For VideoFrame (media.js): the handle of an image source's pixels;
  // 'type' for what isn't one, 'unusable' for one without pixels to give.
  N.imageSourceFor = (v) => {
    if (!isImageSource(v)) return 'type';
    if ((BITMAPS.has(v) && BITMAPS.get(v).closed) || (OFFSCREEN.has(v) && OFFSCREEN.get(v).detached)) return 'unusable';
    if ((isElement(v, 'HTMLCanvasElement') || OFFSCREEN.has(v)) && (v.width === 0 || v.height === 0)) return 'unusable';
    if (N.cvTainted(sourceOf(v))) return 'tainted';
    if (isElement(v, 'HTMLVideoElement')) return 'unusable';
    if (isElement(v, 'HTMLImageElement') && (!v.complete || !v.naturalWidth || !v.naturalHeight)) return 'unusable';
    return sourceOf(v);
  };
  // A closed ImageBitmap can't be drawn or patterned.
  const checkBitmap = (v, method, iface) => {
    const b = BITMAPS.get(v);
    if ((b && b.closed) || closedFrame(v)) throw domErr(`Failed to execute '${method}' on '${iface}': The image source is detached.`, 'InvalidStateError');
  };
  // imageUsable: false while an img element isn't fully decodable; throws
  // InvalidStateError when its image is broken.
  const imageUsable = (img, method, iface) => {
    if (!isElement(img, 'HTMLImageElement')) return true;
    if (!img.complete) return false;
    if (img.naturalWidth === 0 || img.naturalHeight === 0) {
      if (img.currentSrc) throw domErr(`Failed to execute '${method}' on '${iface}': The HTMLImageElement provided is in the 'broken' state.`, 'InvalidStateError');
      return false;
    }
    return true;
  };
  const fillRuleArg = (v, method, iface) => {
    if (v === undefined) return 'nonzero';
    const s = String(v);
    if (s !== 'nonzero' && s !== 'evenodd') throw new TypeError(`Failed to execute '${method}' on '${iface}': The provided value '${s}' is not a valid enum value of type CanvasFillRule.`);
    return s;
  };
  const styleGetter = (k) => function () { return ctxOf(this).state[k]; };
  const multiply = (m, a, b, c, d, e, f) => [
    m[0] * a + m[2] * b, m[1] * a + m[3] * b,
    m[0] * c + m[2] * d, m[1] * c + m[3] * d,
    m[0] * e + m[2] * f + m[4], m[1] * e + m[3] * f + m[5],
  ];
  const rectPath = (x, y, w, h) => [0, x, y, 1, x + w, y, 1, x + w, y + h, 1, x, y + h, 3];
  // The path argument of fill(), stroke(), clip() and the hit tests: a
  // Path2D (drawn through the transform) or the current path; and the
  // transform.
  const pathArg = (c, p) => (p !== undefined && PATHS.get(p) || c.path);
  const pathMatrix = (c, p) => (p !== undefined && PATHS.has(p) ? c.state.matrix : null);

  // A color for a context: currentColor is the canvas element's color.
  const COLORS = new Map(); // of the colors set last, but currentColor
  const ctxColor = (ctx, v) => {
    const s = String(v), known = COLORS.get(s);
    if (known !== undefined) return known;
    const c = parseColor(s);
    if (c === null || !/^\s*currentcolor\s*$/i.test(s)) {
      if (COLORS.size >= 256) COLORS.clear();
      COLORS.set(s, c);
      return c;
    }
    const el = ctx.canvas;
    if (!isElement(el, 'HTMLCanvasElement') || !el.isConnected || typeof N.global('getComputedStyle') !== 'function') return c;
    const r = parseColor(N.global('getComputedStyle')(el).color);
    return r === null ? c : r;
  };

  function contextMembers(iface) {
    const props = {
      canvas: { get() { return ctxOf(this).canvas; } },
      fillStyle: {
        get: styleGetter('fillStyle'),
        set(v) {
          const ctx = ctxOf(this), st = ctx.state;
          if (isPaint(v)) {
            st.fillStyle = v;
            const p = PATTERNS.get(v);
            if (p) N.cvTaint(ctx.surface, p.image);
            return;
          }
          const c = ctxColor(ctx, v);
          if (c !== null) st.fillStyle = c;
        },
      },
      strokeStyle: {
        get: styleGetter('strokeStyle'),
        set(v) {
          const ctx = ctxOf(this), st = ctx.state;
          if (isPaint(v)) {
            st.strokeStyle = v;
            const p = PATTERNS.get(v);
            if (p) N.cvTaint(ctx.surface, p.image);
            return;
          }
          const c = ctxColor(ctx, v);
          if (c !== null) st.strokeStyle = c;
        },
      },
      shadowColor: {
        get: styleGetter('shadowColor'),
        set(v) { const ctx = ctxOf(this); const c = ctxColor(ctx, v); if (c !== null) ctx.state.shadowColor = c; },
      },
      globalAlpha: {
        get: styleGetter('globalAlpha'),
        set(v) { const st = ctxOf(this).state; const n = Number(v); if (Number.isFinite(n) && n >= 0 && n <= 1) st.globalAlpha = n; },
      },
      globalCompositeOperation: {
        get: styleGetter('globalCompositeOperation'),
        set(v) { const st = ctxOf(this).state; const s = String(v); if (COMPOSITE.includes(s)) st.globalCompositeOperation = s; },
      },
      imageSmoothingEnabled: { get: styleGetter('imageSmoothingEnabled'), set(v) { ctxOf(this).state.imageSmoothingEnabled = !!v; } },
      lineWidth: {
        get: styleGetter('lineWidth'),
        set(v) { const st = ctxOf(this).state; const n = Number(v); if (Number.isFinite(n) && n > 0) st.lineWidth = n; },
      },
      miterLimit: {
        get: styleGetter('miterLimit'),
        set(v) { const st = ctxOf(this).state; const n = Number(v); if (Number.isFinite(n) && n > 0) st.miterLimit = n; },
      },
      shadowBlur: {
        get: styleGetter('shadowBlur'),
        set(v) { const st = ctxOf(this).state; const n = Number(v); if (Number.isFinite(n) && n >= 0) st.shadowBlur = n; },
      },
      filter: { get: styleGetter('filter'), set(v) { ctxOf(this).state.filter = String(v); } },
      lang: { get: styleGetter('lang'), set(v) { ctxOf(this).state.lang = String(v); } },
      font: {
        get: styleGetter('font'),
        set(v) {
          const c = ctxOf(this), st = c.state;
          const f = parseFont(v, c.canvas);
          if (f) { st.font = f[0]; st.fontPx = f[1]; st.fontStretch = f[2]; st.fontVariantCaps = f[3] ? 'small-caps' : 'normal'; }
        },
      },
      letterSpacing: { get: styleGetter('letterSpacing'), set(v) { const st = ctxOf(this).state; const s = String(v).trim(); if (/^-?(?:\d+(?:\.\d+)?|\.\d+)(?:px|em|rem|pt)$|^0$/.test(s)) st.letterSpacing = s === '0' ? '0px' : s; } },
      wordSpacing: { get: styleGetter('wordSpacing'), set(v) { const st = ctxOf(this).state; const s = String(v).trim(); if (/^-?(?:\d+(?:\.\d+)?|\.\d+)(?:px|em|rem|pt)$|^0$/.test(s)) st.wordSpacing = s === '0' ? '0px' : s; } },
    };
    for (const k of ['lineDashOffset', 'shadowOffsetX', 'shadowOffsetY']) {
      props[k] = { get: styleGetter(k), set(v) { const st = ctxOf(this).state; const n = Number(v); if (Number.isFinite(n)) st[k] = n; } };
    }
    for (const [k, values] of Object.entries(ENUMS)) {
      props[k] = { get: styleGetter(k), set(v) { const st = ctxOf(this).state; const s = String(v); if (values.includes(s)) st[k] = s; } };
    }
    // small-caps shows in the font attribute too
    props.fontVariantCaps.set = function (v) {
      const c = ctxOf(this), st = c.state, s = String(v);
      if (!ENUMS.fontVariantCaps.includes(s)) return;
      st.fontVariantCaps = s;
      const f = parseFont(st.font, null, s === 'small-caps');
      if (f) st.font = f[0];
    };

    const methods = Object.assign(pathMethods(iface, ctxOf), {
      save() { const c = ctxOf(this); c.stack.push({ ...c.state }); },
      restore() { const c = ctxOf(this); if (c.stack.length) c.state = c.stack.pop(); },
      reset() { ctxOf(this); resetCtx(this, true, true); },
      isContextLost() { ctxOf(this); return false; },
      getContextAttributes() {
        const s = ctxOf(this).settings;
        return { alpha: s.alpha, colorSpace: s.colorSpace, colorType: s.colorType, desynchronized: s.desynchronized, toneMapping: { mode: s.toneMapping.mode }, willReadFrequently: s.willReadFrequently };
      },
      scale(x, y) {
        const st = ctxOf(this).state;
        need(arguments.length, 2, 'scale', iface);
        x = +x; y = +y;
        if (finite2(x, y)) st.matrix = multiply(st.matrix, x, 0, 0, y, 0, 0);
      },
      rotate(angle) {
        const st = ctxOf(this).state;
        need(arguments.length, 1, 'rotate', iface);
        const a = +angle;
        if (Number.isFinite(a)) { const cos = Math.cos(a), sin = Math.sin(a); st.matrix = multiply(st.matrix, cos, sin, -sin, cos, 0, 0); }
      },
      translate(x, y) {
        const st = ctxOf(this).state;
        need(arguments.length, 2, 'translate', iface);
        x = +x; y = +y;
        if (finite2(x, y)) { const m = st.matrix; st.matrix = [m[0], m[1], m[2], m[3], m[0] * x + m[2] * y + m[4], m[1] * x + m[3] * y + m[5]]; }
      },
      transform(a, b, c, d, e, f) {
        const st = ctxOf(this).state;
        need(arguments.length, 6, 'transform', iface);
        a = +a; b = +b; c = +c; d = +d; e = +e; f = +f;
        if (finite4(a, b, c, d) && finite2(e, f)) st.matrix = multiply(st.matrix, a, b, c, d, e, f);
      },
      getTransform() {
        const m = ctxOf(this).state.matrix;
        return new DOMMatrix(m);
      },
      setTransform(...args) {
        const st = ctxOf(this).state;
        if (args.length === 0 || (args.length === 1 && (args[0] === undefined || args[0] === null))) { st.matrix = [1, 0, 0, 1, 0, 0]; return; }
        if (args.length === 1) {
          if (!isObject(args[0])) throw new TypeError(`Failed to execute 'setTransform' on '${iface}': The provided value is not of type 'DOMMatrix2DInit'.`);
          const m = DOMMatrix.fromMatrix(args[0]);
          const v = [m.a, m.b, m.c, m.d, m.e, m.f];
          if (finiteAll(...v)) st.matrix = v;
          return;
        }
        need(args.length, 6, 'setTransform', iface);
        const v = args.slice(0, 6).map(Number);
        if (finiteAll(...v)) st.matrix = v;
      },
      resetTransform() { ctxOf(this).state.matrix = [1, 0, 0, 1, 0, 0]; },
      setLineDash(segments) {
        const st = ctxOf(this).state;
        need(arguments.length, 1, 'setLineDash', iface);
        if (!isObject(segments) || typeof segments[Symbol.iterator] !== 'function') throw new TypeError(`Failed to execute 'setLineDash' on '${iface}': The provided value cannot be converted to a sequence.`);
        const list = Array.from(segments, Number);
        if (list.some((n) => !Number.isFinite(n) || n < 0)) return;
        st.lineDash = list.length % 2 ? list.concat(list) : list;
      },
      getLineDash() { return ctxOf(this).state.lineDash.slice(); },
      createLinearGradient(x0, y0, x1, y1) {
        ctxOf(this);
        need(arguments.length, 4, 'createLinearGradient', iface);
        const a = [x0, y0, x1, y1].map(Number);
        if (!finiteAll(...a)) throw new TypeError(`Failed to execute 'createLinearGradient' on '${iface}': The provided double value is non-finite.`);
        return new CanvasGradient(KEY, { type: 'linear', coords: a, stops: [] });
      },
      createRadialGradient(x0, y0, r0, x1, y1, r1) {
        ctxOf(this);
        need(arguments.length, 6, 'createRadialGradient', iface);
        const a = [x0, y0, r0, x1, y1, r1].map(Number);
        if (!finiteAll(...a)) throw new TypeError(`Failed to execute 'createRadialGradient' on '${iface}': The provided double value is non-finite.`);
        if (a[2] < 0 || a[5] < 0) throw domErr(`Failed to execute 'createRadialGradient' on '${iface}': The ${a[2] < 0 ? 'r0' : 'r1'} provided is less than 0.`, 'IndexSizeError');
        return new CanvasGradient(KEY, { type: 'radial', coords: a, stops: [] });
      },
      createConicGradient(startAngle, x, y) {
        ctxOf(this);
        need(arguments.length, 3, 'createConicGradient', iface);
        const a = [startAngle, x, y].map(Number);
        if (!finiteAll(...a)) throw new TypeError(`Failed to execute 'createConicGradient' on '${iface}': The provided double value is non-finite.`);
        return new CanvasGradient(KEY, { type: 'conic', coords: a, stops: [] });
      },
      createPattern(image, repetition) {
        ctxOf(this);
        need(arguments.length, 2, 'createPattern', iface);
        if (!isImageSource(image)) throw new TypeError(`Failed to execute 'createPattern' on '${iface}': The provided value is not of type '(CSSImageValue or HTMLCanvasElement or HTMLImageElement or HTMLVideoElement or ImageBitmap or OffscreenCanvas or SVGImageElement or VideoFrame)'.`);
        let rep = repetition === null ? '' : String(repetition);
        if (rep === '') rep = 'repeat';
        if (!['repeat', 'repeat-x', 'repeat-y', 'no-repeat'].includes(rep)) throw domErr(`Failed to execute 'createPattern' on '${iface}': The provided type ('${rep}') is not one of 'repeat', 'no-repeat', 'repeat-x', or 'repeat-y'.`, 'SyntaxError');
        if ((isElement(image, 'HTMLCanvasElement') || OFFSCREEN.has(image)) && (image.width === 0 || image.height === 0)) {
          throw domErr(`Failed to execute 'createPattern' on '${iface}': The image argument is a canvas element with a width or height of 0.`, 'InvalidStateError');
        }
        checkBitmap(image, 'createPattern', iface);
        if (!imageUsable(image, 'createPattern', iface)) return null;
        return new CanvasPattern(KEY, { image: N.cvSnapshot(sourceOf(image)), rep, matrix: [1, 0, 0, 1, 0, 0] });
      },
      clearRect(x, y, w, h) {
        const c = ctxOf(this);
        need(arguments.length, 4, 'clearRect', iface);
        x = +x; y = +y; w = +w; h = +h;
        if (finite4(x, y, w, h) && w && h) N.cvClearRect(c.surface, x, y, w, h, c.state);
      },
      fillRect(x, y, w, h) {
        const c = ctxOf(this);
        need(arguments.length, 4, 'fillRect', iface);
        x = +x; y = +y; w = +w; h = +h;
        if (finite4(x, y, w, h) && w && h) N.cvFillRect(c.surface, x, y, w, h, c.state, paintOf(c.state.fillStyle));
      },
      strokeRect(x, y, w, h) {
        const c = ctxOf(this);
        need(arguments.length, 4, 'strokeRect', iface);
        const px = +x, py = +y, pw = +w, ph = +h;
        if (!finite4(px, py, pw, ph) || (!pw && !ph)) return;
        // A line, closed (so with joins and no caps), when one side is zero.
        const path = pw && ph ? rectPath(px, py, pw, ph) : [0, px, py, 1, px + pw, py + ph, 3];
        N.cvStroke(c.surface, path, c.state.matrix, c.state, paintOf(c.state.strokeStyle));
      },
      beginPath() { ctxOf(this).path.clear(); },
      fill(a = undefined, b = undefined) {
        const c = ctxOf(this);
        let rule;
        if (PATHS.has(a)) rule = fillRuleArg(b, 'fill', iface);
        else if (isObject(a) && arguments.length > 1) throw new TypeError(`Failed to execute 'fill' on '${iface}': parameter 1 is not of type 'Path2D'.`);
        else rule = fillRuleArg(a, 'fill', iface);
        const pd = pathArg(c, a), m = pathMatrix(c, a);
        N.cvFill(c.surface, pd.d, m, rule === 'evenodd', c.state, paintOf(c.state.fillStyle));
      },
      stroke(path = undefined) {
        const c = ctxOf(this);
        if (arguments.length && !PATHS.has(path)) throw new TypeError(`Failed to execute 'stroke' on '${iface}': parameter 1 is not of type 'Path2D'.`);
        const pd = pathArg(c, path), m = pathMatrix(c, path);
        N.cvStroke(c.surface, pd.d, m, c.state, paintOf(c.state.strokeStyle));
      },
      clip(a = undefined, b = undefined) {
        const c = ctxOf(this);
        let rule;
        if (PATHS.has(a)) rule = fillRuleArg(b, 'clip', iface);
        else if (isObject(a) && arguments.length > 1) throw new TypeError(`Failed to execute 'clip' on '${iface}': parameter 1 is not of type 'Path2D'.`);
        else rule = fillRuleArg(a, 'clip', iface);
        const pd = pathArg(c, a), m = pathMatrix(c, a);
        c.state.clip = N.cvClip(c.surface, pd.d, m, rule === 'evenodd', c.state.clip);
      },
      isPointInPath(...args) {
        const c = ctxOf(this);
        let x, y, rule, p;
        if (PATHS.has(args[0])) { need(args.length, 3, 'isPointInPath', iface); p = args[0]; x = +args[1]; y = +args[2]; rule = fillRuleArg(args[3], 'isPointInPath', iface); } else { need(args.length, 2, 'isPointInPath', iface); x = +args[0]; y = +args[1]; rule = fillRuleArg(args[2], 'isPointInPath', iface); }
        if (!finite2(x, y)) return false;
        const pd = pathArg(c, p), m = pathMatrix(c, p);
        return N.cvPointInPath(pd.d, m, x, y, rule === 'evenodd');
      },
      isPointInStroke(...args) {
        const c = ctxOf(this);
        const hasPath = PATHS.has(args[0]);
        need(args.length, hasPath ? 3 : 2, 'isPointInStroke', iface);
        const x = +args[hasPath ? 1 : 0], y = +args[hasPath ? 2 : 1];
        if (!finite2(x, y)) return false;
        const pd = pathArg(c, hasPath ? args[0] : undefined), m = pathMatrix(c, hasPath ? args[0] : undefined);
        return N.cvPointInStroke(pd.d, m, x, y, c.state);
      },
      fillText(text, x, y, maxWidth = undefined) {
        const c = ctxOf(this);
        need(arguments.length, 3, 'fillText', iface);
        N.cvFillText(c.surface, String(text), +x, +y, arguments.length > 3 && maxWidth !== undefined ? +maxWidth : null, c.state, paintOf(c.state.fillStyle), false, c.canvas);
      },
      strokeText(text, x, y, maxWidth = undefined) {
        const c = ctxOf(this);
        need(arguments.length, 3, 'strokeText', iface);
        N.cvFillText(c.surface, String(text), +x, +y, arguments.length > 3 && maxWidth !== undefined ? +maxWidth : null, c.state, paintOf(c.state.strokeStyle), true, c.canvas);
      },
      measureText(text) {
        const c = ctxOf(this);
        need(arguments.length, 1, 'measureText', iface);
        const v = N.cvMeasureText(String(text), c.state, c.canvas) || [0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0];
        const m = new TextMetrics(KEY);
        METRICS.set(m, {
          width: v[0], actualBoundingBoxLeft: v[1], actualBoundingBoxRight: v[2],
          fontBoundingBoxAscent: v[3], fontBoundingBoxDescent: v[4],
          actualBoundingBoxAscent: v[5], actualBoundingBoxDescent: v[6],
          emHeightAscent: v[7], emHeightDescent: v[8],
          hangingBaseline: v[9], alphabeticBaseline: v[10], ideographicBaseline: v[11],
        });
        return m;
      },
      drawImage(image, ...rest) {
        const c = ctxOf(this);
        const n = arguments.length;
        if (n !== 3 && n !== 5 && n !== 9) throw new TypeError(`Failed to execute 'drawImage' on '${iface}': Valid arities are: [3, 5, 9], but ${n} arguments provided.`);
        if (!isImageSource(image)) throw new TypeError(`Failed to execute 'drawImage' on '${iface}': The provided value is not of type '(CSSImageValue or HTMLCanvasElement or HTMLImageElement or HTMLVideoElement or ImageBitmap or OffscreenCanvas or SVGImageElement or VideoFrame)'.`);
        if ((isElement(image, 'HTMLCanvasElement') || OFFSCREEN.has(image)) && (image.width === 0 || image.height === 0)) {
          throw domErr(`Failed to execute 'drawImage' on '${iface}': The image argument is a canvas element with a width or height of 0.`, 'InvalidStateError');
        }
        const args = rest.map(Number);
        checkBitmap(image, 'drawImage', iface);
        if (!imageUsable(image, 'drawImage', iface)) return;
        const src = sourceOf(image);
        const size = N.cvImageSize(src);
        if (!size) return;
        const [w, h] = size;
        if (n === 3) N.cvDrawImage(c.surface, src, 0, 0, w, h, args[0], args[1], w, h, c.state);
        else if (n === 5) N.cvDrawImage(c.surface, src, 0, 0, w, h, ...args, c.state);
        else N.cvDrawImage(c.surface, src, ...args, c.state);
      },
      createImageData(a, b, settings = undefined) {
        const c = ctxOf(this);
        need(arguments.length, 1, 'createImageData', iface);
        if (arguments.length === 1) {
          if (!(a instanceof ImageData)) throw new TypeError(`Failed to execute 'createImageData' on '${iface}': parameter 1 is not of type 'ImageData'.`);
          return new ImageData(a.width, a.height, { colorSpace: a.colorSpace, pixelFormat: a.pixelFormat });
        }
        const sw = Math.trunc(Number(a)), sh = Math.trunc(Number(b));
        if (!Number.isFinite(sw) || !Number.isFinite(sh)) throw new TypeError(`Failed to execute 'createImageData' on '${iface}': The provided value is non-finite.`);
        if (sw === 0 || sh === 0) throw indexSize();
        return new ImageData(Math.abs(sw), Math.abs(sh), imageDataSettings(settings, c));
      },
      getImageData(sx, sy, sw, sh, settings = undefined) {
        const c = ctxOf(this);
        need(arguments.length, 4, 'getImageData', iface);
        let x = Math.trunc(Number(sx)), y = Math.trunc(Number(sy)), w = Math.trunc(Number(sw)), h = Math.trunc(Number(sh));
        if (!finite4(x, y, w, h)) throw new TypeError(`Failed to execute 'getImageData' on '${iface}': Value is not of type 'long'.`);
        checkClean(c.surface, `'getImageData' on '${iface}'`, 'The canvas has been tainted by cross-origin data.');
        if (w === 0 || h === 0) throw indexSize();
        if (w < 0) { x += w; w = -w; }
        if (h < 0) { y += h; h = -h; }
        const o = imageDataSettings(settings, c);
        const float = o.pixelFormat === 'rgba-float16';
        const buf = N.cvGetImageData(c.surface, x, y, w, h, o.colorSpace, float);
        if (!buf) throw new RangeError(`Failed to execute 'getImageData' on '${iface}': Out of memory at ImageData creation`);
        const data = float ? new Float16Array(buf) : new Uint8ClampedArray(buf);
        return new ImageData(data, w, h, o);
      },
      putImageData(imagedata, dx, dy, dirtyX = undefined, dirtyY = undefined, dirtyWidth = undefined, dirtyHeight = undefined) {
        const n = arguments.length;
        const c = ctxOf(this);
        need(arguments.length, 3, 'putImageData', iface);
        if (n > 3 && n < 7) throw new TypeError(`Failed to execute 'putImageData' on '${iface}': No function was found that matched the signature provided.`);
        if (!(imagedata instanceof ImageData)) throw new TypeError(`Failed to execute 'putImageData' on '${iface}': parameter 1 is not of type 'ImageData'.`);
        dx = Number(dx); dy = Number(dy);
        if (n >= 7) {
          dirtyX = Number(dirtyX); dirtyY = Number(dirtyY);
          dirtyWidth = Number(dirtyWidth); dirtyHeight = Number(dirtyHeight);
        }
        if (!finite2(dx, dy) || (n >= 7 && !finite4(dirtyX, dirtyY, dirtyWidth, dirtyHeight))) throw new TypeError(`Failed to execute 'putImageData' on '${iface}': The provided double value is non-finite.`);
        const data = imagedata.data;
        if (data.buffer.detached || (data.length === 0 && imagedata.width)) throw domErr(`Failed to execute 'putImageData' on '${iface}': The source data has been detached.`, 'InvalidStateError');
        const iw = imagedata.width, ih = imagedata.height;
        const x0 = n >= 7 ? Math.trunc(dirtyX) : 0, y0 = n >= 7 ? Math.trunc(dirtyY) : 0;
        const w = n >= 7 ? Math.trunc(dirtyWidth) : iw, h = n >= 7 ? Math.trunc(dirtyHeight) : ih;
        N.cvPutImageData(c.surface, data, iw, ih, Math.trunc(dx), Math.trunc(dy), x0, y0, w, h, imagedata.colorSpace, !(data instanceof Uint8ClampedArray));
      },
    });
    return { props, methods };
  }

  const installContext = (cls, iface, extra) => {
    const { props, methods } = contextMembers(iface);
    for (const [k, d] of Object.entries(props)) {
      const desc = { enumerable: true, configurable: true };
      if (d.get) desc.get = Object.getOwnPropertyDescriptor({ get [k]() { return d.get.call(this); } }, k).get;
      if (d.set) desc.set = Object.getOwnPropertyDescriptor({ set [k](v) { d.set.call(this, v); } }, k).set;
      Object.defineProperty(cls.prototype, k, desc);
    }
    installMethods(cls.prototype, Object.assign(methods, extra));
    tag(cls, iface);
  };

  class CanvasRenderingContext2D { constructor(k) { if (k !== KEY) illegal(); } }
  installContext(CanvasRenderingContext2D, 'CanvasRenderingContext2D', {
    drawFocusIfNeeded(a, b = undefined) { ctxOf(this); need(arguments.length, 1, 'drawFocusIfNeeded', 'CanvasRenderingContext2D'); },
  });
  class OffscreenCanvasRenderingContext2D { constructor(k) { if (k !== KEY) illegal(); } }
  installContext(OffscreenCanvasRenderingContext2D, 'OffscreenCanvasRenderingContext2D', {});
  // ctxSettings converts getContext()'s options to a
  // CanvasRenderingContext2DSettings dictionary.
  const COLOR_SPACES = ['srgb', 'display-p3', 'srgb-linear', 'display-p3-linear'];
  const ctxSettings = (o, where) => {
    // getContext() takes any options: other values than objects are none.
    const r = { alpha: true, colorSpace: 'srgb', colorType: 'unorm8', desynchronized: false, toneMapping: { mode: 'standard' }, willReadFrequently: false };
    if (!isObject(o)) return r;
    const enumOf = (k, type, values) => {
      const v = o[k];
      if (v === undefined) return;
      const str = String(v);
      if (!values.includes(str)) throw new TypeError(`${where}: Failed to read the '${k}' property from 'CanvasRenderingContext2DSettings': The provided value '${str}' is not a valid enum value of type ${type}.`);
      r[k] = str;
    };
    const bool = (k) => { const v = o[k]; if (v !== undefined) r[k] = !!v; };
    bool('alpha');
    enumOf('colorSpace', 'PredefinedColorSpace', COLOR_SPACES);
    enumOf('colorType', 'CanvasColorType', ['unorm8', 'float16']);
    bool('desynchronized');
    const tm = o.toneMapping;
    if (tm !== undefined && tm !== null) {
      if (!isObject(tm)) throw new TypeError(`${where}: Failed to read the 'toneMapping' property from 'CanvasRenderingContext2DSettings': The provided value is not of type 'CanvasToneMapping'.`);
      const mode = tm.mode;
      if (mode !== undefined) {
        const str = String(mode);
        if (!['standard', 'extended'].includes(str)) throw new TypeError(`${where}: Failed to read the 'toneMapping' property from 'CanvasRenderingContext2DSettings': Failed to read the 'mode' property from 'CanvasToneMapping': The provided value '${str}' is not a valid enum value of type CanvasToneMappingMode.`);
        r.toneMapping = { mode: str };
      }
    }
    bool('willReadFrequently');
    return r;
  };
  const newContext = (cls, canvas, surface, settings) => {
    const ctx = new cls(KEY);
    settings = settings || ctxSettings(undefined, '');
    CTX.set(ctx, { canvas, surface, settings, state: defaultState(), stack: [], path: new PathData() });
    N.cvConfig(surface, settings.colorSpace, settings.colorType === 'float16', settings.alpha);
    return ctx;
  };
  // resetCtx resets a context's state (a resized canvas, reset()), and with
  // clear, its bitmap.
  const resetCtx = (ctx, clear, keep = false) => {
    const c = CTX.get(ctx);
    if (!c) return;
    c.state = defaultState(); c.stack = []; c.path = new PathData();
    if (clear) N.cvResize(c.surface, c.canvas.width, c.canvas.height, keep);
  };
  const MIME = (type) => (String(type).toLowerCase() === 'image/jpeg' ? 'image/jpeg' : 'image/png');

  // ---------------------------------------------------------------- WebGL
  // The contexts are gpu.js's and webgl.go's. noGPU fires the
  // webglcontextcreationerror a canvas gets when none can be made, with
  // Chrome's message when it has no usable GPU.
  const NO_GPU = 'Could not create a WebGL context, VENDOR = 0xffff, DEVICE = 0xffff, Sandboxed = no, Optimus = no, AMD switchable = no, Reset notification strategy = 0x0000, ErrorMessage = BindToCurrentSequence failed: .';
  class WebGLContextEvent extends Event {
    #statusMessage;
    constructor(type, eventInit = undefined) {
      if (!arguments.length) throw new TypeError("Failed to construct 'WebGLContextEvent': 1 argument required, but only 0 present.");
      if (eventInit !== undefined && eventInit !== null && !isObject(eventInit)) throw new TypeError("Failed to construct 'WebGLContextEvent': The provided value is not of type 'WebGLContextEventInit'.");
      super(type, eventInit);
      this.#statusMessage = eventInit && eventInit.statusMessage !== undefined ? String(eventInit.statusMessage) : '';
    }
    get statusMessage() { return this.#statusMessage; }
  }
  tag(WebGLContextEvent, 'WebGLContextEvent');
  const fireGL = (canvas, type, statusMessage) => {
    const ev = new WebGLContextEvent(type, { cancelable: true, statusMessage });
    if (N.dispatchTrusted) N.dispatchTrusted(canvas, ev); else canvas.dispatchEvent(ev);
    return ev.defaultPrevented;
  };
  const noGPU = (canvas, message = NO_GPU) => { fireGL(canvas, 'webglcontextcreationerror', message); };
  const glSettings = (o, where) => {
    const r = { alpha: true, antialias: true, depth: true, desynchronized: false, failIfMajorPerformanceCaveat: false, powerPreference: 'default',
      premultipliedAlpha: true, preserveDrawingBuffer: false, stencil: false, xrCompatible: false };
    if (!isObject(o)) return r;
    for (const k of Object.keys(r)) {
      const v = o[k];
      if (v === undefined) continue;
      if (k !== 'powerPreference') { r[k] = !!v; continue; }
      const str = String(v);
      if (!['default', 'low-power', 'high-performance'].includes(str)) throw new TypeError(`${where}: Failed to read the 'powerPreference' property from 'CanvasContextCreationAttributesModule': The provided value '${str}' is not a valid enum value of type CanvasPowerPreference.`);
      r[k] = str;
    }
    return r;
  };
  // WebGPU external image copies and WebGL texture uploads use the
  // same image sources and origin checks. Return
  // undefined for no image; ['data', …] for an ImageData; [reason] for one
  // without pixels to give; else what canvas2d.go reads them from, and
  // whether it is an ImageBitmap.
  N.gpuImageSource = (v) => {
    if (ImageData && v instanceof ImageData) return ['data', v.data, v.width, v.height, v.colorSpace, v.pixelFormat === 'rgba-float16'];
    if (!isImageSource(v)) return undefined;
    if ((BITMAPS.has(v) && BITMAPS.get(v).closed) || closedFrame(v)) return ['The source data has been detached.'];
    if (isElement(v, 'HTMLVideoElement')) return ['no video'];
    if (isElement(v, 'HTMLImageElement') && (!v.complete || !v.naturalWidth || !v.naturalHeight)) return ['no image'];
    const canvas = isElement(v, 'HTMLCanvasElement') || OFFSCREEN.has(v);
    if (canvas && (v.width === 0 || v.height === 0)) return ['no canvas'];
    const source = sourceOf(v), bitmap = BITMAPS.has(v);
    if (N.cvTainted(source)) return ['tainted', canvas ? 'Tainted canvases may not be loaded.' : `The ${bitmap ? 'ImageBitmap' : 'image element'} contains cross-origin data, and may not be loaded.`];
    return [source, bitmap];
  };
  // newGL makes a context of a canvas, or fires the error and returns null.
  const newGL = (canvas, surface, id, options, where) => {
    const settings = glSettings(options, where);
    const ctx = N.newGLContext(canvas, surface, id === 'webgl2', settings, fireGL);
    if (!ctx) noGPU(canvas);
    return ctx;
  };

  // ImageBitmapRenderingContext shows ImageBitmaps: the canvas's bitmap
  // becomes the transferred one (at its own size), which closes.
  const RENDERERS = new WeakMap();
  const rendererState = (o) => { const s = RENDERERS.get(o); if (!s) throw new TypeError('Illegal invocation'); return s; };
  class ImageBitmapRenderingContext {
    constructor(k) { if (k !== KEY) illegal(); }
    get canvas() { return rendererState(this).canvas; }
    transferFromImageBitmap(bitmap) {
      const s = rendererState(this);
      need(arguments.length, 1, 'transferFromImageBitmap', 'ImageBitmapRenderingContext');
      if (bitmap === null) {
        s.shown = null;
        N.cvResize(s.surface, s.canvas.width, s.canvas.height, true);
        return;
      }
      if (!BITMAPS.has(bitmap)) throw new TypeError("Failed to execute 'transferFromImageBitmap' on 'ImageBitmapRenderingContext': parameter 1 is not of type 'ImageBitmap'.");
      const b = BITMAPS.get(bitmap);
      if (b.closed) throw domErr("Failed to execute 'transferFromImageBitmap' on 'ImageBitmapRenderingContext': The input ImageBitmap has been detached", 'InvalidStateError');
      N.cvShow(s.surface, b.handle);
      s.shown = b.handle;
      b.closed = true; b.handle = null;
    }
  }
  tag(ImageBitmapRenderingContext, 'ImageBitmapRenderingContext');
  const newBitmapRenderer = (canvas, surface) => {
    const ctx = new ImageBitmapRenderingContext(KEY);
    RENDERERS.set(ctx, { canvas, surface, shown: null });
    return ctx;
  };

  // ---------------------------------------------------------------- OffscreenCanvas
  const OFFSCREEN = new WeakMap();
  const offState = (o) => { const s = OFFSCREEN.get(o); if (!s) throw new TypeError('Illegal invocation'); return s; };
  const OFFSCREEN_IDS = ['2d', 'bitmaprenderer', 'webgl', 'webgl2', 'webgpu'];
  class OffscreenCanvas extends EventTarget {
    constructor(width, height) {
      if (arguments.length < 2) throw new TypeError(`Failed to construct 'OffscreenCanvas': 2 arguments required, but only ${arguments.length} present.`);
      const w = enforceULL(width, "Failed to construct 'OffscreenCanvas'");
      const h = enforceULL(height, "Failed to construct 'OffscreenCanvas'");
      super();
      OFFSCREEN.set(this, { width: w, height: h, context: null, kind: null, detached: false, surface: N.cvNew(null, w, h) });
    }
    get width() { return offState(this).width; }
    set width(v) { const s = offState(this); s.width = enforceULL(v, "Failed to set the 'width' property on 'OffscreenCanvas'"); N.cvResize(s.surface, s.width, s.height); if (s.context) resetCtx(s.context); }
    get height() { return offState(this).height; }
    set height(v) { const s = offState(this); s.height = enforceULL(v, "Failed to set the 'height' property on 'OffscreenCanvas'"); N.cvResize(s.surface, s.width, s.height); if (s.context) resetCtx(s.context); }
    getContext(contextId, options = undefined) {
      const s = offState(this);
      need(arguments.length, 1, 'getContext', 'OffscreenCanvas');
      const id = String(contextId);
      if (!OFFSCREEN_IDS.includes(id)) throw new TypeError(`Failed to execute 'getContext' on 'OffscreenCanvas': The provided value '${id}' is not a valid enum value of type OffscreenRenderingContextType.`);
      if (s.detached) throw domErr("Failed to execute 'getContext' on 'OffscreenCanvas': OffscreenCanvas object is detached.", 'InvalidStateError');
      if (s.kind === null) {
        if (id === 'webgpu' && !N.gpuCanvasContext) return null;
        if (id === 'webgl' || id === 'webgl2') {
          const ctx = newGL(this, s.surface, id, options, "Failed to execute 'getContext' on 'OffscreenCanvas'");
          if (!ctx) return null;
          s.context = ctx;
        } else if (id === '2d') s.context = newContext(OffscreenCanvasRenderingContext2D, this, s.surface, ctxSettings(options, "Failed to execute 'getContext' on 'OffscreenCanvas'"));
        else if (id === 'bitmaprenderer') s.context = newBitmapRenderer(this, s.surface);
        else s.context = N.gpuCanvasContext(this, s.surface);
        s.kind = id;
      }
      return s.kind === id ? s.context : null;
    }
    transferToImageBitmap() {
      const s = offState(this);
      if (s.detached) throw domErr("Failed to execute 'transferToImageBitmap' on 'OffscreenCanvas': Cannot transfer an ImageBitmap from a detached OffscreenCanvas", 'InvalidStateError');
      if (s.kind === null) throw domErr("Failed to execute 'transferToImageBitmap' on 'OffscreenCanvas': Cannot transfer an ImageBitmap from an OffscreenCanvas with no context", 'InvalidStateError');
      if (s.kind === 'bitmaprenderer') {
        // the bitmap it shows, which it then no longer has
        const r = RENDERERS.get(s.context);
        if (!r.shown) throw domErr("Failed to execute 'transferToImageBitmap' on 'OffscreenCanvas': ImageBitmap construction failed", 'UnknownError');
        r.shown = null;
        const size = N.cvImageSize(s.surface);
        const b = newBitmap(N.cvTransfer(s.surface), size[0], size[1]);
        N.cvResize(s.surface, s.width, s.height);
        return b;
      }
      return newBitmap(N.cvTransfer(s.surface), s.width, s.height);
    }
    convertToBlob(options = undefined) {
      try {
        const s = offState(this);
        if (s.detached) throw domErr("Failed to execute 'convertToBlob' on 'OffscreenCanvas': OffscreenCanvas object is detached.", 'InvalidStateError');
        if (s.width === 0 || s.height === 0) throw domErr("Failed to execute 'convertToBlob' on 'OffscreenCanvas': The size of the OffscreenCanvas is zero.", 'IndexSizeError');
        checkClean(s.surface, "'convertToBlob' on 'OffscreenCanvas'", 'A tainted OffscreenCanvas may not be exported.');
        const type = MIME(isObject(options) && options.type !== undefined ? options.type : 'image/png');
        const bytes = N.cvEncode(s.surface, type, isObject(options) ? options.quality : undefined, false);
        if (!bytes) throw domErr("Failed to execute 'convertToBlob' on 'OffscreenCanvas': Encoding failed.", 'EncodingError');
        return Promise.resolve(new Blob([bytes], { type }));
      } catch (e) {
        return Promise.reject(e);
      }
    }
  }
  if (typeof N.defineEventHandler === 'function') {
    for (const t of ['contextlost', 'contextrestored']) N.defineEventHandler(OffscreenCanvas.prototype, t);
  }
  tag(OffscreenCanvas, 'OffscreenCanvas');
  // An OffscreenCanvas with no rendering context can move, including the
  // connection to the original HTMLCanvasElement's presentation surface.
  const movedCanvas = (surface, width, height) => {
    const canvas = new OffscreenCanvas(width, height);
    offState(canvas).surface = surface;
    return canvas;
  };
  if (N.transferSym) {
    define(OffscreenCanvas.prototype, N.transferSym, function () {
      const s = offState(this);
      if (s.detached) throw domErr('OffscreenCanvas is detached.', 'DataCloneError');
      if (s.kind !== null) throw domErr('Cannot transfer an OffscreenCanvas with an existing context.', 'InvalidStateError');
      const canvas = movedCanvas(s.surface, s.width, s.height);
      s.detached = true; s.surface = null; s.width = s.height = 0;
      return canvas;
    });
    Object.defineProperty(OffscreenCanvas.prototype, N.detachedSym, {
      get() { return offState(this).detached; }, configurable: true,
    });
    N.offscreenSurface = (v) => OFFSCREEN.get(v)?.surface;
    N.offscreenFromSurface = movedCanvas;
  }

  // ---------------------------------------------------------------- ImageBitmap
  const bmState = (o) => { const s = BITMAPS.get(o); if (!s) throw new TypeError('Illegal invocation'); return s; };
  class ImageBitmap {
    constructor(k, handle, width, height) {
      if (k !== KEY) illegal();
      BITMAPS.set(this, { handle, width, height, closed: false });
    }
    get width() { const s = bmState(this); return s.closed ? 0 : s.width; }
    get height() { const s = bmState(this); return s.closed ? 0 : s.height; }
    close() { const s = bmState(this); s.closed = true; s.handle = null; }
  }
  tag(ImageBitmap, 'ImageBitmap');
  const newBitmap = (handle, w, h) => new ImageBitmap(KEY, handle, w, h);
  const movable = (s, how) => { if (N.cvTainted(s.handle)) throw domErr(`Non-origin-clean ImageBitmap cannot be ${how}.`, 'DataCloneError'); };
  // Serializable and transferable (polyfill.js), also to other realms (worker.js).
  if (N.cloneSym) {
    define(ImageBitmap.prototype, N.cloneSym, function () {
      const s = bmState(this);
      if (s.closed) throw domErr('An ImageBitmap is detached and could not be cloned.', 'DataCloneError');
      movable(s, 'cloned');
      return newBitmap(s.handle, s.width, s.height);
    });
  }
  if (N.transferSym) {
    define(ImageBitmap.prototype, N.transferSym, function () {
      const s = bmState(this);
      movable(s, 'transferred');
      const b = newBitmap(s.handle, s.width, s.height);
      s.closed = true; s.handle = null;
      return b;
    });
  }
  if (N.detachedSym) {
    Object.defineProperty(ImageBitmap.prototype, N.detachedSym, { get() { const s = BITMAPS.get(this); return !s || s.closed; }, configurable: true });
  }
  if (N.realmCloneSym && N.realmDecoders) {
    define(ImageBitmap.prototype, N.realmCloneSym, function () {
      const s = bmState(this);
      if (s.closed) throw domErr('An ImageBitmap is detached and could not be cloned.', 'DataCloneError');
      movable(s, 'cloned');
      return { type: 'ImageBitmap', data: { pixels: N.cvImagePixels(s.handle), width: s.width, height: s.height } };
    });
    N.realmDecoders.ImageBitmap = (d) => newBitmap(N.cvImageFromPixels(d.pixels, d.width, d.height), d.width, d.height);
  }

  const BITMAP_ENUMS = {
    colorSpaceConversion: ['ColorSpaceConversion', ['none', 'default']],
    imageOrientation: ['ImageOrientation', ['from-image', 'flipY', 'none']],
    premultiplyAlpha: ['PremultiplyAlpha', ['none', 'premultiply', 'default']],
    resizeQuality: ['ResizeQuality', ['pixelated', 'low', 'medium', 'high']],
  };
  const bitmapOptions = (o, where) => {
    if (o !== undefined && o !== null && !isObject(o)) throw new TypeError(`${where}: The provided value is not of type 'ImageBitmapOptions'.`);
    const r = { colorSpaceConversion: 'default', imageOrientation: 'from-image', premultiplyAlpha: 'default', resizeHeight: undefined, resizeQuality: 'low', resizeWidth: undefined };
    if (o === undefined || o === null) return r;
    for (const k of ['colorSpaceConversion', 'imageOrientation', 'premultiplyAlpha', 'resizeHeight', 'resizeQuality', 'resizeWidth']) {
      const v = o[k];
      if (v === undefined) continue;
      if (k === 'resizeWidth' || k === 'resizeHeight') {
        const n = Number(v);
        if (!Number.isFinite(n) || Math.trunc(n) < 0 || Math.trunc(n) > 4294967295) throw new TypeError(`${where}: Value is outside the 'unsigned long' value range.`);
        r[k] = Math.trunc(n);
      } else {
        const str = String(v);
        const [type, values] = BITMAP_ENUMS[k];
        if (!values.includes(str)) throw new TypeError(`${where}: The provided value '${str}' is not a valid enum value of type ${type}.`);
        r[k] = str;
      }
    }
    return r;
  };
  const isBlob = (v) => Blob && v instanceof Blob;
  const isImageDataObj = (v) => ImageData && v instanceof ImageData;
  // makeBitmap crops and scales a source (a handle or element canvas2d.go
  // reads) of size w×h; null when that fails.
  const makeBitmap = (src, w, h, crop, o) => {
    let [x, y, sw, sh] = crop || [0, 0, w, h];
    if (sw < 0) { x += sw; sw = -sw; }
    if (sh < 0) { y += sh; sh = -sh; }
    let ow = sw, oh = sh;
    if (o.resizeWidth !== undefined && o.resizeHeight !== undefined) { ow = o.resizeWidth; oh = o.resizeHeight; }
    else if (o.resizeWidth !== undefined) { ow = o.resizeWidth; oh = Math.ceil(sh * o.resizeWidth / sw); }
    else if (o.resizeHeight !== undefined) { oh = o.resizeHeight; ow = Math.ceil(sw * o.resizeHeight / sh); }
    const handle = N.cvBitmap(src, x, y, sw, sh, ow, oh, o.imageOrientation === 'flipY', o.resizeQuality !== 'pixelated', o.premultiplyAlpha === 'none');
    return handle ? newBitmap(handle, ow, oh) : null;
  };
  const inTask = (fn) => new Promise((resolve, reject) => {
    setTimeoutRef(() => { try { resolve(fn()); } catch (e) { reject(e); } }, 0);
  });
  function createImageBitmap(image, ...rest) {
    const where = `Failed to execute 'createImageBitmap' on '${typeof WorkerGlobalScope === 'function' && G instanceof WorkerGlobalScope ? 'WorkerGlobalScope' : 'Window'}'`;
    try {
      const n = arguments.length;
      if (n < 1) throw new TypeError(`${where}: 1 argument required, but only 0 present.`);
      if (n > 2 && n < 5) throw new TypeError(`${where}: Valid arities are: [1, 2, 5, 6], but ${n} arguments provided.`);
      const isSource = isImageSource(image) || isBlob(image) || isImageDataObj(image);
      if (!isSource) throw new TypeError(`${where}: The provided value is not of type '(Blob or HTMLCanvasElement or HTMLImageElement or HTMLVideoElement or ImageBitmap or ImageData or OffscreenCanvas or SVGImageElement or VideoFrame)'.`);
      const crop = n >= 5 ? rest.slice(0, 4).map((v) => Number(v) | 0) : null;
      const o = bitmapOptions(n >= 5 ? rest[4] : rest[0], where);
      if (crop && (crop[2] === 0 || crop[3] === 0)) throw new RangeError(`${where}: The crop rect ${crop[2] === 0 ? 'width' : 'height'} is 0.`);
      if (o.resizeWidth === 0 || o.resizeHeight === 0) throw domErr(`${where}: The resize ${o.resizeWidth === 0 ? 'width' : 'height'} is 0.`, 'InvalidStateError');
      const bad = (why) => domErr(`${where}: ${why}`, 'InvalidStateError');
      if (isBlob(image)) {
        const bytes = N.blobBytes(image);
        return inTask(() => {
          const handle = N.cvDecode(bytes, image.type);
          const size = handle && N.cvImageSize(handle);
          const b = size && makeBitmap(handle, size[0], size[1], crop, o);
          if (!b) throw bad('The source image could not be decoded.');
          return b;
        });
      }
      let src, w, h;
      if (isImageDataObj(image)) {
        if (image.data.buffer.detached) throw bad('The source data has been detached.');
        w = image.width; h = image.height;
        src = N.cvImageFromData(image.data, w, h, image.colorSpace, image.pixelFormat === 'rgba-float16');
        if (!src) throw bad('The ImageBitmap could not be allocated.');
      } else {
        if (BITMAPS.has(image) && BITMAPS.get(image).closed) throw bad('The image source is detached.');
        if (OFFSCREEN.has(image) && OFFSCREEN.get(image).detached) throw bad('The image source is detached.');
        if (isElement(image, 'HTMLCanvasElement') || OFFSCREEN.has(image)) {
          if (image.width === 0 || image.height === 0) throw bad(`The image argument is a canvas element with a width or height of 0.`);
        }
        if (isElement(image, 'HTMLVideoElement')) {
          throw bad('The provided element has not retrieved data.');
        }
        if (closedFrame(image)) throw bad('The image source is detached.');
        if (isElement(image, 'HTMLImageElement') && (!image.complete || !image.naturalWidth || !image.naturalHeight)) {
          throw bad('No image can be retrieved from the provided element.');
        }
        src = sourceOf(image);
        const size = N.cvImageSize(src);
        if (!size || !size[0] || !size[1]) throw bad('No image can be retrieved from the provided element.');
        [w, h] = size;
        // Canvases are copied now, not when the promise settles. (The pixels
        // of bitmaps and of video frames never change.)
        if (!BITMAPS.has(image) && !frameImage(image)) {
          const big = (crop ? Math.abs(crop[2]) * Math.abs(crop[3]) : w * h) > 1 << 25;
          if (!big) src = N.cvSnapshot(src) || src;
        }
      }
      const b = makeBitmap(src, w, h, crop, o);
      if (!b) throw bad('The ImageBitmap could not be allocated.');
      return inTask(() => b);
    } catch (e) {
      return Promise.reject(e);
    }
  }
  Object.defineProperty(createImageBitmap, 'length', { value: 1, configurable: true });
  defineGlobal('createImageBitmap', createImageBitmap);

  // ---------------------------------------------------------------- HTMLCanvasElement
  const CP = typeof HTMLCanvasElement === 'function' ? HTMLCanvasElement.prototype : null;
  if (CP) {
    const ELSTATE = new WeakMap();
    const isCanvas = (o) => isElement(o, 'HTMLCanvasElement');
    const elState = (el) => {
      let s = ELSTATE.get(el);
      if (!s) ELSTATE.set(el, (s = { context: null, kind: null, offscreen: false, surface: null }));
      return s;
    };
    const method = (name, fn) => {
      const wrapped = {
        [name](...args) {
          if (!isCanvas(this)) throw new TypeError('Illegal invocation');
          return fn.apply(this, args);
        },
      }[name];
      Object.defineProperty(wrapped, 'length', { value: fn.length, configurable: true });
      define(CP, name, wrapped);
    };
    method('getContext', function (contextId, options = undefined) {
      need(arguments.length, 1, 'getContext', 'HTMLCanvasElement');
      const s = elState(this);
      const name = String(contextId);
      const id = name === 'experimental-webgl' ? 'webgl' : name;
      if (s.offscreen) throw domErr("Failed to execute 'getContext' on 'HTMLCanvasElement': Cannot get context from a canvas that has transferred its control to offscreen.", 'InvalidStateError');
      const webgl = id === 'webgl' || id === 'webgl2';
      if (s.kind === null) {
        if (webgl) {
          const surface = N.cvNew(this, this.width, this.height);
          const ctx = newGL(this, surface, id, options, "Failed to execute 'getContext' on 'HTMLCanvasElement'");
          if (!ctx) return null;
          s.surface = surface; s.context = ctx;
        } else if (id === '2d') {
          const settings = ctxSettings(options, "Failed to execute 'getContext' on 'HTMLCanvasElement'");
          s.surface = N.cvNew(this, this.width, this.height);
          s.context = newContext(CanvasRenderingContext2D, this, s.surface, settings);
        } else if (id === 'bitmaprenderer') {
          s.surface = N.cvNew(this, this.width, this.height);
          s.context = newBitmapRenderer(this, s.surface);
        } else if (id === 'webgpu' && N.gpuCanvasContext) {
          s.surface = N.cvNew(this, this.width, this.height);
          s.context = N.gpuCanvasContext(this, s.surface);
        } else return null;
        s.kind = id;
      }
      if (webgl && s.kind !== id) noGPU(this, 'Canvas has an existing context of a different type');
      return s.kind === id ? s.context : null;
    });
    method('toDataURL', function (type = undefined, quality = undefined) {
      const s = elState(this);
      if (s.offscreen) throw domErr("Failed to execute 'toDataURL' on 'HTMLCanvasElement': Cannot read from a canvas that has transferred its control to offscreen.", 'InvalidStateError');
      if (this.width === 0 || this.height === 0) return 'data:,';
      checkClean(s.surface || this, "'toDataURL' on 'HTMLCanvasElement'");
      return N.cvEncode(s.surface || this, MIME(type === undefined ? 'image/png' : type), quality, true) || 'data:,';
    });
    method('toBlob', function (callback, type = undefined, quality = undefined) {
      need(arguments.length, 1, 'toBlob', 'HTMLCanvasElement');
      if (typeof callback !== 'function') throw new TypeError("Failed to execute 'toBlob' on 'HTMLCanvasElement': parameter 1 is not of type 'Function'.");
      const s = elState(this);
      if (s.offscreen) throw domErr("Failed to execute 'toBlob' on 'HTMLCanvasElement': Cannot read from a canvas that has transferred its control to offscreen.", 'InvalidStateError');
      checkClean(s.surface || this, "'toBlob' on 'HTMLCanvasElement'");
      const mime = MIME(type === undefined ? 'image/png' : type);
      const bytes = this.width === 0 || this.height === 0 ? null : N.cvEncode(s.surface || this, mime, quality, false);
      const blob = bytes ? new Blob([bytes], { type: mime }) : null;
      setTimeoutRef(() => { callback(blob); }, 0);
    });
    method('transferControlToOffscreen', function () {
      const s = elState(this);
      if (s.kind !== null || s.offscreen) throw domErr("Failed to execute 'transferControlToOffscreen' on 'HTMLCanvasElement': Cannot transfer control from a canvas that has a rendering context or has already transferred.", 'InvalidStateError');
      s.offscreen = true;
      s.surface = N.cvNew(this, this.width, this.height, true);
      return movedCanvas(s.surface, this.width, this.height);
    });
    // Setting the width or height clears the bitmap and resets the context.
    for (const k of ['width', 'height']) {
      const d = Object.getOwnPropertyDescriptor(CP, k);
      if (d && d.set) {
        const set = d.set;
        Object.defineProperty(CP, k, Object.assign({}, d, {
          set: Object.getOwnPropertyDescriptor({ set [k](v) {
            const s = ELSTATE.get(this);
            if (s?.offscreen) throw domErr('Canvas size is controlled by an OffscreenCanvas.', 'InvalidStateError');
            set.call(this, v);
            if (s?.context) resetCtx(s.context, true);
          } }, k).set,
        }));
      }
    }
  }

  for (const [name, cls] of [['CanvasGradient', CanvasGradient], ['CanvasPattern', CanvasPattern], ['TextMetrics', TextMetrics],
    ['Path2D', Path2D], ['CanvasRenderingContext2D', CanvasRenderingContext2D],
    ['OffscreenCanvasRenderingContext2D', OffscreenCanvasRenderingContext2D], ['OffscreenCanvas', OffscreenCanvas], ['ImageBitmap', ImageBitmap],
    ['ImageBitmapRenderingContext', ImageBitmapRenderingContext], ['WebGLContextEvent', WebGLContextEvent]]) {
    if (N.isWorker && cls === CanvasRenderingContext2D) continue; // (of canvas elements)
    defineGlobal(name, cls);
  }
})
