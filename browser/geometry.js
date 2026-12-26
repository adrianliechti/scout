(function (N) {
  'use strict';
  // Geometry Interfaces Module Level 1: DOMPoint, DOMRect, DOMQuad, DOMMatrix.
  const G = globalThis;
  const defineGlobal = (name, value) =>
    Object.defineProperty(G, name, { value, writable: true, configurable: true, enumerable: false });
  const tag = (cls, name) =>
    Object.defineProperty(cls.prototype, Symbol.toStringTag, { value: name, configurable: true });
  const cloneSym = N.cloneSym;
  const illegal = () => { throw new TypeError('Illegal invocation'); };
  const num = (v, d) => (v === undefined ? d : Number(v));

  // ---------------------------------------------------------------- DOMPoint
  const points = new WeakMap();
  const pt = (o) => points.get(o) || illegal();
  class DOMPointReadOnly {
    constructor(x = 0, y = 0, z = 0, w = 1) { points.set(this, [+x, +y, +z, +w]); }
    static fromPoint(p) { p = p || {}; return new this(num(p.x, 0), num(p.y, 0), num(p.z, 0), num(p.w, 1)); }
    get x() { return pt(this)[0]; }
    get y() { return pt(this)[1]; }
    get z() { return pt(this)[2]; }
    get w() { return pt(this)[3]; }
    matrixTransform(m) {
      const mat = m instanceof DOMMatrixReadOnly ? m : DOMMatrixReadOnly.fromMatrix(m);
      return mat.transformPoint(this);
    }
    toJSON() { return { x: this.x, y: this.y, z: this.z, w: this.w }; }
    [cloneSym]() { const p = pt(this); return new (this instanceof DOMPoint ? DOMPoint : DOMPointReadOnly)(p[0], p[1], p[2], p[3]); }
  }
  class DOMPoint extends DOMPointReadOnly {
    static fromPoint(p) { return super.fromPoint.call(this, p); }
    get x() { return pt(this)[0]; } set x(v) { pt(this)[0] = +v; }
    get y() { return pt(this)[1]; } set y(v) { pt(this)[1] = +v; }
    get z() { return pt(this)[2]; } set z(v) { pt(this)[2] = +v; }
    get w() { return pt(this)[3]; } set w(v) { pt(this)[3] = +v; }
  }
  tag(DOMPointReadOnly, 'DOMPointReadOnly'); tag(DOMPoint, 'DOMPoint');
  defineGlobal('DOMPointReadOnly', DOMPointReadOnly);
  defineGlobal('DOMPoint', DOMPoint);

  // ---------------------------------------------------------------- DOMRect
  const rects = new WeakMap();
  const rc = (o) => rects.get(o) || illegal();
  const nanMin = (a, b) => (Number.isNaN(a) || Number.isNaN(b) ? NaN : Math.min(a, b));
  const nanMax = (a, b) => (Number.isNaN(a) || Number.isNaN(b) ? NaN : Math.max(a, b));
  class DOMRectReadOnly {
    constructor(x = 0, y = 0, width = 0, height = 0) { rects.set(this, [+x, +y, +width, +height]); }
    static fromRect(r) { r = r || {}; return new this(num(r.x, 0), num(r.y, 0), num(r.width, 0), num(r.height, 0)); }
    get x() { return rc(this)[0]; }
    get y() { return rc(this)[1]; }
    get width() { return rc(this)[2]; }
    get height() { return rc(this)[3]; }
    get top() { const r = rc(this); return nanMin(r[1], r[1] + r[3]); }
    get right() { const r = rc(this); return nanMax(r[0], r[0] + r[2]); }
    get bottom() { const r = rc(this); return nanMax(r[1], r[1] + r[3]); }
    get left() { const r = rc(this); return nanMin(r[0], r[0] + r[2]); }
    toJSON() { return { x: this.x, y: this.y, width: this.width, height: this.height, top: this.top, right: this.right, bottom: this.bottom, left: this.left }; }
    [cloneSym]() { const r = rc(this); return new (this instanceof DOMRect ? DOMRect : DOMRectReadOnly)(r[0], r[1], r[2], r[3]); }
  }
  class DOMRect extends DOMRectReadOnly {
    static fromRect(r) { return super.fromRect.call(this, r); }
    get x() { return rc(this)[0]; } set x(v) { rc(this)[0] = +v; }
    get y() { return rc(this)[1]; } set y(v) { rc(this)[1] = +v; }
    get width() { return rc(this)[2]; } set width(v) { rc(this)[2] = +v; }
    get height() { return rc(this)[3]; } set height(v) { rc(this)[3] = +v; }
  }
  tag(DOMRectReadOnly, 'DOMRectReadOnly'); tag(DOMRect, 'DOMRect');
  defineGlobal('DOMRectReadOnly', DOMRectReadOnly);
  defineGlobal('DOMRect', DOMRect);

  class DOMRectList {
    constructor() { illegal(); }
    get length() { let n = 0; while (Object.prototype.hasOwnProperty.call(this, n)) n++; return n; }
    item(i) { return this[i >>> 0] || null; }
    [Symbol.iterator]() { return Array.prototype.values.call(this); }
  }
  tag(DOMRectList, 'DOMRectList');
  defineGlobal('DOMRectList', DOMRectList);
  N.makeRectList = (arr) => {
    const l = Object.create(DOMRectList.prototype);
    arr.forEach((r, i) => Object.defineProperty(l, i, { value: r, enumerable: true }));
    return l;
  };

  // ---------------------------------------------------------------- DOMQuad
  const quads = new WeakMap();
  const qd = (o) => quads.get(o) || illegal();
  class DOMQuad {
    constructor(p1, p2, p3, p4) {
      quads.set(this, [p1, p2, p3, p4].map((p) => DOMPoint.fromPoint(p)));
    }
    static fromRect(r) { r = r || {}; const x = num(r.x, 0), y = num(r.y, 0), w = num(r.width, 0), h = num(r.height, 0); return new DOMQuad({ x, y }, { x: x + w, y }, { x: x + w, y: y + h }, { x, y: y + h }); }
    static fromQuad(q) { q = q || {}; return new DOMQuad(q.p1, q.p2, q.p3, q.p4); }
    get p1() { return qd(this)[0]; }
    get p2() { return qd(this)[1]; }
    get p3() { return qd(this)[2]; }
    get p4() { return qd(this)[3]; }
    getBounds() {
      const ps = qd(this); const xs = ps.map((p) => p.x), ys = ps.map((p) => p.y);
      const l = xs.reduce(nanMin), t = ys.reduce(nanMin), r = xs.reduce(nanMax), b = ys.reduce(nanMax);
      return new DOMRect(l, t, r - l, b - t);
    }
    toJSON() { return { p1: this.p1, p2: this.p2, p3: this.p3, p4: this.p4 }; }
    [cloneSym]() { const p = qd(this); return new DOMQuad(p[0], p[1], p[2], p[3]); }
  }
  tag(DOMQuad, 'DOMQuad');
  defineGlobal('DOMQuad', DOMQuad);

  // ---------------------------------------------------------------- DOMMatrix
  // Storage: m[(i-1)*4 + (j-1)] = m_ij. A point (x,y,z,w) maps to
  // x' = m11 x + m21 y + m31 z + m41 w, and so on (column vectors).
  const mats = new WeakMap();
  const mt = (o) => mats.get(o) || illegal();
  const identity = () => [1, 0, 0, 0, 0, 1, 0, 0, 0, 0, 1, 0, 0, 0, 0, 1];
  const mul = (A, B) => {
    const R = new Array(16);
    for (let c = 0; c < 4; c++) {
      for (let r = 0; r < 4; r++) {
        let s = 0;
        for (let k = 0; k < 4; k++) s += A[k * 4 + r] * B[c * 4 + k];
        R[c * 4 + r] = s;
      }
    }
    return R;
  };
  const from2D = (a, b, c, d, e, f) => [a, b, 0, 0, c, d, 0, 0, 0, 0, 1, 0, e, f, 0, 1];
  const deg = (v) => (v * Math.PI) / 180;
  // [sin, cos] of an angle in degrees, exact for quarter turns (browsers
  // give rotate(90) an exact 0, not 6.1e-17).
  const quarterTurns = [[0, 1], [1, 0], [0, -1], [-1, 0]];
  const sincos = (angleDeg) => {
    const q = angleDeg / 90;
    if (Number.isFinite(q) && Math.abs(q - Math.round(q)) < 1e-12) return quarterTurns[((Math.round(q) % 4) + 4) % 4];
    const a = deg(angleDeg);
    return [Math.sin(a), Math.cos(a)];
  };
  const rotation = (x, y, z, angleDeg) => {
    const len = Math.sqrt(x * x + y * y + z * z);
    if (len === 0) return identity();
    x /= len; y /= len; z /= len;
    const [sin, cos] = sincos(angleDeg);
    const sc = sin / 2, sq = (1 - cos) / 2; // sin(a/2)cos(a/2), sin²(a/2)
    const m = identity();
    m[0] = 1 - 2 * (y * y + z * z) * sq;
    m[1] = 2 * (x * y * sq + z * sc);
    m[2] = 2 * (x * z * sq - y * sc);
    m[4] = 2 * (x * y * sq - z * sc);
    m[5] = 1 - 2 * (x * x + z * z) * sq;
    m[6] = 2 * (y * z * sq + x * sc);
    m[8] = 2 * (x * z * sq + y * sc);
    m[9] = 2 * (y * z * sq - x * sc);
    m[10] = 1 - 2 * (x * x + y * y) * sq;
    return m;
  };
  const rotZ = (angleDeg) => {
    const [s, c] = sincos(angleDeg);
    return from2D(c, s, -s, c, 0, 0);
  };
  const invert = (m) => {
    const inv = new Array(16);
    inv[0] = m[5] * m[10] * m[15] - m[5] * m[11] * m[14] - m[9] * m[6] * m[15] + m[9] * m[7] * m[14] + m[13] * m[6] * m[11] - m[13] * m[7] * m[10];
    inv[4] = -m[4] * m[10] * m[15] + m[4] * m[11] * m[14] + m[8] * m[6] * m[15] - m[8] * m[7] * m[14] - m[12] * m[6] * m[11] + m[12] * m[7] * m[10];
    inv[8] = m[4] * m[9] * m[15] - m[4] * m[11] * m[13] - m[8] * m[5] * m[15] + m[8] * m[7] * m[13] + m[12] * m[5] * m[11] - m[12] * m[7] * m[9];
    inv[12] = -m[4] * m[9] * m[14] + m[4] * m[10] * m[13] + m[8] * m[5] * m[14] - m[8] * m[6] * m[13] - m[12] * m[5] * m[10] + m[12] * m[6] * m[9];
    inv[1] = -m[1] * m[10] * m[15] + m[1] * m[11] * m[14] + m[9] * m[2] * m[15] - m[9] * m[3] * m[14] - m[13] * m[2] * m[11] + m[13] * m[3] * m[10];
    inv[5] = m[0] * m[10] * m[15] - m[0] * m[11] * m[14] - m[8] * m[2] * m[15] + m[8] * m[3] * m[14] + m[12] * m[2] * m[11] - m[12] * m[3] * m[10];
    inv[9] = -m[0] * m[9] * m[15] + m[0] * m[11] * m[13] + m[8] * m[1] * m[15] - m[8] * m[3] * m[13] - m[12] * m[1] * m[11] + m[12] * m[3] * m[9];
    inv[13] = m[0] * m[9] * m[14] - m[0] * m[10] * m[13] - m[8] * m[1] * m[14] + m[8] * m[2] * m[13] + m[12] * m[1] * m[10] - m[12] * m[2] * m[9];
    inv[2] = m[1] * m[6] * m[15] - m[1] * m[7] * m[14] - m[5] * m[2] * m[15] + m[5] * m[3] * m[14] + m[13] * m[2] * m[7] - m[13] * m[3] * m[6];
    inv[6] = -m[0] * m[6] * m[15] + m[0] * m[7] * m[14] + m[4] * m[2] * m[15] - m[4] * m[3] * m[14] - m[12] * m[2] * m[7] + m[12] * m[3] * m[6];
    inv[10] = m[0] * m[5] * m[15] - m[0] * m[7] * m[13] - m[4] * m[1] * m[15] + m[4] * m[3] * m[13] + m[12] * m[1] * m[7] - m[12] * m[3] * m[5];
    inv[14] = -m[0] * m[5] * m[14] + m[0] * m[6] * m[13] + m[4] * m[1] * m[14] - m[4] * m[2] * m[13] - m[12] * m[1] * m[6] + m[12] * m[2] * m[5];
    inv[3] = -m[1] * m[6] * m[11] + m[1] * m[7] * m[10] + m[5] * m[2] * m[11] - m[5] * m[3] * m[10] - m[9] * m[2] * m[7] + m[9] * m[3] * m[6];
    inv[7] = m[0] * m[6] * m[11] - m[0] * m[7] * m[10] - m[4] * m[2] * m[11] + m[4] * m[3] * m[10] + m[8] * m[2] * m[7] - m[8] * m[3] * m[6];
    inv[11] = -m[0] * m[5] * m[11] + m[0] * m[7] * m[9] + m[4] * m[1] * m[11] - m[4] * m[3] * m[9] - m[8] * m[1] * m[7] + m[8] * m[3] * m[5];
    inv[15] = m[0] * m[5] * m[10] - m[0] * m[6] * m[9] - m[4] * m[1] * m[10] + m[4] * m[2] * m[9] + m[8] * m[1] * m[6] - m[8] * m[2] * m[5];
    const det = m[0] * inv[0] + m[1] * inv[4] + m[2] * inv[8] + m[3] * inv[12];
    if (det === 0 || !Number.isFinite(det)) return null;
    for (let i = 0; i < 16; i++) inv[i] /= det;
    return inv;
  };

  // CSS <transform-list> parsing (for the string constructor / setMatrixValue).
  const syntaxErr = (s) => new DOMException(`Failed to parse '${s}'.`, 'SyntaxError');
  const parseTransformList = (src) => {
    const s = String(src).trim();
    if (s === '' || s.toLowerCase() === 'none') return { m: identity(), is2D: true };
    let m = identity(), is2D = true;
    const re = /\s*([a-zA-Z0-9]+)\(([^()]*)\)\s*/y;
    let pos = 0;
    while (pos < s.length) {
      re.lastIndex = pos;
      const mm = re.exec(s);
      if (!mm) throw syntaxErr(src);
      pos = re.lastIndex;
      const fn = mm[1].toLowerCase();
      const args = mm[2].trim() === '' ? [] : mm[2].split(',').map((a) => a.trim());
      const len = (a) => {
        const x = /^([+-]?(?:\d+\.?\d*|\.\d+)(?:e[+-]?\d+)?)(px)?$/i.exec(a);
        if (!x || (!x[2] && Number(x[1]) !== 0)) throw syntaxErr(src);
        return Number(x[1]);
      };
      const number = (a) => {
        const x = /^[+-]?(?:\d+\.?\d*|\.\d+)(?:e[+-]?\d+)?$/i.exec(a);
        if (!x) throw syntaxErr(src);
        return Number(a);
      };
      const angle = (a) => {
        const x = /^([+-]?(?:\d+\.?\d*|\.\d+)(?:e[+-]?\d+)?)(deg|rad|grad|turn)?$/i.exec(a);
        if (!x || (!x[2] && Number(x[1]) !== 0)) throw syntaxErr(src);
        const v = Number(x[1]);
        switch ((x[2] || 'deg').toLowerCase()) {
          case 'rad': return (v * 180) / Math.PI;
          case 'grad': return v * 0.9;
          case 'turn': return v * 360;
          default: return v;
        }
      };
      const need = (lo, hi = lo) => { if (args.length < lo || args.length > hi) throw syntaxErr(src); };
      let t;
      switch (fn) {
        case 'matrix': need(6); t = from2D(...args.map(number)); break;
        case 'matrix3d': need(16); t = args.map(number); is2D = false; break;
        case 'translate': need(1, 2); t = from2D(1, 0, 0, 1, len(args[0]), args[1] === undefined ? 0 : len(args[1])); break;
        case 'translatex': need(1); t = from2D(1, 0, 0, 1, len(args[0]), 0); break;
        case 'translatey': need(1); t = from2D(1, 0, 0, 1, 0, len(args[0])); break;
        case 'translatez': need(1); t = identity(); t[14] = len(args[0]); is2D = false; break;
        case 'translate3d': need(3); t = identity(); t[12] = len(args[0]); t[13] = len(args[1]); t[14] = len(args[2]); is2D = false; break;
        case 'scale': need(1, 2); { const x = number(args[0]); t = from2D(x, 0, 0, args[1] === undefined ? x : number(args[1]), 0, 0); } break;
        case 'scalex': need(1); t = from2D(number(args[0]), 0, 0, 1, 0, 0); break;
        case 'scaley': need(1); t = from2D(1, 0, 0, number(args[0]), 0, 0); break;
        case 'scalez': need(1); t = identity(); t[10] = number(args[0]); is2D = false; break;
        case 'scale3d': need(3); t = identity(); t[0] = number(args[0]); t[5] = number(args[1]); t[10] = number(args[2]); is2D = false; break;
        case 'rotate': case 'rotatez': need(1); t = rotZ(angle(args[0])); if (fn === 'rotatez') is2D = false; break;
        case 'rotatex': need(1); t = rotation(1, 0, 0, angle(args[0])); is2D = false; break;
        case 'rotatey': need(1); t = rotation(0, 1, 0, angle(args[0])); is2D = false; break;
        case 'rotate3d': need(4); t = rotation(number(args[0]), number(args[1]), number(args[2]), angle(args[3])); is2D = false; break;
        case 'skew': need(1, 2); t = from2D(1, Math.tan(deg(args[1] === undefined ? 0 : angle(args[1]))), Math.tan(deg(angle(args[0]))), 1, 0, 0); break;
        case 'skewx': need(1); t = from2D(1, 0, Math.tan(deg(angle(args[0]))), 1, 0, 0); break;
        case 'skewy': need(1); t = from2D(1, Math.tan(deg(angle(args[0]))), 0, 1, 0, 0); break;
        case 'perspective': need(1); t = identity(); { const d = len(args[0]); if (d !== 0) t[11] = -1 / d; } is2D = false; break;
        default: throw syntaxErr(src);
      }
      m = mul(m, t);
    }
    return { m, is2D };
  };

  const keys2D = [['a', 'm11'], ['b', 'm12'], ['c', 'm21'], ['d', 'm22'], ['e', 'm41'], ['f', 'm42']];
  const z3D = ['m13', 'm14', 'm23', 'm24', 'm31', 'm32', 'm34', 'm43'];
  // Validates and fixes up a DOMMatrixInit dictionary -> { m, is2D }.
  const fromDict = (o) => {
    o = o == null ? {} : o;
    if (typeof o !== 'object' && typeof o !== 'function') throw new TypeError("Failed to execute 'fromMatrix': parameter 1 is not an object.");
    const g = (k) => (o[k] === undefined ? undefined : Number(o[k]));
    const v = {};
    for (const [s, l] of keys2D) {
      const sv = g(s), lv = g(l);
      if (sv !== undefined && lv !== undefined && !Object.is(sv, lv) && !(Number.isNaN(sv) && Number.isNaN(lv))) {
        throw new TypeError(`Failed to execute 'fromMatrix': The '${s}' property should equal the '${l}' property.`);
      }
      v[l] = lv !== undefined ? lv : sv !== undefined ? sv : l === 'm11' || l === 'm22' ? 1 : 0;
    }
    for (const k of z3D) v[k] = g(k) ?? 0;
    v.m33 = g('m33') ?? 1; v.m44 = g('m44') ?? 1;
    const flat = z3D.every((k) => v[k] === 0) && v.m33 === 1 && v.m44 === 1;
    let is2D = o.is2D;
    if (is2D === true && !flat) throw new TypeError("Failed to execute 'fromMatrix': The is2D member is set to true but the input matrix is a 3d matrix.");
    if (is2D === undefined) is2D = flat;
    const m = [v.m11, v.m12, v.m13, v.m14, v.m21, v.m22, v.m23, v.m24, v.m31, v.m32, v.m33, v.m34, v.m41, v.m42, v.m43, v.m44];
    return { m, is2D: !!is2D };
  };
  const make = (cls, m, is2D) => {
    const o = Object.create(cls.prototype);
    mats.set(o, { m: m.slice(), is2D });
    return o;
  };
  const fromArray = (cls, a, T) => {
    if (!(a instanceof T)) throw new TypeError(`parameter 1 is not of type '${T.name}'.`);
    const v = Array.from(a);
    if (v.length === 6) return make(cls, from2D(...v), true);
    if (v.length === 16) return make(cls, v, false);
    throw new TypeError('The sequence must contain 6 elements for a 2D matrix or 16 elements for a 3D matrix.');
  };
  const otherMatrix = (o) => (o instanceof DOMMatrixReadOnly ? mt(o) : fromDict(o));
  const fmt = (x) => String(x);
  const post = (self, t, keep2D) => { const s = mt(self); s.m = mul(s.m, t); if (!keep2D) s.is2D = false; return self; };

  class DOMMatrixReadOnly {
    constructor(init) {
      let st;
      if (init === undefined) st = { m: identity(), is2D: true };
      else if (init !== null && typeof init === 'object' && typeof init[Symbol.iterator] === 'function') {
        const a = Array.from(init, Number);
        if (a.length === 6) st = { m: from2D(...a), is2D: true };
        else if (a.length === 16) st = { m: a, is2D: false };
        else throw new TypeError(`Failed to construct '${new.target.name}': The sequence must contain 6 elements for a 2D matrix or 16 elements for a 3D matrix.`);
      } else st = parseTransformList(String(init));
      mats.set(this, st);
    }
    static fromMatrix(o) { const d = fromDict(o); return make(this, d.m, d.is2D); }
    static fromFloat32Array(a) { return fromArray(this, a, Float32Array); }
    static fromFloat64Array(a) { return fromArray(this, a, Float64Array); }
    get a() { return mt(this).m[0]; }
    get b() { return mt(this).m[1]; }
    get c() { return mt(this).m[4]; }
    get d() { return mt(this).m[5]; }
    get e() { return mt(this).m[12]; }
    get f() { return mt(this).m[13]; }
    get is2D() { return mt(this).is2D; }
    get isIdentity() { const m = mt(this).m, id = identity(); return m.every((x, i) => x === id[i]); }
    translate(tx, ty, tz) { return DOMMatrix.fromMatrix(this).translateSelf(tx, ty, tz); }
    scale(sx, sy, sz, ox, oy, oz) { return DOMMatrix.fromMatrix(this).scaleSelf(sx, sy, sz, ox, oy, oz); }
    scaleNonUniform(sx = 1, sy = 1) { return DOMMatrix.fromMatrix(this).scaleSelf(sx, sy, 1, 0, 0, 0); }
    scale3d(s, ox, oy, oz) { return DOMMatrix.fromMatrix(this).scale3dSelf(s, ox, oy, oz); }
    rotate(rx, ry, rz) { return DOMMatrix.fromMatrix(this).rotateSelf(rx, ry, rz); }
    rotateFromVector(x, y) { return DOMMatrix.fromMatrix(this).rotateFromVectorSelf(x, y); }
    rotateAxisAngle(x, y, z, a) { return DOMMatrix.fromMatrix(this).rotateAxisAngleSelf(x, y, z, a); }
    skewX(s) { return DOMMatrix.fromMatrix(this).skewXSelf(s); }
    skewY(s) { return DOMMatrix.fromMatrix(this).skewYSelf(s); }
    multiply(o) { return DOMMatrix.fromMatrix(this).multiplySelf(o); }
    flipX() { return DOMMatrix.fromMatrix(this).multiplySelf(make(DOMMatrix, from2D(-1, 0, 0, 1, 0, 0), true)); }
    flipY() { return DOMMatrix.fromMatrix(this).multiplySelf(make(DOMMatrix, from2D(1, 0, 0, -1, 0, 0), true)); }
    inverse() { return DOMMatrix.fromMatrix(this).invertSelf(); }
    transformPoint(p) {
      p = p || {};
      const x = num(p.x, 0), y = num(p.y, 0), z = num(p.z, 0), w = num(p.w, 1);
      const m = mt(this).m;
      return new DOMPoint(
        m[0] * x + m[4] * y + m[8] * z + m[12] * w,
        m[1] * x + m[5] * y + m[9] * z + m[13] * w,
        m[2] * x + m[6] * y + m[10] * z + m[14] * w,
        m[3] * x + m[7] * y + m[11] * z + m[15] * w);
    }
    toFloat32Array() { return new Float32Array(mt(this).m); }
    toFloat64Array() { return new Float64Array(mt(this).m); }
    toString() {
      const { m, is2D } = mt(this);
      if (!m.every(Number.isFinite)) throw new DOMException("Failed to execute 'toString' on 'DOMMatrixReadOnly': Cannot be serialized with NaN or Infinity values.", 'InvalidStateError');
      if (is2D) return `matrix(${[m[0], m[1], m[4], m[5], m[12], m[13]].map(fmt).join(', ')})`;
      return `matrix3d(${m.map(fmt).join(', ')})`;
    }
    toJSON() {
      const o = {};
      for (const k of ['a', 'b', 'c', 'd', 'e', 'f']) o[k] = this[k];
      for (let i = 1; i <= 4; i++) for (let j = 1; j <= 4; j++) o[`m${i}${j}`] = this[`m${i}${j}`];
      o.is2D = this.is2D; o.isIdentity = this.isIdentity;
      return o;
    }
    [cloneSym]() { const s = mt(this); return make(this instanceof DOMMatrix ? DOMMatrix : DOMMatrixReadOnly, s.m, s.is2D); }
  }
  for (let i = 1; i <= 4; i++) {
    for (let j = 1; j <= 4; j++) {
      const idx = (i - 1) * 4 + (j - 1);
      Object.defineProperty(DOMMatrixReadOnly.prototype, `m${i}${j}`, { get() { return mt(this).m[idx]; }, configurable: true, enumerable: true });
    }
  }

  class DOMMatrix extends DOMMatrixReadOnly {
    static fromMatrix(o) { return super.fromMatrix.call(this, o); }
    static fromFloat32Array(a) { return super.fromFloat32Array.call(this, a); }
    static fromFloat64Array(a) { return super.fromFloat64Array.call(this, a); }
    multiplySelf(o) { const other = otherMatrix(o); return post(this, other.m, mt(this).is2D && other.is2D); }
    preMultiplySelf(o) { const other = otherMatrix(o); const s = mt(this); s.m = mul(other.m, s.m); s.is2D = s.is2D && other.is2D; return this; }
    translateSelf(tx = 0, ty = 0, tz = 0) {
      tx = +tx; ty = +ty; tz = +tz;
      const t = identity(); t[12] = tx; t[13] = ty; t[14] = tz;
      return post(this, t, mt(this).is2D && tz === 0);
    }
    scaleSelf(sx = 1, sy, sz = 1, ox = 0, oy = 0, oz = 0) {
      sx = +sx; sy = sy === undefined ? sx : +sy; sz = +sz; ox = +ox; oy = +oy; oz = +oz;
      const keep = mt(this).is2D && sz === 1 && oz === 0;
      this.translateSelf(ox, oy, oz);
      const t = identity(); t[0] = sx; t[5] = sy; t[10] = sz;
      post(this, t, true);
      this.translateSelf(-ox, -oy, -oz);
      mt(this).is2D = keep;
      return this;
    }
    scale3dSelf(s = 1, ox = 0, oy = 0, oz = 0) {
      s = +s;
      const keep = mt(this).is2D && s === 1;
      this.translateSelf(ox, oy, oz);
      const t = identity(); t[0] = s; t[5] = s; t[10] = s;
      post(this, t, true);
      this.translateSelf(-ox, -oy, -oz);
      mt(this).is2D = keep;
      return this;
    }
    rotateSelf(rx = 0, ry, rz) {
      if (ry === undefined && rz === undefined) { rz = rx; rx = 0; ry = 0; }
      rx = +rx; ry = ry === undefined ? 0 : +ry; rz = rz === undefined ? 0 : +rz;
      const keep = mt(this).is2D && rx === 0 && ry === 0;
      if (rz) post(this, rotation(0, 0, 1, rz), true);
      if (ry) post(this, rotation(0, 1, 0, ry), true);
      if (rx) post(this, rotation(1, 0, 0, rx), true);
      mt(this).is2D = keep;
      return this;
    }
    rotateFromVectorSelf(x = 0, y = 0) {
      x = +x; y = +y;
      const a = x === 0 && y === 0 ? 0 : (Math.atan2(y, x) * 180) / Math.PI;
      return post(this, rotZ(a), mt(this).is2D);
    }
    rotateAxisAngleSelf(x = 0, y = 0, z = 0, angle = 0) {
      x = +x; y = +y; z = +z; angle = +angle;
      return post(this, rotation(x, y, z, angle), mt(this).is2D && x === 0 && y === 0);
    }
    skewXSelf(sx = 0) { return post(this, from2D(1, 0, Math.tan(deg(+sx)), 1, 0, 0), mt(this).is2D); }
    skewYSelf(sy = 0) { return post(this, from2D(1, Math.tan(deg(+sy)), 0, 1, 0, 0), mt(this).is2D); }
    invertSelf() {
      const s = mt(this); const inv = invert(s.m);
      if (!inv) { s.m = new Array(16).fill(NaN); s.is2D = false; } else s.m = inv;
      return this;
    }
    setMatrixValue(str) { const r = parseTransformList(String(str)); const s = mt(this); s.m = r.m; s.is2D = r.is2D; return this; }
  }
  for (const [s, l] of keys2D) {
    const idx = (Number(l[1]) - 1) * 4 + (Number(l[2]) - 1);
    const d = Object.getOwnPropertyDescriptor(DOMMatrixReadOnly.prototype, s);
    Object.defineProperty(DOMMatrix.prototype, s, { get: d.get, set(v) { mt(this).m[idx] = +v; }, configurable: true, enumerable: true });
  }
  for (let i = 1; i <= 4; i++) {
    for (let j = 1; j <= 4; j++) {
      const name = `m${i}${j}`, idx = (i - 1) * 4 + (j - 1);
      const is3D = z3D.includes(name), isDiag = name === 'm33' || name === 'm44';
      Object.defineProperty(DOMMatrix.prototype, name, {
        get() { return mt(this).m[idx]; },
        set(v) {
          const s = mt(this); v = +v; s.m[idx] = v;
          if ((is3D && v !== 0) || (isDiag && v !== 1)) s.is2D = false;
        },
        configurable: true, enumerable: true,
      });
    }
  }
  tag(DOMMatrixReadOnly, 'DOMMatrixReadOnly'); tag(DOMMatrix, 'DOMMatrix');
  defineGlobal('DOMMatrixReadOnly', DOMMatrixReadOnly);
  defineGlobal('DOMMatrix', DOMMatrix);
  defineGlobal('WebKitCSSMatrix', DOMMatrix);

  // ---------------------------------------------------------------- ImageData (HTML canvas)
  const imageColorSpaces = ['srgb', 'display-p3', 'srgb-linear', 'display-p3-linear'];
  const u32 = (v) => { const n = Number(v); return Number.isFinite(n) ? Math.trunc(n) >>> 0 : 0; };
  const isImageDataArray = (x) => x instanceof Uint8ClampedArray || (typeof Float16Array === 'function' && x instanceof Float16Array);
  const idFail = (msg, name) => new DOMException("Failed to construct 'ImageData': " + msg, name);
  function readSettings(s) {
    if (s !== undefined && s !== null && (typeof s !== 'object' && typeof s !== 'function')) throw new TypeError("Failed to construct 'ImageData': The provided value is not of type 'ImageDataSettings'.");
    const o = s || {};
    const colorSpace = o.colorSpace === undefined ? 'srgb' : String(o.colorSpace);
    if (!imageColorSpaces.includes(colorSpace)) throw new TypeError(`Failed to construct 'ImageData': The provided value '${colorSpace}' is not a valid enum value of type PredefinedColorSpace.`);
    const pixelFormat = o.pixelFormat === undefined ? 'rgba-unorm8' : String(o.pixelFormat);
    if (pixelFormat !== 'rgba-unorm8' && pixelFormat !== 'rgba-float16') throw new TypeError(`Failed to construct 'ImageData': The provided value '${pixelFormat}' is not a valid enum value of type ImageDataPixelFormat.`);
    return { colorSpace, pixelFormat };
  }
  class ImageData {
    #data; #width; #height; #settings;
    constructor(a, b, c = undefined, d = undefined) {
      if (arguments.length < 2) throw new TypeError(`Failed to construct 'ImageData': 2 arguments required, but only ${arguments.length} present.`);
      let data, width, height, settings;
      if (isImageDataArray(a)) {
        width = u32(b);
        settings = readSettings(d);
        const len = a.length;
        if (len === 0) throw idFail('The input data has zero elements.', 'InvalidStateError');
        if (len % 4 !== 0) throw idFail('The input data length is not a multiple of 4.', 'InvalidStateError');
        if (width === 0) throw idFail('The source width is zero or not a number.', 'IndexSizeError');
        const pixels = len / 4;
        if (pixels % width !== 0) throw idFail('The input data length is not a multiple of (4 * width).', 'IndexSizeError');
        height = pixels / width;
        if (c !== undefined && u32(c) !== height) throw idFail('The input data length is not equal to (4 * width * height).', 'IndexSizeError');
        data = a;
      } else {
        width = u32(a);
        height = u32(b);
        settings = readSettings(c);
        if (width === 0) throw idFail('The source width is zero or not a number.', 'IndexSizeError');
        if (height === 0) throw idFail('The source height is zero or not a number.', 'IndexSizeError');
        if (width * height * 4 > 0x7fffffff) throw idFail('The requested image size exceeds the supported range.', 'IndexSizeError');
        data = settings.pixelFormat === 'rgba-float16' && typeof Float16Array === 'function'
          ? new Float16Array(width * height * 4) : new Uint8ClampedArray(width * height * 4);
      }
      this.#data = data;
      this.#width = width;
      this.#height = height;
      this.#settings = settings;
    }
    get width() { return this.#width; }
    get height() { return this.#height; }
    get data() { return this.#data; }
    get colorSpace() { return this.#settings.colorSpace; }
    get pixelFormat() { return this.#settings.pixelFormat; }
    [cloneSym]() {
      return new ImageData(this.#data.slice(), this.#width, this.#height, this.#settings);
    }
  }
  for (const k of ['width', 'height', 'data', 'colorSpace', 'pixelFormat']) {
    Object.defineProperty(ImageData.prototype, k, { enumerable: true });
  }
  tag(ImageData, 'ImageData');
  defineGlobal('ImageData', ImageData);
})
