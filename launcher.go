package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

// runLauncher opens the library in the browser, starting the background server first if needed.
func runLauncher() {
	if url := findRunning(); url != "" {
		openBrowser(url)
		return
	}
	bin := serverBinary()
	if _, err := os.Stat(bin); err != nil {
		// no separate server program on the drive: run this one in server mode
		if exe, err := os.Executable(); err == nil {
			bin = exe
		}
	}
	cmd := exec.Command(bin, "--serve", "--no-browser")
	cmd.Dir = appDir
	detach(cmd)
	if err := cmd.Start(); err != nil {
		showError("Photo Finder could not start.\n\n" + err.Error())
		return
	}
	_ = cmd.Process.Release()
	deadline := time.Now().Add(25 * time.Second)
	for time.Now().Before(deadline) {
		time.Sleep(300 * time.Millisecond)
		if url := findRunning(); url != "" {
			openBrowser(url)
			return
		}
	}
	showError("Photo Finder could not start.\n\nDetails are in HSS/App/log.txt on the drive.")
}

type appInfo struct {
	App     string `json:"app"`
	Library string `json:"library"`
	Version string `json:"version"`
}

// findRunning returns the URL of a Photo Finder server already serving this library.
func findRunning() string {
	client := &http.Client{Timeout: 700 * time.Millisecond}
	for port := firstPort; port <= lastPort; port++ {
		base := fmt.Sprintf("http://127.0.0.1:%d/", port)
		resp, err := client.Get(base + "api/info")
		if err != nil {
			continue
		}
		var info appInfo
		err = json.NewDecoder(resp.Body).Decode(&info)
		resp.Body.Close()
		if err == nil && info.App == appID && sameDir(info.Library, lib) {
			return base
		}
	}
	return ""
}

func sameDir(a, b string) bool {
	if a == b {
		return true
	}
	sa, err1 := os.Stat(a)
	sb, err2 := os.Stat(b)
	if err1 == nil && err2 == nil && os.SameFile(sa, sb) {
		return true
	}
	return filepath.Clean(a) == filepath.Clean(b)
}
