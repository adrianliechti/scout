#import <AppKit/AppKit.h>
#import <WebKit/WebKit.h>

// In full screen AppKit moves the title bar into a window above the page and
// the native surface, which shows once the mouse is at the top of the
// screen. The window's page then moves its tabs and its toolbar there
// (scoutFullScreen in scout.js), into two web views of their own: the first
// one it opens is beside the traffic lights, the second one below. AppKit
// takes care of revealing them, hit testing and hiding them, and the web
// page has all of the screen.
@interface ScoutTitleBar : NSObject <NSWindowDelegate, WKUIDelegate, WKNavigationDelegate, WKScriptMessageHandler>
@property(weak) id<NSWindowDelegate> windowDelegate;
@property(weak) id<WKUIDelegate> uiDelegate;
@property(strong) NSTitlebarAccessoryViewController *tabs, *toolbar;
@property BOOL fullScreen;
@end

@implementation ScoutTitleBar

// Keep go-shell's handling of the window and the page.
- (BOOL)respondsToSelector:(SEL)selector {
    return [super respondsToSelector:selector] || [self.windowDelegate respondsToSelector:selector] ||
        [self.uiDelegate respondsToSelector:selector];
}

- (id)forwardingTargetForSelector:(SEL)selector {
    if ([self.windowDelegate respondsToSelector:selector]) return self.windowDelegate;
    if ([self.uiDelegate respondsToSelector:selector]) return self.uiDelegate;
    return [super forwardingTargetForSelector:selector];
}

- (NSApplicationPresentationOptions)window:(NSWindow *)window
       willUseFullScreenPresentationOptions:(NSApplicationPresentationOptions)options {
    return options | NSApplicationPresentationAutoHideToolbar;
}

- (void)removeBars:(NSWindow *)window {
    for (NSTitlebarAccessoryViewController *bar in @[self.tabs ?: NSNull.null, self.toolbar ?: NSNull.null]) {
        NSUInteger index = [window.titlebarAccessoryViewControllers indexOfObjectIdenticalTo:bar];
        if (index != NSNotFound) [window removeTitlebarAccessoryViewControllerAtIndex:index];
    }
    self.tabs = self.toolbar = nil;
}

- (void)update:(NSWindow *)window {
    BOOL fullScreen = (window.styleMask & NSWindowStyleMaskFullScreen) != 0;
    if (self.fullScreen == fullScreen) return;
    self.fullScreen = fullScreen;
    WKWebView *page = (WKWebView *)window.contentView;
    if (fullScreen) {
        [page evaluateJavaScript:@"window.scoutFullScreen?.(true)" completionHandler:nil];
    } else {
        // Keep the views alive until the page has taken their content back.
        [page evaluateJavaScript:@"window.scoutFullScreen?.(false)" completionHandler:^(id value, NSError *error) {
            if (!self.fullScreen) [self removeBars:window];
        }];
    }
}

- (void)windowChanged:(NSNotification *)note {
    [self update:note.object];
}

- (void)userContentController:(WKUserContentController *)controller
      didReceiveScriptMessage:(WKScriptMessage *)message {
    if (!message.frameInfo.mainFrame) return;
    NSWindow *window = message.webView.window;
    if ([message.body isEqual:@"ready"]) {
        // Also covers reloading while already full screen.
        [self removeBars:window];
        self.fullScreen = NO;
        [self update:window];
    } else if ([message.body isEqual:@"focus"]) {
        [window makeFirstResponder:message.webView];
    } else if ([message.body isEqual:@"edit"]) {
        // For the address field. AppKit reveals the bars for it.
        if (self.toolbar) [window makeFirstResponder:self.toolbar.view];
    } else if ([message.body isEqual:@"hide"] || [message.body isEqual:@"show"]) {
        // An element of the page, such as a video, has the screen for itself.
        self.tabs.hidden = self.toolbar.hidden = [message.body isEqual:@"hide"];
    } else if ([message.body isKindOfClass:NSNumber.class] && self.toolbar) {
        // The toolbar's height, which has the address suggestions too.
        NSView *view = self.toolbar.view;
        [view setFrameSize:NSMakeSize(NSWidth(view.frame), MAX(1, [message.body doubleValue]))];
    }
}

- (WKWebView *)webView:(WKWebView *)page
    createWebViewWithConfiguration:(WKWebViewConfiguration *)configuration
               forNavigationAction:(WKNavigationAction *)action
                    windowFeatures:(WKWindowFeatures *)features {
    // Only the empty documents opened for the bars belong in the title bar.
    NSString *url = action.request.URL.absoluteString;
    if (!self.fullScreen || self.toolbar || !action.sourceFrame.mainFrame || (url.length && ![url isEqual:@"about:blank"])) {
        if (![self.uiDelegate respondsToSelector:_cmd]) return nil;
        return [self.uiDelegate webView:page createWebViewWithConfiguration:configuration
                   forNavigationAction:action windowFeatures:features];
    }
    configuration.userContentController = [WKUserContentController new];
    WKWebView *view = [[WKWebView alloc] initWithFrame:NSMakeRect(0, 0, NSWidth(page.frame), 44) configuration:configuration];
    [view setValue:@NO forKey:@"drawsBackground"]; // (as go-shell does for the page)
    view.navigationDelegate = self;
    NSTitlebarAccessoryViewController *bar = [NSTitlebarAccessoryViewController new];
    bar.view = view;
    if (!self.tabs) {
        bar.layoutAttribute = NSLayoutAttributeTop;
        self.tabs = bar;
    } else {
        bar.layoutAttribute = NSLayoutAttributeBottom;
        self.toolbar = bar;
    }
    [page.window addTitlebarAccessoryViewController:bar];
    return view;
}

// Only the bars use this navigation delegate. A dropped URL must not replace
// the documents holding them.
- (void)webView:(WKWebView *)bar decidePolicyForNavigationAction:(WKNavigationAction *)action
    decisionHandler:(void (^)(WKNavigationActionPolicy))decide {
    decide(WKNavigationActionPolicyCancel);
}
@end

void ScoutTitleBarInstall(uintptr_t handle) {
    NSWindow *window = (__bridge NSWindow *)(void *)handle;
    if (![window.contentView isKindOfClass:WKWebView.class]) return;
    WKWebView *page = (WKWebView *)window.contentView;
    ScoutTitleBar *bar = [ScoutTitleBar new];
    bar.windowDelegate = window.delegate;
    bar.uiDelegate = page.UIDelegate;
    // The page retains its handlers until go-shell closes the window.
    [page.configuration.userContentController addScriptMessageHandler:bar name:@"scoutTitleBar"];
    window.delegate = bar;
    page.UIDelegate = bar;

    // Resize normally comes first, while AppKit animates the transition.
    for (NSString *name in @[NSWindowDidResizeNotification, NSWindowDidEnterFullScreenNotification,
                             NSWindowDidExitFullScreenNotification]) {
        [NSNotificationCenter.defaultCenter addObserver:bar selector:@selector(windowChanged:) name:name object:window];
    }
}
