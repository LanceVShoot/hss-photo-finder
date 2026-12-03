package main

// The library index: what's already on the drive, so imports can skip duplicates and reuse tags.
//
//	App/data.js     the original library (read-only here)
//	App/added.js    photos added through Photo Finder: window.ADDED=[records]
//	App/tags.jsonl  every tag result Photo Finder has paid for, keyed by the photo's md5, so the
//	                same photo is never sent to Claude twice (even if renamed, moved or re-imported)
//
// A record has the same fields as data.js (p, th, d, a, c, s, z, w, h, r, v, cap, o, col, cw, m, f,
// st, k) plus md5, added (YYYYMMDD) and u=1 while it isn't tagged yet.

import (
	"bufio"
	"encoding/csv"
	"encoding/json"
	"errors"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
)

type record map[string]any

type property struct {
	Folder string `json:"folder"`
	D      string `json:"d"`
	A      string `json:"a"`
	C      string `json:"c"`
	S      string `json:"s"`
	Z      string `json:"z"`
	Count  int    `json:"count"`
	maxNum int
}

type library struct {
	loaded  bool
	byMD5   map[string]string    // md5 -> photo path (relative to Photos)
	thumbOf map[string]string    // photo path -> preview (relative to App)
	hashes  []uint64             // dHash of every photo, for near-duplicate warnings
	hashOf  []string             // path for hashes[i]
	props   map[string]*property // folder -> property
	added   []record             // contents of added.js
	tagByMD map[string]record    // md5 -> tag fields (from tags.jsonl)
}

var (
	libMu sync.Mutex
	L     = &library{}
)

func addedPath() string { return filepath.Join(appDir, "added.js") }
func tagsPath() string  { return filepath.Join(appDir, "tags.jsonl") }

// ensureLoaded reads the library index once (about a second for 26,000 photos). Call with libMu held.
func (l *library) ensureLoaded() error {
	if l.loaded {
		return nil
	}
	l.byMD5 = map[string]string{}
	l.thumbOf = map[string]string{}
	l.props = map[string]*property{}
	l.tagByMD = map[string]record{}

	b, err := os.ReadFile(filepath.Join(appDir, "data.js"))
	if err != nil {
		return errors.New("can't read the search data (HSS/App/data.js)")
	}
	var base []struct {
		P, Th, D, A, C, S, Z string
	}
	js := strings.TrimSuffix(strings.TrimSpace(strings.TrimPrefix(string(b), "window.PHOTOS=")), ";")
	if err := json.Unmarshal([]byte(js), &base); err != nil {
		return errors.New("search data is damaged: " + err.Error())
	}
	for _, r := range base {
		l.note(r.P, strings.TrimSuffix(path.Base(r.Th), ".jpg"), r.D, r.A, r.C, r.S, r.Z)
	}

	if b, err := os.ReadFile(addedPath()); err == nil {
		js := strings.TrimSuffix(strings.TrimSpace(strings.TrimPrefix(string(b), "window.ADDED=")), ";")
		if err := json.Unmarshal([]byte(js), &l.added); err != nil {
			return errors.New("HSS/App/added.js is damaged: " + err.Error())
		}
	}
	for _, r := range l.added {
		l.note(str(r, "p"), str(r, "md5"), str(r, "d"), str(r, "a"), str(r, "c"), str(r, "s"), str(r, "z"))
		if h, err := strconv.ParseUint(str(r, "dh"), 16, 64); err == nil {
			l.hashes, l.hashOf = append(l.hashes, h), append(l.hashOf, str(r, "p"))
		}
	}

	// fingerprints.json: md5 of each library file as it is on the drive now. (data.js has the md5 of
	// the file as delivered by ViewShoot; writing tags into the files changed their bytes, so both
	// are needed to recognize a photo whichever copy someone adds back.)
	if b, err := os.ReadFile(filepath.Join(appDir, "fingerprints.json")); err == nil {
		var fp map[string]string
		if json.Unmarshal(b, &fp) == nil {
			for m, p := range fp {
				if _, ok := l.byMD5[m]; !ok {
					l.byMD5[m] = p
				}
			}
		}
	}

	// near-duplicate hashes of the original library come from the delivery report
	if f, err := os.Open(filepath.Join(lib, "Reports", "Photo list.csv")); err == nil {
		rd := csv.NewReader(bufio.NewReader(f))
		head, _ := rd.Read()
		pi, hi := -1, -1
		for i, h := range head {
			switch h {
			case "path":
				pi = i
			case "dhash":
				hi = i
			}
		}
		for pi >= 0 && hi >= 0 {
			row, err := rd.Read()
			if err != nil {
				break
			}
			if h, err := strconv.ParseUint(row[hi], 16, 64); err == nil {
				l.hashes, l.hashOf = append(l.hashes, h), append(l.hashOf, row[pi])
			}
		}
		f.Close()
	}

	if f, err := os.Open(tagsPath()); err == nil {
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 1<<20), 1<<24)
		for sc.Scan() {
			var t struct {
				MD5  string `json:"md5"`
				Tags record `json:"tags"`
			}
			if json.Unmarshal(sc.Bytes(), &t) == nil && t.MD5 != "" {
				l.tagByMD[t.MD5] = t.Tags
			}
		}
		f.Close()
	}
	l.loaded = true
	return nil
}

func (l *library) note(p, md5, d, a, c, s, z string) {
	if md5 != "" {
		l.byMD5[md5] = p
		l.thumbOf[p] = "thumbs/" + md5 + ".jpg"
	}
	folder, file, ok := strings.Cut(p, "/")
	if !ok {
		return
	}
	pr := l.props[folder]
	if pr == nil {
		pr = &property{Folder: folder, D: d, A: a, C: c, S: s, Z: z}
		l.props[folder] = pr
	}
	pr.Count++
	if n, err := strconv.Atoi(strings.SplitN(file, "-", 2)[0]); err == nil && n > pr.maxNum {
		pr.maxNum = n
	}
}

// nearest returns the closest existing photo by dHash, if within maxDist bits.
func (l *library) nearest(h uint64, maxDist int) (string, int) {
	best, bestD := "", maxDist+1
	for i, x := range l.hashes {
		if d := hamming(h, x); d < bestD {
			best, bestD = l.hashOf[i], d
		}
	}
	if best == "" {
		return "", -1
	}
	return best, bestD
}

// saveAdded rewrites added.js atomically. Call with libMu held.
func (l *library) saveAdded() error {
	b, err := json.Marshal(l.added)
	if err != nil {
		return err
	}
	tmp := addedPath() + ".tmp"
	if err := os.WriteFile(tmp, []byte("window.ADDED="+string(b)+";\n"), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, addedPath())
}

// appendTags records a paid-for tag result. Call with libMu held.
func (l *library) appendTags(md5 string, tags record, usage map[string]int64) error {
	f, err := os.OpenFile(tagsPath(), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	b, _ := json.Marshal(map[string]any{"md5": md5, "model": tagModel, "tags": tags, "usage": usage})
	if _, err := f.Write(append(b, '\n')); err != nil {
		return err
	}
	l.tagByMD[md5] = tags
	return nil
}

// untagged lists added photos still waiting for tags. Call with libMu held.
func (l *library) untagged() []record {
	var out []record
	for _, r := range l.added {
		if r["u"] != nil {
			out = append(out, r)
		}
	}
	return out
}

func (l *library) propertyList() []*property {
	out := make([]*property, 0, len(l.props))
	for _, p := range l.props {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].D != out[j].D {
			return out[i].D > out[j].D
		}
		return out[i].Folder < out[j].Folder
	})
	return out
}

// applyTags copies tag results into a search record the same way the original library was built.
func applyTags(r record, t record) {
	room := strings.ToLower(str(t, "room"))
	r["r"], r["v"], r["cap"] = room, str(t, "view"), str(t, "caption")
	r["o"], r["m"], r["f"], r["st"], r["k"] = list(t, "objects"), list(t, "materials"), list(t, "features"), list(t, "style"), list(t, "keywords")
	var col []string
	seen := map[string]bool{}
	var cw []string
	if cs, ok := t["colors"].([]any); ok {
		for _, c := range cs {
			m, _ := c.(map[string]any)
			color, object := str(m, "color"), str(m, "object")
			col = append(col, strings.TrimSpace(color+" "+object))
			if lc := strings.ToLower(color); lc != "" && !seen[lc] {
				seen[lc] = true
				cw = append(cw, lc)
			}
		}
	}
	sort.Strings(cw)
	r["col"], r["cw"] = nonNil(col), nonNil(cw)
	delete(r, "u")
}

func str(m map[string]any, k string) string {
	if m == nil {
		return ""
	}
	s, _ := m[k].(string)
	return s
}

func list(m map[string]any, k string) []string {
	var out []string
	if a, ok := m[k].([]any); ok {
		for _, v := range a {
			if s, ok := v.(string); ok {
				out = append(out, s)
			}
		}
	}
	if a, ok := m[k].([]string); ok {
		out = a
	}
	return nonNil(out)
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
