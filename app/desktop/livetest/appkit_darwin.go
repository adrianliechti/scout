//go:build darwin && scout_live

// Package livetest looks at the native window of a running Scout, for the
// tests that need one (go test -tags scout_live).
package livetest

/*
#cgo CFLAGS: -x objective-c -fobjc-arc
#cgo LDFLAGS: -framework Cocoa -framework WebKit
#import <Cocoa/Cocoa.h>
#import <WebKit/WebKit.h>

static __weak NSWindow *window;

static void watchWindow(uintptr_t handle) {
    window = (__bridge NSWindow *)(void *)handle;
}

// The layout can change before AppKit accepts input in the new Space.
static bool toggle(void) {
    dispatch_semaphore_t ready = dispatch_semaphore_create(0);
    dispatch_async(dispatch_get_main_queue(), ^{
        NSString *event = window.styleMask & NSWindowStyleMaskFullScreen ?
            NSWindowDidExitFullScreenNotification : NSWindowDidEnterFullScreenNotification;
        NSNotificationCenter *center = NSNotificationCenter.defaultCenter;
        __block id token = [center addObserverForName:event object:window queue:nil usingBlock:^(NSNotification *note) {
            [NSNotificationCenter.defaultCenter removeObserver:token];
            token = nil;
            dispatch_semaphore_signal(ready);
        }];
        [window toggleFullScreen:nil];
    });
    return dispatch_semaphore_wait(ready, dispatch_time(DISPATCH_TIME_NOW, 8 * NSEC_PER_SEC)) == 0;
}

static NSView *bar(int i) {
    NSArray *bars = window.titlebarAccessoryViewControllers;
    return i < (int)bars.count ? ((NSTitlebarAccessoryViewController *)bars[i]).view : nil;
}

static void describe(char *text, int size) {
    dispatch_sync(dispatch_get_main_queue(), ^{
        NSButton *zoom = [window standardWindowButton:NSWindowZoomButton];
        NSMutableString *s = [NSMutableString stringWithFormat:@"window %@ layout %@ zoom %@", NSStringFromRect(window.frame),
            NSStringFromRect(window.contentLayoutRect), NSStringFromRect([zoom convertRect:zoom.bounds toView:nil])];
        for (int i = 0; i < 2; i++) {
            NSView *v = bar(i);
            [s appendFormat:@" bar %d %@ in %@ alpha %.2f", i, v ? NSStringFromRect([v convertRect:v.bounds toView:nil]) : @"none",
                NSStringFromRect(v.window.frame), v.window.alphaValue];
        }
        [s appendFormat:@" keyboard %@ in %@ (page %p, tabs %p, toolbar %p), key window %@, active %d", window.firstResponder.class, window.firstResponder,
            window.contentView, bar(0), bar(1), NSApp.keyWindow.class, NSApp.active];
        strlcpy(text, s.UTF8String, size);
    });
}

// bars reports whether the tabs are on the row of the window's controls and
// the toolbar is below them, in the window that AppKit reveals (or hides),
// while the page has all of the screen.
static bool bars(bool visible) {
    __block bool matches = false;
    dispatch_sync(dispatch_get_main_queue(), ^{
        NSButton *button = [window standardWindowButton:NSWindowZoomButton];
        NSView *top = bar(0), *bottom = bar(1);
        if (!top || !bottom || top.window != button.window || bottom.window != top.window || top.window == window) return;
        if (!NSEqualRects(window.contentLayoutRect, window.contentView.bounds)) return;
        NSRect tabs = [top convertRect:top.bounds toView:nil], tools = [bottom convertRect:bottom.bounds toView:nil];
        NSRect zoom = [button convertRect:button.bounds toView:nil];
        if (NSIsEmptyRect(tabs) || NSIsEmptyRect(tools) || NSIntersectsRect(tabs, zoom) || NSIntersectsRect(tabs, tools) ||
            NSMidY(zoom) < NSMinY(tabs) || NSMidY(zoom) > NSMaxY(tabs) || NSMaxY(tools) > NSMinY(tabs)) return;
        bool shown = NSIntersectsRect(window.frame, top.window.frame) && top.window.alphaValue > 0;
        matches = visible == shown;
    });
    return matches;
}

static bool evaluate(int view, const char *expression) {
    NSString *script = @(expression);
    dispatch_semaphore_t ready = dispatch_semaphore_create(0);
    __block bool ok = false;
    dispatch_async(dispatch_get_main_queue(), ^{
        NSView *target = view < 0 ? window.contentView : bar(view);
        if (![target isKindOfClass:WKWebView.class]) {
            dispatch_semaphore_signal(ready);
            return;
        }
        [(WKWebView *)target evaluateJavaScript:script completionHandler:^(id result, NSError *error) {
            ok = !error && [result isEqual:@YES];
            dispatch_semaphore_signal(ready);
        }];
    });
    return !dispatch_semaphore_wait(ready, dispatch_time(DISPATCH_TIME_NOW, 2 * NSEC_PER_SEC)) && ok;
}

// snapshot writes what a web view shows to a PNG file.
static bool snapshot(int view, const char *file) {
    NSString *path = @(file);
    dispatch_semaphore_t ready = dispatch_semaphore_create(0);
    __block bool ok = false;
    dispatch_async(dispatch_get_main_queue(), ^{
        NSView *target = view < 0 ? window.contentView : bar(view);
        if (![target isKindOfClass:WKWebView.class]) {
            dispatch_semaphore_signal(ready);
            return;
        }
        [(WKWebView *)target takeSnapshotWithConfiguration:nil completionHandler:^(NSImage *image, NSError *error) {
            NSBitmapImageRep *rep = image ? [NSBitmapImageRep imageRepWithData:image.TIFFRepresentation] : nil;
            ok = [[rep representationUsingType:NSBitmapImageFileTypePNG properties:@{}] writeToFile:path atomically:YES];
            dispatch_semaphore_signal(ready);
        }];
    });
    return !dispatch_semaphore_wait(ready, dispatch_time(DISPATCH_TIME_NOW, 4 * NSEC_PER_SEC)) && ok;
}
*/
import "C"

import "unsafe"

// The web views: the window's page and, in full screen, those in its title
// bar.
const (
	Page    = -1
	Tabs    = 0
	Toolbar = 1
)

// Watch sets the window to look at, from its native handle.
func Watch(handle uintptr) { C.watchWindow(C.uintptr_t(handle)) }

// ToggleFullScreen enters or leaves full screen, and waits until it did.
func ToggleFullScreen() bool { return bool(C.toggle()) }

// Bars reports whether the title bar has the tabs and the toolbar in full
// screen, and shows or hides them.
func Bars(visible bool) bool { return bool(C.bars(C.bool(visible))) }

// Describe returns where they are, for a test that failed.
func Describe() string {
	var text [2048]C.char
	C.describe(&text[0], C.int(len(text)))
	return C.GoString(&text[0])
}

// Evaluate reports whether a script in a web view returns true.
func Evaluate(view int, script string) bool {
	s := C.CString(script)
	defer C.free(unsafe.Pointer(s))
	return bool(C.evaluate(C.int(view), s))
}

// Snapshot writes a picture of a web view to a PNG file.
func Snapshot(view int, path string) bool {
	s := C.CString(path)
	defer C.free(unsafe.Pointer(s))
	return bool(C.snapshot(C.int(view), s))
}
