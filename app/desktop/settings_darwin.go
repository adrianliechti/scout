package main

/*
#cgo CFLAGS: -x objective-c -fobjc-arc
#cgo LDFLAGS: -framework Cocoa
#import <Cocoa/Cocoa.h>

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
*/
import "C"

import (
	"os"
	"path/filepath"
)

func prepareSettingsMenu() { C.ScoutSettingsMenu() }

func downloadsDirectory() (string, error) {
	home, err := os.UserHomeDir()
	return filepath.Join(home, "Downloads"), err
}
