//go:build !darwin && !windows

package main

import "errors"

func prepareSettingsMenu()                {}
func settingsWindow(string)               {}
func downloadsDirectory() (string, error) { return "", errors.ErrUnsupported }
