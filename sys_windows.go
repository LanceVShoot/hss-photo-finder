//go:build windows

package main

import (
	"os/exec"
	"syscall"
	"unsafe"
)

const (
	createNoWindow        = 0x08000000
	createNewProcessGroup = 0x00000200
	detachedProcess       = 0x00000008
)

// detach starts the server with no console window, independent of the launcher.
func detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: detachedProcess | createNewProcessGroup}
}

func hidden(name string, args ...string) *exec.Cmd {
	cmd := exec.Command(name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
	return cmd
}

func openBrowser(url string) { _ = hidden("rundll32", "url.dll,FileProtocolHandler", url).Start() }
func openFolder(dir string)  { _ = exec.Command("explorer", dir).Start() }

// explorer needs /select,"path" as one raw argument; Go's default quoting breaks paths with spaces.
func revealFile(p string) {
	cmd := exec.Command("explorer")
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: `explorer /select,"` + p + `"`}
	_ = cmd.Start()
}

var messageBoxW = syscall.NewLazyDLL("user32.dll").NewProc("MessageBoxW")

// showError pops up a message box (the app is built without a console window).
func showError(msg string) {
	t, _ := syscall.UTF16PtrFromString("Photo Finder")
	m, _ := syscall.UTF16PtrFromString(msg)
	const mbOK, mbIconWarning = 0x0, 0x30
	_, _, _ = messageBoxW.Call(0, uintptr(unsafe.Pointer(m)), uintptr(unsafe.Pointer(t)), mbOK|mbIconWarning)
}
