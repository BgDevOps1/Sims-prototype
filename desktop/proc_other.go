//go:build !windows

package main

import (
	"os/exec"
	"runtime"
)

func hideWindow(c *exec.Cmd) {}

func openCmd(target string) *exec.Cmd {
	if runtime.GOOS == "darwin" {
		return exec.Command("open", target)
	}
	return exec.Command("xdg-open", target)
}

func exeSuffix() string { return "" }
