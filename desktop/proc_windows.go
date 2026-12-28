//go:build windows

package main

import (
	"os/exec"
	"syscall"
)

// hideWindow stops a console window flashing up for every yt-dlp/ffmpeg process.
func hideWindow(c *exec.Cmd) {
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
}

func openCmd(target string) *exec.Cmd {
	return exec.Command("rundll32", "url.dll,FileProtocolHandler", target)
}

func exeSuffix() string { return ".exe" }
