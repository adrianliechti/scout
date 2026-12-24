package passwords

import (
	"os/exec"
	"syscall"
)

// hideConsole has a command of the desktop app open no console window.
func hideConsole(cmd *exec.Cmd) {
	const createNoWindow = 0x08000000
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
}
