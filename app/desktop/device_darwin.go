package main

/*
#cgo CFLAGS: -x objective-c -fobjc-arc
#cgo LDFLAGS: -framework Foundation
#import <Foundation/Foundation.h>
#include <stdlib.h>
#include <string.h>

static char *ScoutPreferredLanguages(void) {
	@autoreleasepool {
		NSString *languages = [NSLocale.preferredLanguages componentsJoinedByString:@" "];
		const char *text = languages.UTF8String;
		return text ? strdup(text) : NULL;
	}
}
*/
import "C"

import (
	"strings"
	"unsafe"

	"golang.org/x/sys/unix"
)

func systemMemory() int64 {
	n, _ := unix.SysctlUint64("hw.memsize")
	return int64(n)
}

// platformVersion is the version of macOS in three parts: "26.1.0".
func platformVersion() string {
	v, err := unix.Sysctl("kern.osproductversion")
	if err != nil {
		return ""
	}
	for strings.Count(v, ".") < 2 {
		v += ".0"
	}
	return v
}

// The first request needs Accept-Language. Ask macOS directly so startup
// doesn't have to wait for a subprocess.
func systemLanguages() []string {
	languages := C.ScoutPreferredLanguages()
	defer C.free(unsafe.Pointer(languages))
	return strings.Fields(C.GoString(languages))
}
