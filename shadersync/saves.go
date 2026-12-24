package main

import (
	"archive/zip"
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
	"time"
)

// Vodka keeps the active saves of the game in <data>\7952987A\saves
// (launcher/src-tauri/SAVES.md; the data folder is "Saves and settings" in the
// launcher's Settings > Launcher > Folders, paths.dataDir). The launcher's own
// backups (saves-backup-*) and everything else in the data folder stay
// local. ShaderSync syncs this one tree as a small archive per version under
// shadersync/saves/<title id>/, separate from the shader cache.

// SavesToken names the saves tree inside a saves archive.
const SavesToken = "saves"

// SavesKeep is how many save versions stay in the bucket.
var SavesKeep = 10

// SavesLocalKeep is how many saves.before-shadersync-* copies stay on the PC.
var SavesLocalKeep = 3

// savesBackupPrefix names the copy of the local saves made before a restore.
const savesBackupPrefix = "saves.before-shadersync-"

// SavesDir is the active saves folder for the settings target.
func SavesDir(t SettingsTarget) string {
	cfg, _ := os.ReadFile(t.Config)
	d := vodkaDataDir(cfg, t.DataDir)
	if d == "" {
		return ""
	}
	return filepath.Join(d, VodkaTitleDir, "saves")
}

// savesState survives restarts of the app within one rental session.
type savesState struct {
	// Checked: this session compared the local saves with the cloud copy
	// (restored, already equal, kept the newer local ones, or none in the cloud).
	Checked bool `json:"checked"`
}

func (e *Engine) savesStatePath() string { return filepath.Join(e.StateDir, "saves-state.json") }

func (e *Engine) loadSavesState() savesState {
	var s savesState
	if b, err := os.ReadFile(e.savesStatePath()); err == nil {
		json.Unmarshal(b, &s)
	}
	return s
}

func (e *Engine) saveSavesState(s savesState) {
	b, _ := json.Marshal(s)
	os.MkdirAll(e.StateDir, 0o755)
	writeAtomic(e.savesStatePath(), b)
}

// savesTarget is the saves folder, "" when there is none to sync.
func (e *Engine) savesTarget() string {
	if e.VodkaSettings == nil || e.SavesKey == "" {
		return ""
	}
	t, ok := e.VodkaSettings()
	if !ok {
		return ""
	}
	return SavesDir(t)
}

func scanSaves(dir string, logf func(string, ...any)) []FileRef {
	return Scan([]Source{{Token: SavesToken, Dir: dir}}, logf)
}

// zipManifest reads an archive's manifest from the archive itself.
func zipManifest(path string) (*CloudManifest, error) {
	r, err := zip.OpenReader(path)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	m := &CloudManifest{Archive: filepath.Base(path)}
	for _, f := range r.File {
		if strings.HasPrefix(f.Name, MetaToken+"/") || strings.HasSuffix(f.Name, "/") {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return nil, err
		}
		h := sha256.New()
		_, err = io.Copy(h, rc)
		rc.Close()
		if err != nil {
			return nil, fmt.Errorf("%s: %w", f.Name, err)
		}
		m.Files = append(m.Files, CloudFile{Path: f.Name, Size: int64(f.UncompressedSize64), SHA256: hex.EncodeToString(h.Sum(nil)), Mod: f.Modified.Unix()})
	}
	return m, nil
}

// savesRunning names a program that may write the saves, "" if none runs.
func (e *Engine) savesRunning() string {
	if exe, running := e.GameRunning(); running {
		return exe
	}
	if e.LauncherRunning != nil {
		if exe, running := e.LauncherRunning(); running {
			return exe
		}
	}
	return ""
}

// RestoreSaves brings the cloud saves to this PC unless the local ones are
// newer. It returns a sentence for the restore message, "" if none.
func (e *Engine) RestoreSaves() string {
	dir := e.savesTarget()
	if dir == "" {
		return ""
	}
	if exe := e.savesRunning(); exe != "" {
		e.Logf("saves not restored: %s is running", exe)
		e.partRestore("Saves", "skipped, "+exe+" was running")
		return "Saves were not restored because " + exe + " is running. Close it and press Restore."
	}
	st := e.loadSavesState()
	versions, err := e.versionsOf(e.SavesKey)
	if err != nil {
		e.Logf("saves not restored: %v", err)
		return "Saves could not be read from the cloud (see log)."
	}
	local := scanSaves(dir, e.Logf)
	if len(versions) == 0 {
		e.Logf("no saves in the cloud yet (%d local files); they are uploaded with the next backup", len(local))
		st.Checked = true
		e.saveSavesState(st)
		e.partRestore("Saves", "none in the cloud yet")
		return ""
	}
	v := versions[0]
	zipPath, cleanup, err := e.tempFile("saves.zip")
	if err != nil {
		e.Logf("saves: %v", err)
		return "Saves were not restored (see log)."
	}
	defer cleanup()
	if err := e.Store.Get(v.Key, zipPath, v.Size, nil); err != nil {
		e.Logf("saves not restored: download of %s failed: %v", v.Key, err)
		return "Saves could not be downloaded, the local saves were not changed."
	}
	if _, err := VerifyZip(zipPath); err != nil {
		e.Logf("saves not restored: %s is damaged: %v", v.Key, err)
		return "The cloud saves archive is damaged, the local saves were not changed."
	}
	cloud, err := zipManifest(zipPath)
	if err != nil {
		e.Logf("saves not restored: %v", err)
		return "The cloud saves archive is damaged, the local saves were not changed."
	}
	if _, failed := e.hashes().Fill(local, nil); len(failed) > 0 {
		e.Logf("saves not restored: %d local save files could not be read", len(failed))
		return "Some local save files could not be read, so nothing was changed."
	}
	e.hashes().Save()
	if len(local) > 0 && cloud.Diff(local).Empty() {
		e.Logf("saves already match the cloud copy %s", v.Key)
		st.Checked = true
		e.saveSavesState(st)
		e.partRestore("Saves", "already up to date")
		return ""
	}
	if ln, cn := newestMod(local), cloud.Newest(); len(local) > 0 && ln >= cn {
		e.Logf("local saves (newest %s) are newer than the cloud copy %s (newest %s); kept local, they are uploaded with the next backup",
			time.Unix(ln, 0).Format("2006-01-02 15:04:05"), v.Key, time.Unix(cn, 0).Format("2006-01-02 15:04:05"))
		st.Checked = true
		e.saveSavesState(st)
		e.partRestore("Saves", "kept local (newer)")
		return "Local saves are newer than the cloud copy; kept local."
	}
	n, err := e.swapSaves(dir, zipPath, cloud)
	if err != nil {
		e.Logf("saves not restored: %v", err)
		e.partRestore("Saves", "failed, local saves kept")
		return "Saves could not be restored; the local saves were not changed."
	}
	e.seedHashes(cloud, scanSaves(dir, e.Logf))
	st.Checked = true
	e.saveSavesState(st)
	e.Logf("restored %d save files from %s", n, v.Key)
	e.partRestore("Saves", fmt.Sprintf("restored %d files", n))
	return fmt.Sprintf("Saves restored from %s.", stampText(v.Stamp))
}

// swapSaves unpacks the archive next to the saves folder, checks every file
// against the manifest, then moves the local folder to
// saves.before-shadersync-<time> and the new one into place. If any step
// fails the local folder is left (or put back) as it was.
func (e *Engine) swapSaves(dir, zipPath string, cloud *CloudManifest) (int, error) {
	parent := filepath.Dir(dir)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return 0, err
	}
	staging := dir + ".shadersync-new"
	os.RemoveAll(staging)
	defer os.RemoveAll(staging)
	res, err := Extract(zipPath, map[string]string{SavesToken: staging}, nil, e.Logf)
	if err != nil {
		return 0, err
	}
	staged := scanSaves(staging, e.Logf)
	for i := range staged {
		s, err := fileSHA256(staged[i].Abs)
		if err != nil {
			return 0, err
		}
		staged[i].Sum = s
	}
	if res.Skipped > 0 || !cloud.Diff(staged).Empty() {
		return 0, fmt.Errorf("the unpacked saves do not match the archive (%d skipped)", res.Skipped)
	}
	backup := ""
	if _, err := os.Stat(dir); err == nil {
		backup = filepath.Join(parent, savesBackupPrefix+time.Now().Format("20060102-150405"))
		if err := os.Rename(dir, backup); err != nil {
			return 0, fmt.Errorf("could not move the local saves aside: %w", err)
		}
		e.Logf("local saves kept as %s", backup)
	}
	if err := os.Rename(staging, dir); err != nil {
		if backup != "" {
			if err2 := os.Rename(backup, dir); err2 != nil {
				return 0, fmt.Errorf("%v; the local saves are in %s (%v)", err, backup, err2)
			}
		}
		return 0, err
	}
	pruneSaveCopies(parent, SavesLocalKeep, e.Logf)
	return res.Restored, nil
}

// pruneSaveCopies keeps the newest keep saves.before-shadersync-* folders.
func pruneSaveCopies(parent string, keep int, logf func(string, ...any)) {
	ents, err := os.ReadDir(parent)
	if err != nil {
		return
	}
	var names []string
	for _, d := range ents {
		if d.IsDir() && strings.HasPrefix(d.Name(), savesBackupPrefix) {
			names = append(names, d.Name())
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(names)))
	for i, n := range names {
		if i >= keep {
			if err := os.RemoveAll(filepath.Join(parent, n)); err != nil {
				logf("could not delete %s: %v", n, err)
			} else {
				logf("deleted old local copy %s", n)
			}
		}
	}
}

// BackupSaves uploads the saves when they differ from the newest cloud copy.
// Without force it uploads only after this session compared them with the
// cloud, and never saves older than the cloud's. It returns a sentence for
// the backup message, "" if none.
func (e *Engine) BackupSaves(force bool) string {
	dir := e.savesTarget()
	if dir == "" {
		return ""
	}
	files := scanSaves(dir, e.Logf)
	if len(files) == 0 {
		e.Logf("no save files in %s", dir)
		return ""
	}
	if _, failed := e.hashes().Fill(files, nil); len(failed) > 0 {
		e.Logf("saves not uploaded: %d save files could not be read", len(failed))
		return "Saves were not uploaded: some files could not be read (see log)."
	}
	e.hashes().Save()
	versions, err := e.versionsOf(e.SavesKey)
	if err != nil {
		e.Logf("saves not uploaded: %v", err)
		return "Saves were not uploaded: the cloud could not be reached."
	}
	var cloud *CloudManifest
	if len(versions) > 0 {
		if cloud, err = e.savesManifest(versions[0]); err != nil {
			e.Logf("saves not uploaded: %v", err)
			return "Saves were not uploaded: the cloud copy could not be read."
		}
	}
	if cloud != nil {
		d := cloud.Diff(files)
		if d.Empty() {
			e.Logf("Saves unchanged, nothing to upload")
			e.partUpload("Saves", "unchanged")
			return ""
		}
		// unchecked saves go up only when strictly newer: the cloud keeps the older versions
		if !force && !e.loadSavesState().Checked && newestMod(files) <= cloud.Newest() {
			e.Logf("saves not uploaded: this session did not restore the cloud saves first (Back up now uploads them)")
			return ""
		}
		if !force && newestMod(files) < cloud.Newest() {
			e.Logf("saves not uploaded: the cloud copy is newer (%s) than these (%s)",
				time.Unix(cloud.Newest(), 0).Format("2006-01-02 15:04:05"), time.Unix(newestMod(files), 0).Format("2006-01-02 15:04:05"))
			return "Saves were not uploaded: the cloud copy is newer. Back up now uploads them anyway."
		}
		e.Logf("saves changed since the cloud copy: %s", d.Text(20))
	}
	zipPath, cleanup, err := e.tempFile("saves.zip")
	if err != nil {
		e.Logf("saves: %v", err)
		return ""
	}
	defer cleanup()
	written, skipped, err := WriteZip(zipPath, files, nil, e.Logf)
	if err == nil && len(skipped) > 0 {
		err = fmt.Errorf("%d save files could not be read", len(skipped))
	}
	if err == nil {
		_, err = VerifyZip(zipPath)
	}
	st, serr := os.Stat(zipPath)
	if err == nil {
		err = serr
	}
	if err != nil {
		e.Logf("saves not uploaded: %v", err)
		return "Saves were not uploaded (see log)."
	}
	key := ObjectKey(e.SavesKey, time.Now(), Fingerprint(written))
	if err := e.Store.Put(key, zipPath, nil); err != nil {
		e.Logf("saves not uploaded: %v", err)
		return "Saves could not be uploaded; the cloud copy was not changed."
	}
	if err := e.putManifest(key, written); err != nil {
		e.Logf("could not upload the manifest of %s: %v", key, err)
	}
	st2 := e.loadSavesState()
	st2.Checked = true
	e.saveSavesState(st2)
	e.Logf("uploaded %d save files (%s) as %s", len(written), humanBytes(st.Size()), key)
	e.partUpload("Saves", fmt.Sprintf("uploaded %d files", len(written)))
	if err := e.checkUploaded(key, st.Size()); err != nil {
		e.Logf("kept the older save versions: %v", err)
	} else if all, err := e.versionsOf(e.SavesKey); err == nil && len(all) > SavesKeep {
		for _, v := range all[SavesKeep:] {
			if err := e.delVersion(v.Key); err != nil {
				e.Logf("could not delete old save version %s: %v", v.Key, err)
			} else {
				e.Logf("deleted old save version %s", v.Key)
			}
		}
	}
	return fmt.Sprintf("Saves uploaded (%d files).", len(written))
}

// savesManifest is the manifest of a save version, from the bucket or, when
// it has none, from the archive itself.
func (e *Engine) savesManifest(v Version) (*CloudManifest, error) {
	if m, err := e.cloudManifest(v.Key); err != nil || m != nil {
		return m, err
	}
	zipPath, cleanup, err := e.tempFile("saves.zip")
	if err != nil {
		return nil, err
	}
	defer cleanup()
	if err := e.Store.Get(v.Key, zipPath, v.Size, nil); err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return zipManifest(zipPath)
}
