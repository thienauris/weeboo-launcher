package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

// CloudFile is one file of an archive in its cloud manifest.
type CloudFile struct {
	Path   string `json:"path"` // zip name, such as vodka-cache/shaders/x
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
	Mod    int64  `json:"mod"` // modified time, Unix seconds
}

// CloudManifest sits next to each archive in the bucket
// (<stamp>-<fp>.manifest.json beside <stamp>-<fp>.zip), so a backup can tell
// whether anything really changed without downloading the archive.
type CloudManifest struct {
	Archive string      `json:"archive"`
	Files   []CloudFile `json:"files"`
}

// ManifestKey is the manifest's object key for an archive's object key.
func ManifestKey(zipKey string) string { return strings.TrimSuffix(zipKey, ".zip") + ".manifest.json" }

// NewCloudManifest describes files whose Sum is set.
func NewCloudManifest(archive string, files []FileRef) CloudManifest {
	m := CloudManifest{Archive: archive}
	for _, f := range files {
		m.Files = append(m.Files, CloudFile{Path: f.Name(), Size: f.Size, SHA256: f.Sum, Mod: f.Mod.Unix()})
	}
	sort.Slice(m.Files, func(i, j int) bool { return strings.ToLower(m.Files[i].Path) < strings.ToLower(m.Files[j].Path) })
	return m
}

// index maps the lower-case path to each file.
func (m CloudManifest) index() map[string]CloudFile {
	ix := make(map[string]CloudFile, len(m.Files))
	for _, f := range m.Files {
		ix[strings.ToLower(f.Path)] = f
	}
	return ix
}

// Diff compares the local files (Sum set) with the manifest by size and content.
func (m CloudManifest) Diff(files []FileRef) ManifestDiff {
	var d ManifestDiff
	ix := m.index()
	seen := map[string]bool{}
	for _, f := range files {
		k := strings.ToLower(f.Name())
		seen[k] = true
		c, ok := ix[k]
		switch {
		case !ok:
			d.Added = append(d.Added, f.Name())
			d.ChangedBytes += f.Size
		case c.Size != f.Size || !strings.EqualFold(c.SHA256, f.Sum):
			d.Changed = append(d.Changed, f.Name())
			d.ChangedBytes += f.Size
		}
	}
	for _, c := range m.Files {
		if !seen[strings.ToLower(c.Path)] {
			d.Removed = append(d.Removed, c.Path)
		}
	}
	sort.Strings(d.Added)
	sort.Strings(d.Changed)
	sort.Strings(d.Removed)
	return d
}

// Newest is the newest modified time in the manifest, 0 when empty.
func (m CloudManifest) Newest() int64 {
	var n int64
	for _, f := range m.Files {
		if f.Mod > n {
			n = f.Mod
		}
	}
	return n
}

// newestMod is the newest modified time of files, Unix seconds.
func newestMod(files []FileRef) int64 {
	var n int64
	for _, f := range files {
		if t := f.Mod.Unix(); t > n {
			n = t
		}
	}
	return n
}

// HashCache remembers each file's SHA-256 by path, size and modified time, so
// an unchanged 8 GB cache is not read again for every backup.
type HashCache struct {
	mu    sync.Mutex
	path  string
	m     map[string]hashEntry
	dirty bool
}

type hashEntry struct {
	Size int64  `json:"s"`
	Mod  int64  `json:"m"` // UnixNano
	Sum  string `json:"h"`
}

// OpenHashCache loads the cache file; a missing or broken file starts empty.
func OpenHashCache(path string) *HashCache {
	h := &HashCache{path: path, m: map[string]hashEntry{}}
	if b, err := os.ReadFile(path); err == nil {
		json.Unmarshal(b, &h.m)
		if h.m == nil {
			h.m = map[string]hashEntry{}
		}
	}
	return h
}

func hashKey(abs string) string { return strings.ToLower(filepath.Clean(abs)) }

// Known returns the remembered sum of f, "" if f changed since.
func (h *HashCache) Known(f FileRef) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	e, ok := h.m[hashKey(f.Abs)]
	if ok && e.Size == f.Size && e.Mod == f.Mod.UnixNano() {
		return e.Sum
	}
	return ""
}

// Put remembers f's sum.
func (h *HashCache) Put(f FileRef, sum string) {
	if sum == "" {
		return
	}
	h.mu.Lock()
	h.m[hashKey(f.Abs)] = hashEntry{f.Size, f.Mod.UnixNano(), sum}
	h.dirty = true
	h.mu.Unlock()
}

// Fill sets Sum on every file, reading only those not remembered. Files that
// cannot be read are left without a sum and returned in failed.
func (h *HashCache) Fill(files []FileRef, progress func(done, total int64)) (hashed int, failed []FileRef) {
	var total, done int64
	for _, f := range files {
		total += f.Size
	}
	for i := range files {
		f := &files[i]
		if s := h.Known(*f); s != "" {
			f.Sum = s
		} else if s, err := fileSHA256(f.Abs); err == nil {
			f.Sum = s
			h.Put(*f, s)
			hashed++
		} else {
			failed = append(failed, *f)
		}
		done += f.Size
		if progress != nil {
			progress(done, total)
		}
	}
	return hashed, failed
}

// Save writes the cache file if it changed, dropping files that are gone.
func (h *HashCache) Save() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.dirty {
		return
	}
	for k := range h.m {
		if _, err := os.Stat(k); err != nil {
			delete(h.m, k)
		}
	}
	b, err := json.Marshal(h.m)
	if err == nil && writeAtomic(h.path, b) == nil {
		h.dirty = false
	}
}

func fileSHA256(path string) (string, error) {
	f, err := openShared(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	s := sha256.New()
	if _, err := io.Copy(s, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(s.Sum(nil)), nil
}

// hashes is the engine's hash cache, opened on first use.
func (e *Engine) hashes() *HashCache {
	e.hashOnce.Do(func() { e.hashCache = OpenHashCache(filepath.Join(e.StateDir, "hashes.json")) })
	return e.hashCache
}

// cloudManifest downloads the manifest next to an archive; nil, nil when there is none.
func (e *Engine) cloudManifest(zipKey string) (*CloudManifest, error) {
	tmp, cleanup, err := e.tempFile("manifest.json")
	if err != nil {
		return nil, err
	}
	defer cleanup()
	if err := e.Store.Get(ManifestKey(zipKey), tmp, 0, nil); errors.Is(err, ErrNotFound) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(tmp)
	if err != nil {
		return nil, err
	}
	var m CloudManifest
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, fmt.Errorf("manifest of %s is damaged: %w", zipKey, err)
	}
	return &m, nil
}

// putManifest uploads the manifest of an archive.
func (e *Engine) putManifest(zipKey string, files []FileRef) error {
	b, err := json.Marshal(NewCloudManifest(filepath.Base(zipKey), files))
	if err != nil {
		return err
	}
	tmp, cleanup, err := e.tempFile("manifest.json")
	if err != nil {
		return err
	}
	defer cleanup()
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return e.Store.Put(ManifestKey(zipKey), tmp, nil)
}

// delVersion deletes an archive and its manifest.
func (e *Engine) delVersion(zipKey string) error {
	if err := e.Store.Del(zipKey); err != nil {
		return err
	}
	if err := e.Store.Del(ManifestKey(zipKey)); err != nil && !errors.Is(err, ErrNotFound) {
		e.Logf("could not delete %s: %v", ManifestKey(zipKey), err)
	}
	return nil
}

// seedHashes remembers the sums of files just restored from an archive with a manifest.
func (e *Engine) seedHashes(m *CloudManifest, files []FileRef) {
	if m == nil {
		return
	}
	ix := m.index()
	h := e.hashes()
	for _, f := range files {
		if c, ok := ix[strings.ToLower(f.Name())]; ok && c.Size == f.Size && c.Mod == f.Mod.Unix() {
			h.Put(f, c.SHA256)
		}
	}
	h.Save()
}
