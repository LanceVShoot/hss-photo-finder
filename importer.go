package main

// Adding photos:
//
//	POST /api/import/start                    -> {session}
//	POST /api/import/file?session=&name=      body = photo bytes -> what we found (new / duplicate / near / unsupported)
//	GET  /api/import/properties               homes already on the drive (to add photos to one)
//	POST /api/import/commit                   {session, include:[ids], folder? | home:{d,a,c,s,z}}
//	POST /api/import/cancel                   {session}
//
// Files wait in HSS/App/.import/<session>/ until committed, then move into HSS/Photos/<home>/.
// Exact duplicates of photos already on the drive are never added (and never cost anything).

import (
	"crypto/md5"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

const nearDupBits = 10 // same limit the delivery audit used for "same picture"; resized social copies land around 8

type staged struct {
	ID       int    `json:"id"`
	Name     string `json:"name"`
	Status   string `json:"status"` // new | duplicate | near | unsupported | repeat
	Match    string `json:"match,omitempty"`
	MatchTh  string `json:"matchThumb,omitempty"`
	Date     string `json:"date,omitempty"`
	W        int    `json:"w,omitempty"`
	H        int    `json:"h,omitempty"`
	Message  string `json:"message,omitempty"`
	md5      string
	file     string
	ext      string
	dh       uint64
	hasTags  bool
	thumbErr error
}

type importSession struct {
	dir   string
	files []*staged
	seen  map[string]int
}

var (
	impMu    sync.Mutex
	sessions = map[string]*importSession{}
	sessRe   = regexp.MustCompile(`^[0-9a-f]{16}$`)
)

func importRoot() string { return filepath.Join(appDir, ".import") }

func handleImportStart(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		fail(w, http.StatusMethodNotAllowed, "method")
		return
	}
	libMu.Lock()
	err := L.ensureLoaded()
	libMu.Unlock()
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	id := hex.EncodeToString(b)
	dir := filepath.Join(importRoot(), id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		fail(w, http.StatusInternalServerError, "can't write to the drive: "+err.Error())
		return
	}
	impMu.Lock()
	sessions[id] = &importSession{dir: dir, seen: map[string]int{}}
	impMu.Unlock()
	jsonOut(w, map[string]string{"session": id})
}

func getSession(id string) *importSession {
	if !sessRe.MatchString(id) {
		return nil
	}
	impMu.Lock()
	defer impMu.Unlock()
	return sessions[id]
}

func handleImportFile(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		fail(w, http.StatusMethodNotAllowed, "method")
		return
	}
	s := getSession(r.URL.Query().Get("session"))
	if s == nil {
		fail(w, http.StatusBadRequest, "import session expired; start again")
		return
	}
	name := cleanName(r.URL.Query().Get("name"), "photo.jpg")
	impMu.Lock()
	st := &staged{ID: len(s.files), Name: name}
	s.files = append(s.files, st)
	impMu.Unlock()
	st.file = filepath.Join(s.dir, strconv.Itoa(st.ID))

	f, err := os.Create(st.file)
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	h := md5.New()
	_, err = io.Copy(io.MultiWriter(f, h), io.LimitReader(r.Body, 150<<20))
	f.Close()
	if err != nil {
		os.Remove(st.file)
		fail(w, http.StatusInternalServerError, "upload failed: "+err.Error())
		return
	}
	st.md5 = hex.EncodeToString(h.Sum(nil))

	img, info, err := loadPhoto(st.file)
	if err != nil {
		st.Status = "unsupported"
		st.Message = "Not a JPG or PNG photo."
		if ext := strings.ToLower(filepath.Ext(name)); ext == ".heic" || ext == ".heif" {
			st.Message = "iPhone HEIC photo. Export it as JPG (or set the iPhone camera to \"Most Compatible\") and add it again."
		}
		os.Remove(st.file)
		jsonOut(w, st)
		return
	}
	st.ext = map[string]string{"jpeg": ".jpg", "png": ".png"}[info.Format]
	st.Date, st.W, st.H = info.Date, info.W, info.H
	st.dh = dhash(img)

	libMu.Lock()
	existing := L.byMD5[st.md5]
	_, st.hasTags = L.tagByMD[st.md5]
	near, dist := "", -1
	if existing == "" {
		near, dist = L.nearest(st.dh, nearDupBits)
	}
	libMu.Unlock()

	impMu.Lock()
	first, repeat := s.seen[st.md5]
	if !repeat {
		s.seen[st.md5] = st.ID
	}
	impMu.Unlock()

	switch {
	case existing != "":
		st.Status, st.Match = "duplicate", existing
		os.Remove(st.file)
	case repeat:
		st.Status, st.Match = "repeat", s.files[first].Name
		os.Remove(st.file)
	case near != "":
		st.Status, st.Match = "near", near
		libMu.Lock()
		st.MatchTh = L.thumbOf[near]
		libMu.Unlock()
		st.Message = fmt.Sprintf("Looks like a photo already on the drive (%d of 64 points differ).", dist)
	default:
		st.Status = "new"
	}
	if st.Status == "new" || st.Status == "near" {
		// make the preview now, while the photo is decoded
		st.thumbErr = saveJPEG(scaled(img, info, 400), st.file+".thumb.jpg", 78)
	}
	jsonOut(w, st)
}

func handleImportProperties(w http.ResponseWriter, r *http.Request) {
	libMu.Lock()
	defer libMu.Unlock()
	if err := L.ensureLoaded(); err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	jsonOut(w, L.propertyList())
}

func handleImportCancel(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Session string `json:"session"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&req)
	if s := getSession(req.Session); s != nil {
		impMu.Lock()
		delete(sessions, req.Session)
		impMu.Unlock()
		_ = os.RemoveAll(s.dir)
	}
	jsonOut(w, okJSON)
}

var zipRe = regexp.MustCompile(`^\d{5}$`)

func handleImportCommit(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		fail(w, http.StatusMethodNotAllowed, "method")
		return
	}
	var req struct {
		Session string `json:"session"`
		Include []int  `json:"include"`
		Folder  string `json:"folder"`
		Home    struct {
			D, A, C, S, Z string
		} `json:"home"`
	}
	if json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req) != nil {
		fail(w, http.StatusBadRequest, "bad request")
		return
	}
	s := getSession(req.Session)
	if s == nil {
		fail(w, http.StatusBadRequest, "import session expired; start again")
		return
	}

	libMu.Lock()
	defer libMu.Unlock()
	if err := L.ensureLoaded(); err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}

	// which home
	var pr *property
	if req.Folder != "" {
		pr = L.props[req.Folder]
		if pr == nil {
			fail(w, http.StatusBadRequest, "that home isn't on the drive")
			return
		}
	} else {
		h := req.Home
		h.A, h.C, h.S, h.Z = strings.TrimSpace(h.A), strings.TrimSpace(h.C), strings.ToUpper(strings.TrimSpace(h.S)), strings.TrimSpace(h.Z)
		if h.A == "" || h.C == "" {
			fail(w, http.StatusBadRequest, "Enter the street address and city.")
			return
		}
		if len(h.D) != 8 {
			fail(w, http.StatusBadRequest, "Enter the shoot date.")
			return
		}
		if h.S == "" {
			h.S = "TX"
		}
		if h.Z != "" && !zipRe.MatchString(h.Z) {
			fail(w, http.StatusBadRequest, "ZIP code should be 5 digits.")
			return
		}
		folder := cleanName(strings.Join(nonEmpty(h.D, h.A, h.C, h.S, h.Z), "-"), "")
		if folder == "" {
			fail(w, http.StatusBadRequest, "Enter the address.")
			return
		}
		pr = L.props[folder]
		if pr == nil {
			pr = &property{Folder: folder, D: h.D, A: h.A, C: h.C, S: h.S, Z: h.Z}
		}
	}
	dir := filepath.Join(photoDir, pr.Folder)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		fail(w, http.StatusInternalServerError, "can't write to the drive: "+err.Error())
		return
	}
	suffix := strings.Join(nonEmpty(pr.A, pr.C, pr.S, pr.Z), "-")

	want := map[int]bool{}
	for _, id := range req.Include {
		want[id] = true
	}
	added, reused := 0, 0
	today := time.Now().Format("20060102")
	thumbs := filepath.Join(appDir, "thumbs")
	_ = os.MkdirAll(thumbs, 0o755)
	var errs []string
	for _, st := range s.files {
		if !want[st.ID] || (st.Status != "new" && st.Status != "near") {
			continue
		}
		if L.byMD5[st.md5] != "" { // added by another window meanwhile
			continue
		}
		pr.maxNum++
		name := cleanName(fmt.Sprintf("%03d-%s%s", pr.maxNum, suffix, st.ext), fmt.Sprintf("%03d%s", pr.maxNum, st.ext))
		dst := uniquePath(dir, name)
		rel := pr.Folder + "/" + filepath.Base(dst)
		if err := moveFile(st.file, dst); err != nil {
			errs = append(errs, st.Name+": "+err.Error())
			continue
		}
		th := "thumbs/" + st.md5 + ".jpg"
		if err := moveFile(st.file+".thumb.jpg", filepath.Join(appDir, filepath.FromSlash(th))); err != nil {
			log.Println("thumb:", err)
		}
		rec := record{"p": rel, "th": th, "d": pr.D, "a": pr.A, "c": pr.C, "s": pr.S, "z": pr.Z,
			"w": st.W, "h": st.H, "md5": st.md5, "dh": strconv.FormatUint(st.dh, 16), "added": today, "u": 1}
		if t, ok := L.tagByMD[st.md5]; ok { // tagged before (e.g. removed and added again): free
			applyTags(rec, t)
			reused++
		}
		L.added = append(L.added, rec)
		L.note(rel, st.md5, pr.D, pr.A, pr.C, pr.S, pr.Z)
		L.props[pr.Folder].maxNum = pr.maxNum
		L.hashes, L.hashOf = append(L.hashes, st.dh), append(L.hashOf, rel)
		added++
	}
	if err := L.saveAdded(); err != nil {
		fail(w, http.StatusInternalServerError, "photos were copied but the search list couldn't be saved: "+err.Error())
		return
	}
	impMu.Lock()
	delete(sessions, req.Session)
	impMu.Unlock()
	_ = os.RemoveAll(s.dir)
	log.Printf("import: %d photos into %s (%d with saved tags)", added, pr.Folder, reused)
	jsonOut(w, map[string]any{"added": added, "reusedTags": reused, "folder": pr.Folder, "errors": errs})
}

func nonEmpty(xs ...string) []string {
	var out []string
	for _, x := range xs {
		if x = strings.TrimSpace(x); x != "" {
			out = append(out, x)
		}
	}
	return out
}

// moveFile renames (same drive), falling back to copy+delete.
func moveFile(src, dst string) error {
	if err := os.Rename(src, dst); err == nil {
		return nil
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		os.Remove(dst)
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	in.Close()
	return os.Remove(src)
}

// cleanupImports removes unfinished imports from earlier runs.
func cleanupImports() { _ = os.RemoveAll(importRoot()) }
