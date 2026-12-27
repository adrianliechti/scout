#import "PageView.h"
#import "media.h"

// Frame preparation runs on Scout's paint goroutine. Copy each changed
// bitmap once before that goroutine can reuse its storage.
@interface ScoutImage : NSObject
@property(nonatomic) ScoutTile tile;
@property(nonatomic, strong) id pixels;
@end
@implementation ScoutImage
@end

@interface ScoutFrame : NSObject
@property(nonatomic) ScoutMetrics metrics;
@property(nonatomic, strong) NSMutableData *groups, *regions;
@property(nonatomic, strong) NSMutableArray<ScoutImage *> *images;
@end
@implementation ScoutFrame
@end

void *beginFrame(ScoutMetrics metrics) {
    ScoutFrame *frame = [ScoutFrame new];
    frame.metrics = metrics;
    frame.images = [NSMutableArray new];
    frame.groups = [NSMutableData new];
    frame.regions = [NSMutableData new];
    return (__bridge_retained void *)frame;
}

void addGroup(void *frame, ScoutGroup group) {
    [((__bridge ScoutFrame *)frame).groups appendBytes:&group length:sizeof group];
}

void addRegion(void *frame, ScoutRegion region) {
    [((__bridge ScoutFrame *)frame).regions appendBytes:&region length:sizeof region];
}

void updateTile(void *opaque, ScoutTile tile, const unsigned char *pixels, int width, int height, int stride) {
    @autoreleasepool {
        ScoutFrame *frame = (__bridge ScoutFrame *)opaque;
        ScoutImage *image = [ScoutImage new];
        if (pixels) {
            if (!tile.width) {
                tile.width = width / frame.metrics.scale;
                tile.height = height / frame.metrics.scale;
            }
            size_t row = 4 * (size_t)width;
            NSData *data;
            if (stride == row) {
                data = [NSData dataWithBytes:pixels length:row * height];
            } else {
                NSMutableData *copy = [NSMutableData dataWithLength:row * height];
                uint8_t *dest = copy.mutableBytes;
                for (int y = 0; y < height; y++) memcpy(dest + y * row, pixels + y * (size_t)stride, row);
                data = copy;
            }
            CGDataProviderRef provider = CGDataProviderCreateWithCFData((__bridge CFDataRef)data);
            CGColorSpaceRef space = CGColorSpaceCreateDeviceRGB();
            image.pixels = CFBridgingRelease(CGImageCreate(width, height, 8, 32, row, space,
                kCGBitmapByteOrder32Big | kCGImageAlphaPremultipliedLast,
                provider, NULL, false, kCGRenderingIntentDefault));
            CGColorSpaceRelease(space);
            CGDataProviderRelease(provider);
        }
        image.tile = tile;
        [frame.images addObject:image];
    }
}

// A group is one compositor layer in paint order. Only sticky and fixed
// groups need a position update while UIScrollView moves the document.
@interface ScoutLayer : CALayer
@property(nonatomic) ScoutGroup info;
@property(nonatomic, strong) NSMutableDictionary<NSNumber *, CALayer *> *tiles;
@property(nonatomic, strong) CALayer *videoClip;
@end
@implementation ScoutLayer
- (void)placeVideo:(ScoutVideo)v {
    CALayer *movie = v.show ? videoLayer(v.player, v.fit) : nil;
    if (!movie) {
        [self.videoClip removeFromSuperlayer];
        self.videoClip = nil;
        return;
    }
    if (!self.videoClip) {
        self.videoClip = [CALayer layer];
        self.videoClip.masksToBounds = YES;
        [self addSublayer:self.videoClip];
    }
    CGRect rect = CGRectMake(v.x, v.y, v.width, v.height);
    CGRect clip = rect;
    if (v.clipWidth > 0 && v.clipHeight > 0) {
        clip = CGRectIntersection(rect, CGRectMake(v.clipX, v.clipY, v.clipWidth, v.clipHeight));
    }
    self.videoClip.hidden = CGRectIsEmpty(clip);
    if (self.videoClip.hidden) return;
    self.videoClip.frame = clip;
    movie.frame = CGRectOffset(rect, -clip.origin.x, -clip.origin.y);
    if (movie.superlayer != self.videoClip) self.videoClip.sublayers = @[movie];
}
@end

// Same constraints as layout.StickyConstraint.Offset. NaN means "auto".
static double stickyOffset(ScoutAxis axis, double scroll) {
    double delta = 0;
    if (!isnan(axis.after)) {
        double room = axis.pos - axis.start;
        delta -= fmax(0, fmin(room, axis.pos + axis.size - (scroll + axis.viewport - axis.after)));
    }
    if (!isnan(axis.before)) {
        double room = axis.start + axis.length - axis.pos - axis.size;
        delta += fmax(0, fmin(room, scroll + axis.before - axis.pos));
    }
    return delta;
}

static bool canScroll(double delta, double pos, double max) {
    return delta < 0 ? pos > 0 : delta > 0 && pos < max;
}

@implementation PageView {
    CALayer *_document;
    NSDictionary<NSNumber *, ScoutLayer *> *_layers;
    NSArray<ScoutLayer *> *_attached;
    NSData *_regions;
    ScoutMetrics _metrics;
    CGPoint _pointer, _last, _gestureStart;
    uint64_t _seq;
    BOOL _applying, _handlesWheel;
}

- (instancetype)initWithFrame:(CGRect)frame {
    self = [super initWithFrame:frame];
    if (!self) return nil;
    self.contentInsetAdjustmentBehavior = UIScrollViewContentInsetAdjustmentNever;
    self.directionalLockEnabled = YES;
    self.delaysContentTouches = NO;
    self.clipsToBounds = YES;
    self.delegate = self;
    self.panGestureRecognizer.allowedScrollTypesMask = UIScrollTypeMaskAll;
    _document = [CALayer layer];
    [self.layer insertSublayer:_document atIndex:0];
    return self;
}

- (void)updateAttached {
    CGPoint p = self.contentOffset;
    for (ScoutLayer *group in _attached) {
        ScoutGroup info = group.info;
        CGPoint position = info.fixed ? p : CGPointMake(stickyOffset(info.horizontal, p.x), stickyOffset(info.vertical, p.y));
        group.position = position;
    }
}

- (void)applyLayers:(NSData *)data {
    const ScoutGroup *groups = data.bytes;
    NSMutableDictionary *next = [NSMutableDictionary dictionary];
    NSMutableArray *ordered = [NSMutableArray array], *attached = [NSMutableArray array];
    for (NSUInteger i = 0; i < data.length / sizeof(ScoutGroup); i++) {
        ScoutGroup info = groups[i];
        ScoutLayer *group = _layers[@(info.id)];
        if (!group) {
            group = [ScoutLayer layer];
            group.tiles = [NSMutableDictionary dictionary];
        }
        group.info = info;
        if (info.video.player) [group placeVideo:info.video];
        if (info.fixed || info.sticky) [attached addObject:group];
        else group.position = CGPointMake(0, info.tileY);
        next[@(info.id)] = group;
        [ordered addObject:group];
    }
    _layers = next;
    _attached = attached;
    _document.sublayers = ordered;
}

- (BOOL)fullscreen { return _metrics.fullscreen; }

- (void)presentFrame:(ScoutFrame *)frame {
    ScoutMetrics m = frame.metrics;
    [CATransaction begin];
    [CATransaction setDisableActions:YES];
    _applying = YES;
    if (m.reset) {
        _layers = nil;
        _attached = nil;
        _regions = nil;
        _document.sublayers = nil;
        _handlesWheel = NO;
    }
    if (m.layersChanged) [self applyLayers:frame.groups];
    if (m.scrollersChanged) _regions = frame.regions;
    BOOL canceled = m.canceled && !_handlesWheel && !m.reset;
    if (canceled) {
        // A listener took the wheel while its first movement was already
        // visible. Stop that gesture and route the rest through the page.
        _handlesWheel = YES;
        self.panGestureRecognizer.enabled = NO;
        self.panGestureRecognizer.enabled = YES;
    }
    for (ScoutImage *image in frame.images) {
        ScoutTile t = image.tile;
        ScoutLayer *group = _layers[@(t.layer)];
        if (t.column < 0) {
            for (CALayer *old in group.tiles.allValues) [old removeFromSuperlayer];
            [group.tiles removeAllObjects];
            continue;
        }
        NSNumber *key = @(((uint64_t)(uint32_t)t.row << 32) | (uint32_t)t.column);
        CALayer *tile = group.tiles[key];
        if (!image.pixels) {
            [tile removeFromSuperlayer];
            [group.tiles removeObjectForKey:key];
            continue;
        }
        if (!tile) {
            tile = [CALayer layer];
            group.tiles[key] = tile;
            [group addSublayer:tile];
        }
        tile.frame = CGRectMake(t.x, t.y, t.width, t.height);
        tile.contents = image.pixels;
    }
    if (m.reset || m.red != _metrics.red || m.green != _metrics.green || m.blue != _metrics.blue || m.alpha != _metrics.alpha) {
        self.backgroundColor = [UIColor colorWithRed:m.red/255.0 green:m.green/255.0 blue:m.blue/255.0 alpha:m.alpha/255.0];
        self.indicatorStyle = 299*m.red + 587*m.green + 114*m.blue < 128000
            ? UIScrollViewIndicatorStyleWhite : UIScrollViewIndicatorStyleBlack;
    }
    CGSize size = CGSizeMake(m.width, m.height);
    if (!CGSizeEqualToSize(self.contentSize, size)) self.contentSize = size;
    // A late frame must never snap a newer local gesture back. Apply only
    // scroll anchoring until Scout has caught up with the latest position.
    CGPoint p = self.contentOffset;
    if (m.reset) p = CGPointMake(m.x, m.y);
    else if (canceled && !m.pageScrolled) p = _gestureStart;
    else if (m.seq != _seq) p.y += m.shift - _metrics.shift;
    else if (m.pageScrolled) p = CGPointMake(m.x, m.y);
    if (!CGPointEqualToPoint(p, self.contentOffset)) self.contentOffset = p;
    _metrics = m;
    _last = self.contentOffset;
    [self updateAttached];
    _applying = NO;
    [CATransaction commit];
    if (canceled) ScoutViewport(_session, _last.x, _last.y, m.shift, ++_seq);
}

- (CGPoint)pointInViewport:(UIGestureRecognizer *)gesture {
    CGPoint p = [gesture locationInView:self];
    return CGPointMake(p.x - self.contentOffset.x, p.y - self.contentOffset.y);
}

// Nested scroll boxes and sites that cancel wheel events need the engine's
// hit testing. The fallback gestures on the controller handle those cases.
- (BOOL)gestureRecognizerShouldBegin:(UIGestureRecognizer *)gesture {
    if (gesture != self.panGestureRecognizer) return [super gestureRecognizerShouldBegin:gesture];
    CGPoint p = [self pointInViewport:gesture];
    CGPoint d = [self.panGestureRecognizer translationInView:self];
    _pointer = CGPointMake(p.x - d.x, p.y - d.y);
    if (CGPointEqualToPoint(d, CGPointZero)) d = [self.panGestureRecognizer velocityInView:self];
    if (_handlesWheel || (fabs(d.y) >= fabs(d.x) ? !_metrics.userY : !_metrics.userX)) return NO;
    const ScoutRegion *regions = _regions.bytes;
    for (NSUInteger i = 0; i < _regions.length / sizeof(ScoutRegion); i++) {
        ScoutRegion r = regions[i];
        double x = _pointer.x + (r.fixed ? 0 : self.contentOffset.x) - r.left;
        double y = _pointer.y + (r.fixed ? 0 : self.contentOffset.y) - r.top;
        if (x < 0 || y < 0 || x >= r.width || y >= r.height) continue;
        if ((r.x && canScroll(-d.x, r.offsetX, r.maxX)) || (r.y && canScroll(-d.y, r.offsetY, r.maxY))) return NO;
    }
    _gestureStart = self.contentOffset;
    return [super gestureRecognizerShouldBegin:gesture];
}

- (void)scrollViewDidScroll:(UIScrollView *)view {
    if (_applying || !_session || !_metrics.scale) return;
    CGPoint p = self.contentOffset;
    [CATransaction begin];
    [CATransaction setDisableActions:YES];
    [self updateAttached];
    [CATransaction commit];
    // Keep UIKit's rubber banding local to the window.
    p.x = fmax(0, fmin(p.x, _metrics.width - self.bounds.size.width));
    p.y = fmax(0, fmin(p.y, _metrics.height - self.bounds.size.height));
    if (CGPointEqualToPoint(p, _last)) return;
    CGPoint old = _last;
    _last = p;
    ScoutViewport(_session, p.x, p.y, _metrics.shift, ++_seq);
    ScoutScroll(_session, _pointer.x, _pointer.y, p.x - old.x, p.y - old.y, 0);
}

- (BOOL)canBecomeFirstResponder { return YES; }
- (BOOL)hasText { return YES; }
- (void)insertText:(NSString *)text {
    if (!_session) return;
    if ([text isEqualToString:@"\n"]) {
        ScoutInput(_session, "enter", NULL);
        if (_returnKeyType != UIReturnKeyDefault) [self resignFirstResponder];
    } else {
        ScoutInput(_session, "insert", (char *)text.UTF8String);
    }
}
- (void)deleteBackward {
    if (_session) ScoutInput(_session, "delete", NULL);
}
@end
