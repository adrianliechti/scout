package main

/*
#include <stdint.h>
void ScoutTitleBarInstall(uintptr_t window);
*/
import "C"

// windowCreated has the title bar show the tabs and the toolbar in full
// screen (titlebar_darwin.m).
func windowCreated(handle uintptr) { C.ScoutTitleBarInstall(C.uintptr_t(handle)) }
