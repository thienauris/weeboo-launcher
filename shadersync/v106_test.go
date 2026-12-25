package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func TestGameTracker(t *testing.T) {
	SetGameExes([]string{"vodka.exe"})
	defer SetGameExes(nil)
	var tr GameTracker
	noPath := func(uint32) string { return "" }
	// the launcher alone is not the game
	ps := []proc{{1, 0, "explorer.exe"}, {10, 1, "vodka-launcher.exe"}}
	if _, run := tr.Scan(ps, nil, noPath); run {
		t.Fatal("launcher alone")
	}
	// vodka.exe starts a child, then exits: the child keeps the session alive
	ps = append(ps, proc{20, 10, "vodka.exe"}, proc{30, 20, "crashpad.exe"}, proc{31, 30, "helper.exe"})
	if n, run := tr.Scan(ps, nil, noPath); !run || n != "vodka.exe" {
		t.Fatal(n, run)
	}
	ps = []proc{{1, 0, "explorer.exe"}, {10, 1, "vodka-launcher.exe"}, {30, 20, "crashpad.exe"}, {31, 30, "helper.exe"}}
	if n, run := tr.Scan(ps, nil, noPath); !run || n != "crashpad.exe" {
		t.Fatal("descendants after vodka.exe exited:", n, run)
	}
	// a pid reused by another program is not the game
	ps = []proc{{1, 0, "explorer.exe"}, {30, 1, "notepad.exe"}}
	if n, run := tr.Scan(ps, nil, noPath); run {
		t.Fatal("reused pid:", n)
	}
	// any process under the game folder counts
	game := `G:\Games\GTA VI\GTA6 CYBERLEEK`
	path := func(pid uint32) string {
		if pid == 40 {
			return game + `\bin\GTA6.exe`
		}
		return `C:\Windows\explorer.exe`
	}
	ps = []proc{{1, 0, "explorer.exe"}, {40, 1, "GTA6.exe"}}
	if n, run := tr.Scan(ps, []string{game}, path); !run || n != "GTA6.exe" {
		t.Fatal(n, run)
	}
	var fresh GameTracker
	if _, run := fresh.Scan(ps, []string{`G:\Games\GTA VI\GTA6`}, path); run {
		t.Fatal("a folder with the same start is not the game folder")
	}
}

func TestSession(t *testing.T) {
	s := Session{Quiet: 60 * time.Second, MinPlay: 2 * time.Minute}
	t0 := time.Date(2026, 12, 24, 17, 0, 0, 0, time.Local)
	at := func(sec int) time.Time { return t0.Add(time.Duration(sec) * time.Second) }
	if s.Tick(false, "", time.Time{}, at(0)) != SessionNone {
		t.Fatal("idle")
	}
	// a launcher probe of vodka.exe: 9 s, then gone
	if s.Tick(true, "vodka.exe", time.Time{}, at(3)) != SessionStarted || s.Tick(true, "vodka.exe", time.Time{}, at(12)) != SessionNone {
		t.Fatal("start")
	}
	if s.Tick(false, "", time.Time{}, at(15)) != SessionClosing || s.Tick(false, "", time.Time{}, at(40)) != SessionNone {
		t.Fatal("closing")
	}
	if ev := s.Tick(false, "", time.Time{}, at(75)); ev != SessionShort {
		t.Fatal("a 9 s run is not a game session:", ev)
	}
	// a real session with a restart gap shorter than the quiet time
	s.Tick(true, "vodka.exe", time.Time{}, at(100))
	s.Tick(true, "vodka.exe", time.Time{}, at(400))
	if s.Tick(false, "", time.Time{}, at(403)) != SessionClosing {
		t.Fatal("closing")
	}
	if s.Tick(true, "vodka.exe", time.Time{}, at(430)) != SessionNone { // came back within 60 s
		t.Fatal("restart inside the quiet time continues the session")
	}
	s.Tick(true, "vodka.exe", time.Time{}, at(1300))
	s.Tick(false, "", time.Time{}, at(1303))
	if s.Tick(false, "", time.Time{}, at(1350)) != SessionNone {
		t.Fatal("not yet 60 s")
	}
	if s.Tick(false, "", time.Time{}, at(1361)) != SessionEnded || s.Played() != 1200*time.Second || s.LastSeen() != at(1300) {
		t.Fatal("ended", s.Played(), s.LastSeen())
	}
}

// A restore immediately followed by a backup with nothing touched is a no-op,
// and a small change uploads the whole archive and logs what changed.
func TestManifestAfterRestore(t *testing.T) {
	store := &memStore{objs: map[string][]byte{}}
	a := fakeEnv(t.TempDir())
	write(t, filepath.Join(a.LocalAppData, `NVIDIA\DXCache\a.nvph`), "a")
	write(t, filepath.Join(a.LocalAppData, `NVIDIA\DXCache\b.nvph`), "b")
	ea := newEngine(t, store, a, "K/1")
	if _, err := ea.Backup(true); err != nil {
		t.Fatal(err)
	}

	b := fakeEnv(t.TempDir())
	var logs []string
	eb := newEngine(t, store, b, "K/1")
	eb.Logf = func(f string, x ...any) { logs = append(logs, strings.TrimSpace(sprintf(f, x...))) }
	if _, err := eb.Restore(); err != nil {
		t.Fatal(err)
	}
	// restored files carry the archive's modified time
	src, _ := os.Stat(filepath.Join(a.LocalAppData, `NVIDIA\DXCache\a.nvph`))
	dst, _ := os.Stat(filepath.Join(b.LocalAppData, `NVIDIA\DXCache\a.nvph`))
	if src.ModTime().Unix() != dst.ModTime().Unix() {
		t.Fatal("mtime not kept", src.ModTime(), dst.ModTime())
	}
	if msg, err := eb.Backup(true); err != nil || msg != "Shader cache unchanged since restore, nothing to upload." {
		t.Fatal(msg, err)
	}
	write(t, filepath.Join(b.LocalAppData, `NVIDIA\DXCache\c.nvph`), "new")
	if msg, err := eb.Backup(false); err != nil || !strings.HasPrefix(msg, "Backed up 3 cache files") {
		t.Fatal(msg, err)
	}
	joined := strings.Join(logs, "\n")
	if !strings.Contains(joined, "changed since restore: 1 added, 0 changed, 0 removed") || !strings.Contains(joined, "nvidia-dxcache/c.nvph") {
		t.Fatal(joined)
	}
	if msg, _ := eb.Backup(false); msg != "Shader cache unchanged since the last backup, nothing to upload." {
		t.Fatal(msg)
	}
}

func TestManifestDiff(t *testing.T) {
	now := time.Unix(1700000000, 0)
	f := func(name string, size int64, mod time.Time) FileRef {
		tok, rel, _ := strings.Cut(name, "/")
		return FileRef{Token: tok, Rel: rel, Size: size, Mod: mod}
	}
	m := NewManifest([]FileRef{f("x/a", 1, now), f("x/b", 2, now), f("x/c", 3, now)})
	d := m.Diff([]FileRef{f("x/a", 1, now), f("x/b", 2, now.Add(time.Second)), f("x/d", 4, now)})
	if len(d.Added) != 1 || len(d.Changed) != 1 || len(d.Removed) != 1 || d.ChangedBytes != 6 || d.Empty() {
		t.Fatalf("%+v", d)
	}
	if txt := d.Text(1); !strings.HasPrefix(txt, "1 added, 1 changed, 1 removed (6 B new or changed)") {
		t.Fatal(txt)
	}
	if !m.Diff([]FileRef{f("X/A", 1, now), f("x/b", 2, now), f("x/c", 3, now)}).Empty() {
		t.Fatal("names are case-insensitive on Windows")
	}
}

// Restored files get their creation time back (Vodka lists DXCache files by it).
func TestCreationTimeKept(t *testing.T) {
	store := &memStore{objs: map[string][]byte{}}
	a := fakeEnv(t.TempDir())
	p := filepath.Join(a.LocalAppData, `NVIDIA\DXCache\408da93abc.nvph`)
	write(t, p, "x")
	old := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	ft := syscall.NsecToFiletime(old.UnixNano())
	if err := setCreated(p, int64(ft.HighDateTime)<<32|int64(ft.LowDateTime)); err != nil {
		t.Fatal(err)
	}
	ea := newEngine(t, store, a, "K/1")
	if _, err := ea.Backup(true); err != nil {
		t.Fatal(err)
	}
	b := fakeEnv(t.TempDir())
	if _, err := newEngine(t, store, b, "K/1").Restore(); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(filepath.Join(b.LocalAppData, `NVIDIA\DXCache\408da93abc.nvph`))
	if err != nil {
		t.Fatal(err)
	}
	got := time.Unix(0, st.Sys().(*syscall.Win32FileAttributeData).CreationTime.Nanoseconds())
	if !got.Equal(old) {
		t.Fatal("creation time", got, "want", old)
	}
}

// ctxStore uploads slowly and stops when its context is cancelled.
type ctxStore struct {
	*memStore
	cancelled atomic.Bool
}

func (c *ctxStore) PutCtx(ctx context.Context, key, file string, p func(int64, int64)) error {
	select {
	case <-ctx.Done():
		c.cancelled.Store(true)
		return ctx.Err()
	case <-time.After(5 * time.Second):
		return c.memStore.Put(key, file, p)
	}
}

func TestUploadStopsWhenGameStarts(t *testing.T) {
	defer func(d time.Duration) { GamePoll = d }(GamePoll)
	GamePoll = 50 * time.Millisecond
	env := fakeEnv(t.TempDir())
	write(t, filepath.Join(env.LocalAppData, `NVIDIA\DXCache\a.nvph`), "a")
	s := &ctxStore{memStore: &memStore{objs: map[string][]byte{}}}
	e := newEngine(t, s, env, "K/1")
	var calls atomic.Int32
	e.GameRunning = func() (string, bool) {
		if calls.Add(1) > 2 { // free at the start and after packing, running during the upload
			return "vodka.exe", true
		}
		return "", false
	}
	_, err := e.Backup(true)
	var gr *GameRunningError
	if !asGameRunning(err, &gr) || gr.Exe != "vodka.exe" || !s.cancelled.Load() || len(s.objs) != 0 {
		t.Fatal(err, s.cancelled.Load(), len(s.objs))
	}
}

// After the first rental stored gpu/driver/vodka-build-<commit>, the next one
// that reads the version restores it under gpu/driver/vodka-0.9.2.
func TestFamilyFallback(t *testing.T) {
	store := &memStore{objs: map[string][]byte{}}
	plain := "NVIDIA-GeForce-RTX-4060/617.42"
	a := fakeEnv(t.TempDir())
	write(t, filepath.Join(a.LocalAppData, `NVIDIA\DXCache\a.nvph`), "a")
	ea := newEngine(t, store, a, plain+"/vodka-build-3c0e1f2a9b7d")
	if _, err := ea.Backup(true); err != nil {
		t.Fatal(err)
	}
	b := fakeEnv(t.TempDir())
	eb := newEngine(t, store, b, plain+"/vodka-0.9.2")
	eb.SetKeys(plain+"/vodka-0.9.2", plain)
	if msg, err := eb.Restore(); err != nil || !strings.HasPrefix(msg, "Restored") {
		t.Fatal(msg, err)
	}
	write(t, filepath.Join(b.LocalAppData, `NVIDIA\DXCache\b.nvph`), "b")
	if _, err := eb.Backup(false); err != nil {
		t.Fatal(err)
	}
	var all []Object
	objs, _ := store.List(Prefix)
	for _, o := range objs {
		if strings.HasSuffix(o.Key, ".zip") {
			all = append(all, o)
		} else if !strings.HasSuffix(o.Key, ".manifest.json") || !strings.Contains(o.Key, "/vodka-0.9.2/") {
			t.Fatalf("left behind: %s", o.Key)
		}
	}
	if len(all) != 1 || !strings.Contains(all[0].Key, "/vodka-0.9.2/") {
		t.Fatalf("want only the vodka-0.9.2 backup: %+v", all)
	}
}

func sprintf(f string, a ...any) string { return fmt.Sprintf(f, a...) }

func asGameRunning(err error, gr **GameRunningError) bool { return errors.As(err, gr) }
