package main

import (
	"context"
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
	// VodkaSettings says where the Vodka launcher's settings live; false when
	// the Vodka profile is off. SettingsKey is their object in the bucket.
	VodkaSettings   func() (SettingsTarget, bool)
	SettingsKey     string
	LauncherRunning func() (string, bool)
	settingsChanged bool
	// SavesKey is the cache key of the saves archives ("saves/<title id>"), "" for none.
	SavesKey string
	// OnParts gets the status of each part (Shader cache, Settings, Saves) when one changes.
	OnParts func(map[string]PartStatus)

	hashOnce  sync.Once
	hashCache *HashCache
	partsMu   sync.Mutex
	parts     map[string]PartStatus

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
	LastWhat  string `json:"lastWhat"`        // "restore" or "the last backup", for messages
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

// familyVersions lists the backups of the fallback key and of every other key
// below it (gpu/driver and gpu/driver/vodka-*), except this key, newest first.
func (e *Engine) familyVersions() ([]Version, error) {
	objs, err := e.Store.List(Prefix + e.Fallback + "/")
	if err != nil {
		return nil, err
	}
	var v []Version
	for _, o := range objs {
		if k, stamp, fp, ok := ParseObjectKey(o.Key); ok && e.inFamily(k) {
			v = append(v, Version{Key: o.Key, Stamp: stamp, FP: fp, Size: o.Size})
		}
	}
	SortVersions(v)
	return v, nil
}

// allVersions lists every backup for this GPU and driver, newest first: this
// key's and, with a fallback, those of every key below it (gpu/driver and
// gpu/driver/vodka-*). The Vodka version is read differently on some PCs
// (0.9.1 on one rental, 0.9.2 on another), so a newer cache can sit under
// another key; the driver cache only needs the GPU and driver to match, and
// Vodka checks its own entries.
func (e *Engine) allVersions() ([]Version, error) {
	own, err := e.Versions()
	if err != nil || e.Fallback == "" {
		return own, err
	}
	fam, err := e.familyVersions()
	if err != nil {
		return nil, err
	}
	all := append(own, fam...)
	SortVersions(all)
	return all, nil
}

// inFamily reports whether cache key k is the fallback key or below it, and not this key.
func (e *Engine) inFamily(k string) bool {
	return e.Fallback != "" && k != e.Key && (k == e.Fallback || strings.HasPrefix(k, e.Fallback+"/"))
}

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
	e.settingsChanged = false
	var notes []string
	if n := e.RestoreSettings(); n != "" {
		notes = append(notes, n)
	}
	if n := e.RestoreSaves(); n != "" {
		notes = append(notes, n)
	}
	msg, err := e.restoreCache()
	return joinNotes(msg, notes, err)
}

// joinNotes adds the settings and saves sentences to the cache's message.
func joinNotes(msg string, notes []string, err error) (string, error) {
	if len(notes) == 0 {
		return msg, err
	}
	if err != nil {
		return "", fmt.Errorf("%w. %s", err, strings.Join(notes, " "))
	}
	return strings.TrimSpace(msg + " " + strings.Join(notes, " ")), nil
}

func (e *Engine) restoreCache() (string, error) {
	versions, err := e.allVersions()
	if err != nil {
		return "", fmt.Errorf("cannot reach the cloud: %w", err)
	}
	if len(versions) > 0 {
		if from, _, _, _ := ParseObjectKey(versions[0].Key); from != e.Key {
			e.Logf("the newest cache for this GPU and driver is under %s (%s), not %s: restoring it. The next backup is stored under %s and replaces it.", from, stampText(versions[0].Stamp), e.Key, e.Key)
		}
	}
	if len(versions) == 0 {
		e.partRestore("Shader cache", "none in the cloud yet")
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
	t0 := time.Now()
	if err := e.Store.Get(v.Key, zipPath, v.Size, func(d, t int64) { e.progress("Downloading", d, t) }); err != nil {
		return "", err
	}
	dl := time.Since(t0)
	e.Logf("downloaded in %s (%s)", dl.Round(time.Second), rateText(v.Size, dl))
	// one pass: every entry is checked and staged, then swapped in only if all were intact
	srcs := e.sources()
	t1 := time.Now()
	res, err := Extract(zipPath, targets(srcs), func(d, t int64) { e.progress("Unpacking", d, t) }, e.Logf)
	if err != nil {
		return "", fmt.Errorf("downloaded archive: %w", err)
	}
	ex := time.Since(t1)
	e.Logf("unpacked %d files in %s (download %s, unpack %s)", res.Restored, ex.Round(time.Second), dl.Round(time.Second), ex.Round(time.Second))
	after := scanAll(srcs, e.Logf)
	if m, err := e.cloudManifest(v.Key); err != nil {
		e.Logf("cache manifest: %v", err)
	} else {
		e.seedHashes(m, after)
	}
	e.partRestore("Shader cache", "restored "+nFiles(res.Restored))
	e.state.Restored = v.Key
	e.state.LastFP = Fingerprint(after)
	e.state.LastWhat = "restore"
	e.saveState()
	e.saveManifest(after)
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
	var notes []string
	if n := e.BackupSettings(force); n != "" {
		notes = append(notes, n)
	}
	if n := e.BackupSaves(force); n != "" {
		notes = append(notes, n)
	}
	msg, err := e.backupCache(force)
	if err == nil && (strings.Contains(msg, "unchanged") || strings.Contains(msg, "exact cache")) {
		e.partUpload("Shader cache", "unchanged")
	}
	return joinNotes(msg, notes, err)
}

func (e *Engine) backupCache(force bool) (string, error) {
	srcs := e.sources()
	files := scanAll(srcs, e.Logf)
	e.report(Summary(srcs, files, nil))
	if len(files) == 0 {
		return "No shader cache files found, nothing to back up.", nil
	}
	fp := Fingerprint(files)
	since := "the last restore or backup"
	if e.state.LastWhat != "" {
		since = e.state.LastWhat
	}
	if m := e.loadManifest(); m != nil {
		d := m.Diff(files)
		if d.Empty() {
			return "Shader cache unchanged since " + since + ", nothing to upload.", nil
		}
		e.Logf("changed since %s: %s", since, d.Text(20))
	} else if fp == e.state.LastFP {
		return "Shader cache unchanged since " + since + ", nothing to upload.", nil
	}
	versions, err := e.allVersions() // the newest of every key of this GPU and driver
	if err != nil {
		return "", fmt.Errorf("cannot reach the cloud: %w", err)
	}
	superset := false // the local cache holds every file of the cloud copy
	if len(versions) > 0 {
		// the content decides: files touched but not changed are not uploaded again
		if m, err := e.cloudManifest(versions[0].Key); err != nil {
			e.Logf("cache manifest: %v", err)
		} else if m != nil {
			hashed, failed := e.hashes().Fill(files, func(d, t int64) { e.progress("Comparing", d, t) })
			e.hashes().Save()
			d := m.Diff(files)
			superset = len(d.Removed) == 0
			if len(failed) == 0 && d.Empty() {
				e.state.LastFP, e.state.Restored, e.state.LastWhat = fp, versions[0].Key, "the last backup"
				e.saveState()
				e.saveManifest(files)
				return "Shader cache unchanged (same content as the cloud copy), nothing to upload.", nil
			}
			e.Logf("compared with the cloud copy (%d files read, %d unreadable): %s", hashed, len(failed), d.Text(20))
		}
	}
	if len(versions) > 0 && versions[0].FP == fp {
		e.state.LastFP, e.state.Restored, e.state.LastWhat = fp, versions[0].Key, "the last backup"
		e.saveState()
		e.saveManifest(files)
		return "The cloud already has this exact cache, nothing uploaded.", nil
	}
	if !force && len(versions) > 0 && e.state.Restored == "" && superset {
		e.Logf("this session did not restore the cloud cache, but the local cache holds every file of the cloud copy: uploading")
	} else if !force && len(versions) > 0 && e.state.Restored == "" {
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
	if exe, running := e.GameRunning(); running { // packing can take minutes
		return "", &GameRunningError{exe, GameStartedText}
	}
	key := ObjectKey(e.Key, time.Now(), fp)
	e.Logf("uploading %s (%s)", key, humanBytes(st.Size()))
	if exe, err := e.upload(key, zipPath); exe != "" {
		e.Logf("upload stopped: %s started", exe)
		return "", &GameRunningError{exe, GameStartedText}
	} else if err != nil {
		return "", fmt.Errorf("upload failed, the cloud copy was not changed: %w", err)
	}
	for _, f := range written {
		e.hashes().Put(f, f.Sum)
	}
	e.hashes().Save()
	if err := e.putManifest(key, written); err != nil {
		e.Logf("could not upload the manifest of %s: %v", key, err)
	}
	e.partUpload("Shader cache", "uploaded "+nFiles(len(written)))
	// the whole scan, so a file that stays locked does not count as new next time
	e.state.LastFP, e.state.Restored, e.state.LastWhat = fp, key, "the last backup"
	e.saveState()
	e.saveManifest(files)

	// Only once the new archive is in the bucket at full size are older ones
	// deleted: every other backup of this GPU and driver, under any key.
	if err := e.checkUploaded(key, st.Size()); err != nil {
		e.Logf("kept the older backups: %v", err)
	} else {
		for _, v := range versions {
			if v.Key == key {
				continue
			}
			if err := e.delVersion(v.Key); err != nil {
				e.Logf("could not delete old backup %s: %v", v.Key, err)
			} else if k, _, _, _ := ParseObjectKey(v.Key); k != e.Key {
				e.Logf("deleted older backup %s (another key of this GPU and driver; now stored as %s)", v.Key, key)
			} else {
				e.Logf("deleted old backup %s", v.Key)
			}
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

// GameStartedText explains a backup stopped because the game started.
const GameStartedText = "The game started, so the backup was stopped to keep the connection free for play. It runs again after the game exits"

// CtxPutter is a Store whose upload can be stopped.
type CtxPutter interface {
	PutCtx(ctx context.Context, key, file string, progress func(done, total int64)) error
}

// GamePoll is how often an upload checks whether the game started.
var GamePoll = 5 * time.Second

// upload puts file at key, and stops when the game starts (returning its exe).
func (e *Engine) upload(key, file string) (string, error) {
	progress := func(d, t int64) { e.progress("Uploading", d, t) }
	cp, ok := e.Store.(CtxPutter)
	if !ok {
		return "", e.Store.Put(key, file, progress)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var mu sync.Mutex
	started := ""
	done := make(chan struct{})
	go func() {
		t := time.NewTicker(GamePoll)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-t.C:
				if exe, running := e.GameRunning(); running {
					mu.Lock()
					started = exe
					mu.Unlock()
					cancel()
					return
				}
			}
		}
	}()
	err := cp.PutCtx(ctx, key, file, progress)
	close(done)
	mu.Lock()
	defer mu.Unlock()
	return started, err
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

// rateText is a transfer speed such as "38.6 MB/s".
func rateText(n int64, d time.Duration) string {
	if d <= 0 {
		return "-"
	}
	return fmt.Sprintf("%.1f MB/s", float64(n)/(1<<20)/d.Seconds())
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
