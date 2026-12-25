package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Manifest is the cache as it was right after the last restore or backup:
// each file's zip name with its size and modified time (restored files get
// the archive's times back, so an untouched cache matches it exactly).
type Manifest map[string][2]int64

// NewManifest records files.
func NewManifest(files []FileRef) Manifest {
	m := Manifest{}
	for _, f := range files {
		m[strings.ToLower(f.Name())] = [2]int64{f.Size, f.Mod.Unix()}
	}
	return m
}

// ManifestDiff is what changed since a manifest was written.
type ManifestDiff struct {
	Added, Changed, Removed []string
	ChangedBytes            int64 // size of the added and changed files
}

// Empty reports whether nothing changed.
func (d ManifestDiff) Empty() bool { return len(d.Added)+len(d.Changed)+len(d.Removed) == 0 }

// Diff compares the files on disk now with the manifest.
func (m Manifest) Diff(files []FileRef) ManifestDiff {
	var d ManifestDiff
	seen := map[string]bool{}
	for _, f := range files {
		k := strings.ToLower(f.Name())
		seen[k] = true
		old, ok := m[k]
		switch {
		case !ok:
			d.Added = append(d.Added, f.Name())
			d.ChangedBytes += f.Size
		case old != [2]int64{f.Size, f.Mod.Unix()}:
			d.Changed = append(d.Changed, f.Name())
			d.ChangedBytes += f.Size
		}
	}
	for k := range m {
		if !seen[k] {
			d.Removed = append(d.Removed, k)
		}
	}
	sort.Strings(d.Added)
	sort.Strings(d.Changed)
	sort.Strings(d.Removed)
	return d
}

// Text summarizes the diff for the log, naming at most max files per kind.
func (d ManifestDiff) Text(max int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%d added, %d changed, %d removed (%s new or changed)", len(d.Added), len(d.Changed), len(d.Removed), humanBytes(d.ChangedBytes))
	list := func(kind string, names []string) {
		if len(names) == 0 {
			return
		}
		shown := names[:min(len(names), max)]
		fmt.Fprintf(&b, "\n  %s: %s", kind, strings.Join(shown, ", "))
		if len(names) > len(shown) {
			fmt.Fprintf(&b, " and %d more", len(names)-len(shown))
		}
	}
	list("added", d.Added)
	list("changed", d.Changed)
	list("removed", d.Removed)
	return b.String()
}

func (e *Engine) manifestPath() string { return filepath.Join(e.StateDir, "manifest.json") }

// saveManifest stores files as the cache of this key right after a restore or backup.
func (e *Engine) saveManifest(files []FileRef) {
	b, err := json.Marshal(struct {
		Key   string   `json:"key"`
		Files Manifest `json:"files"`
	}{e.Key, NewManifest(files)})
	if err != nil {
		return
	}
	os.MkdirAll(e.StateDir, 0o755)
	tmp := e.manifestPath() + tmpSuffix
	if os.WriteFile(tmp, b, 0o644) == nil {
		replaceFile(tmp, e.manifestPath())
	}
}

// loadManifest returns the manifest of this key, nil if there is none.
func (e *Engine) loadManifest() Manifest {
	b, err := os.ReadFile(e.manifestPath())
	if err != nil {
		return nil
	}
	var m struct {
		Key   string   `json:"key"`
		Files Manifest `json:"files"`
	}
	if json.Unmarshal(b, &m) != nil || m.Key != e.Key || m.Files == nil {
		return nil
	}
	return m.Files
}
