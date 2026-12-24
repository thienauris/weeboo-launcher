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

// Keep is how many backups stay in the bucket per cache key. The new archive
// is uploaded and checked before the older one is deleted, so a failed upload
// never leaves the key without a backup.
const Keep = 1

// StaleUpload is how old an unfinished multipart upload must be before it is
// aborted (its parts cost storage but are never seen in a listing).
const StaleUpload = 24 * time.Hour

// GameRunningError refuses a restore or backup while the game runs. Its text is
// shown in the window as is.
type GameRunningError struct{ Exe, Text string }

func (e *GameRunningError) Error() string { return e.Text + " (" + e.Exe + " is running)." }

// ErrBusy means another restore or backup is still running.
var ErrBusy = errors.New("another restore or backup is still running")

// BusyError names the job that is still running; errors.Is(err, ErrBusy) holds.
type BusyError struct{ Job string }

func (e *BusyError) Error() string        { return e.Job + " already in progress" }
func (e *BusyError) Is(target error) bool { return target == ErrBusy }

// Busy reports whether a restore or backup is running.
func (e *Engine) Busy() bool {
	if e.mu.TryLock() {
		e.mu.Unlock()
		return false
	}
	return true
}

// lock takes the engine for job, or says which job holds it.
func (e *Engine) lock(job string) error {
	if !e.mu.TryLock() {
		e.jobMu.Lock()
		defer e.jobMu.Unlock()
		return &BusyError{Job: e.job}
	}
	e.jobMu.Lock()
	e.job = job
	e.jobMu.Unlock()
	return nil
}

// Engine restores and backs up the cache of one GPU/driver key.
type Engine struct {
	Store    Store
	Env      func() Env
	Key      string // CacheKey
	Fallback string // restored from when Key has no backup yet, "" for none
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
	jobMu sync.Mutex
	job   string // the job holding mu, for BusyError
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
func (e *Engine) Versions() ([]Version, error) { return e.versionsOf(e.Key) }

func (e *Engine) versionsOf(key string) ([]Version, error) {
	objs, err := e.Store.List(Prefix + key + "/")
	if err != nil {
		return nil, err
	}
	var v []Version
	for _, o := range objs {
		if k, stamp, fp, ok := ParseObjectKey(o.Key); ok && k == key {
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
	if err := e.lock("Restore"); err != nil {
		return "", err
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
	if len(versions) == 0 && e.Fallback != "" {
		// a backup made before the Vodka version could be read: same GPU and
		// driver, so the driver cache matches; Vodka checks its own entries
		if versions, err = e.versionsOf(e.Fallback); err != nil {
			return "", fmt.Errorf("cannot reach the cloud: %w", err)
		}
		if len(versions) > 0 {
			e.Logf("no backup for %s yet, using the one for %s", e.Key, e.Fallback)
		}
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
	if err := e.lock("Backup"); err != nil {
		return "", err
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
	restoredFrom := e.state.Restored
	e.state.LastFP, e.state.Restored = fp, key
	e.saveState()

	// Only once the new archive is in the bucket at full size are older ones
	// deleted, keeping the newest Keep (the one just uploaded included).
	if err := e.checkUploaded(key, st.Size()); err != nil {
		e.Logf("kept the older backups: %v", err)
	} else if len(versions) >= Keep {
		for _, v := range versions[Keep-1:] {
			if v.Key == key {
				continue
			}
			if err := e.Store.Del(v.Key); err != nil {
				e.Logf("could not delete old backup %s: %v", v.Key, err)
			} else {
				e.Logf("deleted old backup %s", v.Key)
			}
		}
	}
	// the fallback backup this session restored from is now part of the new one
	if k, _, _, ok := ParseObjectKey(restoredFrom); ok && e.Fallback != "" && k == e.Fallback && e.checkUploaded(key, st.Size()) == nil {
		if err := e.Store.Del(restoredFrom); err != nil {
			e.Logf("could not delete old backup %s: %v", restoredFrom, err)
		} else {
			e.Logf("deleted old backup %s (replaced by %s)", restoredFrom, key)
		}
	}
	e.abortStale()
	msg := fmt.Sprintf("Backed up %d cache files (%s compressed).", len(written), humanBytes(st.Size()))
	if len(skipped) > 0 {
		msg += fmt.Sprintf(" %d locked file(s) skipped (listed below).", len(skipped))
	}
	e.Logf("%s", msg)
	return msg, nil
}

// checkUploaded confirms key is listed in the bucket with the size uploaded.
func (e *Engine) checkUploaded(key string, size int64) error {
	objs, err := e.Store.List(key)
	if err != nil {
		return fmt.Errorf("cannot check the upload: %w", err)
	}
	for _, o := range objs {
		if o.Key == key {
			if o.Size != size {
				return fmt.Errorf("uploaded %s is %d bytes in the bucket, %d expected", key, o.Size, size)
			}
			return nil
		}
	}
	return fmt.Errorf("uploaded %s is not listed in the bucket", key)
}

// Uploads is a Store that can list and abort unfinished multipart uploads.
type Uploads interface {
	ListUploads(prefix string) ([]Upload, error)
	AbortUpload(key, id string) error
}

// Upload is an unfinished multipart upload.
type Upload struct {
	Key       string    `xml:"Key"`
	ID        string    `xml:"UploadId"`
	Initiated time.Time `xml:"Initiated"`
}

// abortStale aborts ShaderSync's multipart uploads started more than
// StaleUpload ago (a PC that was shut down mid-upload leaves its parts behind).
func (e *Engine) abortStale() {
	u, ok := e.Store.(Uploads)
	if !ok {
		return
	}
	n, err := AbortStale(u, Prefix, time.Now().Add(-StaleUpload), e.Logf)
	if err != nil {
		e.Logf("could not list unfinished uploads: %v", err)
	} else if n > 0 {
		e.Logf("aborted %d unfinished upload(s) older than %s", n, StaleUpload)
	}
}

// AbortStale aborts the uploads under prefix started before cutoff.
func AbortStale(u Uploads, prefix string, cutoff time.Time, logf func(string, ...any)) (int, error) {
	list, err := u.ListUploads(prefix)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, up := range list {
		if !strings.HasPrefix(up.Key, prefix) || up.Initiated.IsZero() || !up.Initiated.Before(cutoff) {
			continue
		}
		if err := u.AbortUpload(up.Key, up.ID); err != nil {
			logf("could not abort upload %s: %v", up.Key, err)
			continue
		}
		logf("aborted unfinished upload %s from %s", up.Key, up.Initiated.Format(time.RFC3339))
		n++
	}
	return n, nil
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
func (e *Engine) SetKey(key string) { e.SetKeys(key, "") }

// SetKeys sets the cache key and the key restored from when it has no backup
// yet (gpu/driver for a gpu/driver/vodka-<version> key).
func (e *Engine) SetKeys(key, fallback string) {
	e.mu.Lock()
	e.Key, e.Fallback = key, fallback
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
