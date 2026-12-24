//go:build !windows

package passwords

import "os/exec"

func hideConsole(*exec.Cmd) {}
