// The scout engine (Go, through ScoutEngine's C interface): one EngineTab
// per browser tab. Frames come from the engine's goroutines: EngineTab
// turns their pixels into images there, and hands the main thread a
// FrameUpdate to apply to the layers.

import Accelerate
import AppKit
import IOSurface
import ScoutEngine

/// What the page view does with a tab's output, on the main thread.
protocol EngineTabDelegate: AnyObject {
    func tab(_ tab: EngineTab, apply update: FrameUpdate)
    func tab(_ tab: EngineTab, location: PageLocation)
    func tab(_ tab: EngineTab, cursor: String, link: String)
    func tab(_ tab: EngineTab, open url: String)
    /// The web inspector highlights an element (nil: none).
    func tab(_ tab: EngineTab, highlight: PageHighlight?)
    /// The web inspector's element picker turned on or off.
    func tab(_ tab: EngineTab, inspectMode on: Bool)
}

/// An element's boxes, which the web inspector highlights over the page
/// (scout_highlight): in CSS px of the document.
struct PageHighlight {
    var content: CGRect, padding: CGRect, border: CGRect, margin: CGRect
    var label: String
}

struct PageLocation: Equatable {
    var url = "", title = ""
    var canGoBack = false, canGoForward = false, loading = false
    var icon: Data?
}

struct TileKey: Hashable {
    var layer: Int32, x: Int32, y: Int32
}

/// A layer of the page (browser.CompositorLayer).
struct PageLayer {
    enum Kind: Int32 { case document = 0, fixed = 1, sticky = 2, video = 3 }
    var id: Int32
    var kind: Kind
    var opaque: Bool
    var sticky: StickyConstraint
    var video: VideoPlacement?
}

/// Where a video layer shows its player's frames (browser.VideoPlacement):
/// in CSS px of the document, or of the viewport when fixed; moved by the
/// layer's sticky constraint when stuck.
struct VideoPlacement {
    var player: Int32
    var rect: CGRect
    var clip: CGRect? // the part of the page it shows in
    var fixed: Bool, stuck: Bool
    var fit: Int32 // SCOUT_FIT_
    var show: Bool // its frames; else the poster painted below it shows
}

/// layout.StickyConstraint: where a sticky positioned box goes as the
/// viewport scrolls (CSS px).
struct StickyConstraint {
    var rect: CGRect, container: CGRect
    var inset: (top: Double, right: Double, bottom: Double, left: Double)
    var viewSize: CGSize

    /// The box's offset at a scroll position (css-position-3 §3.4, as
    /// layout.stickyShift computes it).
    func offset(scroll: CGPoint) -> CGPoint {
        let view = CGRect(origin: scroll, size: viewSize)
        let r = rect, cb = container
        var dx = 0.0, dy = 0.0
        if !inset.right.isNaN {
            let d = view.maxX - inset.right - r.maxX, room = r.minX - cb.minX
            if d < 0 && room > 0 { dx += max(d, -room) }
        }
        if !inset.left.isNaN {
            let d = view.minX + inset.left - r.minX, room = cb.maxX - r.maxX
            if d > 0 && room > 0 { dx += min(d, room) }
        }
        if !inset.bottom.isNaN {
            let d = view.maxY - inset.bottom - r.maxY, room = r.minY - cb.minY
            if d < 0 && room > 0 { dy += max(d, -room) }
        }
        if !inset.top.isNaN {
            let d = view.minY + inset.top - r.minY, room = cb.maxY - r.maxY
            if d > 0 && room > 0 { dy += min(d, room) }
        }
        return CGPoint(x: dx, y: dy)
    }
}

/// An element that scrolls its content: wheel events over it go to the
/// page.
struct Scroller {
    var rect: CGRect
    var fixed: Bool
    var scrollsX: Bool, scrollsY: Bool
    var scroll: CGPoint, max: CGPoint

    /// Whether it scrolls further for a wheel delta.
    func scrolls(dx: Double, dy: Double) -> Bool {
        if abs(dy) >= abs(dx) {
            return scrollsY && (dy > 0 ? scroll.y < max.y - 0.5 : scroll.y > 0.5)
        }
        return scrollsX && (dx > 0 ? scroll.x < max.x - 0.5 : scroll.x > 0.5)
    }
}

/// A frame, ready for the main thread: its tiles and contents are images.
struct FrameUpdate {
    var reset = false
    var generation: UInt64 = 0
    var scale: CGFloat = 1
    var tileSize = 512
    var documentSize = CGSize.zero, viewportSize = CGSize.zero
    var scroll = CGPoint.zero
    var pageScrolled = false, smooth = false
    var userScrollSeq: UInt64 = 0
    var userScrollsX = true, userScrollsY = true
    var wheelCanceled = false
    var background = NSColor.white

    var layers: [PageLayer]? // when they changed
    var drops: [TileKey] = []
    var tiles: [(key: TileKey, surface: IOSurface, size: CGSize)] = []
    /// new contents of fixed and sticky layers (surface nil: nothing)
    var contents: [(layer: Int32, origin: CGPoint, surface: IOSurface?, size: CGSize)] = []
    var repainted = 0 // tiles in tiles the window had already
    var scrollers: [Scroller]? // when they changed
}

private let sRGB = CGColorSpace(name: CGColorSpace.sRGB)!
private let sRGBProperties = sRGB.copyPropertyList()

/// SurfacePool hands out IOSurfaces: GPU-shareable memory that a layer
/// shows without copying it. The engine's thread writes a tile's pixels
/// into a surface and the main thread only sets the layer's contents to
/// it. A surface the window let go of is reused once the window server
/// no longer shows it.
private final class SurfacePool {
    private var free: [(surface: IOSurface, since: CFTimeInterval)] = []
    private let limit = 48

    func get(width: Int, height: Int) -> IOSurface? {
        let now = CACurrentMediaTime()
        if let i = free.firstIndex(where: { $0.surface.width == width && $0.surface.height == height &&
                now - $0.since > 0.1 && !$0.surface.isInUse }) {
            return free.remove(at: i).surface
        }
        guard let s = IOSurface(properties: [
            .width: width, .height: height, .bytesPerElement: 4,
            .bytesPerRow: IOSurfaceAlignProperty(kIOSurfaceBytesPerRow, width * 4),
            .pixelFormat: 0x4247_5241, // 'BGRA'
        ]) else { return nil }
        if let sRGBProperties {
            IOSurfaceSetValue(unsafeBitCast(s, to: IOSurfaceRef.self), kIOSurfaceColorSpace, sRGBProperties)
        }
        return s
    }

    func put(_ s: IOSurface) {
        free.append((s, CACurrentMediaTime()))
        if free.count > limit {
            free.removeFirst(free.count - limit)
        }
    }

    func removeAll() { free.removeAll() }
}

private func copyRows(from src: UnsafeRawPointer, rowBytes: Int, to dst: UnsafeMutableRawPointer, rowBytes dstRowBytes: Int, width: Int, height: Int) {
    if rowBytes == dstRowBytes {
        dst.copyMemory(from: src, byteCount: rowBytes * height)
        return
    }
    for y in 0 ..< height {
        (dst + y * dstRowBytes).copyMemory(from: src + y * rowBytes, byteCount: width * 4)
    }
}

/// bgra copies RGBA pixels (as the engine paints them) to BGRA ones.
private func bgra(from src: UnsafeRawPointer, width: Int, height: Int, srcRowBytes: Int,
                  to dst: UnsafeMutableRawPointer, dstRowBytes: Int) {
    var s = vImage_Buffer(data: UnsafeMutableRawPointer(mutating: src), height: vImagePixelCount(height),
                          width: vImagePixelCount(width), rowBytes: srcRowBytes)
    var d = vImage_Buffer(data: dst, height: vImagePixelCount(height), width: vImagePixelCount(width), rowBytes: dstRowBytes)
    let order: [UInt8] = [2, 1, 0, 3]
    vImagePermuteChannels_ARGB8888(&s, &d, order, vImage_Flags(kvImageNoFlags))
}

/// The engine calls back through a box that outlives the tab: a goroutine
/// may call while the tab closes.
private final class CallbackBox {
    weak var tab: EngineTab?
}

/// EngineTab is one page of the engine.
final class EngineTab {
    weak var delegate: EngineTabDelegate?
    /// The web inspector's messages for its frontend (a JSON array), on
    /// the main thread, while a frontend is connected (devtoolsConnect).
    var onDevTools: ((String) -> Void)?
    private var handle: scout_tab = 0
    private let box = CallbackBox()

    // the media players, by id: the engine's goroutines open, feed and
    // close them; the page view shows their video
    private let mediaLock = NSLock()
    private var players: [Int32: MediaPlayer] = [:]
    // the WebCodecs decoders, by id (the engine's goroutines too)
    private var decoders: [Int32: MediaDecoder] = [:]

    // the tiles' pixels (on the engine's goroutine that renders frames)
    private let lock = NSLock()
    private var surfaces: [TileKey: IOSurface] = [:]
    private let pool = SurfacePool()
    /// frames on their way to the main thread
    private let inFlight = DispatchSemaphore(value: 2)

    init(width: Double, height: Double, scale: Double, input: String) {
        box.tab = self
        var cb = scout_callbacks()
        cb.context = Unmanaged.passRetained(box).toOpaque() // (never released, see CallbackBox)
        cb.frame = { ctx, frame in
            guard let ctx, let frame else { return }
            Unmanaged<CallbackBox>.fromOpaque(ctx).takeUnretainedValue().tab?.receive(frame.pointee)
        }
        cb.location = { ctx, url, title, back, forward, loading, icon in
            guard let ctx else { return }
            let loc = PageLocation(url: url.map { String(cString: $0) } ?? "", title: title.map { String(cString: $0) } ?? "",
                                   canGoBack: back != 0, canGoForward: forward != 0, loading: loading != 0,
                                   icon: icon.map { Data(bytes: $0, count: 32 * 32 * 4) })
            let box = Unmanaged<CallbackBox>.fromOpaque(ctx).takeUnretainedValue()
            DispatchQueue.main.async {
                if let tab = box.tab { tab.delegate?.tab(tab, location: loc) }
            }
        }
        cb.hover = { ctx, cursor, link in
            guard let ctx else { return }
            let c = cursor.map { String(cString: $0) } ?? "default", l = link.map { String(cString: $0) } ?? ""
            let box = Unmanaged<CallbackBox>.fromOpaque(ctx).takeUnretainedValue()
            DispatchQueue.main.async {
                if let tab = box.tab { tab.delegate?.tab(tab, cursor: c, link: l) }
            }
        }
        cb.open = { ctx, url in
            guard let ctx, let url else { return }
            let u = String(cString: url)
            let box = Unmanaged<CallbackBox>.fromOpaque(ctx).takeUnretainedValue()
            DispatchQueue.main.async {
                if let tab = box.tab { tab.delegate?.tab(tab, open: u) }
            }
        }
        cb.clipboard = { _, text in
            guard let text else { return }
            let s = String(cString: text)
            DispatchQueue.main.async {
                NSPasteboard.general.clearContents()
                NSPasteboard.general.setString(s, forType: .string)
            }
        }
        cb.devtools = { ctx, messages in
            guard let ctx, let messages else { return }
            let s = String(cString: messages)
            let box = Unmanaged<CallbackBox>.fromOpaque(ctx).takeUnretainedValue()
            DispatchQueue.main.async { box.tab?.onDevTools?(s) }
        }
        cb.highlight = { ctx, h in
            guard let ctx else { return }
            func rect(_ r: (Double, Double, Double, Double)) -> CGRect { CGRect(x: r.0, y: r.1, width: r.2, height: r.3) }
            // (the label is valid during the call)
            let highlight = h.map { p -> PageHighlight in
                let h = p.pointee
                return PageHighlight(content: rect(h.content), padding: rect(h.padding), border: rect(h.border),
                                     margin: rect(h.margin), label: h.label.map { String(cString: $0) } ?? "")
            }
            let box = Unmanaged<CallbackBox>.fromOpaque(ctx).takeUnretainedValue()
            DispatchQueue.main.async {
                if let tab = box.tab { tab.delegate?.tab(tab, highlight: highlight) }
            }
        }
        cb.inspect_mode = { ctx, on in
            guard let ctx else { return }
            let box = Unmanaged<CallbackBox>.fromOpaque(ctx).takeUnretainedValue()
            DispatchQueue.main.async {
                if let tab = box.tab { tab.delegate?.tab(tab, inspectMode: on != 0) }
            }
        }
        // (the media callbacks run on the engine's goroutines, and copy
        // what they get before they return)
        cb.media_open = { ctx, id, tracks, n in
            guard let ctx else { return }
            let player = MediaPlayer(id: id, tracks: UnsafeBufferPointer(start: tracks, count: Int(max(n, 0))))
            Unmanaged<CallbackBox>.fromOpaque(ctx).takeUnretainedValue().tab?.addPlayer(player)
        }
        cb.media_enqueue = { ctx, id, track, samples, n in
            guard let ctx else { return }
            Unmanaged<CallbackBox>.fromOpaque(ctx).takeUnretainedValue().tab?.player(id)?
                .enqueue(track: Int(track), samples: UnsafeBufferPointer(start: samples, count: Int(max(n, 0))))
        }
        cb.media_flush = { ctx, id in
            guard let ctx else { return }
            Unmanaged<CallbackBox>.fromOpaque(ctx).takeUnretainedValue().tab?.player(id)?.flush()
        }
        cb.media_reformat = { ctx, id, track, t in
            guard let ctx, let t else { return }
            Unmanaged<CallbackBox>.fromOpaque(ctx).takeUnretainedValue().tab?.player(id)?.reformat(track: Int(track), t.pointee)
        }
        cb.media_playback = { ctx, id, time, rate, volume, muted in
            guard let ctx else { return }
            Unmanaged<CallbackBox>.fromOpaque(ctx).takeUnretainedValue().tab?.player(id)?
                .setPlayback(time: time, rate: rate, volume: volume, muted: muted != 0)
        }
        cb.media_close = { ctx, id in
            guard let ctx else { return }
            Unmanaged<CallbackBox>.fromOpaque(ctx).takeUnretainedValue().tab?.removePlayer(id)?.close()
        }
        cb.decoder_supported = { _, t in
            guard let t else { return 0 }
            return MediaDecoder.decodes(t.pointee) ? 1 : 0
        }
        cb.decoder_open = { ctx, id, t in
            guard let ctx, let t else { return }
            Unmanaged<CallbackBox>.fromOpaque(ctx).takeUnretainedValue().tab?.addDecoder(MediaDecoder(id: id, track: t.pointee))
        }
        cb.decoder_reformat = { ctx, id, t in
            guard let ctx, let t else { return }
            Unmanaged<CallbackBox>.fromOpaque(ctx).takeUnretainedValue().tab?.decoder(id)?.reformat(t.pointee)
        }
        cb.decoder_decode = { ctx, id, sample in
            guard let ctx, let sample else { return }
            Unmanaged<CallbackBox>.fromOpaque(ctx).takeUnretainedValue().tab?.decoder(id)?.decode(sample.pointee)
        }
        cb.decoder_flush = { ctx, id in
            guard let ctx else { return }
            Unmanaged<CallbackBox>.fromOpaque(ctx).takeUnretainedValue().tab?.decoder(id)?.flush()
        }
        cb.decoder_close = { ctx, id in
            guard let ctx else { return }
            Unmanaged<CallbackBox>.fromOpaque(ctx).takeUnretainedValue().tab?.removeDecoder(id)?.close()
        }
        _ = EngineTab.players
        let dark = NSApp.effectiveAppearance.bestMatch(from: [.aqua, .darkAqua]) == .darkAqua
        handle = input.withCString { scout_tab_new(cb, width, height, scale, dark ? 1 : 0, $0) }
    }

    /// What the window plays, told the engine before its first tab.
    private static let players: Void = {
        let p = MediaPlayer.players()
        p.video.withCString { v in p.audio.withCString { a in scout_set_players(v, a) } }
    }()

    func close() {
        if handle != 0 {
            scout_tab_close(handle)
            handle = 0
        }
        mediaLock.lock()
        let open = Array(players.values), openDecoders = Array(decoders.values)
        players.removeAll()
        decoders.removeAll()
        mediaLock.unlock()
        open.forEach { $0.close() }
        openDecoders.forEach { $0.close() }
    }

    // MARK: Media

    /// The player of a video layer (nil: closed, or not open).
    func player(_ id: Int32) -> MediaPlayer? {
        mediaLock.lock()
        defer { mediaLock.unlock() }
        return players[id]
    }

    fileprivate func addPlayer(_ p: MediaPlayer) {
        mediaLock.lock()
        players[p.id] = p
        mediaLock.unlock()
    }

    fileprivate func removePlayer(_ id: Int32) -> MediaPlayer? {
        mediaLock.lock()
        defer { mediaLock.unlock() }
        return players.removeValue(forKey: id)
    }

    fileprivate func decoder(_ id: Int32) -> MediaDecoder? {
        mediaLock.lock()
        defer { mediaLock.unlock() }
        return decoders[id]
    }

    fileprivate func addDecoder(_ d: MediaDecoder) {
        mediaLock.lock()
        decoders[d.id] = d
        mediaLock.unlock()
    }

    fileprivate func removeDecoder(_ id: Int32) -> MediaDecoder? {
        mediaLock.lock()
        defer { mediaLock.unlock() }
        return decoders.removeValue(forKey: id)
    }

    deinit { close() }

    // MARK: Input

    func navigate(_ input: String) { input.withCString { scout_tab_navigate(handle, $0) } }
    func back() { scout_tab_back(handle) }
    func forward() { scout_tab_forward(handle) }
    func reload() { scout_tab_reload(handle) }
    func stop() { scout_tab_stop(handle) }
    func setPrefersDark(_ dark: Bool) { scout_tab_set_dark(handle, dark ? 1 : 0) }
    func resize(width: Double, height: Double, scale: Double) { scout_tab_resize(handle, width, height, scale) }
    func scroll(to p: CGPoint, seq: UInt64) { scout_tab_scroll_to(handle, p.x, p.y, seq) }
    func mouseMove(_ p: CGPoint, buttons: Int) { scout_tab_mouse_move(handle, p.x, p.y, Int32(buttons)) }
    func mouseButton(down: Bool, _ p: CGPoint, button: Int, clicks: Int, modifiers: Int) {
        scout_tab_mouse_button(handle, down ? 1 : 0, p.x, p.y, Int32(button), Int32(clicks), Int32(modifiers))
    }
    func wheel(_ p: CGPoint, dx: Double, dy: Double, scroll: Bool) { scout_tab_wheel(handle, p.x, p.y, dx, dy, scroll ? 1 : 0) }
    func key(down: Bool, keyCode: UInt16, characters: String, flags: NSEvent.ModifierFlags) {
        characters.withCString { scout_tab_key(handle, down ? 1 : 0, Int32(keyCode), $0, UInt64(flags.rawValue)) }
    }
    func insertText(_ text: String) { text.withCString { scout_tab_insert_text(handle, $0) } }
    func copy() { scout_tab_copy(handle) }
    func selectAll() { scout_tab_select_all(handle) }

    // MARK: The web inspector

    /// The web inspector's frontend: an HTML document.
    static let frontendHTML = String(cString: scout_devtools_frontend())

    func devtoolsConnect() { scout_tab_devtools_connect(handle) }
    func devtoolsSend(_ message: String) { message.withCString { scout_tab_devtools_send(handle, $0) } }
    func devtoolsDisconnect() { scout_tab_devtools_disconnect(handle) }

    // MARK: Frames

    /// receive turns a frame into a FrameUpdate for the main thread (on
    /// the engine's goroutine: the frame's pixels are valid until it
    /// returns).
    private func receive(_ f: scout_frame) {
        var u = FrameUpdate()
        u.reset = f.reset != 0
        u.generation = f.generation
        u.scale = f.scale
        u.tileSize = Int(f.tile_size)
        u.documentSize = CGSize(width: f.width, height: f.height)
        u.viewportSize = CGSize(width: f.viewport_width, height: f.viewport_height)
        u.scroll = CGPoint(x: f.scroll_x, y: f.scroll_y)
        u.pageScrolled = f.page_scrolled != 0
        u.smooth = f.smooth != 0
        u.userScrollSeq = f.user_scroll_seq
        u.userScrollsX = f.user_scroll_x != 0
        u.userScrollsY = f.user_scroll_y != 0
        u.wheelCanceled = f.wheel_canceled != 0
        let bg = f.background
        u.background = NSColor(srgbRed: CGFloat(bg >> 24 & 0xff) / 255, green: CGFloat(bg >> 16 & 0xff) / 255,
                               blue: CGFloat(bg >> 8 & 0xff) / 255, alpha: CGFloat(bg & 0xff) / 255)

        lock.lock()
        if u.reset {
            surfaces.values.forEach(pool.put)
            surfaces.removeAll()
        }
        if f.layers_changed != 0 {
            var layers: [PageLayer] = []
            for i in 0 ..< Int(f.nlayers) {
                let l = f.layers[i]
                let sticky = StickyConstraint(
                    rect: CGRect(x: l.rect.0, y: l.rect.1, width: l.rect.2, height: l.rect.3),
                    container: CGRect(x: l.container.0, y: l.container.1, width: l.container.2, height: l.container.3),
                    inset: (l.inset.0, l.inset.1, l.inset.2, l.inset.3),
                    viewSize: CGSize(width: l.view_width, height: l.view_height))
                let kind = PageLayer.Kind(rawValue: l.kind) ?? .document
                var video: VideoPlacement?
                if kind == .video {
                    let clip = CGRect(x: l.video_clip.0, y: l.video_clip.1, width: l.video_clip.2, height: l.video_clip.3)
                    video = VideoPlacement(player: l.player,
                                           rect: CGRect(x: l.video_rect.0, y: l.video_rect.1, width: l.video_rect.2, height: l.video_rect.3),
                                           clip: clip.width > 0 ? clip : nil, fixed: l.video_fixed != 0, stuck: l.video_stuck != 0,
                                           fit: l.video_fit, show: l.video_show != 0)
                }
                layers.append(PageLayer(id: l.id, kind: kind, opaque: l.opaque != 0, sticky: sticky, video: video))
            }
            let ids = Set(layers.map(\.id))
            for (key, s) in surfaces where !ids.contains(key.layer) {
                pool.put(s)
                surfaces[key] = nil
            }
            u.layers = layers
        }
        for i in 0 ..< Int(f.ndrops) {
            let d = f.drops[i]
            let key = TileKey(layer: d.layer, x: d.x, y: d.y)
            if let s = surfaces.removeValue(forKey: key) {
                pool.put(s)
            }
            u.drops.append(key)
        }
        // A tile the window shows is not written to: its new pixels go to
        // another surface, with the old ones around the area repainted.
        var updated: [TileKey: IOSurface] = [:]
        var order: [TileKey] = []
        for i in 0 ..< Int(f.ntiles) {
            let t = f.tiles[i]
            guard let pixels = t.pixels else { continue }
            let key = TileKey(layer: t.layer, x: t.x, y: t.y)
            let w = Int(t.width), h = Int(t.height)
            let ax = Int(t.area_x), ay = Int(t.area_y), aw = Int(t.area_w), ah = Int(t.area_h)
            guard ax >= 0, ay >= 0, aw > 0, ah > 0, ax + aw <= w, ay + ah <= h else { continue }
            var surface = updated[key]
            if surface == nil {
                guard let s = pool.get(width: w, height: h) else { continue }
                s.lock(options: [], seed: nil)
                if let old = surfaces[key] {
                    u.repainted += 1
                    if old.width == w && old.height == h && (aw < w || ah < h) {
                        old.lock(options: .readOnly, seed: nil)
                        copyRows(from: old.baseAddress, rowBytes: old.bytesPerRow, to: s.baseAddress, rowBytes: s.bytesPerRow, width: w, height: h)
                        old.unlock(options: .readOnly, seed: nil)
                    }
                    pool.put(old)
                }
                surfaces[key] = s
                updated[key] = s
                order.append(key)
                surface = s
            }
            let s = surface!
            bgra(from: pixels, width: aw, height: ah, srcRowBytes: Int(t.stride),
                 to: s.baseAddress + ay * s.bytesPerRow + ax * 4, dstRowBytes: s.bytesPerRow)
        }
        for key in order {
            let s = updated[key]!
            s.unlock(options: [], seed: nil)
            u.tiles.append((key, s, CGSize(width: s.width, height: s.height)))
        }

        for i in 0 ..< Int(f.ncontents) {
            let c = f.contents[i]
            let origin = CGPoint(x: c.x, y: c.y)
            guard let pixels = c.pixels, c.width > 0, c.height > 0,
                  let s = pool.get(width: Int(c.width), height: Int(c.height)) else {
                u.contents.append((c.layer, origin, nil, .zero))
                continue
            }
            s.lock(options: [], seed: nil)
            bgra(from: pixels, width: Int(c.width), height: Int(c.height), srcRowBytes: Int(c.stride),
                 to: s.baseAddress, dstRowBytes: s.bytesPerRow)
            s.unlock(options: [], seed: nil)
            u.contents.append((c.layer, origin, s, CGSize(width: s.width, height: s.height)))
        }
        lock.unlock()

        if f.scrollers_changed != 0 {
            var list: [Scroller] = []
            for i in 0 ..< Int(f.nscrollers) {
                let s = f.scrollers[i]
                list.append(Scroller(rect: CGRect(x: s.rect.0, y: s.rect.1, width: s.rect.2, height: s.rect.3),
                                     fixed: s.fixed != 0, scrollsX: s.scrolls_x != 0, scrollsY: s.scrolls_y != 0,
                                     scroll: CGPoint(x: s.scroll_x, y: s.scroll_y), max: CGPoint(x: s.max_x, y: s.max_y)))
            }
            u.scrollers = list
        }

        // at most two frames on their way: the engine waits for the window
        // (The block gives the slot back to the semaphore, which it holds,
        // also when the tab has closed: a semaphore freed below its
        // starting value crashes the process.)
        let inFlight = inFlight
        let slot = inFlight.wait(timeout: .now() + .milliseconds(100)) == .success
        let update = u
        DispatchQueue.main.async { [weak self] in
            if let self { self.delegate?.tab(self, apply: update) }
            if slot { inFlight.signal() }
        }
    }
}
