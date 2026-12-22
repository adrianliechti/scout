package main

/*
#cgo CFLAGS: -x objective-c -fobjc-arc
#cgo LDFLAGS: -framework Cocoa -framework WebKit
#import <Cocoa/Cocoa.h>
#import <WebKit/WebKit.h>

// go-shell builds the menus before it enters the event loop. Move its
// command to the customary location without replacing its responder.
static void ScoutSettingsMenu(void) {
	dispatch_async(dispatch_get_main_queue(), ^{
		NSMenu *bar = NSApp.mainMenu;
		NSMenu *app = bar.itemArray.firstObject.submenu;
		for (NSMenuItem *menu in bar.itemArray) {
			for (NSMenuItem *item in menu.submenu.itemArray) {
				if ([item.representedObject isEqual:@"settings"]) {
					[menu.submenu removeItem:item];
					[app insertItem:[NSMenuItem separatorItem] atIndex:0];
					[app insertItem:item atIndex:0];
					return;
				}
			}
		}
	});
}

// Auxiliary windows inherit the browser's size. Identify this one by
// its own web view's URL, never by the title of a page the user visits.
static void ScoutSettingsWindow(int action) {
	dispatch_async(dispatch_get_main_queue(), ^{
		static CGFloat expandedHeight;
		for (NSWindow *window in NSApp.windows) {
			if (![window.contentView isKindOfClass:WKWebView.class]) continue;
			WKWebView *view = (WKWebView *)window.contentView;
			if (view.URL == nil) continue;
			NSURLComponents *url = [NSURLComponents componentsWithURL:view.URL resolvingAgainstBaseURL:NO];
			if (![url.queryItems containsObject:[NSURLQueryItem queryItemWithName:@"settings" value:@"1"]]) continue;
			if (action == 2) {
				[window performClose:nil];
				return;
			}
			if (action == 1) {
				expandedHeight = 0;
				[window setContentSize:NSMakeSize(660, 486)];
				window.minSize = NSMakeSize(480, 360);
				[window center];
			}
			if (action == 3 || action == 4) {
				// Keep the toolbar stationary and restore the user's height.
				BOOL compact = action == 3;
				if (compact == (expandedHeight > 0)) return;
				NSRect frame = window.frame;
				CGFloat height = compact ? 236 : expandedHeight;
				expandedHeight = compact ? frame.size.height : 0;
				frame.origin.y += frame.size.height - height;
				frame.size.height = height;
				window.minSize = NSMakeSize(480, compact ? 224 : 360);
				[window setFrame:frame display:YES];
				return;
			}
			[window makeKeyAndOrderFront:nil];
			return;
		}
	});
}
*/
import "C"

import (
	"os"
	"path/filepath"
)

func prepareSettingsMenu() { C.ScoutSettingsMenu() }

func settingsWindow(action string) {
	switch action {
	case "focus":
		C.ScoutSettingsWindow(0)
	case "ready":
		C.ScoutSettingsWindow(1)
	case "close":
		C.ScoutSettingsWindow(2)
	case "compact":
		C.ScoutSettingsWindow(3)
	case "expand":
		C.ScoutSettingsWindow(4)
	}
}

func downloadsDirectory() (string, error) {
	home, err := os.UserHomeDir()
	return filepath.Join(home, "Downloads"), err
}
