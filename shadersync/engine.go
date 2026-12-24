package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Keep is how many backups stay in the bucket per cache key.
const Keep = 3

// GameRunningError refuses a restore or backup while the game runs. Its text is
// shown in the window as is.
type GameRunningError struct{ Exe, Text string }

func (e *GameRunningError) Error() string { return e.Text + " (" + e.Exe + " is running)." }

// ErrBusy means another restore or backup is still running.
var ErrBusy = errors.New("another restore or backup is still running")

// Engine restores and backs up the cache of one GPU/driver key.
type Engine struct {
	Store    Store
	Env      func() Env
	Key      string // CacheKey
	StateDir string
	TempDir  string
	Logf     func(string, ...any)
	// Progress reports a phase ("Downloading", "Unpacking", "Packing", "Uploading") and bytes.
	Progress    func(phase string, done, total int64)
	GameRunning func() (string, bool)
	// Report gets the per-folder summary of a backup, for the window.
	Report func(string)
	// Folders returns the ticked extra folders (portable paths); nil means none.
	Folders func() []string
	// Profile returns built-in profile folders, such as the Vodka cache.
	Profile func() []Source

	mu    sync.Mutex
	state state
}

// state survives restarts of the app within one rental session.
type state struct {
	Key       string `json:"key"`
	LastFP    string `json:"lastFingerprint"` // local cache right after the last restore or backup
	Restored  string `json:"restored"`        // object key restored or uploaded this session
	UpdatedAt string `json:"updatedAt"`
}

func (e *Engine) statePath() string { return filepath.Join(e.StateDir, "state.json") }

func (e *Engine) loadState() {
	e.state = state{}
	if b, err := os.ReadFile(e.statePath()); err == nil {
		json.Unmarshal(b, &e.state)
	}
	if e.state.Key != e.Key {
		e.state = state{Key: e.Key}
	}
}

func (e *Engine) saveState() {
	e.state.Key, e.state.UpdatedAt = e.Key, time.Now().Format(time.RFC3339)
	b, _ := json.MarshalIndent(e.state, "", "  ")
	os.MkdirAll(e.StateDir, 0o755)
	tmp := e.statePath() + tmpSuffix
	if os.WriteFile(tmp, b, 0o644) == nil {
		replaceFile(tmp, e.statePath())
	}
}

func (e *Engine) progress(phase string, done, total int64) {
	if e.Progress != nil {
		e.Progress(phase, done, total)
	}
}

// Versions lists this key's backups, newest first.
func (e *Engine) Versions() ([]Version, error) {
	objs, err := e.Store.List(Prefix + e.Key + "/")
	if err != nil {
		return nil, err
	}
	var v []Version
	for _, o := range objs {
		if k, stamp, fp, ok := ParseObjectKey(o.Key); ok && k == e.Key {
			v = append(v, Version{Key: o.Key, Stamp: stamp, FP: fp, Size: o.Size})
		}
	}
	SortVersions(v)
	return v, nil
}

func (e *Engine) tempFile(name string) (string, func(), error) {
	dir, err := os.MkdirTemp(e.TempDir, "shadersync-")
	if err != nil {
		return "", nil, err
	}
	return filepath.Join(dir, name), func() { os.RemoveAll(dir) }, nil
}

// targets maps each token to its folder on this machine.
func targets(srcs []Source) map[string]string {
	m := map[string]string{}
	for _, s := range srcs {
		m[s.Token] = s.Dir
	}
	return m
}

// Restore puts the newest verified backup for this key into the cache folders.
// It returns a one-line summary for the user.
func (e *Engine) Restore() (string, error) {
	if !e.mu.TryLock() {
		return "", ErrBusy
	}
	defer e.mu.Unlock()
	e.loadState()
	if exe, running := e.GameRunning(); running {
		return "", &GameRunningError{exe, "Close the game first, then Restore"}
	}
	versions, err := e.Versions()
	if err != nil {
		return "", fmt.Errorf("cannot reach the cloud: %w", err)
	}
	if len(versions) == 0 {
		return "No cloud cache for " + e.Key + " yet. It will be backed up after you play.", nil
	}
	var lastErr error
	for _, v := range versions { // newest first; fall back to an older one if a download is bad
		msg, err := e.restoreOne(v)
		if err == nil {
			return msg, nil
		}
		lastErr = err
		e.Logf("restore %s failed: %v", v.Key, err)
	}
	return "", lastErr
}

func (e *Engine) restoreOne(v Version) (string, error) {
	zipPath, cleanup, err := e.tempFile("restore.zip")
	if err != nil {
		return "", err
	}
	defer cleanup()
	e.Logf("downloading %s (%s)", v.Key, humanBytes(v.Size))
	if err := e.Store.Get(v.Key, zipPath, v.Size, func(d, t int64) { e.progress("Downloading", d, t) }); err != nil {
		return "", err
	}
	e.progress("Verifying", 0, 1)
	n, err := VerifyZip(zipPath)
	if err != nil {
		return "", fmt.Errorf("downloaded archive is damaged, nothing was changed: %w", err)
	}
	e.Logf("verified %d files", n)
	srcs := e.sources()
	res, err := Extract(zipPath, targets(srcs), func(d, t int64) { e.progress("Unpacking", d, t) }, e.Logf)
	if err != nil {
		return "", err
	}
	e.state.Restored = v.Key
	e.state.LastFP = Fingerprint(scanAll(srcs, e.Logf))
	e.saveState()
	msg := fmt.Sprintf("Restored %d cache files (%s) from %s.", res.Restored, humanBytes(v.Size), stampText(v.Stamp))
	if res.Skipped > 0 {
		msg += fmt.Sprintf(" %d skipped (see log).", res.Skipped)
	}
	e.Logf("%s", msg)
	return msg, nil
}

// Backup packs the cache folders and uploads them when they changed. Without
// force it also refuses to replace a cloud cache this session never restored,
// so a failed restore cannot push a near-empty cache over a good one.
func (e *Engine) Backup(force bool) (string, error) {
	if !e.mu.TryLock() {
		return "", ErrBusy
	}
	defer e.mu.Unlock()
	e.loadState()
	if exe, running := e.GameRunning(); running {
		return "", &GameRunningError{exe, "Close the game first, then Back up, so the driver finishes writing its cache"}
	}
	srcs := e.sources()
	files := scanAll(srcs, e.Logf)
	e.report(Summary(srcs, files, nil))
	if len(files) == 0 {
		return "No shader cache files found, nothing to back up.", nil
	}
	fp := Fingerprint(files)
	if fp == e.state.LastFP {
		return "Shader cache unchanged since the last restore or backup, nothing uploaded.", nil
	}
	versions, err := e.Versions()
	if err != nil {
		return "", fmt.Errorf("cannot reach the cloud: %w", err)
	}
	if len(versions) > 0 && versions[0].FP == fp {
		e.state.LastFP, e.state.Restored = fp, versions[0].Key
		e.saveState()
		return "The cloud already has this exact cache, nothing uploaded.", nil
	}
	if !force && len(versions) > 0 && e.state.Restored == "" {
		return "", errors.New("skipped automatic backup: this session did not restore the cloud cache first. Press \"Back up now\" to upload anyway")
	}

	zipPath, cleanup, err := e.tempFile("backup.zip")
	if err != nil {
		return "", err
	}
	defer cleanup()
	e.Logf("packing %d files (%s), fingerprint %s", len(files), humanBytes(TotalSize(files)), fp)
	written, skipped, err := WriteZip(zipPath, files, func(d, t int64) { e.progress("Packing", d, t) }, e.Logf)
	if err != nil {
		return "", fmt.Errorf("packing failed: %w", err)
	}
	e.report(Summary(srcs, written, skipped))
	if len(written) == 0 {
		return "", errors.New("every cache file is locked by another program, nothing uploaded")
	}
	if _, err := VerifyZip(zipPath); err != nil {
		return "", fmt.Errorf("packed archive failed verification: %w", err)
	}
	st, err := os.Stat(zipPath)
	if err != nil {
		return "", err
	}
	key := ObjectKey(e.Key, time.Now(), fp)
	e.Logf("uploading %s (%s)", key, humanBytes(st.Size()))
	if err := e.Store.Put(key, zipPath, func(d, t int64) { e.progress("Uploading", d, t) }); err != nil {
		return "", fmt.Errorf("upload failed, the cloud copy was not changed: %w", err)
	}
	e.state.LastFP, e.state.Restored = fp, key
	e.saveState()

	// keep the newest Keep backups (the one just uploaded included)
	if old := versions; len(old) >= Keep {
		for _, v := range old[Keep-1:] {
			if err := e.Store.Del(v.Key); err != nil {
				e.Logf("could not delete old backup %s: %v", v.Key, err)
			} else {
				e.Logf("deleted old backup %s", v.Key)
			}
		}
	}
	msg := fmt.Sprintf("Backed up %d cache files (%s compressed).", len(written), humanBytes(st.Size()))
	if len(skipped) > 0 {
		msg += fmt.Sprintf(" %d locked file(s) skipped (listed below).", len(skipped))
	}
	e.Logf("%s", msg)
	return msg, nil
}

func (e *Engine) sources() []Source {
	var f []string
	if e.Folders != nil {
		f = e.Folders()
	}
	var more []Source
	if e.Profile != nil {
		more = e.Profile()
	}
	return AllSources(e.Env(), f, more...)
}

// scanAll is Scan without the same file twice when ticked folders overlap.
func scanAll(srcs []Source, logf func(string, ...any)) []FileRef {
	files := Scan(srcs, logf)
	files = dedupeFiles(files)
	return files
}

// SetKey switches the cache key (a new game or Vodka version). It waits for a
// running restore or backup to finish first.
func (e *Engine) SetKey(key string) {
	e.mu.Lock()
	e.Key = key
	e.mu.Unlock()
}

func (e *Engine) report(s string) {
	if e.Report != nil {
		e.Report(s)
	}
}

// Summary lists, per cache folder, how many files and bytes went into the
// backup, then the files that were skipped.
func Summary(srcs []Source, files, skipped []FileRef) string {
	type agg struct {
		n    int
		size int64
	}
	per := map[string]*agg{}
	for _, f := range files {
		a := per[f.Token]
		if a == nil {
			a = &agg{}
			per[f.Token] = a
		}
		a.n++
		a.size += f.Size
	}
	var b strings.Builder
	labels := map[string]string{}
	for _, s := range srcs {
		labels[s.Token] = s.Label
	}
	b.WriteString("Cache folders:\r\n")
	empty := 0
	for _, s := range srcs {
		a := per[s.Token]
		if a == nil {
			empty++
			continue
		}
		fmt.Fprintf(&b, "  %-26s %5d files  %10s\r\n", s.Label, a.n, humanBytes(a.size))
	}
	if len(per) == 0 {
		b.WriteString("  (no cache files found)\r\n")
	}
	fmt.Fprintf(&b, "  %d other cache folders are empty or not present.\r\n", empty)
	if len(skipped) > 0 {
		fmt.Fprintf(&b, "Skipped, locked by another program (%d):\r\n", len(skipped))
		for i, f := range skipped {
			if i == 40 {
				fmt.Fprintf(&b, "  ... and %d more (see log)\r\n", len(skipped)-40)
				break
			}
			fmt.Fprintf(&b, "  %s\\%s (%s)\r\n", labels[f.Token], f.Rel, humanBytes(f.Size))
		}
		b.WriteString("Tip: close the programs that hold them (browser, Steam overlay), or right-click\r\nShaderSync.exe > Run as administrator, which can copy locked files too.\r\n")
	}
	return b.String()
}

func humanBytes(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.2f GB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.0f KB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d B", n)
}

func stampText(stamp string) string {
	t, err := time.Parse("20060102T150405Z", stamp)
	if err != nil {
		return stamp
	}
	return t.Local().Format("Jan 2 15:04")
}

// Logger writes timestamped lines to a file.
type Logger struct {
	mu   sync.Mutex
	f    *os.File
	Path string
}

func OpenLogger(dir string) *Logger {
	os.MkdirAll(dir, 0o755)
	p := filepath.Join(dir, "shadersync.log")
	if st, err := os.Stat(p); err == nil && st.Size() > 5<<20 {
		os.Rename(p, p+".old")
	}
	f, _ := os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	return &Logger{f: f, Path: p}
}

func (l *Logger) Logf(format string, a ...any) {
	line := time.Now().Format("2006-01-02 15:04:05 ") + strings.TrimSpace(fmt.Sprintf(format, a...)) + "\r\n"
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.f != nil {
		l.f.WriteString(line)
	}
}
