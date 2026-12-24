package main

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// countStore counts uploads per key prefix.
type countStore struct {
	*memStore
	mu   sync.Mutex
	puts []string
}

func (c *countStore) Put(key, file string, p func(int64, int64)) error {
	c.mu.Lock()
	c.puts = append(c.puts, key)
	c.mu.Unlock()
	return c.memStore.Put(key, file, p)
}

func (c *countStore) count(part string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for _, k := range c.puts {
		if strings.Contains(k, part) && !strings.HasSuffix(k, ".manifest.json") {
			n++
		}
	}
	return n
}

func savesEngine(t *testing.T, store Store, root string) (*Engine, string) {
	tg := vodkaPC(t, root)
	e := settingsEngine(t, store, root, tg)
	e.SavesKey = "saves/" + VodkaTitleDir
	return e, filepath.Join(tg.DataDir, VodkaTitleDir, "saves")
}

func writeAt(t *testing.T, p, body string, at time.Time) {
	write(t, p, body)
	if err := os.Chtimes(p, at, at); err != nil {
		t.Fatal(err)
	}
}

func saveVersions(t *testing.T, s Store) []Version {
	e := &Engine{Store: s}
	v, err := e.versionsOf("saves/" + VodkaTitleDir)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestSavesRoundTripAndUnchanged(t *testing.T) {
	store := &countStore{memStore: &memStore{objs: map[string][]byte{}}}
	ra, rb := t.TempDir(), t.TempDir()
	ea, sa := savesEngine(t, store, ra)
	t0 := time.Date(2026, 12, 24, 18, 16, 0, 0, time.Local)
	writeAt(t, filepath.Join(sa, `0009000000000001\SARC0000\data`), "gone fishing 3%", t0)
	writeAt(t, filepath.Join(sa, `0009000000000001\SARC0001\data`), "autosave", t0.Add(-time.Minute))
	write(t, filepath.Join(filepath.Dir(sa), "settings.ini"), "taa = 0\n")
	write(t, filepath.Join(filepath.Dir(sa), "saves-backup-v1-1\\saves\\x"), "launcher's own backup")

	ea.Restore() // nothing in the cloud
	if msg, err := ea.Backup(false); err != nil || !strings.Contains(msg, "Saves uploaded (2 files)") {
		t.Fatal(msg, err)
	}
	vs := saveVersions(t, store)
	if len(vs) != 1 {
		t.Fatalf("versions: %+v", vs)
	}
	if _, ok := store.objs[ManifestKey(vs[0].Key)]; !ok {
		t.Fatal("no manifest next to the saves archive")
	}
	// touched but not changed: nothing uploaded, for any part
	os.Chtimes(filepath.Join(sa, `0009000000000001\SARC0000\data`), t0, t0)
	puts := len(store.puts)
	if msg, err := ea.Backup(false); err != nil || strings.Contains(msg, "uploaded") {
		t.Fatal(msg, err)
	}
	if len(store.puts) != puts {
		t.Fatalf("unchanged backup uploaded: %v", store.puts[puts:])
	}
	if p := ea.Parts()["Saves"]; !strings.HasSuffix(p.Upload, "unchanged") {
		t.Fatalf("saves status: %+v", p)
	}
	if p := ea.Parts()["Settings"]; !strings.HasSuffix(p.Upload, "unchanged") {
		t.Fatalf("settings status: %+v", p)
	}

	// a new rental with no saves gets them, without the launcher's backups
	eb, sb := savesEngine(t, store, rb)
	if msg, err := eb.Restore(); err != nil || !strings.Contains(msg, "Saves restored") {
		t.Fatal(msg, err)
	}
	if read(t, filepath.Join(sb, `0009000000000001\SARC0000\data`)) != "gone fishing 3%" {
		t.Fatal("save not restored")
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(sb), "saves-backup-v1-1")); err == nil {
		t.Fatal("the launcher's own backups must stay local")
	}
	st, _ := os.Stat(filepath.Join(sb, `0009000000000001\SARC0000\data`))
	if !st.ModTime().Equal(t0) {
		t.Fatal("modified time not restored:", st.ModTime())
	}
	// and an immediate backup there uploads nothing
	if msg, _ := eb.Backup(false); strings.Contains(msg, "Saves uploaded") {
		t.Fatal(msg)
	}
	if p := eb.Parts()["Saves"]; !strings.Contains(p.Restore, "restored 2 files") || !strings.HasSuffix(p.Upload, "unchanged") {
		t.Fatalf("status: %+v", p)
	}
}

func TestSavesNewerLocalKept(t *testing.T) {
	store := &memStore{objs: map[string][]byte{}}
	ra, rb := t.TempDir(), t.TempDir()
	t0 := time.Date(2026, 12, 24, 18, 16, 0, 0, time.Local)
	ea, sa := savesEngine(t, store, ra)
	writeAt(t, filepath.Join(sa, `p\SARC0000\data`), "cloud progress", t0)
	ea.Restore()
	ea.Backup(false)

	eb, sb := savesEngine(t, store, rb)
	writeAt(t, filepath.Join(sb, `p\SARC0000\data`), "newer local progress", t0.Add(time.Hour))
	msg, err := eb.Restore()
	if err != nil || !strings.Contains(msg, "Local saves are newer than the cloud copy; kept local") {
		t.Fatal(msg, err)
	}
	if read(t, filepath.Join(sb, `p\SARC0000\data`)) != "newer local progress" {
		t.Fatal("newer local save replaced")
	}
	if ents, _ := filepath.Glob(filepath.Join(filepath.Dir(sb), savesBackupPrefix+"*")); len(ents) != 0 {
		t.Fatal("nothing should have been moved:", ents)
	}
	// the next (automatic) backup uploads them
	if msg, err := eb.Backup(false); err != nil || !strings.Contains(msg, "Saves uploaded") {
		t.Fatal(msg, err)
	}
	if n := len(saveVersions(t, store)); n != 2 {
		t.Fatal("versions:", n)
	}
}

func TestSavesOlderLocalReplacedWithCopy(t *testing.T) {
	store := &memStore{objs: map[string][]byte{}}
	ra, rb := t.TempDir(), t.TempDir()
	t0 := time.Date(2026, 12, 24, 18, 16, 0, 0, time.Local)
	ea, sa := savesEngine(t, store, ra)
	writeAt(t, filepath.Join(sa, `p\SARC0000\data`), "cloud progress", t0)
	ea.Restore()
	ea.Backup(false)

	eb, sb := savesEngine(t, store, rb)
	parent := filepath.Dir(sb)
	for _, n := range []string{"20261201-000000", "20261202-000000", "20261203-000000"} {
		write(t, filepath.Join(parent, savesBackupPrefix+n, "x"), n)
	}
	writeAt(t, filepath.Join(sb, `p\SARC0000\data`), "old local progress", t0.Add(-24*time.Hour))
	writeAt(t, filepath.Join(sb, `p\SARC0009\data`), "old extra slot", t0.Add(-24*time.Hour))
	if msg, err := eb.Restore(); err != nil || !strings.Contains(msg, "Saves restored") {
		t.Fatal(msg, err)
	}
	if read(t, filepath.Join(sb, `p\SARC0000\data`)) != "cloud progress" {
		t.Fatal("not restored")
	}
	if _, err := os.Stat(filepath.Join(sb, `p\SARC0009`)); err == nil {
		t.Fatal("the restored tree must be the cloud's whole tree")
	}
	copies, _ := filepath.Glob(filepath.Join(parent, savesBackupPrefix+"*"))
	if len(copies) != 3 {
		t.Fatal("keep the last 3 local copies:", copies)
	}
	newest := copies[len(copies)-1]
	if read(t, filepath.Join(newest, `p\SARC0000\data`)) != "old local progress" {
		t.Fatal("the local saves were not kept before the restore")
	}
	if _, err := os.Stat(filepath.Join(parent, savesBackupPrefix+"20261201-000000")); err == nil {
		t.Fatal("the oldest copy should be gone")
	}
}

func TestSavesGuards(t *testing.T) {
	store := &memStore{objs: map[string][]byte{}}
	ra, rb := t.TempDir(), t.TempDir()
	t0 := time.Date(2026, 12, 24, 18, 16, 0, 0, time.Local)
	ea, sa := savesEngine(t, store, ra)
	writeAt(t, filepath.Join(sa, `p\SARC0000\data`), "cloud progress", t0)
	ea.Restore()
	ea.Backup(false)

	eb, sb := savesEngine(t, store, rb)
	writeAt(t, filepath.Join(sb, `p\SARC0000\data`), "old local", t0.Add(-time.Hour))
	// the launcher is open: nothing is restored
	eb.LauncherRunning = func() (string, bool) { return "vodka-launcher.exe", true }
	if msg := eb.RestoreSaves(); !strings.Contains(msg, "vodka-launcher.exe is running") {
		t.Fatal(msg)
	}
	if read(t, filepath.Join(sb, `p\SARC0000\data`)) != "old local" {
		t.Fatal("saves changed while the launcher was open")
	}
	eb.LauncherRunning = nil
	// no restore this session, and older than the cloud: an automatic backup keeps the cloud copy
	eb.BackupSaves(false)
	if n := len(saveVersions(t, store)); n != 1 {
		t.Fatal("older local saves were uploaded:", n)
	}
	// a damaged cloud archive leaves the local saves alone
	v := saveVersions(t, store)[0]
	store.objs[v.Key] = []byte("PK not a zip")
	if msg := eb.RestoreSaves(); !strings.Contains(msg, "not changed") {
		t.Fatal(msg)
	}
	if read(t, filepath.Join(sb, `p\SARC0000\data`)) != "old local" {
		t.Fatal("local saves changed by a failed restore")
	}
	if ents, _ := filepath.Glob(filepath.Join(filepath.Dir(sb), "saves.*")); len(ents) != 0 {
		t.Fatal("left behind:", ents)
	}
}

func TestSavesKeepTen(t *testing.T) {
	store := &memStore{objs: map[string][]byte{}}
	r := t.TempDir()
	e, s := savesEngine(t, store, r)
	e.Restore()
	t0 := time.Date(2026, 12, 24, 18, 0, 0, 0, time.Local)
	for i := 0; i < 12; i++ {
		writeAt(t, filepath.Join(s, `p\SARC0000\data`), sprintf("progress %d", i), t0.Add(time.Duration(i)*time.Minute))
		if msg := e.BackupSaves(false); !strings.Contains(msg, "Saves uploaded") {
			t.Fatal(i, msg)
		}
		time.Sleep(1050 * time.Millisecond) // one stamp per second
	}
	vs := saveVersions(t, store)
	if len(vs) != SavesKeep {
		t.Fatalf("want %d versions, got %d", SavesKeep, len(vs))
	}
	manifests := 0
	for k := range store.objs {
		if strings.HasSuffix(k, ".manifest.json") && strings.Contains(k, "/saves/") {
			manifests++
		}
	}
	if manifests != SavesKeep {
		t.Fatal("manifests of deleted versions left behind:", manifests)
	}
}

func TestCacheUnchangedByContent(t *testing.T) {
	store := &countStore{memStore: &memStore{objs: map[string][]byte{}}}
	a, b := fakeEnv(t.TempDir()), fakeEnv(t.TempDir())
	write(t, filepath.Join(a.LocalAppData, `NVIDIA\DXCache\a.nvph`), "aaaa")
	ea := newEngine(t, store, a, "K/1")
	if _, err := ea.Backup(true); err != nil {
		t.Fatal(err)
	}
	eb := newEngine(t, store, b, "K/1")
	if _, err := eb.Restore(); err != nil {
		t.Fatal(err)
	}
	if h := eb.hashes().Known(scanAll(eb.sources(), nolog)[0]); h == "" {
		t.Fatal("restore did not remember the sums from the cloud manifest")
	}
	// rewritten with the same content: the manifest of size and time differs, the content does not
	p := filepath.Join(b.LocalAppData, `NVIDIA\DXCache\a.nvph`)
	write(t, p, "aaaa")
	later := time.Now().Add(time.Hour)
	os.Chtimes(p, later, later)
	before := store.count("/K/1/")
	msg, err := eb.Backup(false)
	if err != nil || msg != "Shader cache unchanged (same content as the cloud copy), nothing to upload." {
		t.Fatal(msg, err)
	}
	if store.count("/K/1/") != before {
		t.Fatal("unchanged cache uploaded")
	}
	// a real change uploads, and the log names it
	write(t, p, "bbbb")
	os.Chtimes(p, later.Add(time.Hour), later.Add(time.Hour))
	if msg, err := eb.Backup(false); err != nil || !strings.HasPrefix(msg, "Backed up") {
		t.Fatal(msg, err)
	}
	if p := eb.Parts()["Shader cache"]; !strings.Contains(p.Upload, "uploaded 1 files") {
		t.Fatalf("status: %+v", p)
	}
}
