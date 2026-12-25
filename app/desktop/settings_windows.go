package main

import "golang.org/x/sys/windows"

func prepareSettingsMenu() {} // Windows uses Ctrl+comma.

func downloadsDirectory() (string, error) {
	return windows.KnownFolderPath(windows.FOLDERID_Downloads, 0)
}
