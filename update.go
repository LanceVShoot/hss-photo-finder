package main

// Updates: the newest GitHub release of updateRepo carries three files:
//
//	manifest.json   {"app","version","notes","zipSha256","files":[{"path","sha256"}]}
//	manifest.sig    base64 ed25519 signature of manifest.json (key kept by the publisher)
//	update.zip      the files listed in the manifest
//
// Nothing is installed unless the signature checks out against releasePublicKey and every file
// matches its sha256. Only app files can be replaced (see installPath); photos, search data,
// previews and collections are never touched.

import (
	"archive/zip"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type manifest struct {
	App       string `json:"app"`
	Version   string `json:"version"`
	Date      string `json:"date"`
	Notes     string `json:"notes"`
	ZipSHA256 string `json:"zipSha256"`
	Files     []struct {
		Path   string `json:"path"`
		SHA256 string `json:"sha256"`
	} `json:"files"`
}

type updateState struct {
	Current   string `json:"current"`
	Latest    string `json:"latest,omitempty"`
	Available bool   `json:"available"`
	Notes     string `json:"notes,omitempty"`
	Error     string `json:"error,omitempty"`
	checked   time.Time
	man       *manifest
	zipURL    string
}

var (
	updMu    sync.Mutex
	updLast  updateState
	applyMu  sync.Mutex
	applying bool
	httpc    = &http.Client{Timeout: 60 * time.Second}
)

func updateBusy() bool {
	updMu.Lock()
	defer updMu.Unlock()
	return applying
}

func handleUpdateStatus(w http.ResponseWriter, r *http.Request) {
	s := checkForUpdate(r.URL.Query().Get("force") == "1")
	w.Header().Set("Cache-Control", "no-store")
	jsonOut(w, s)
}

// checkForUpdate asks GitHub for the newest release (at most every 6 hours unless forced).
func checkForUpdate(force bool) updateState {
	updMu.Lock()
	if !force && !updLast.checked.IsZero() && time.Since(updLast.checked) < 6*time.Hour {
		s := updLast
		updMu.Unlock()
		s.Current = bundleVersion()
		s.Available = s.man != nil && newer(s.Latest, s.Current)
		return s
	}
	updMu.Unlock()

	s := updateState{Current: bundleVersion(), checked: time.Now()}
	man, zipURL, err := fetchLatest()
	if err != nil {
		s.Error = err.Error()
		log.Println("update check:", err)
	} else {
		s.Latest, s.Notes, s.man, s.zipURL = man.Version, man.Notes, man, zipURL
		s.Available = newer(man.Version, s.Current)
	}
	updMu.Lock()
	updLast = s
	updMu.Unlock()
	return s
}

func get(url string, limit int64) ([]byte, error) {
	req, _ := http.NewRequest(http.MethodGet, url, nil)
	req.Header.Set("User-Agent", appID+"/"+Version)
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := httpc.Do(req)
	if err != nil {
		return nil, errors.New("no internet connection")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("%s: %s", url, resp.Status)
	}
	return io.ReadAll(io.LimitReader(resp.Body, limit))
}

func fetchLatest() (*manifest, string, error) {
	api := "https://api.github.com/repos/" + updateRepo + "/releases/latest"
	if v := os.Getenv("PHOTO_FINDER_UPDATE_API"); v != "" { // for testing a release before publishing
		api = v
	}
	b, err := get(api, 2<<20)
	if err != nil {
		return nil, "", err
	}
	var rel struct {
		Assets []struct {
			Name string `json:"name"`
			URL  string `json:"browser_download_url"`
		} `json:"assets"`
	}
	if err := json.Unmarshal(b, &rel); err != nil {
		return nil, "", err
	}
	urls := map[string]string{}
	for _, a := range rel.Assets {
		urls[a.Name] = a.URL
	}
	if urls["manifest.json"] == "" || urls["manifest.sig"] == "" || urls["update.zip"] == "" {
		return nil, "", errors.New("the latest release has no update files")
	}
	mb, err := get(urls["manifest.json"], 1<<20)
	if err != nil {
		return nil, "", err
	}
	sb, err := get(urls["manifest.sig"], 4096)
	if err != nil {
		return nil, "", err
	}
	if err := verifySignature(mb, sb); err != nil {
		return nil, "", err
	}
	var m manifest
	if err := json.Unmarshal(mb, &m); err != nil {
		return nil, "", err
	}
	if m.App != appID || m.Version == "" {
		return nil, "", errors.New("update is for a different app")
	}
	return &m, urls["update.zip"], nil
}

func verifySignature(msg, sigB64 []byte) error {
	pub, err := base64.StdEncoding.DecodeString(releasePublicKey)
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return errors.New("bad built-in public key")
	}
	sig, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(sigB64)))
	if err != nil || !ed25519.Verify(ed25519.PublicKey(pub), msg, sig) {
		return errors.New("update signature is not valid; not installing it")
	}
	return nil
}

// newer reports whether version a > b ("1.10.0" > "1.9.2"). "dev" is older than everything.
func newer(a, b string) bool {
	pa, pb := strings.Split(strings.TrimPrefix(a, "v"), "."), strings.Split(strings.TrimPrefix(b, "v"), ".")
	for i := 0; i < 3; i++ {
		var x, y int
		if i < len(pa) {
			x, _ = strconv.Atoi(pa[i])
		}
		if i < len(pb) {
			y, _ = strconv.Atoi(pb[i])
		}
		if x != y {
			return x > y
		}
	}
	return false
}

// installPath maps a manifest path to its place on the drive. Only app files are allowed.
func installPath(p string) (string, error) {
	clean := path.Clean(p)
	if clean != p || strings.HasPrefix(clean, "/") || strings.Contains(clean, "..") || strings.Contains(clean, "\\") {
		return "", fmt.Errorf("refusing path %q", p)
	}
	if rel, ok := strings.CutPrefix(clean, "app/"); ok {
		allowed := rel == "index.html" || rel == "version.json" ||
			strings.HasPrefix(rel, "assets/") || strings.HasPrefix(rel, "bin/") ||
			strings.HasPrefix(rel, "Photo Finder (Mac).app/")
		if allowed {
			return filepath.Join(appDir, filepath.FromSlash(rel)), nil
		}
	}
	if clean == "drive/START HERE.html" || clean == "drive/Photo Finder.exe" {
		return filepath.Join(driveRoot, strings.TrimPrefix(clean, "drive/")), nil
	}
	return "", fmt.Errorf("refusing path %q", p)
}

func handleUpdateApply(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		fail(w, http.StatusMethodNotAllowed, "method")
		return
	}
	if !applyMu.TryLock() {
		fail(w, http.StatusConflict, "an update is already running")
		return
	}
	defer applyMu.Unlock()
	updMu.Lock()
	applying = true
	updMu.Unlock()
	defer func() { updMu.Lock(); applying = false; updMu.Unlock() }()

	s := checkForUpdate(true)
	if s.man == nil {
		fail(w, http.StatusBadGateway, "couldn't reach the update server: "+s.Error)
		return
	}
	if !s.Available {
		fail(w, http.StatusConflict, "already up to date")
		return
	}
	if err := applyUpdate(s.man, s.zipURL); err != nil {
		log.Println("update failed:", err)
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	log.Printf("updated %s -> %s", s.Current, s.man.Version)
	jsonOut(w, map[string]any{"ok": true, "version": s.man.Version})
	go func() { time.Sleep(500 * time.Millisecond); stopServer <- "restart" }()
}

func applyUpdate(m *manifest, zipURL string) error {
	work := filepath.Join(appDir, ".update")
	_ = os.RemoveAll(work)
	if err := os.MkdirAll(filepath.Join(work, "staging"), 0o755); err != nil {
		return fmt.Errorf("can't write to the drive: %w", err)
	}
	defer os.RemoveAll(work)

	// 1. download and check the zip
	zipPath := filepath.Join(work, "update.zip")
	if err := download(zipURL, zipPath, 500<<20); err != nil {
		return err
	}
	if sum, _ := fileSHA(zipPath); sum != m.ZipSHA256 {
		return errors.New("download was damaged (checksum mismatch)")
	}
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return err
	}
	defer zr.Close()
	entries := map[string]*zip.File{}
	for _, f := range zr.File {
		entries[f.Name] = f
	}

	// 2. unpack every file to staging and check it
	type move struct{ staged, dest string }
	var moves []move
	for i, f := range m.Files {
		dest, err := installPath(f.Path)
		if err != nil {
			return err
		}
		zf := entries[f.Path]
		if zf == nil {
			return fmt.Errorf("%s missing from the download", f.Path)
		}
		staged := filepath.Join(work, "staging", strconv.Itoa(i))
		if err := unzipOne(zf, staged); err != nil {
			return err
		}
		if sum, _ := fileSHA(staged); sum != f.SHA256 {
			return fmt.Errorf("%s was damaged (checksum mismatch)", f.Path)
		}
		moves = append(moves, move{staged, dest})
	}
	// version.json goes in last, so a half-done update still looks old and is offered again
	sort.SliceStable(moves, func(i, j int) bool {
		return !strings.HasSuffix(moves[i].dest, "version.json") && strings.HasSuffix(moves[j].dest, "version.json")
	})

	// 3. swap them in; old copies become *.old (a running program can be renamed but not replaced)
	var done []move
	rollback := func() {
		for i := len(done) - 1; i >= 0; i-- {
			_ = os.Remove(done[i].dest)
			_ = os.Rename(done[i].dest+".old", done[i].dest)
		}
	}
	for _, mv := range moves {
		if err := os.MkdirAll(filepath.Dir(mv.dest), 0o755); err != nil {
			rollback()
			return err
		}
		_ = os.Remove(mv.dest + ".old")
		if _, err := os.Stat(mv.dest); err == nil {
			if err := os.Rename(mv.dest, mv.dest+".old"); err != nil {
				rollback()
				return fmt.Errorf("can't replace %s: %w", filepath.Base(mv.dest), err)
			}
		}
		if err := os.Rename(mv.staged, mv.dest); err != nil {
			_ = os.Rename(mv.dest+".old", mv.dest)
			rollback()
			return fmt.Errorf("can't install %s: %w", filepath.Base(mv.dest), err)
		}
		if runtime.GOOS != "windows" && (strings.Contains(mv.dest, string(filepath.Separator)+"bin"+string(filepath.Separator)) || strings.Contains(mv.dest, "Contents"+string(filepath.Separator)+"MacOS")) {
			_ = os.Chmod(mv.dest, 0o755)
		}
		done = append(done, mv)
	}
	for _, mv := range done {
		_ = os.Remove(mv.dest + ".old") // fails for the running program on Windows; cleaned up next start
	}
	return nil
}

func download(url, dst string, limit int64) error {
	req, _ := http.NewRequest(http.MethodGet, url, nil)
	req.Header.Set("User-Agent", appID+"/"+Version)
	c := &http.Client{Timeout: 15 * time.Minute}
	resp, err := c.Do(req)
	if err != nil {
		return errors.New("download failed (is the computer online?)")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("download failed: %s", resp.Status)
	}
	f, err := os.Create(dst)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, io.LimitReader(resp.Body, limit))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

func unzipOne(zf *zip.File, dst string) error {
	rc, err := zf.Open()
	if err != nil {
		return err
	}
	defer rc.Close()
	f, err := os.Create(dst)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, io.LimitReader(rc, 200<<20))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

func fileSHA(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// restartServer starts the (possibly just updated) server program on the same port; the old one
// exits right after, and the new one waits for the port.
func restartServer() {
	bin := serverBinary()
	if _, err := os.Stat(bin); err != nil {
		bin, _ = os.Executable()
	}
	cmd := exec.Command(bin, "--serve", "--no-browser", "--port", strconv.Itoa(serverPort))
	cmd.Dir = appDir
	detach(cmd)
	if err := cmd.Start(); err != nil {
		log.Println("restart failed:", err)
		return
	}
	_ = cmd.Process.Release()
}

// cleanupAfterUpdate removes leftovers from an earlier update (old program copies, staging).
func cleanupAfterUpdate() {
	_ = os.RemoveAll(filepath.Join(appDir, ".update"))
	dirs := []string{appDir, filepath.Join(appDir, "bin"), filepath.Join(appDir, "assets"), driveRoot,
		filepath.Join(appDir, "Photo Finder (Mac).app", "Contents", "MacOS")}
	for _, d := range dirs {
		olds, _ := filepath.Glob(filepath.Join(d, "*.old"))
		for _, o := range olds {
			_ = os.Remove(o)
		}
	}
}
