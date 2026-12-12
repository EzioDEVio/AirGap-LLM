//go:build !windows

package main

import (
	"os/exec"
	"runtime"
	"syscall"
)

func openBrowser(url string) {
	if runtime.GOOS == "darwin" {
		_ = exec.Command("open", url).Start()
		return
	}
	_ = exec.Command("xdg-open", url).Start()
}

func isWindowsDoubleClick() bool { return false }

// configureCmd puts the engine in its own process group so we can stop it and its children.
func configureCmd(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func afterStart(cmd *exec.Cmd) {}

func killProcess(cmd *exec.Cmd) {
	if cmd.Process == nil {
		return
	}
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
	_ = cmd.Process.Kill()
}

// engineCommand: llamafile is an "Actually Portable Executable"; launching it through
// sh works even when the stick's filesystem does not keep the executable bit.
func engineCommand(bin string, isLlamafile bool, args []string) *exec.Cmd {
	if isLlamafile {
		return exec.Command("/bin/sh", append([]string{bin}, args...)...)
	}
	return exec.Command(bin, args...)
}
