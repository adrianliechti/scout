//go:build !darwin && !windows

package main

import "errors"

func downloadsDirectory() (string, error) { return "", errors.ErrUnsupported }
