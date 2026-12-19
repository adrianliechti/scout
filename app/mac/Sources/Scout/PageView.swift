// The page: the engine's layers in a native scroll view. Scrolling,
// momentum and rubber-banding are AppKit's; Core Animation composites the
// layers on the GPU at the display's rate. The engine is told where the
// window scrolled, and catches up: it paints the tiles coming into view
// and runs the page's scroll events, while the window keeps scrolling.

import AppKit
import AVFoundation
import QuartzCore
import ScoutEngine

/// What the window controller shows for a page.
protocol PageViewHost: AnyObject {
    func page(_ page: PageView, location: PageLocation)
    func page(_ page: PageView, open url: String)
}

/// A layer of the page and its Core Animation layers: a container, which
/// moves with the viewport (fixed) or by its sticky offset (sticky), and
/// the tiles or the content in it; for a video layer, its player's
/// display layer in a layer that clips it.
private final class LayerNode {
    let container = CALayer()
    var info: PageLayer
    var tiles: [TileKey: CALayer] = [:]
    var content: CALayer?
    var clip: CALayer?
    var display: AVSampleBufferDisplayLayer?

    init(_ info: PageLayer) {
        self.info = info
        container.anchorPoint = .zero
        container.masksToBounds = false
    }
}

final class PageView: NSView, EngineTabDelegate {
    weak var host: PageViewHost?
    let tab: EngineTab
    let scrollView = PageScrollView()
    let documentView = DocumentView()
    private let pageLayer = CALayer() // the page's layers, in CSS px, scaled by the zoom
    private let overlay = CALayer()   // the web inspector's highlight, in CSS px, scaled by the zoom
    private let progress = ProgressLine()
    private let status = StatusBubble()

    /// Points per CSS px.
    private(set) var zoom: CGFloat = 1

    // the layers as the engine painted them
    private var generation: UInt64 = 0
    private var scale: CGFloat = 2
    private var tileSize = 512
    private var documentSize = CGSize(width: 1, height: 1) // CSS px
    private var nodes: [Int32: LayerNode] = [:]
    private var order: [LayerNode] = []
    private var scrollers: [Scroller] = []
    private var userScrolls = (x: true, y: true)

    // scrolling
    private var seq: UInt64 = 0                // scroll positions sent to the engine
    private var sent = CGPoint(x: -1, y: -1)
    private var followingPage = false         // moving to where the page scrolled itself
    private var pageHandlesWheel = false      // a wheel listener canceled a wheel event
    private var wheelToPage = false           // the wheel gesture scrolls an element of the page
    private var hoverTimer: Timer?

    private(set) var location = PageLocation()
    private var pageCursor = "default"
    /// The web inspector's element picker is on: a click picks an element.
    private(set) var inspecting = false

    init(input: String, size: NSSize, scale backing: CGFloat) {
        tab = EngineTab(width: size.width, height: size.height, scale: backing, input: input)
        super.init(frame: NSRect(origin: .zero, size: size))
        tab.delegate = self
        scale = backing

        scrollView.frame = bounds
        scrollView.autoresizingMask = [.width, .height]
        scrollView.hasVerticalScroller = true
        scrollView.hasHorizontalScroller = true
        scrollView.autohidesScrollers = true
        scrollView.drawsBackground = true
        scrollView.backgroundColor = .white
        scrollView.verticalScrollElasticity = .allowed
        scrollView.horizontalScrollElasticity = .automatic
        scrollView.documentView = documentView
        scrollView.page = self
        documentView.page = self
        documentView.frame = NSRect(origin: .zero, size: size)
        addSubview(scrollView)

        pageLayer.anchorPoint = .zero
        pageLayer.position = .zero
        documentView.layer?.addSublayer(pageLayer)
        // (beside the page's layers, which relayer replaces)
        overlay.anchorPoint = .zero
        overlay.position = .zero
        overlay.zPosition = 1
        documentView.layer?.addSublayer(overlay)

        progress.frame = NSRect(x: 0, y: bounds.height - 3, width: bounds.width, height: 3)
        progress.autoresizingMask = [.width, .minYMargin]
        addSubview(progress)
        status.autoresizingMask = [.maxXMargin, .maxYMargin]
        addSubview(status)

        let clip = scrollView.contentView
        clip.postsBoundsChangedNotifications = true
        clip.postsFrameChangedNotifications = true
        NotificationCenter.default.addObserver(self, selector: #selector(scrolled), name: NSView.boundsDidChangeNotification, object: clip)
        NotificationCenter.default.addObserver(self, selector: #selector(resized), name: NSView.frameDidChangeNotification, object: clip)
    }

    @available(*, unavailable)
    required init?(coder: NSCoder) { fatalError() }

    func close() {
        NotificationCenter.default.removeObserver(self)
        hoverTimer?.invalidate()
        tab.close()
    }

    override var isFlipped: Bool { true }

    // MARK: Size and zoom

    private var backingScale: CGFloat { window?.backingScaleFactor ?? NSScreen.main?.backingScaleFactor ?? 2 }

    /// The viewport's size in CSS px.
    private var viewportSize: CGSize {
        let s = scrollView.contentView.bounds.size
        return CGSize(width: s.width / zoom, height: s.height / zoom)
    }

    @objc private func resized() {
        let v = viewportSize
        tab.resize(width: v.width, height: v.height, scale: backingScale * zoom)
        sizeDocument()
    }

    override func viewDidChangeEffectiveAppearance() {
        super.viewDidChangeEffectiveAppearance()
        tab.setPrefersDark(effectiveAppearance.bestMatch(from: [.aqua, .darkAqua]) == .darkAqua)
    }

    override func viewDidChangeBackingProperties() {
        super.viewDidChangeBackingProperties()
        resized()
    }

    override func viewDidMoveToWindow() {
        super.viewDidMoveToWindow()
        if window != nil {
            resized()
        }
    }

    func setZoom(_ z: CGFloat) {
        let z = min(max(z, 0.3), 5)
        guard z != zoom else { return }
        let at = scrollCSS
        zoom = z
        CATransaction.begin()
        CATransaction.setDisableActions(true)
        pageLayer.setAffineTransform(CGAffineTransform(scaleX: z, y: z))
        overlay.setAffineTransform(CGAffineTransform(scaleX: z, y: z))
        CATransaction.commit()
        resized()
        scroll(toCSS: at, animated: false)
    }

    /// sizeDocument sizes the document view to the document, in points.
    private func sizeDocument() {
        let clip = scrollView.contentView.bounds.size
        let size = NSSize(width: max(documentSize.width * zoom, clip.width), height: max(documentSize.height * zoom, clip.height))
        if documentView.frame.size != size {
            documentView.setFrameSize(size)
        }
        scrollView.hasHorizontalScroller = documentSize.width * zoom > clip.width + 0.5
    }

    // MARK: Frames

    func tab(_ tab: EngineTab, apply u: FrameUpdate) {
        let start = CACurrentMediaTime()
        CATransaction.begin()
        CATransaction.setDisableActions(true)
        if u.reset || u.generation != generation {
            for n in order {
                n.container.removeFromSuperlayer()
            }
            nodes.removeAll()
            order.removeAll()
            generation = u.generation
            pageHandlesWheel = false
            scrollers = []
        }
        scale = u.scale
        tileSize = u.tileSize
        userScrolls = (u.userScrollsX, u.userScrollsY)
        if u.wheelCanceled {
            pageHandlesWheel = true
        }
        if scrollView.backgroundColor != u.background {
            scrollView.backgroundColor = u.background
            documentView.layer?.backgroundColor = u.background.cgColor
        }
        if let layers = u.layers {
            relayer(layers)
        }
        for key in u.drops {
            nodes[key.layer]?.tiles.removeValue(forKey: key)?.removeFromSuperlayer()
        }
        let ts = CGFloat(tileSize)
        for t in u.tiles {
            guard let node = nodes[t.key.layer] else { continue }
            let layer: CALayer
            if let l = node.tiles[t.key] {
                layer = l
            } else {
                layer = CALayer()
                layer.anchorPoint = .zero
                layer.isOpaque = node.info.opaque
                layer.magnificationFilter = .nearest
                layer.minificationFilter = .linear
                node.tiles[t.key] = layer
                node.container.addSublayer(layer)
            }
            layer.contentsScale = scale
            layer.frame = CGRect(x: CGFloat(t.key.x) * ts / scale, y: CGFloat(t.key.y) * ts / scale,
                                 width: t.size.width / scale, height: t.size.height / scale)
            layer.contents = t.surface
        }
        for c in u.contents {
            guard let node = nodes[c.layer] else { continue }
            guard let surface = c.surface else {
                node.content?.removeFromSuperlayer()
                node.content = nil
                continue
            }
            let layer = node.content ?? {
                let l = CALayer()
                l.anchorPoint = .zero
                l.magnificationFilter = .nearest
                node.container.addSublayer(l)
                node.content = l
                return l
            }()
            layer.contentsScale = scale
            layer.frame = CGRect(x: c.origin.x, y: c.origin.y, width: c.size.width / scale, height: c.size.height / scale)
            layer.contents = surface
        }
        if let s = u.scrollers {
            scrollers = s
        }
        if documentSize != u.documentSize {
            documentSize = u.documentSize
            sizeDocument()
        }
        if u.pageScrolled && u.userScrollSeq == seq {
            // the page scrolled by itself, after the window's last scrolling
            scroll(toCSS: u.scroll, animated: u.smooth)
        }
        positionLayers()
        CATransaction.commit()
        Bench.shared?.frameApplied(u, seconds: CACurrentMediaTime() - start)
    }

    /// relayer makes the layer tree the engine's layers, in paint order.
    private func relayer(_ layers: [PageLayer]) {
        var next: [Int32: LayerNode] = [:]
        var list: [LayerNode] = []
        for info in layers {
            let node = nodes[info.id] ?? LayerNode(info)
            node.info = info
            next[info.id] = node
            list.append(node)
        }
        for (id, node) in nodes where next[id] == nil {
            node.container.removeFromSuperlayer()
        }
        nodes = next
        order = list
        pageLayer.sublayers = list.map(\.container)
        for node in list where node.info.kind == .video {
            placeVideo(node)
        }
    }

    /// placeVideo puts a video layer's player's frames where the page's
    /// video is, clipped as the page clips it.
    private func placeVideo(_ node: LayerNode) {
        guard let v = node.info.video else { return }
        let display = tab.player(v.player)?.displayLayer
        let clip = node.clip ?? {
            let l = CALayer()
            l.anchorPoint = .zero
            node.container.addSublayer(l)
            node.clip = l
            return l
        }()
        if node.display !== display {
            node.display?.removeFromSuperlayer()
            node.display = display
            if let display {
                clip.addSublayer(display)
            }
        }
        let bounds = v.clip ?? v.rect
        clip.frame = bounds
        clip.masksToBounds = v.clip != nil
        guard let display else { return }
        display.frame = CGRect(x: v.rect.minX - bounds.minX, y: v.rect.minY - bounds.minY, width: v.rect.width, height: v.rect.height)
        switch Int(v.fit) {
        case Int(SCOUT_FIT_COVER): display.videoGravity = .resizeAspectFill
        case Int(SCOUT_FIT_FILL): display.videoGravity = .resize
        default: display.videoGravity = .resizeAspect // (contain; none and scale-down as contain)
        }
        display.isHidden = !v.show
    }

    /// positionLayers moves the fixed layers to the viewport and the sticky
    /// ones by their offsets at the scroll position.
    private func positionLayers() {
        let origin = scrollView.contentView.bounds.origin
        let visible = CGPoint(x: origin.x / zoom, y: origin.y / zoom)
        let scroll = scrollCSS
        for node in order {
            switch node.info.kind {
            case .document:
                break
            case .fixed:
                node.container.position = visible
            case .sticky:
                node.container.position = node.info.sticky.offset(scroll: scroll)
            case .video:
                guard let v = node.info.video else { break }
                if v.fixed {
                    node.container.position = visible
                } else if v.stuck {
                    node.container.position = node.info.sticky.offset(scroll: scroll)
                }
            }
        }
    }

    // MARK: Scrolling

    /// The scroll position in CSS px, within the document (not where the
    /// rubber band pulled it).
    var scrollCSS: CGPoint {
        let o = scrollView.contentView.bounds.origin
        let v = viewportSize
        let maxX = max(0, documentSize.width - v.width), maxY = max(0, documentSize.height - v.height)
        return CGPoint(x: min(max(o.x / zoom, 0), maxX), y: min(max(o.y / zoom, 0), maxY))
    }

    @objc private func scrolled() {
        CATransaction.begin()
        CATransaction.setDisableActions(true)
        positionLayers()
        CATransaction.commit()
        let p = scrollCSS
        if !followingPage && p != sent {
            seq += 1
            sent = p
            tab.scroll(to: p, seq: seq)
        }
        // the element under the mouse changes as the page moves under it:
        // hover once the scrolling stops
        hoverTimer?.invalidate()
        hoverTimer = Timer.scheduledTimer(withTimeInterval: 0.12, repeats: false) { [weak self] _ in
            self?.hoverAtMouse()
        }
        Bench.shared?.scrolled()
    }

    /// scroll moves to where the page scrolled itself: smoothly for a key.
    func scroll(toCSS p: CGPoint, animated: Bool) {
        let clip = scrollView.contentView
        let docSize = documentView.frame.size
        let target = NSPoint(x: min(max(p.x * zoom, 0), max(0, docSize.width - clip.bounds.width)),
                             y: min(max(p.y * zoom, 0), max(0, docSize.height - clip.bounds.height)))
        guard target != clip.bounds.origin else { return }
        sent = p
        followingPage = true
        if animated {
            NSAnimationContext.runAnimationGroup({ ctx in
                ctx.duration = 0.16
                ctx.timingFunction = CAMediaTimingFunction(name: .easeOut)
                clip.animator().setBoundsOrigin(target)
            }, completionHandler: { [weak self] in
                guard let self else { return }
                self.followingPage = false
                self.scrollView.reflectScrolledClipView(clip)
            })
        } else {
            clip.scroll(to: target)
            scrollView.reflectScrolledClipView(clip)
            followingPage = false
        }
    }

    /// wheel decides what a wheel event scrolls: the viewport, which the
    /// scroll view scrolls (false), or an element of the page, which the
    /// page scrolls (true). Either way the page gets its wheel event. A
    /// gesture, with its momentum, stays with what it began on.
    func wheel(_ event: NSEvent) -> Bool {
        followingPage = false
        let p = viewportPoint(event)
        var dx = -event.scrollingDeltaX, dy = -event.scrollingDeltaY
        if !event.hasPreciseScrollingDeltas {
            dx *= 40
            dy *= 40
        }
        dx /= zoom
        dy /= zoom
        let begins = event.phase.contains(.began) || (event.phase.isEmpty && event.momentumPhase.isEmpty)
        if begins {
            let viewportScrolls = abs(dy) >= abs(dx) ? userScrolls.y : userScrolls.x
            wheelToPage = pageHandlesWheel || !viewportScrolls || scroller(at: p, dx: dx, dy: dy) != nil
        }
        if dx == 0 && dy == 0 {
            return wheelToPage
        }
        tab.wheel(p, dx: dx, dy: dy, scroll: wheelToPage)
        return wheelToPage
    }

    /// The innermost element under a point (CSS px of the viewport) that
    /// scrolls further for a wheel delta.
    private func scroller(at p: CGPoint, dx: Double, dy: Double) -> Scroller? {
        let s = scrollCSS
        let doc = CGPoint(x: p.x + s.x, y: p.y + s.y)
        for sc in scrollers.reversed() where sc.rect.contains(sc.fixed ? p : doc) {
            if sc.scrolls(dx: dx, dy: dy) {
                return sc
            }
        }
        return nil
    }

    // MARK: Input

    /// A point of an event in CSS px of the viewport.
    func viewportPoint(_ event: NSEvent) -> CGPoint {
        let p = documentView.convert(event.locationInWindow, from: nil)
        let o = scrollView.contentView.bounds.origin
        return CGPoint(x: (p.x - o.x) / zoom, y: (p.y - o.y) / zoom)
    }

    private func hoverAtMouse() {
        guard let window else { return }
        let p = documentView.convert(window.mouseLocationOutsideOfEventStream, from: nil)
        guard documentView.visibleRect.contains(p) else { return }
        let o = scrollView.contentView.bounds.origin
        tab.mouseMove(CGPoint(x: (p.x - o.x) / zoom, y: (p.y - o.y) / zoom), buttons: NSEvent.pressedMouseButtons)
    }

    func pointerMoved(_ event: NSEvent) {
        tab.mouseMove(viewportPoint(event), buttons: NSEvent.pressedMouseButtons)
    }

    func pointerButton(_ event: NSEvent, down: Bool) {
        var button = 0
        switch event.type {
        case .rightMouseDown, .rightMouseUp: button = 2
        case .otherMouseDown, .otherMouseUp: button = 1
        default: break
        }
        tab.mouseButton(down: down, viewportPoint(event), button: button, clicks: event.clickCount,
                        modifiers: PageView.modifiers(event.modifierFlags))
    }

    /// The CDP modifier bits: Alt 1, Ctrl 2, Meta 4, Shift 8.
    static func modifiers(_ f: NSEvent.ModifierFlags) -> Int {
        var m = 0
        if f.contains(.option) { m |= 1 }
        if f.contains(.control) { m |= 2 }
        if f.contains(.command) { m |= 4 }
        if f.contains(.shift) { m |= 8 }
        return m
    }

    func keyEvent(_ event: NSEvent, down: Bool) {
        tab.key(down: down, keyCode: event.keyCode, characters: event.characters ?? "", flags: event.modifierFlags)
    }

    // MARK: The engine's other output

    func tab(_ tab: EngineTab, location loc: PageLocation) {
        if loc.loading != location.loading {
            progress.loading = loc.loading
        }
        location = loc
        host?.page(self, location: loc)
    }

    func tab(_ tab: EngineTab, cursor: String, link: String) {
        pageCursor = cursor
        if !inspecting {
            documentView.showCursor(PageView.cursor(named: cursor))
        }
        status.show(link)
        let size = status.fittingSize
        status.frame = NSRect(x: 6, y: bounds.height - size.height - 6, width: min(size.width, bounds.width * 0.6), height: size.height)
    }

    func tab(_ tab: EngineTab, open url: String) {
        host?.page(self, open: url)
    }

    // MARK: The web inspector

    func tab(_ tab: EngineTab, inspectMode on: Bool) {
        inspecting = on
        documentView.showCursor(on ? .crosshair : PageView.cursor(named: pageCursor))
    }

    /// Highlights an element's boxes as Chrome's inspector does: the
    /// margin orange, the border yellow, the padding green, the content
    /// blue, and a label with its name and size.
    func tab(_ tab: EngineTab, highlight h: PageHighlight?) {
        CATransaction.begin()
        CATransaction.setDisableActions(true)
        defer { CATransaction.commit() }
        overlay.sublayers = nil
        guard let h else { return }
        func ring(_ outer: CGRect, _ inner: CGRect, _ r: CGFloat, _ g: CGFloat, _ b: CGFloat, _ a: CGFloat) -> CAShapeLayer {
            let l = CAShapeLayer()
            let path = CGMutablePath()
            path.addRect(outer)
            path.addRect(inner)
            l.path = path
            l.fillRule = .evenOdd
            l.fillColor = CGColor(srgbRed: r / 255, green: g / 255, blue: b / 255, alpha: a)
            return l
        }
        let content = CAShapeLayer()
        content.path = CGPath(rect: h.content, transform: nil)
        content.fillColor = CGColor(srgbRed: 111 / 255, green: 168 / 255, blue: 220 / 255, alpha: 0.66)
        overlay.addSublayer(ring(h.margin, h.border, 246, 178, 107, 0.66))
        overlay.addSublayer(ring(h.border, h.padding, 255, 229, 153, 0.66))
        overlay.addSublayer(ring(h.padding, h.content, 147, 196, 125, 0.55))
        overlay.addSublayer(content)

        // the label, above the element (below when there is no room)
        let text = NSAttributedString(string: h.label, attributes: [
            .font: NSFont.monospacedSystemFont(ofSize: 11, weight: .regular),
            .foregroundColor: NSColor.black,
        ])
        let size = text.size()
        let pad = CGSize(width: 6, height: 3)
        let box = CGSize(width: ceil(size.width) + 2 * pad.width, height: ceil(size.height) + 2 * pad.height)
        let top = scrollCSS.y
        var y = h.border.minY - box.height - 6
        if y < top {
            y = h.border.maxY + 6
        }
        let x = max(scrollCSS.x, min(h.border.minX, scrollCSS.x + viewportSize.width - box.width))
        let label = CALayer()
        label.frame = CGRect(x: x, y: y, width: box.width, height: box.height)
        label.backgroundColor = NSColor.white.cgColor
        label.cornerRadius = 3
        label.borderColor = NSColor(white: 0, alpha: 0.2).cgColor
        label.borderWidth = 0.5
        label.shadowOpacity = 0.25
        label.shadowRadius = 3
        label.shadowOffset = CGSize(width: 0, height: 1)
        let textLayer = CATextLayer()
        textLayer.string = text
        textLayer.frame = CGRect(x: pad.width, y: pad.height, width: ceil(size.width), height: ceil(size.height))
        textLayer.contentsScale = backingScale * zoom
        label.addSublayer(textLayer)
        overlay.addSublayer(label)
    }

    static func cursor(named name: String) -> NSCursor {
        switch name {
        case "pointer": return .pointingHand
        case "text": return .iBeam
        case "crosshair": return .crosshair
        case "not-allowed", "no-drop": return .operationNotAllowed
        case "grab": return .openHand
        case "grabbing": return .closedHand
        case "col-resize", "ew-resize", "e-resize", "w-resize": return .resizeLeftRight
        case "row-resize", "ns-resize", "n-resize", "s-resize": return .resizeUpDown
        default: return .arrow
        }
    }

    // MARK: Snapshots (for tests)

    /// snapshot draws what the page view shows of the page.
    func snapshot() -> CGImage? {
        let clip = scrollView.contentView.bounds
        let s = backingScale
        let w = Int(clip.width * s), h = Int(clip.height * s)
        guard w > 0, h > 0, let ctx = CGContext(data: nil, width: w, height: h, bitsPerComponent: 8, bytesPerRow: 0,
                                                space: CGColorSpace(name: CGColorSpace.sRGB)!,
                                                bitmapInfo: CGImageAlphaInfo.premultipliedFirst.rawValue | CGBitmapInfo.byteOrder32Little.rawValue)
        else { return nil }
        ctx.setFillColor(scrollView.backgroundColor.cgColor)
        ctx.fill(CGRect(x: 0, y: 0, width: w, height: h))
        ctx.translateBy(x: 0, y: CGFloat(h))
        ctx.scaleBy(x: s, y: -s)
        ctx.translateBy(x: -clip.origin.x, y: -clip.origin.y)
        pageLayer.render(in: ctx)
        return ctx.makeImage()
    }

    /// Visible tiles missing: places of the viewport the opaque document
    /// layer has no tile for yet (for benchmarks).
    func missingTiles() -> Int {
        guard let base = order.first(where: { $0.info.kind == .document && $0.info.opaque }) else { return 0 }
        let s = scrollCSS, v = viewportSize
        let ts = CGFloat(tileSize) / scale
        guard ts > 0 else { return 0 }
        let maxX = documentSize.width, maxY = documentSize.height
        var missing = 0
        var y = floor(s.y / ts)
        while y * ts < min(s.y + v.height, maxY) {
            var x = floor(s.x / ts)
            while x * ts < min(s.x + v.width, maxX) {
                if base.tiles[TileKey(layer: base.info.id, x: Int32(x), y: Int32(y))] == nil {
                    missing += 1
                }
                x += 1
            }
            y += 1
        }
        return missing
    }
}

/// The scroll view: AppKit scrolls the viewport, unless the wheel scrolls
/// an element of the page.
final class PageScrollView: NSScrollView {
    weak var page: PageView?

    override func scrollWheel(with event: NSEvent) {
        if let page, page.wheel(event) {
            return
        }
        super.scrollWheel(with: event)
    }
}

/// The document view: the page's layers in a layer-hosting view of the
/// document's size, which forwards the input to the page.
final class DocumentView: NSView {
    weak var page: PageView?
    private var tracking: NSTrackingArea?
    private var pageCursor = NSCursor.arrow

    override init(frame: NSRect) {
        super.init(frame: frame)
        let root = CALayer()
        root.isGeometryFlipped = true
        root.backgroundColor = NSColor.white.cgColor
        layer = root
        wantsLayer = true
    }

    @available(*, unavailable)
    required init?(coder: NSCoder) { fatalError() }

    override var isFlipped: Bool { true }
    override var acceptsFirstResponder: Bool { true }
    override func acceptsFirstMouse(for event: NSEvent?) -> Bool { true }

    override func updateTrackingAreas() {
        if let tracking {
            removeTrackingArea(tracking)
        }
        let t = NSTrackingArea(rect: .zero, options: [.mouseMoved, .cursorUpdate, .activeInKeyWindow, .inVisibleRect], owner: self)
        addTrackingArea(t)
        tracking = t
        super.updateTrackingAreas()
    }

    func showCursor(_ c: NSCursor) {
        pageCursor = c
        if let window, visibleRect.contains(convert(window.mouseLocationOutsideOfEventStream, from: nil)) {
            c.set()
        }
    }

    override func cursorUpdate(with event: NSEvent) { pageCursor.set() }

    override func mouseMoved(with event: NSEvent) { page?.pointerMoved(event) }
    override func mouseDragged(with event: NSEvent) { page?.pointerMoved(event) }
    override func rightMouseDragged(with event: NSEvent) { page?.pointerMoved(event) }
    override func otherMouseDragged(with event: NSEvent) { page?.pointerMoved(event) }
    override func mouseDown(with event: NSEvent) {
        window?.makeFirstResponder(self)
        page?.pointerButton(event, down: true)
    }
    override func mouseUp(with event: NSEvent) { page?.pointerButton(event, down: false) }
    override func rightMouseDown(with event: NSEvent) { page?.pointerButton(event, down: true) }
    override func rightMouseUp(with event: NSEvent) { page?.pointerButton(event, down: false) }
    override func otherMouseDown(with event: NSEvent) { page?.pointerButton(event, down: true) }
    override func otherMouseUp(with event: NSEvent) { page?.pointerButton(event, down: false) }

    override func keyDown(with event: NSEvent) { page?.keyEvent(event, down: true) }
    override func keyUp(with event: NSEvent) { page?.keyEvent(event, down: false) }

    @objc func copy(_ sender: Any?) { page?.tab.copy() }
    @objc func paste(_ sender: Any?) {
        if let text = NSPasteboard.general.string(forType: .string), !text.isEmpty {
            page?.tab.insertText(text)
        }
    }
    override func selectAll(_ sender: Any?) { page?.tab.selectAll() }
}

/// ProgressLine is the loading progress along the top of the page: it
/// creeps along while the page loads and runs out when it has.
final class ProgressLine: NSView {
    private let bar = CALayer()

    override init(frame: NSRect) {
        super.init(frame: frame)
        wantsLayer = true
        bar.anchorPoint = .zero
        bar.backgroundColor = NSColor.controlAccentColor.cgColor
        bar.opacity = 0
        layer?.addSublayer(bar)
    }

    @available(*, unavailable)
    required init?(coder: NSCoder) { fatalError() }

    override func hitTest(_ point: NSPoint) -> NSView? { nil }

    var loading = false {
        didSet {
            guard loading != oldValue else { return }
            let w = bounds.width
            bar.removeAllAnimations()
            if loading {
                CATransaction.begin()
                CATransaction.setDisableActions(true)
                bar.frame = CGRect(x: 0, y: 0, width: 0, height: bounds.height)
                bar.opacity = 1
                CATransaction.commit()
                let grow = CABasicAnimation(keyPath: "bounds.size.width")
                grow.fromValue = 0
                grow.toValue = w * 0.85
                grow.duration = 6
                grow.timingFunction = CAMediaTimingFunction(controlPoints: 0.1, 0.7, 0.3, 1)
                bar.bounds.size.width = w * 0.85
                bar.add(grow, forKey: "grow")
            } else {
                CATransaction.begin()
                CATransaction.setAnimationDuration(0.25)
                bar.bounds.size.width = w
                CATransaction.setCompletionBlock { [bar] in
                    CATransaction.begin()
                    CATransaction.setAnimationDuration(0.3)
                    bar.opacity = 0
                    CATransaction.commit()
                }
                CATransaction.commit()
            }
        }
    }
}

/// StatusBubble shows the link under the mouse in the page's bottom left
/// corner.
final class StatusBubble: NSView {
    private let label = NSTextField(labelWithString: "")

    override init(frame: NSRect) {
        super.init(frame: frame)
        wantsLayer = true
        layer?.cornerRadius = 6
        layer?.backgroundColor = NSColor.windowBackgroundColor.withAlphaComponent(0.95).cgColor
        layer?.borderColor = NSColor.separatorColor.cgColor
        layer?.borderWidth = 0.5
        label.font = .systemFont(ofSize: 11)
        label.textColor = .secondaryLabelColor
        label.lineBreakMode = .byTruncatingMiddle
        label.translatesAutoresizingMaskIntoConstraints = false
        addSubview(label)
        NSLayoutConstraint.activate([
            label.leadingAnchor.constraint(equalTo: leadingAnchor, constant: 8),
            label.trailingAnchor.constraint(equalTo: trailingAnchor, constant: -8),
            label.centerYAnchor.constraint(equalTo: centerYAnchor),
        ])
        isHidden = true
    }

    @available(*, unavailable)
    required init?(coder: NSCoder) { fatalError() }

    override func hitTest(_ point: NSPoint) -> NSView? { nil }

    override var fittingSize: NSSize {
        let s = label.intrinsicContentSize
        return NSSize(width: s.width + 16, height: s.height + 8)
    }

    func show(_ link: String) {
        label.stringValue = link
        isHidden = link.isEmpty
    }
}
