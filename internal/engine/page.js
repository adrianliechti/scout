// The web view owns input, document geometry and scrolling. In canvas mode
// it also applies the compositor's pixel updates in paint order.
//
// Two zooms scale the page. The page zoom (Zoom In, Zoom Out) lays the page
// out in a viewport that many times smaller, at as many more device pixels
// per CSS px, as browsers zoom pages. A pinch magnifies the page without
// laying it out again, as Safari does: the window shows part of the
// viewport, the visual viewport, which scrolls within the viewport and
// pushes it along at its edges, as in Chrome. Spreading two fingers
// magnifies the page up to maxPinch times; pinching them shrinks it back,
// to no less than its size.
const mac = navigator.platform.startsWith('Mac');

// Safari's page zoom levels
export const zoomLevels = [0.5, 0.75, 0.85, 1, 1.15, 1.25, 1.5, 1.75, 2, 2.5, 3];
const maxPinch = 5;
// At most maxScale device px per CSS px of the page, and maxPixels device
// px for a viewport of the page (see input.validSize in tab.go).
const maxScale = 16, maxPixels = 32e6;
// Allow this long (ms) between events of a scroll or wheel pinch.
const scrollEnd = 150, pinchEnd = 200;

export class Page {
  constructor(panel, send) {
    this.view = panel.querySelector('.viewport');
    this.page = panel.querySelector('.page');
    this.send = send;
    this.seq = 0;
    this.shift = 0; // the last frame's Shift (engine.ScrollState)
    this.pendingShift = 0; // part of Shift carried by the page's margin until scrolling stops
    this.layers = new Map();
    this.scrollers = [];
    this.overlay = document.createElement('div');
    this.overlay.className = 'highlight';
    // the page zoom (CSS px of the window per CSS px of the page), the
    // pinch, and the pinch the page's tiles are rendered for
    this.zoom = 1;
    this.pinch = this.rendered = 1;
    // the page's scroll position, and where the visual viewport is in the
    // viewport (CSS px of the page)
    this.scroll = { x: 0, y: 0 };
    this.visual = { x: 0, y: 0 };
    // the document's scrollable size (CSS px of the page), and whether the
    // user may scroll it on either axis
    this.doc = { width: 0, height: 0, x: true, y: true };
    this.pointer = { x: 0, y: 0 }; // where the mouse is (client coordinates)
    // where the window scrolls to for a key that scrolled the page, and how
    // far that is, till it is there or the user scrolls
    this.glide = null;
    this.view.onscroll = () => {
      this.follow();
      this.position();
      this.report(this.glides());
    };
    for (const type of ['wheel', 'pointerdown', 'touchstart']) {
      this.view.addEventListener(type, () => { this.glide = null; }, { passive: true, capture: true });
    }
    this.view.addEventListener('wheel', e => this.wheel(e), { passive: false });
    // WebKit reports a pinch on the trackpad as gesture events, whose scale
    // grows from 1 as the fingers spread.
    this.view.addEventListener('gesturestart', e => {
      e.preventDefault();
      this.gesture = 1;
    });
    this.view.addEventListener('gesturechange', e => {
      e.preventDefault();
      this.magnify(e.scale / this.gesture, e.clientX ?? this.pointer.x, e.clientY ?? this.pointer.y);
      this.gesture = e.scale;
    });
    this.view.addEventListener('gestureend', e => {
      e.preventDefault();
      this.settle();
    });
    this.view.oncontextmenu = e => e.preventDefault();
    this.view.onpointerdown = e => this.view.setPointerCapture(e.pointerId);
    this.view.onmousedown = e => {
      e.preventDefault();
      this.view.focus({ preventScroll: true });
      if (e.button === 3 || e.button === 4) return send(e.button === 3 ? 'back' : 'forward');
      // On macOS a Control-click is a right-click, till the button goes up.
      this.secondary = mac && e.button === 0 && e.ctrlKey;
      this.placed(e);
      send('down', { Mouse: this.mouse(e, this.secondary) });
    };
    this.view.onmousemove = this.view.onmouseleave = e => {
      this.pointer = { x: e.clientX, y: e.clientY };
      this.placed(e);
      send('move', { Mouse: this.mouse(e, this.secondary) });
    };
    this.view.onmouseup = e => {
      send('up', { Mouse: this.mouse(e, this.secondary && e.button === 0) });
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

  // size is the viewport, in CSS px of the page, and the device px per CSS
  // px to lay the page out for (Scale) and to render it at (Render, for the
  // pinch rendered).
  size() {
    const { width, height } = this.viewport();
    const Width = Math.min(8192, width), Height = Math.min(8192, height);
    const most = Math.min(maxScale, Math.sqrt(maxPixels / (Width * Height)));
    const Scale = Math.min(devicePixelRatio * this.zoom, most);
    const Render = Math.min(Scale * this.rendered, most);
    const { left: Left, top: Top } = this.view.getBoundingClientRect();
    const Window = this.window();
    this.told = JSON.stringify(Window);
    return { Width, Height, Scale, Left, Top, Ratio: devicePixelRatio, Zoom: this.zoom, Render, Window };
  }

  // window is what the page's scripts may read of the window: where it and
  // the viewport are on the screen, and the screen, in CSS px of the screen.
  window() {
    const { left, top } = this.view.getBoundingClientRect();
    // the window's frame, until a mouse event has told it exactly
    const edge = Math.max(0, (outerWidth - innerWidth) / 2);
    const frame = this.frame ?? { x: edge, y: Math.max(0, outerHeight - innerHeight - edge) };
    return {
      X: Math.round(screenX), Y: Math.round(screenY), Width: Math.round(outerWidth), Height: Math.round(outerHeight),
      ViewX: screenX + frame.x + left, ViewY: screenY + frame.y + top, Zoom: this.zoom,
      Screen: {
        Width: screen.width, Height: screen.height, ColorDepth: screen.colorDepth, Extended: screen.isExtended === true,
        AvailLeft: screen.availLeft ?? 0, AvailTop: screen.availTop ?? 0, AvailWidth: screen.availWidth, AvailHeight: screen.availHeight,
      },
    };
  }

  // placed tells Scout where the window is, ahead of the mouse event e, if
  // it moved.
  placed(e) {
    this.frame = { x: e.screenX - e.clientX - screenX, y: e.screenY - e.clientY - screenY };
    const Window = this.window(), told = JSON.stringify(Window);
    if (told === this.told) return;
    this.told = told;
    this.send('window', { Window });
  }

  // viewport is the viewport's size in CSS px of the page.
  viewport() {
    return { width: this.view.clientWidth / this.zoom, height: this.view.clientHeight / this.zoom };
  }

  // resized tells Scout the viewport's new size, and keeps the visual
  // viewport within it.
  resized() {
    this.send('resize', this.size());
    if (this.pinch > 1) {
      this.place(this.scroll.x + this.visual.x, this.scroll.y + this.visual.y);
      this.report();
    }
  }

  // The shell decides how to expand its own window. Only the foreground
  // tab can take over the window, even if a late frame arrives.
  setFullscreen(on) {
    if (this.fullscreen === on) return;
    this.fullscreen = on;
    if (on) this.unpinch();
    this.onfullscreen?.(on);
  }

  // reset forgets the pinch, for a new page in the tab.
  reset() {
    this.setFullscreen(false);
    this.carryShift(0);
    this.glide = null;
    this.seq = this.shift = 0;
    this.pinch = this.rendered = 1;
    this.visual = { x: 0, y: 0 };
  }

  // setZoom sets the page zoom: Scout lays the page out anew in a viewport
  // as many times smaller, where it was scrolled. It ends a pinch.
  setZoom(zoom) {
    if (zoom === this.zoom) return;
    const x = this.scroll.x + this.visual.x, y = this.scroll.y + this.visual.y;
    this.zoom = zoom;
    this.pinch = this.rendered = 1;
    this.place(x, y);
    this.send('resize', this.size());
    this.report();
  }

  // unpinch shows the page at its size again, from where the pinch showed
  // it.
  unpinch() {
    if (this.pinch === 1) return;
    this.pinch = 1;
    this.place(this.scroll.x + this.visual.x, this.scroll.y + this.visual.y);
    this.report();
    this.settle();
  }

  // magnify pinches the page by factor around a point of the window (client
  // coordinates), which stays where it is.
  magnify(factor, x, y) {
    const from = this.pinch, to = Math.min(maxPinch, Math.max(1, from * factor));
    if (!Number.isFinite(to) || to === from) return;
    const r = this.view.getBoundingClientRect(), z = this.zoom;
    const dx = (x - r.left) / z * (1 / from - 1 / to), dy = (y - r.top) / z * (1 / from - 1 / to);
    this.pinch = to;
    this.place(this.scroll.x + this.visual.x + dx, this.scroll.y + this.visual.y + dy);
    this.report();
  }

  // settle renders the page anew for the pinch, sharp, once it ended (as
  // far as maxPixels allows).
  settle() {
    clearTimeout(this.settling);
    if (this.rendered === this.pinch) return;
    this.rendered = this.pinch;
    this.send('magnify', this.size());
  }

  // place shows the visual viewport from (x, y) of the document, as far as
  // the page lets it.
  place(x, y) {
    this.carryShift(0);
    this.glide = null;
    const { width, height } = this.viewport(), p = this.pinch, k = this.zoom * p;
    const h = along(x, this.scroll.x, width, width / p, this.doc.width, this.doc.x);
    const v = along(y, this.scroll.y, height, height / p, this.doc.height, this.doc.y);
    this.scroll = { x: h.scroll, y: v.scroll };
    this.visual = { x: h.visual, y: v.visual };
    this.fit();
    this.view.scrollTo({ left: (h.scroll + h.visual) * k, top: (v.scroll + v.visual) * k, behavior: 'instant' });
    this.position();
  }

  // Writing scrollTop during a wheel gesture can discard wheel deltas in
  // WebKit. Carry scroll anchoring in the document's position instead,
  // then transfer it to the scrollbar once the gesture has settled.
  carryShift(y = this.pendingShift) {
    if (y !== this.pendingShift) {
      this.pendingShift = y;
      this.page.style.marginTop = y ? -y + 'px' : '';
    }
    if (this.shiftFrame) cancelAnimationFrame(this.shiftFrame);
    if (!y) return;
    // A long paint can hold up the next wheel event past a timer's
    // deadline. Give the window at least four frames to deliver input.
    let idle = 0, last;
    const settle = now => {
      if (last !== undefined) idle += Math.min(now - last, scrollEnd / 4);
      last = now;
      if (idle >= scrollEnd) this.commitShift();
      else this.shiftFrame = requestAnimationFrame(settle);
    };
    this.shiftFrame = requestAnimationFrame(settle);
  }

  commitShift() {
    if (!this.pendingShift) return;
    const top = this.view.scrollTop + this.pendingShift * this.zoom * this.pinch;
    this.carryShift(0);
    this.view.scrollTo({ top, behavior: 'instant' });
  }

  // follow takes the window's scroll position, where the user scrolled.
  follow() {
    const k = this.zoom * this.pinch;
    if (this.pendingShift) {
      // At the start, neither the page nor the scrollbar can move up
      // any further without transferring the shift.
      const top = this.view.scrollTop;
      if (top <= 0 || top + this.pendingShift * k <= 0) this.commitShift();
      else this.carryShift();
    }
    const x = this.view.scrollLeft / k, y = this.view.scrollTop / k + this.pendingShift;
    if (this.pinch === 1) {
      this.scroll = { x, y };
      this.visual = { x: 0, y: 0 };
      return;
    }
    const { width, height } = this.viewport(), p = this.pinch;
    const h = along(x, this.scroll.x, width, width / p, this.doc.width, this.doc.x);
    const v = along(y, this.scroll.y, height, height / p, this.doc.height, this.doc.y);
    this.scroll = { x: h.scroll, y: v.scroll };
    this.visual = { x: h.visual, y: v.visual };
    // (the page does not scroll that far on an axis)
    const left = (h.scroll + h.visual) * k, top = (v.scroll + v.visual - this.pendingShift) * k;
    if (Math.abs(left - this.view.scrollLeft) > 1 || Math.abs(top - this.view.scrollTop) > 1) {
      this.view.scrollTo({ left, top, behavior: 'instant' });
    }
  }

  // glides reports whether the window is on its way to this.glide, rather
  // than where the user scrolls it.
  glides() {
    const to = this.glide;
    if (!to) return false;
    const left = Math.abs(to.x - this.scroll.x) + Math.abs(to.y - this.scroll.y);
    const on = left < to.left + 100; // (it may turn around first)
    to.left = Math.min(to.left, left);
    if (!on || left < 1) this.glide = null;
    return on;
  }

  // report tells Scout where the window scrolled the page, and the part of
  // the viewport it shows. Gliding, it leaves the page free to scroll on.
  report(Glide = false) {
    const { width, height } = this.viewport(), p = this.pinch;
    this.send('scroll', {
      Mouse: { X: this.scroll.x, Y: this.scroll.y }, Shift: this.shift, Seq: Glide ? this.seq : ++this.seq, Glide,
      Pinch: p, Visual: { X: this.visual.x, Y: this.visual.y, W: width / p, H: height / p },
    });
  }

  // fit sizes the document in the window, at the page zoom and pinch. The
  // user may scroll a page they magnified on either axis.
  fit() {
    const k = this.zoom * this.pinch, pinched = this.pinch > 1;
    if (this.k !== k) this.page.style.zoom = this.k = k;
    this.page.style.width = this.doc.width + 'px';
    this.page.style.height = this.doc.height + 'px';
    this.view.style.overflowX = this.doc.x || pinched ? 'auto' : 'hidden';
    this.view.style.overflowY = this.doc.y || pinched ? 'auto' : 'hidden';
  }

  apply(buffer) {
    const bytes = new Uint8Array(buffer);
    const end = bytes.indexOf(10); // JSON line, followed by tightly packed patches
    const f = JSON.parse(new TextDecoder().decode(bytes.subarray(0, end)));
    this.view.classList.toggle('native', f.Native);
    this.setFullscreen(!!f.Fullscreen && !this.view.closest('[inert]') && !document.hidden);
    let offset = end + 1;
    if (f.Reset) {
      this.commitShift();
      this.glide = null;
      this.layers.clear();
      this.page.replaceChildren();
      this.handlesWheel = false;
      this.overlay.replaceChildren();
    }
    if (f.LayersChanged) {
      const next = new Map();
      let reorder = f.Reset || f.Layers.length !== this.layers.size;
      for (const info of f.Layers) {
        const layer = this.layers.get(info.ID) ?? { node: document.createElement('div'), tiles: new Map() };
        // Keep the canvases attached when only the geometry changed.
        reorder ||= this.page.children[next.size] !== layer.node;
        if (!layer.info) layer.node.className = 'layer';
        layer.info = info;
        if (info.Kind === 0) {
          layer.node.style.transform = info.TileY ? 'translateY(' + info.TileY / f.Scale + 'px)' : '';
        }
        next.set(info.ID, layer);
      }
      this.layers = next;
      if (reorder) this.page.replaceChildren(...Array.from(next.values(), l => l.node), this.overlay);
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
        width: (u.W ?? u.Size.X / f.Scale) + 'px', height: (u.H ?? u.Size.Y / f.Scale) + 'px',
      });
      const { Min, Max } = u.Area;
      const w = Max.X - Min.X, h = Max.Y - Min.Y;
      if (!w || !h) continue; // A layer can move without new pixels.
      const rgba = new Uint8ClampedArray(buffer, offset, 4 * w * h);
      canvas.getContext('2d').putImageData(new ImageData(rgba, w, h), Min.X, Min.Y);
      offset += rgba.length;
    }
    if (f.ScrollersChanged) this.scrollers = f.Scrollers ?? [];
    if (f.WheelCanceled) this.handlesWheel = true;
    // The web view owns the scrollbar, including any gutter beside the
    // native surface. Follow the page's canvas even in a differently themed window.
    const { R, G, B, A } = f.Background;
    const prev = this.background;
    if (!prev || R !== prev.R || G !== prev.G || B !== prev.B || A !== prev.A) {
      this.background = f.Background;
      this.view.style.backgroundColor = `rgba(${R}, ${G}, ${B}, ${A / 255})`;
      this.view.style.colorScheme = (299 * R + 587 * G + 114 * B) < 128000 ? 'dark' : 'light';
    }
    this.doc = { width: f.Width, height: f.Height, x: f.UserScrollX, y: f.UserScrollY };
    this.fit();
    // Never undo a newer local scroll with an older frame from Scout: it
    // moves along when the page kept what the user sees in place.
    const k = this.zoom * this.pinch, moved = f.Shift - this.shift;
    this.shift = f.Shift;
    const current = f.UserSeq === this.seq;
    // A current frame can also include a script or key scroll. Scout
    // rounds the position it receives to the nearest device pixel.
    const scale = Math.min(f.Scale, devicePixelRatio * this.zoom);
    const anchored = !f.Smooth && Math.abs(f.X - this.scroll.x) * scale < 1 &&
                     Math.abs(f.Y - this.scroll.y - moved) * scale < 1;
    if (moved && (!current || anchored || this.glide && !f.Smooth)) {
      this.scroll.y += moved;
      if (this.glide) this.glide.y += moved;
      this.carryShift(this.pendingShift + moved);
      if (this.scroll.y < 0) { // the window already scrolled back to the start
        this.scroll.y = 0;
        this.commitShift();
      }
    } else if (current && f.PageScrolled) {
      this.carryShift(0);
      // (A window that only just set out for another key stays there when
      // it is to scroll back smoothly.)
      const smooth = f.Smooth && this.pinch === 1 && Math.abs(f.X - this.scroll.x) + Math.abs(f.Y - this.scroll.y) > 10;
      this.glide = smooth ? { x: f.X, y: f.Y, left: Infinity } : null;
      if (!smooth) this.scroll = { x: f.X, y: f.Y };
      this.view.scrollTo({
        left: (f.X + this.visual.x) * k, top: (f.Y + this.visual.y) * k, behavior: smooth ? 'smooth' : 'instant',
      });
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
    const { x, y } = this.scroll;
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
    if (this.pendingShift) this.carryShift();
    // Chromium reports a pinch on the touchpad as wheel events with the
    // Control key, and so a mouse wheel turned with it.
    if (e.ctrlKey && !mac) return this.zoomWheel(e);
    const m = this.mouse(e), k = this.zoom * this.pinch;
    const scale = e.deltaMode === 1 ? 16 : (e.deltaMode === 2 ? this.view.clientHeight : 1) / k;
    m.DeltaX = e.deltaX * scale;
    m.DeltaY = e.deltaY * scale;
    const vertical = Math.abs(m.DeltaY) >= Math.abs(m.DeltaX);
    const overflow = vertical ? this.view.style.overflowY : this.view.style.overflowX;
    const Scroll = this.handlesWheel || overflow === 'hidden' || this.scrollers.some(s => {
      const x = m.X + (s.Fixed ? 0 : this.scroll.x) - s.Rect.X;
      const y = m.Y + (s.Fixed ? 0 : this.scroll.y) - s.Rect.Y;
      if (x < 0 || y < 0 || x >= s.Rect.W || y >= s.Rect.H) return false;
      return (s.X && canScroll(m.DeltaX, s.ScrollX, s.MaxX)) ||
             (s.Y && canScroll(m.DeltaY, s.ScrollY, s.MaxY));
    });
    if (Scroll) e.preventDefault();
    this.send('wheel', { Mouse: m, Scroll });
  }

  // zoomWheel pinches for small steps; whole notches of a mouse wheel zoom
  // the page in or out (onzoom), as in Chrome.
  zoomWheel(e) {
    e.preventDefault();
    if (e.deltaMode !== 0 || Math.abs(e.deltaY) >= 50) {
      if (e.deltaY) this.onzoom?.(e.deltaY < 0 ? 1 : -1);
      return;
    }
    this.magnify(Math.exp(-e.deltaY / 100), e.clientX, e.clientY);
    clearTimeout(this.settling);
    this.settling = setTimeout(() => this.settle(), pinchEnd);
  }

  // mouse is where a mouse event is in CSS px of the page's viewport.
  // secondary reports the left button as the right one.
  mouse(e, secondary = false) {
    const r = this.view.getBoundingClientRect(), k = this.zoom * this.pinch;
    let { button: Button, buttons: Buttons } = e;
    if (secondary) {
      if (Button === 0) Button = 2;
      if (Buttons & 1) Buttons = (Buttons & ~1) | 2;
    }
    return { X: (e.clientX - r.left) / k + this.visual.x, Y: (e.clientY - r.top) / k + this.visual.y,
             Button, Buttons, ClickCount: e.detail || 1, Modifiers: modifiers(e) };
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
    label.style.top = Math.max(this.scroll.y + this.visual.y, h.Border.Y - 26) + 'px';
    this.overlay.append(label);
  }
}

function tileKey(ref) { return ref.X + ',' + ref.Y; }
function canScroll(delta, pos, max) { return delta < 0 ? pos > 0 : delta > 0 && pos < max; }
function clamp(v, min, max) { return Math.min(Math.max(v, min), max); }

// along places the visual viewport, part long, at x on an axis of the
// document (length long), whose viewport (view long) is scrolled to scroll.
// The visual viewport moves within the viewport and pushes it along at its
// edges, unless the user may not scroll the document on the axis. It
// returns the viewport's scroll position and the visual viewport's in it.
export function along(x, scroll, view, part, length, user) {
  length = Math.max(length, view);
  if (user) {
    x = clamp(x, 0, length - part);
    scroll = clamp(scroll, Math.max(0, x + part - view), Math.min(x, length - view));
  } else {
    x = clamp(x, scroll, scroll + view - part);
  }
  return { scroll, visual: x - scroll };
}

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
