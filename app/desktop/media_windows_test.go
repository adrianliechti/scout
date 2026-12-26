package main

import (
	"runtime"
	"testing"

	"golang.org/x/sys/windows"
)

// Scout probes codecs before go-shell starts WebView2 on the UI thread.
func TestMediaProbeBeforeWebView(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	mediaPlayers()
	if err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED); err != nil {
		t.Fatalf("cannot start WebView2 after probing codecs: %v", err)
	}
	windows.CoUninitialize()
}
