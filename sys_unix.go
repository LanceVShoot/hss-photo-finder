//go:build !windows

package main

import (
	"os/exec"
	"runtime"
	"strings"
	"syscall"
)

// detach lets the server outlive the launcher (own session, no terminal).
func detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}

func openBrowser(url string) { openWith(url) }
func openFolder(dir string)  { openWith(dir) }

func revealFile(p string) {
	if runtime.GOOS == "darwin" {
		_ = exec.Command("open", "-R", p).Start()
		return
	}
	_ = exec.Command("xdg-open", p[:strings.LastIndex(p, "/")]).Start()
}

func openWith(target string) {
	if runtime.GOOS == "darwin" {
		_ = exec.Command("open", target).Start()
		return
	}
	_ = exec.Command("xdg-open", target).Start()
}

// showError pops up a dialog (the Mac launcher has no terminal to print to).
func showError(msg string) {
	println("Photo Finder:", msg)
	if runtime.GOOS != "darwin" {
		return
	}
	esc := strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(msg)
	_ = exec.Command("osascript", "-e", `display alert "Photo Finder" message "`+esc+`" as warning`).Run()
}
