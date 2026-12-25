#import <AppKit/AppKit.h>
#import <WebKit/WebKit.h>
#import <objc/runtime.h>

// Keep both the title bar web view and the native video surface in the
// original window. Only undo a Space transition Scout started itself.
@interface ScoutFullscreen : NSObject
@property(nonatomic, weak) NSWindow *window;
@property(nonatomic) BOOL requested, owned, transitioning;
@end

@implementation ScoutFullscreen
- (void)update {
    NSWindow *w = self.window;
    if (!w || self.transitioning) return;
    BOOL full = (w.styleMask & NSWindowStyleMaskFullScreen) != 0;
    if (self.requested == full || (!self.requested && !self.owned)) return;
    self.owned = self.requested;
    [w toggleFullScreen:nil];
}
- (void)willChange:(NSNotification *)note {
    self.transitioning = YES;
    if (self.requested && [note.name isEqual:NSWindowWillExitFullScreenNotification]) {
        // The user left through the system menu or the green window button.
        self.requested = self.owned = NO;
        WKWebView *view = (WKWebView *)self.window.contentView;
        [view evaluateJavaScript:@"dispatchEvent(new Event('scout:exit-fullscreen'))" completionHandler:nil];
    }
}
- (void)didChange:(NSNotification *)note {
    self.transitioning = NO;
    [self update]; // the player may have exited during the animation
}
@end

void ScoutWindowFullscreen(const char *windowID, int enter) {
    @autoreleasepool {
        NSString *target = @(windowID);
        dispatch_async(dispatch_get_main_queue(), ^{
            for (NSWindow *w in NSApp.windows) {
                // go-shell loads the window's own local UI at /?window=id.
                // The first window has no ID. Never operate on another tab's
                // window just because it gained focus during a transition.
                if (![w.contentView isKindOfClass:WKWebView.class]) continue;
                NSURL *url = ((WKWebView *)w.contentView).URL;
                if (![url.path isEqual:@"/"]) continue;
                NSString *identifier = @"";
                for (NSURLQueryItem *item in [NSURLComponents componentsWithURL:url resolvingAgainstBaseURL:NO].queryItems) {
                    if ([item.name isEqual:@"window"]) identifier = item.value;
                }
                if (![identifier isEqual:target]) continue;
                static char key;
                ScoutFullscreen *state = objc_getAssociatedObject(w, &key);
                if (!state) {
                    if (!enter || !w.isKeyWindow) return;
                    state = [ScoutFullscreen new];
                    state.window = w;
                    objc_setAssociatedObject(w, &key, state, OBJC_ASSOCIATION_RETAIN_NONATOMIC);
                    NSNotificationCenter *nc = NSNotificationCenter.defaultCenter;
                    for (NSString *name in @[NSWindowWillEnterFullScreenNotification, NSWindowWillExitFullScreenNotification])
                        [nc addObserver:state selector:@selector(willChange:) name:name object:w];
                    for (NSString *name in @[NSWindowDidEnterFullScreenNotification, NSWindowDidExitFullScreenNotification])
                        [nc addObserver:state selector:@selector(didChange:) name:name object:w];
                }
                state.requested = enter;
                [state update];
                return;
            }
        });
    }
}
