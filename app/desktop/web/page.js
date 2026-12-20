// The web view owns input, document geometry and scrolling. In canvas mode
// it also applies the compositor's pixel updates in paint order.
const mac = navigator.platform.startsWith('Mac');

export class Page {
  constructor(panel, send) {
    this.view = panel.querySelector('.viewport');
    this.page = panel.querySelector('.page');
    this.send = send;
    this.seq = 0;
    this.layers = new Map();
    this.scrollers = [];
    this.overlay = document.createElement('div');
    this.overlay.className = 'highlight';
    this.view.onscroll = () => {
      this.position();
      this.send('scroll', { Mouse: { X: this.view.scrollLeft, Y: this.view.scrollTop }, Seq: ++this.seq });
    };
    this.view.addEventListener('wheel', e => this.wheel(e), { passive: false });
    this.view.oncontextmenu = e => e.preventDefault();
    this.view.onpointerdown = e => this.view.setPointerCapture(e.pointerId);
    this.view.onmousedown = e => {
      e.preventDefault();
      this.view.focus({ preventScroll: true });
      if (e.button === 3 || e.button === 4) return send(e.button === 3 ? 'back' : 'forward');
      // On macOS a Control-click is a right-click, till the button goes up.
      this.secondary = mac && e.button === 0 && e.ctrlKey;
      send('down', { Mouse: mouse(e, this.secondary) });
    };
    this.view.onmousemove = this.view.onmouseleave = e => send('move', { Mouse: mouse(e, this.secondary) });
    this.view.onmouseup = e => {
      send('up', { Mouse: mouse(e, this.secondary && e.button === 0) });
      if (e.button === 0) this.secondary = false;
    };
    // Native Edit menu actions may arrive without a key event. Only a
    // trusted paste may ask the host to read the system clipboard.
    this.view.oncopy = this.view.oncut = this.view.onpaste = e => {
      if (!e.isTrusted) return;
      e.preventDefault();
      send(e.type);
    };
    this.view.onkeydown = this.view.onkeyup = e => {
      if (e.defaultPrevented || e.isComposing) return;
      // Let the web view produce a paste event. Scout handles the other
      // shortcuts after the page has had a chance to cancel keydown.
      const paste = (e.metaKey || e.ctrlKey) && !e.altKey && e.key.toLowerCase() === 'v';
      if (!paste) e.preventDefault();
      const text = e.key === 'Enter' ? '\r' : [...e.key].length === 1 ? e.key : '';
      send(e.type, { Key: {
        Key: e.key, Code: e.code, KeyCode: e.keyCode, Text: text,
        Modifiers: modifiers(e), Location: e.location, Repeat: e.repeat,
      } });
    };
  }

  size() {
    const Width = Math.min(8192, this.view.clientWidth), Height = Math.min(8192, this.view.clientHeight);
    const Scale = Math.min(devicePixelRatio, 4, Math.sqrt(32000000 / (Width * Height)));
    const { left: Left, top: Top } = this.view.getBoundingClientRect();
    return { Width, Height, Scale, Left, Top, Ratio: devicePixelRatio };
  }

  apply(buffer) {
    const bytes = new Uint8Array(buffer);
    const end = bytes.indexOf(10); // JSON line, followed by tightly packed patches
    const f = JSON.parse(new TextDecoder().decode(bytes.subarray(0, end)));
    this.view.classList.toggle('native', f.Native);
    let offset = end + 1;
    if (f.Reset) {
      this.layers.clear();
      this.page.replaceChildren();
      this.handlesWheel = false;
      this.overlay.replaceChildren();
    }
    if (f.LayersChanged) {
      const next = new Map();
      for (const info of f.Layers) {
        const layer = this.layers.get(info.ID) ?? { node: document.createElement('div'), tiles: new Map() };
        layer.info = info;
        layer.node.className = 'layer';
        next.set(info.ID, layer);
      }
      this.layers = next;
      this.page.replaceChildren(...Array.from(next.values(), l => l.node), this.overlay);
    }
    for (const d of f.Drops ?? []) this.drop(d);
    for (const u of f.Updates ?? []) {
      if (!u.Size.X || !u.Size.Y) {
        this.drop(u);
        continue;
      }
      const layer = this.layers.get(u.Layer);
      const key = tileKey(u);
      let canvas = layer.tiles.get(key);
      if (!canvas) {
        canvas = document.createElement('canvas');
        layer.tiles.set(key, canvas);
        layer.node.append(canvas);
      }
      if (canvas.width !== u.Size.X || canvas.height !== u.Size.Y) {
        canvas.width = u.Size.X;
        canvas.height = u.Size.Y;
      }
      Object.assign(canvas.style, {
        left: u.Left + 'px', top: u.Top + 'px',
        width: u.Size.X / f.Scale + 'px', height: u.Size.Y / f.Scale + 'px',
      });
      const { Min, Max } = u.Area;
      const w = Max.X - Min.X, h = Max.Y - Min.Y;
      const rgba = new Uint8ClampedArray(buffer, offset, 4 * w * h);
      canvas.getContext('2d').putImageData(new ImageData(rgba, w, h), Min.X, Min.Y);
      offset += rgba.length;
    }
    if (f.ScrollersChanged) this.scrollers = f.Scrollers ?? [];
    if (f.WheelCanceled) this.handlesWheel = true;
    const { R, G, B, A } = f.Background;
    this.page.style.background = 'rgba(' + [R, G, B, A / 255].join(',') + ')';
    this.page.style.width = f.Width + 'px';
    this.page.style.height = f.Height + 'px';
    this.view.style.overflowX = f.UserScrollX ? 'auto' : 'hidden';
    this.view.style.overflowY = f.UserScrollY ? 'auto' : 'hidden';
    // Never undo a newer local scroll with an older frame from Scout.
    if (f.PageScrolled && f.UserSeq === this.seq) {
      this.view.scrollTo({ left: f.X, top: f.Y, behavior: f.Smooth ? 'smooth' : 'instant' });
    }
    this.position();
    if (!f.Native) this.send('painted');
  }

  drop(ref) {
    const tiles = this.layers.get(ref.Layer)?.tiles;
    const key = tileKey(ref);
    tiles?.get(key)?.remove();
    tiles?.delete(key);
  }

  position() {
    const x = this.view.scrollLeft, y = this.view.scrollTop;
    for (const { node, info } of this.layers.values()) {
      if (info.Kind === 0) continue;
      let dx = x, dy = y; // fixed layer
      if (info.Sticky) {
        const { Rect: r, Container: c, Width, Height, Inset: [t, right, b, l] } = info.Sticky;
        dx = shift(x, Width, r.X, r.W, c.X, c.W, l, right);
        dy = shift(y, Height, r.Y, r.H, c.Y, c.H, t, b);
      }
      node.style.transform = 'translate(' + dx + 'px,' + dy + 'px)';
    }
  }

  // The web view scrolls the document. Scout handles nested scroll
  // containers and pages which cancel the default wheel action.
  wheel(e) {
    const m = mouse(e);
    const scale = e.deltaMode === 1 ? 16 : e.deltaMode === 2 ? this.view.clientHeight : 1;
    m.DeltaX = e.deltaX * scale;
    m.DeltaY = e.deltaY * scale;
    const vertical = Math.abs(m.DeltaY) >= Math.abs(m.DeltaX);
    const overflow = vertical ? this.view.style.overflowY : this.view.style.overflowX;
    const Scroll = this.handlesWheel || overflow === 'hidden' || this.scrollers.some(s => {
      const x = m.X + (s.Fixed ? 0 : this.view.scrollLeft) - s.Rect.X;
      const y = m.Y + (s.Fixed ? 0 : this.view.scrollTop) - s.Rect.Y;
      if (x < 0 || y < 0 || x >= s.Rect.W || y >= s.Rect.H) return false;
      return (s.X && canScroll(m.DeltaX, s.ScrollX, s.MaxX)) ||
             (s.Y && canScroll(m.DeltaY, s.ScrollY, s.MaxY));
    });
    if (Scroll) e.preventDefault();
    this.send('wheel', { Mouse: m, Scroll });
  }

  highlight(h) {
    this.overlay.replaceChildren();
    if (!h) return;
    for (const [box, color] of [[h.Margin, '#f6b26b'], [h.Border, '#ffe599'], [h.Padding, '#93c47d'], [h.Content, '#6fa8dc']]) {
      const el = document.createElement('div');
      Object.assign(el.style, { left: box.X + 'px', top: box.Y + 'px', width: box.W + 'px', height: box.H + 'px', background: color });
      this.overlay.append(el);
    }
    const label = document.createElement('span');
    label.textContent = h.Label;
    label.style.left = Math.max(0, h.Border.X) + 'px';
    label.style.top = Math.max(this.view.scrollTop, h.Border.Y - 26) + 'px';
    this.overlay.append(label);
  }
}

function tileKey(ref) { return ref.X + ',' + ref.Y; }
function canScroll(delta, pos, max) { return delta < 0 ? pos > 0 : delta > 0 && pos < max; }

// layout.StickyConstraint.Offset on one axis. Null insets mean auto.
function shift(scroll, view, pos, size, start, length, before, after) {
  let delta = 0;
  if (after !== null) delta -= Math.max(0, Math.min(pos - start, pos + size - (scroll + view - after)));
  if (before !== null) delta += Math.max(0, Math.min(start + length - pos - size, scroll + before - pos));
  return delta;
}

function modifiers(e) {
  return +e.altKey + 2 * e.ctrlKey + 4 * e.metaKey + 8 * e.shiftKey;
}

// secondary reports the left button as the right one.
function mouse(e, secondary = false) {
  const rect = e.currentTarget.getBoundingClientRect();
  let { button: Button, buttons: Buttons } = e;
  if (secondary) {
    if (Button === 0) Button = 2;
    if (Buttons & 1) Buttons = (Buttons & ~1) | 2;
  }
  return { X: e.clientX - rect.left, Y: e.clientY - rect.top, Button,
           Buttons, ClickCount: e.detail || 1, Modifiers: modifiers(e) };
}
