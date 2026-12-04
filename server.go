package main

// Endpoints (anything but GET/HEAD needs header X-Photo-Finder: 1, and every request needs a
// localhost Host, so other websites can't call them):
//
//	GET  /api/info                  app id, version, library path, export folder
//	POST /api/ping?id=              a browser tab is still open
//	POST /api/bye?id=               a browser tab closed (sendBeacon: no custom header possible)
//	POST /api/quit                  stop now
//	GET  /api/collections           collections JSON stored on the drive
//	PUT  /api/collections           replace it
//	GET  /api/prefs                 page preferences stored on the drive (App/prefs.json)
//	PUT  /api/prefs                 replace them
//	POST /api/save?folder=&name=    body = image bytes -> <Downloads>/Photo Finder/<folder>/<name>
//	POST /api/copy                  {"folder":..,"items":[{"path":..,"name":..}]} copy originals
//	POST /api/reveal                {"path":..} show a photo in Finder/Explorer
//	POST /api/open-folder           {"folder":..} open an export folder
//	GET  /api/update/status[?force=1]
//	POST /api/update/apply

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"
)

var (
	exportDir  string
	serverPort int
	collMu     sync.Mutex
	badChars   = regexp.MustCompile(`[\\/:*?"<>|\x00-\x1f]`)
	stopServer = make(chan string, 1)
)

func runServer(wantPort int, openTab bool) {
	home, _ := os.UserHomeDir()
	exportDir = filepath.Join(home, "Downloads", "Photo Finder")
	cleanupAfterUpdate()
	cleanupImports()

	mux := http.NewServeMux()
	mux.HandleFunc("/api/info", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		jsonOut(w, map[string]any{"app": appID, "server": true, "version": bundleVersion(), "program": Version,
			"library": lib, "exportDir": exportDir, "os": runtime.GOOS})
	})
	mux.HandleFunc("/api/ping", func(w http.ResponseWriter, r *http.Request) {
		clients.ping(r.URL.Query().Get("id"))
		jsonOut(w, okJSON)
	})
	mux.HandleFunc("/api/bye", func(w http.ResponseWriter, r *http.Request) { clients.bye(r.URL.Query().Get("id")); jsonOut(w, okJSON) })
	mux.HandleFunc("/api/quit", func(w http.ResponseWriter, r *http.Request) {
		jsonOut(w, okJSON)
		go func() { time.Sleep(300 * time.Millisecond); stopServer <- "closed from the page" }()
	})
	mux.HandleFunc("/api/collections", handleCollections)
	mux.HandleFunc("/api/prefs", handlePrefs)
	mux.HandleFunc("/api/save", handleSave)
	mux.HandleFunc("/api/copy", handleCopy)
	mux.HandleFunc("/api/reveal", handleReveal)
	mux.HandleFunc("/api/open-folder", handleOpenFolder)
	mux.HandleFunc("/api/update/status", handleUpdateStatus)
	mux.HandleFunc("/api/update/apply", handleUpdateApply)
	mux.HandleFunc("/api/settings", handleSettings)
	mux.HandleFunc("/api/settings/test", handleSettingsTest)
	mux.HandleFunc("/api/import/start", handleImportStart)
	mux.HandleFunc("/api/import/file", handleImportFile)
	mux.HandleFunc("/api/import/properties", handleImportProperties)
	mux.HandleFunc("/api/import/commit", handleImportCommit)
	mux.HandleFunc("/api/import/cancel", handleImportCancel)
	mux.HandleFunc("/api/tag/status", handleTagStatus)
	mux.HandleFunc("/api/tag/start", handleTagStart)
	mux.HandleFunc("/api/tag/stop", handleTagStop)
	files := http.FileServer(http.Dir(lib))
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			http.Redirect(w, r, "/App/", http.StatusFound)
			return
		}
		// programs and logs are not for the browser
		if strings.HasPrefix(r.URL.Path, "/App/bin") || strings.HasPrefix(r.URL.Path, "/App/.") || strings.HasSuffix(r.URL.Path, ".txt") || strings.HasSuffix(r.URL.Path, ".jsonl") {
			http.NotFound(w, r)
			return
		}
		if strings.HasSuffix(r.URL.Path, ".html") || strings.HasSuffix(r.URL.Path, ".js") || strings.HasSuffix(r.URL.Path, ".json") {
			w.Header().Set("Cache-Control", "no-cache")
		}
		files.ServeHTTP(w, r)
	})

	ln, err := listen(wantPort)
	if err != nil {
		log.Println("no free port:", err)
		showError("Photo Finder could not start: " + err.Error())
		return
	}
	serverPort = ln.Addr().(*net.TCPAddr).Port
	url := fmt.Sprintf("http://127.0.0.1:%d/", serverPort)
	log.Printf("serving %s on %s (exports -> %s)", lib, url, exportDir)
	if openTab {
		go func() { time.Sleep(300 * time.Millisecond); openBrowser(url) }()
	}
	go clients.watch()
	go func() { _ = checkForUpdate(false) }()

	srv := &http.Server{Handler: guard(mux), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Println("server error:", err)
			stopServer <- "server error"
		}
	}()
	reason := <-stopServer
	log.Println("stopping:", reason)
	_ = srv.Close()
	if reason == "restart" {
		restartServer()
	}
}

// listen takes the requested port (retrying while an old copy lets go of it after an update),
// else the first free one from 8765. A fixed port keeps the browser's saved settings.
func listen(want int) (net.Listener, error) {
	if want > 0 {
		deadline := time.Now().Add(20 * time.Second)
		for {
			ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", want))
			if err == nil || time.Now().After(deadline) {
				if err == nil {
					return ln, nil
				}
				break
			}
			time.Sleep(250 * time.Millisecond)
		}
	}
	var lastErr error
	for p := firstPort; p <= lastPort; p++ {
		ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", p))
		if err == nil {
			return ln, nil
		}
		lastErr = err
	}
	return nil, lastErr
}

// ---------- open tabs: the server stops itself shortly after the last tab closes

type tabs struct {
	mu       sync.Mutex
	seen     map[string]time.Time
	everSeen bool
	started  time.Time
	emptyAt  time.Time
}

var clients = &tabs{seen: map[string]time.Time{}, started: time.Now()}

const (
	tabTimeout  = 150 * time.Second // tabs ping every 20 s; hidden tabs may be throttled to once a minute
	closeGrace  = 45 * time.Second  // after the last tab goes away (covers page reloads)
	neverOpened = 3 * time.Minute   // browser never showed up
	watchEvery  = 5 * time.Second
)

func (t *tabs) ping(id string) {
	if id == "" {
		return
	}
	t.mu.Lock()
	t.seen[id] = time.Now()
	t.everSeen = true
	t.mu.Unlock()
}

func (t *tabs) bye(id string) {
	t.mu.Lock()
	delete(t.seen, id)
	if len(t.seen) == 0 {
		t.emptyAt = time.Now()
	}
	t.mu.Unlock()
}

func (t *tabs) watch() {
	for range time.Tick(watchEvery) {
		if updateBusy() || taggingBusy() {
			continue
		}
		t.mu.Lock()
		now := time.Now()
		for id, at := range t.seen {
			if now.Sub(at) > tabTimeout {
				delete(t.seen, id)
				if len(t.seen) == 0 {
					t.emptyAt = now
				}
			}
		}
		stop := ""
		switch {
		case !t.everSeen && now.Sub(t.started) > neverOpened:
			stop = "no browser tab ever connected"
		case t.everSeen && len(t.seen) == 0 && now.Sub(t.emptyAt) > closeGrace:
			stop = "all browser tabs closed"
		}
		t.mu.Unlock()
		if stop != "" {
			stopServer <- stop
			return
		}
	}
}

// ---------- helpers

var okJSON = map[string]bool{"ok": true}

func cleanName(s string, fallback string) string {
	s = badChars.ReplaceAllString(strings.TrimSpace(s), "-")
	s = strings.Trim(s, " .")
	if s == "" || s == ".." {
		return fallback
	}
	if len(s) > 120 {
		s = s[:120]
	}
	return s
}

// inPhotos resolves a photo path (relative to HSS/Photos) and refuses anything outside it.
func inPhotos(rel string) (string, error) {
	p := filepath.Join(photoDir, filepath.FromSlash(rel))
	r, err := filepath.Rel(photoDir, p)
	if err != nil || r == "." || r == ".." || strings.HasPrefix(r, ".."+string(filepath.Separator)) {
		return "", errors.New("path outside the photo library")
	}
	return p, nil
}

func uniquePath(dir, name string) string {
	p := filepath.Join(dir, name)
	if _, err := os.Stat(p); errors.Is(err, os.ErrNotExist) {
		return p
	}
	ext := filepath.Ext(name)
	base := strings.TrimSuffix(name, ext)
	for i := 2; ; i++ {
		p = filepath.Join(dir, fmt.Sprintf("%s (%d)%s", base, i, ext))
		if _, err := os.Stat(p); errors.Is(err, os.ErrNotExist) {
			return p
		}
	}
}

// exportFolder maps "Name" or "Name/Size" to a folder under exportDir (each part sanitized,
// so nothing can escape it).
func exportFolder(folder string) (string, error) {
	d := exportDir
	parts := strings.Split(folder, "/")
	if len(parts) > 2 {
		parts = parts[:2]
	}
	for i, part := range parts {
		fallback := "Export " + time.Now().Format("2006-01-02")
		if i > 0 {
			fallback = "Other"
		}
		d = filepath.Join(d, cleanName(part, fallback))
	}
	return d, os.MkdirAll(d, 0o755)
}

func jsonOut(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

// guard blocks requests from other websites: Host must be ours, and writes need a custom header
// (browsers won't send it cross-site without a CORS preflight, which we never approve).
// /api/bye is exempt from the header because sendBeacon can't set one; all it can do is let the
// server shut down sooner.
func guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, _ := net.SplitHostPort(r.Host)
		if host != "127.0.0.1" && host != "localhost" {
			fail(w, http.StatusForbidden, "bad host")
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead && r.URL.Path != "/api/bye" {
			if r.Header.Get("X-Photo-Finder") != "1" {
				fail(w, http.StatusForbidden, "missing header")
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// ---------- collections, exports, reveal

func collectionsPath() string { return filepath.Join(appDir, "collections.json") }
func prefsPath() string       { return filepath.Join(appDir, "prefs.json") }

func handleCollections(w http.ResponseWriter, r *http.Request) {
	serveJSONFile(w, r, collectionsPath(), 20<<20)
}

// handlePrefs stores how the page looks (sort, photo size, export options, filter panel) on the
// drive, so it opens the same way next time on any computer. Searches and filters are not saved.
func handlePrefs(w http.ResponseWriter, r *http.Request) {
	serveJSONFile(w, r, prefsPath(), 64<<10)
}

// serveJSONFile reads (GET) or atomically replaces (PUT) a small JSON file in App/.
func serveJSONFile(w http.ResponseWriter, r *http.Request, path string, limit int64) {
	collMu.Lock()
	defer collMu.Unlock()
	switch r.Method {
	case http.MethodGet:
		b, err := os.ReadFile(path)
		if err != nil || !json.Valid(b) {
			b = []byte("{}")
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(b)
	case http.MethodPut:
		b, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
		if err != nil || int64(len(b)) > limit || !json.Valid(b) {
			fail(w, http.StatusBadRequest, "invalid JSON")
			return
		}
		tmp := path + ".tmp"
		if err := os.WriteFile(tmp, b, 0o644); err != nil {
			fail(w, http.StatusInternalServerError, "could not save on the drive: "+err.Error())
			return
		}
		if err := os.Rename(tmp, path); err != nil {
			fail(w, http.StatusInternalServerError, err.Error())
			return
		}
		jsonOut(w, okJSON)
	default:
		fail(w, http.StatusMethodNotAllowed, "method")
	}
}

func handleSave(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		fail(w, http.StatusMethodNotAllowed, "method")
		return
	}
	dir, err := exportFolder(r.URL.Query().Get("folder"))
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	p := uniquePath(dir, cleanName(r.URL.Query().Get("name"), "photo.jpg"))
	f, err := os.Create(p)
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	_, err = io.Copy(f, io.LimitReader(r.Body, 200<<20))
	f.Close()
	if err != nil {
		os.Remove(p)
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	jsonOut(w, map[string]string{"saved": p})
}

func handleCopy(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		fail(w, http.StatusMethodNotAllowed, "method")
		return
	}
	var req struct {
		Folder string `json:"folder"`
		Items  []struct {
			Path string `json:"path"`
			Name string `json:"name"`
		} `json:"items"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 10<<20)).Decode(&req); err != nil {
		fail(w, http.StatusBadRequest, "bad request")
		return
	}
	dir, err := exportFolder(req.Folder)
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	saved := 0
	var errs []string
	for _, it := range req.Items {
		src, err := inPhotos(it.Path)
		if err != nil {
			errs = append(errs, it.Path+": "+err.Error())
			continue
		}
		in, err := os.Open(src)
		if err != nil {
			errs = append(errs, it.Path+": "+err.Error())
			continue
		}
		dst := uniquePath(dir, cleanName(it.Name, filepath.Base(src)))
		out, err := os.Create(dst)
		if err == nil {
			_, err = io.Copy(out, in)
			out.Close()
		}
		in.Close()
		if err != nil {
			errs = append(errs, it.Path+": "+err.Error())
			continue
		}
		saved++
	}
	jsonOut(w, map[string]any{"saved": saved, "folder": dir, "errors": errs})
}

func handleReveal(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Path string `json:"path"`
	}
	if r.Method != http.MethodPost || json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req) != nil {
		fail(w, http.StatusBadRequest, "bad request")
		return
	}
	p, err := inPhotos(req.Path)
	if err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	revealFile(p)
	jsonOut(w, okJSON)
}

func handleOpenFolder(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Folder string `json:"folder"`
	}
	if r.Method != http.MethodPost || json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req) != nil {
		fail(w, http.StatusBadRequest, "bad request")
		return
	}
	d, err := exportFolder(req.Folder)
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	openFolder(d)
	jsonOut(w, map[string]string{"folder": d})
}
