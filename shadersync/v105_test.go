package main

import (
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// hideStore uploads but does not list what it uploaded, like a bucket where
// the new object never arrived.
type hideStore struct {
	*memStore
	hide string
}

func (h *hideStore) Put(key, file string, p func(int64, int64)) error {
	if strings.HasSuffix(key, ".zip") { // the archive, not its manifest
		h.hide = key
	}
	return h.memStore.Put(key, file, p)
}

func (h *hideStore) List(prefix string) ([]Object, error) {
	all, err := h.memStore.List(prefix)
	var out []Object
	for _, o := range all {
		if o.Key != h.hide {
			out = append(out, o)
		}
	}
	return out, err
}

// The old backup is deleted only after the new one is listed at full size.
func TestKeepOneAfterVerify(t *testing.T) {
	if Keep != 1 {
		t.Fatal("Keep", Keep)
	}
	key := "NVIDIA-GeForce-RTX-4060/617.42/vodka-0.9.2"
	mem := &memStore{objs: map[string][]byte{}}
	env := fakeEnv(t.TempDir())
	write(t, filepath.Join(env.LocalAppData, `NVIDIA\DXCache\a.nvph`), "a")
	e := newEngine(t, mem, env, key)
	if _, err := e.Backup(true); err != nil {
		t.Fatal(err)
	}
	first, _ := e.Versions()

	// the second upload is not listed afterwards: the first stays
	time.Sleep(1100 * time.Millisecond)
	write(t, filepath.Join(env.LocalAppData, `NVIDIA\DXCache\b.nvph`), "b")
	e.Store = &hideStore{memStore: mem}
	if _, err := e.Backup(true); err != nil {
		t.Fatal(err)
	}
	if _, ok := mem.objs[first[0].Key]; !ok {
		t.Fatal("old backup deleted although the new one could not be checked")
	}

	// a checked upload replaces every older one
	time.Sleep(1100 * time.Millisecond)
	write(t, filepath.Join(env.LocalAppData, `NVIDIA\DXCache\c.nvph`), "c")
	e.Store = mem
	if _, err := e.Backup(true); err != nil {
		t.Fatal(err)
	}
	if v, _ := e.Versions(); len(v) != 1 || v[0].Key == first[0].Key {
		t.Fatalf("want only the newest backup: %+v", v)
	}
}

type fakeUploads struct {
	list    []Upload
	aborted []string
}

func (f *fakeUploads) ListUploads(prefix string) ([]Upload, error) { return f.list, nil }
func (f *fakeUploads) AbortUpload(key, id string) error {
	f.aborted = append(f.aborted, key+"#"+id)
	return nil
}

func TestAbortStale(t *testing.T) {
	now := time.Now()
	f := &fakeUploads{list: []Upload{
		{Key: "shadersync/k/old.zip", ID: "1", Initiated: now.Add(-30 * time.Hour)},
		{Key: "shadersync/k/running.zip", ID: "2", Initiated: now.Add(-2 * time.Hour)},
		{Key: "saves/other.zip", ID: "3", Initiated: now.Add(-90 * time.Hour)},
		{Key: "shadersync/k/nodate.zip", ID: "4"},
	}}
	n, err := AbortStale(f, Prefix, now.Add(-StaleUpload), func(string, ...any) {})
	if err != nil || n != 1 || len(f.aborted) != 1 || f.aborted[0] != "shadersync/k/old.zip#1" {
		t.Fatal(n, err, f.aborted)
	}
}

// slowStore holds an upload until released, so a second press finds the
// engine busy.
type slowStore struct {
	*memStore
	started, release chan struct{}
	once             sync.Once
}

func (s *slowStore) Put(key, file string, p func(int64, int64)) error {
	s.once.Do(func() { close(s.started) })
	<-s.release
	return s.memStore.Put(key, file, p)
}

func TestBusyNamesTheRunningJob(t *testing.T) {
	env := fakeEnv(t.TempDir())
	write(t, filepath.Join(env.LocalAppData, `NVIDIA\DXCache\a.nvph`), "a")
	s := &slowStore{memStore: &memStore{objs: map[string][]byte{}}, started: make(chan struct{}), release: make(chan struct{})}
	e := newEngine(t, s, env, "K/1")
	done := make(chan error)
	go func() { _, err := e.Backup(true); done <- err }()
	<-s.started
	if !e.Busy() {
		t.Fatal("not busy during a backup")
	}
	for _, try := range []func() (string, error){e.Restore, func() (string, error) { return e.Backup(true) }} {
		_, err := try()
		var b *BusyError
		if !errors.As(err, &b) || !errors.Is(err, ErrBusy) || err.Error() != "Backup already in progress" {
			t.Fatal(err)
		}
	}
	close(s.release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if e.Busy() {
		t.Fatal("still busy")
	}
	if _, err := e.Restore(); err != nil && strings.Contains(err.Error(), "in progress") {
		t.Fatal(err)
	}
}

func TestBuildID(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "vodka.exe")
	// the stamp straddles the 4 MiB read boundary, after a stray marker
	pad := strings.Repeat("x", 4<<20-20)
	write(t, exe, "MZ VODKA-BUILD-ID:not valid!;"+pad+"VODKA-BUILD-ID:3c0e1f2a9b7d-20261222101500;tail")
	if id := BuildID(exe); id != "3c0e1f2a9b7d-20261222101500" {
		t.Fatalf("%q", id)
	}
	write(t, exe, "MZ no stamp here")
	if id := BuildID(exe); id != "" {
		t.Fatal(id)
	}
	if shortBuild("3c0e1f2a9b7d-20261222101500") != "3c0e1f2a9b7d" || shortBuild("dev") != "dev" {
		t.Fatal(shortBuild("3c0e1f2a9b7d-20261222101500"))
	}
}

func TestLogVersion(t *testing.T) {
	logs := t.TempDir()
	write(t, filepath.Join(logs, "launcher.log"), strings.Join([]string{
		`2026-12-20T00:52:33Z  INFO vodka: vodka build version="0.8.1" build="VODKA-BUILD-ID:aaa-1;"`,
		`2026-12-24T06:52:33Z  INFO vodka: vodka build version="0.9.2" build="VODKA-BUILD-ID:bbb-2;"`,
		`2026-12-24T06:53:00Z  INFO larp_gpu::shader_replace: shader replaced hash="a25e"`,
	}, "\n"))
	write(t, filepath.Join(logs, "notes.txt"), `vodka build version="9.9.9"`)
	if v, from := LogVersion("", logs); v != "0.9.2" || filepath.Base(from) != "launcher.log" {
		t.Fatal(v, from)
	}
	if v, _ := LogVersion("aaa-1", logs); v != "0.8.1" {
		t.Fatal("the line for this build wins:", v)
	}
	if v, _ := LogVersion("ccc-3", logs); v != "" {
		t.Fatal("a log of another build says nothing about this one:", v)
	}
	write(t, filepath.Join(logs, "old.log"), `INFO vodka: vodka build version="0.7.7"`) // no build field
	if v, _ := LogVersion("ccc-3", logs); v != "0.7.7" {
		t.Fatal(v)
	}
}

// FindVodka reads the version from the launcher's log folder and the build
// from vodka.exe when the exe has no version resource (real Vodka 0.9.2).
func TestFindVodkaLogVersion(t *testing.T) {
	noRunning(t)
	e := fullEnv(t.TempDir())
	install := filepath.Join(t.TempDir(), "VODKA")
	exe := filepath.Join(install, "vodka.exe")
	write(t, exe, "MZ\x00VODKA-BUILD-ID:bbb-2;\x00")
	v := FindVodka(e, noEnv, []string{install})
	if v.Build != "bbb-2" || v.Version != "" {
		t.Fatalf("%+v", v)
	}
	write(t, filepath.Join(e.LocalAppData, `app.skuza.vodka\logs\launcher.log`), `INFO vodka: vodka build version="0.9.2" build="VODKA-BUILD-ID:bbb-2;"`)
	if v = FindVodka(e, noEnv, []string{install}); v.Version != "0.9.2" || !strings.HasSuffix(v.VersionFrom, "launcher.log") {
		t.Fatalf("%+v", v)
	}
}

// A gpu/driver/vodka-<v> key with no backup yet restores the gpu/driver one
// (made before the version was read), and the first backup under the new key
// then replaces it.
func TestFallbackKey(t *testing.T) {
	store := &memStore{objs: map[string][]byte{}}
	plain, vodka := "NVIDIA-GeForce-RTX-4060/617.42", "NVIDIA-GeForce-RTX-4060/617.42/vodka-0.9.2"
	a := fakeEnv(t.TempDir())
	write(t, filepath.Join(a.LocalAppData, `NVIDIA\DXCache\a.nvph`), "a")
	ea := newEngine(t, store, a, plain)
	if _, err := ea.Backup(true); err != nil {
		t.Fatal(err)
	}
	old, _ := ea.Versions()

	b := fakeEnv(t.TempDir())
	eb := newEngine(t, store, b, vodka)
	eb.SetKeys(vodka, plain)
	if msg, err := eb.Restore(); err != nil || !strings.HasPrefix(msg, "Restored") {
		t.Fatal(msg, err)
	}
	if read(t, filepath.Join(b.LocalAppData, `NVIDIA\DXCache\a.nvph`)) != "a" {
		t.Fatal("fallback not restored")
	}
	write(t, filepath.Join(b.LocalAppData, `NVIDIA\DXCache\b.nvph`), "b")
	if _, err := eb.Backup(false); err != nil {
		t.Fatal(err)
	}
	if _, ok := store.objs[old[0].Key]; ok {
		t.Fatal("the restored fallback backup should be replaced by the new one")
	}
	if v, _ := eb.Versions(); len(v) != 1 {
		t.Fatal(v)
	}

	// 1.0.10: a verified backup leaves one cache per GPU and driver, so an
	// older one under another key goes too (whether restored or not)
	ec := newEngine(t, store, fakeEnv(t.TempDir()), plain)
	write(t, filepath.Join(ec.Env().LocalAppData, `NVIDIA\DXCache\c.nvph`), "c")
	if _, err := ec.Backup(true); err != nil {
		t.Fatal(err)
	}
	other, _ := ec.Versions()
	ed := newEngine(t, store, fakeEnv(t.TempDir()), vodka)
	ed.SetKeys(vodka, plain)
	write(t, filepath.Join(ed.Env().LocalAppData, `NVIDIA\DXCache\d.nvph`), "d")
	time.Sleep(1100 * time.Millisecond)
	if _, err := ed.Backup(true); err != nil {
		t.Fatal(err)
	}
	if _, ok := store.objs[other[0].Key]; ok {
		t.Fatal("the older gpu/driver backup should be gone after a verified newer one")
	}
}
