// Photo Finder: browse, search and export the Home Star Staging photo library on a USB drive.
//
// The drive looks like this:
//
//	START HERE.html
//	Photo Finder.exe              <- Windows launcher (double-click)
//	HSS/
//	  Photos/<property>/...       the photos
//	  Reports/                    delivery records
//	  App/                        everything the app needs (UI, search data, previews, programs)
//	    index.html  data.js  thumbs/  collections.json  version.json  assets/
//	    bin/photofinder-mac  bin/photofinder-windows.exe      <- the server, replaced by updates
//	    Photo Finder (Mac).app                                <- Mac launcher
//
// The same program plays two roles:
//
//	launcher (no flags): find the library, start the server in the background if it isn't
//	  running yet, open the browser, and exit. No terminal window stays open.
//	server (--serve): serve HSS/ on 127.0.0.1, handle exports/collections/updates, and shut
//	  itself off when the last browser tab closes.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"io"
	"log"
	"os"
	"path/filepath"
	"runtime"
)

// Version is stamped at build time (-ldflags "-X main.Version=1.2.3").
var Version = "dev"

const (
	appID      = "hss-photo-finder"
	updateRepo = "LanceVShoot/hss-photo-finder"
	firstPort  = 8765
	lastPort   = 8789
)

var (
	lib       string // .../HSS
	appDir    string // .../HSS/App
	photoDir  string // .../HSS/Photos
	driveRoot string // the folder that holds HSS (the USB drive)
)

func main() {
	serve := flag.Bool("serve", false, "run the server (normally started by the launcher)")
	port := flag.Int("port", 0, "port to use (used when restarting after an update)")
	noBrowser := flag.Bool("no-browser", false, "with --serve: don't open the browser")
	flag.Parse()

	if err := findLibrary(); err != nil {
		showError("Photo Finder can't find the photo library.\n\nKeep Photo Finder on the photo drive, next to the HSS folder, and open it from there.")
		return
	}
	if *serve {
		setupLog()
		runServer(*port, !*noBrowser)
		return
	}
	runLauncher()
}

// findLibrary walks up from the program (and the working folder) looking for HSS/App.
func findLibrary() error {
	var starts []string
	if exe, err := os.Executable(); err == nil {
		if r, err := filepath.EvalSymlinks(exe); err == nil {
			exe = r
		}
		starts = append(starts, filepath.Dir(exe))
	}
	if wd, err := os.Getwd(); err == nil {
		starts = append(starts, wd)
	}
	isLib := func(d string) bool {
		st, err := os.Stat(filepath.Join(d, "App", "index.html"))
		return err == nil && !st.IsDir()
	}
	for _, d := range starts {
		for i := 0; i < 8; i++ {
			for _, cand := range []string{filepath.Join(d, "HSS"), d} {
				if isLib(cand) {
					lib = cand
					appDir = filepath.Join(lib, "App")
					photoDir = filepath.Join(lib, "Photos")
					driveRoot = filepath.Dir(lib)
					return nil
				}
			}
			parent := filepath.Dir(d)
			if parent == d {
				break
			}
			d = parent
		}
	}
	return errors.New("library not found")
}

// bundleVersion is the installed app version on the drive (App/version.json), which is what
// updates compare against. Falls back to the program's own version.
func bundleVersion() string {
	b, err := os.ReadFile(filepath.Join(appDir, "version.json"))
	if err == nil {
		var v struct {
			Version string `json:"version"`
		}
		if json.Unmarshal(b, &v) == nil && v.Version != "" {
			return v.Version
		}
	}
	return Version
}

// serverBinary is the server program inside App/bin for this computer.
func serverBinary() string {
	name := "photofinder-linux"
	switch runtime.GOOS {
	case "darwin":
		name = "photofinder-mac"
	case "windows":
		name = "photofinder-windows.exe"
	}
	return filepath.Join(appDir, "bin", name)
}

// setupLog writes to HSS/App/log.txt (kept under ~1 MB) so problems on someone else's computer
// can be diagnosed later.
func setupLog() {
	p := filepath.Join(appDir, "log.txt")
	if st, err := os.Stat(p); err == nil && st.Size() > 1<<20 {
		_ = os.Rename(p, p+".1")
	}
	f, err := os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		log.SetOutput(io.Discard)
		return
	}
	log.SetOutput(io.MultiWriter(f, os.Stderr))
	log.SetFlags(log.Ldate | log.Ltime)
	log.Printf("---- Photo Finder %s (%s/%s) library=%s", Version, runtime.GOOS, runtime.GOARCH, lib)
}
