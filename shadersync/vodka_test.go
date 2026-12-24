package main

import (
	"path/filepath"
	"strings"
	"testing"
)

func noEnv(string) string { return "" }

func TestLarpCacheOrder(t *testing.T) {
	e := fullEnv(t.TempDir())
	install := filepath.Join(t.TempDir(), "VODKA")
	exe := filepath.Join(install, "vodka.exe")
	write(t, exe, "MZ")

	// default: %LOCALAPPDATA%\larp\cache
	v := FindVodka(e, noEnv, []string{install})
	if v.Exe != exe || v.CacheDir != filepath.Join(e.LocalAppData, `larp\cache`) || v.CacheHow != "default" || v.DataDir != filepath.Join(e.LocalAppData, `larp\data`) {
		t.Fatalf("%+v", v)
	}
	// a cache folder beside vodka.exe (portable install) wins over the default
	write(t, filepath.Join(install, `cache\shaders\a.bin`), "x")
	v = FindVodka(e, noEnv, []string{install})
	if v.CacheDir != filepath.Join(install, "cache") || v.CacheHow != "beside vodka.exe" {
		t.Fatalf("%+v", v)
	}
	if v.DataDir != filepath.Join(e.LocalAppData, `larp\data`) {
		t.Fatal("no data folder beside the exe: the default stays", v.DataDir)
	}
	// LARP_CACHE_DIR wins over both
	env := func(k string) string {
		if k == "LARP_CACHE_DIR" {
			return ` E:\VodkaCache `
		}
		return ""
	}
	if v = FindVodka(e, env, []string{install}); v.CacheDir != `E:\VodkaCache` || v.CacheHow != "LARP_CACHE_DIR" {
		t.Fatalf("%+v", v)
	}
}

func TestFindVodkaExe(t *testing.T) {
	defer func(f func() []string) { runningExePaths = f }(runningExePaths)
	runningExePaths = func() []string { return nil }
	e := fullEnv(t.TempDir())
	if v := FindVodka(e, noEnv, []string{t.TempDir()}); v.Exe != "" {
		t.Fatal("nothing installed:", v.Exe)
	}
	// one level below the picked game folder, with a version file
	game := t.TempDir()
	write(t, filepath.Join(game, `VODKA\vodka.exe`), "MZ")
	write(t, filepath.Join(game, `VODKA\VERSION`), "0.9.2\n")
	v := FindVodka(e, noEnv, []string{game})
	if v.Exe != filepath.Join(game, `VODKA\vodka.exe`) || v.Version != "0.9.2" {
		t.Fatalf("%+v", v)
	}
	// only the launcher was picked: vodka.exe belongs beside it
	l := t.TempDir()
	write(t, filepath.Join(l, "vodka-launcher.exe"), "MZ")
	if v := FindVodka(e, noEnv, []string{l}); v.Exe != filepath.Join(l, "vodka.exe") {
		t.Fatal(v.Exe)
	}
	// a running Vodka process
	run := t.TempDir()
	write(t, filepath.Join(run, "vodka.exe"), "MZ")
	runningExePaths = func() []string { return []string{filepath.Join(run, "vodka-launcher.exe")} }
	if v := FindVodka(e, noEnv, nil); v.Exe != filepath.Join(run, "vodka.exe") {
		t.Fatal(v.Exe)
	}
	// the per-user installer location
	runningExePaths = func() []string { return nil }
	write(t, filepath.Join(e.LocalAppData, `Programs\VODKA\vodka.exe`), "MZ")
	if v := FindVodka(e, noEnv, nil); v.Exe != filepath.Join(e.LocalAppData, `Programs\VODKA\vodka.exe`) {
		t.Fatal(v.Exe)
	}
}

func TestVodkaSourceAndData(t *testing.T) {
	e := fullEnv(t.TempDir())
	v := FindVodka(e, noEnv, nil)
	s := AllSources(e, []string{`%LOCALAPPDATA%\larp\cache`, `%LOCALAPPDATA%\larp\data`}, v.Source())
	m := targets(s)
	if m[VodkaCacheToken] != filepath.Join(e.LocalAppData, `larp\cache`) {
		t.Fatal(m)
	}
	if _, dup := m[ExtraToken(`%LOCALAPPDATA%\larp\cache`)]; dup {
		t.Fatal("ticking the Vodka cache again must not add it twice")
	}
	if m[ExtraToken(`%LOCALAPPDATA%\larp\data`)] == "" {
		t.Fatal("a ticked data folder is backed up")
	}
	// without ticking, larp\data is never a source
	for _, x := range AllSources(e, nil, v.Source()) {
		if strings.Contains(strings.ToLower(x.Dir), `larp\data`) {
			t.Fatal("larp\\data must not be backed up unless ticked")
		}
	}
	if !insideDir(filepath.Join(v.CacheDir, "shaders"), v.CacheDir) || insideDir(v.CacheDir+"2", v.CacheDir) {
		t.Fatal("insideDir")
	}
}

// A portable install's cache (beside vodka.exe) restores on a rental where
// Vodka is not found yet into %LOCALAPPDATA%\larp\cache, the folder Vodka will
// use there, together with the NVIDIA DXCache, under the vodka-keyed backup.
func TestEngineVodkaProfile(t *testing.T) {
	store := &memStore{objs: map[string][]byte{}}
	key := "NVIDIA-GeForce-RTX-4060/617.42/vodka-0.9.2"
	a := fullEnv(t.TempDir())
	install := filepath.Join(t.TempDir(), "VODKA")
	write(t, filepath.Join(install, "vodka.exe"), "MZ")
	write(t, filepath.Join(install, `cache\shaders\s1.dxil`), "shader")
	write(t, filepath.Join(install, `cache\warm-manifest-v1.bin`), "manifest")
	write(t, filepath.Join(install, `data\saves\slot1`), "SAVE")
	write(t, filepath.Join(a.LocalAppData, `NVIDIA\DXCache\x.nvph`), "nv")
	va := FindVodka(a, noEnv, []string{install})
	ea := newEngine(t, store, a, key)
	ea.Profile = func() []Source { return []Source{va.Source()} }
	if _, err := ea.Backup(true); err != nil {
		t.Fatal(err)
	}
	for k, b := range store.objs {
		if strings.Contains(string(b), "SAVE") {
			t.Fatal("vodka data (saves) must not be in the backup", k)
		}
	}

	b := fullEnv(t.TempDir())
	vb := FindVodka(b, noEnv, nil) // not installed yet on this rental
	eb := newEngine(t, store, b, key)
	eb.Profile = func() []Source { return []Source{vb.Source()} }
	if _, err := eb.Restore(); err != nil {
		t.Fatal(err)
	}
	if read(t, filepath.Join(b.LocalAppData, `larp\cache\shaders\s1.dxil`)) != "shader" || read(t, filepath.Join(b.LocalAppData, `larp\cache\warm-manifest-v1.bin`)) != "manifest" {
		t.Fatal("Vodka cache not restored")
	}
	if read(t, filepath.Join(b.LocalAppData, `NVIDIA\DXCache\x.nvph`)) != "nv" {
		t.Fatal("DXCache not restored with it")
	}
}

// A fresh Vodka install at another path has no cache folder yet. When the last
// PC kept the cache beside vodka.exe, it is restored beside the new vodka.exe.
func TestUseBeside(t *testing.T) {
	e := fullEnv(t.TempDir())
	install := filepath.Join(t.TempDir(), "Other", "VODKA")
	write(t, filepath.Join(install, "vodka.exe"), "MZ")
	v := FindVodka(e, noEnv, []string{install})
	if v.CacheHow != "default" {
		t.Fatal("fresh install should resolve to the default first", v.CacheHow)
	}
	v.UseBeside()
	if v.CacheDir != filepath.Join(install, "cache") || !strings.HasPrefix(v.CacheHow, BesideHow) {
		t.Fatal("remembered beside not applied", v.CacheDir, v.CacheHow)
	}
	env := func(k string) string {
		if k == "LARP_CACHE_DIR" {
			return `E:\VodkaCache`
		}
		return ""
	}
	v = FindVodka(e, env, []string{install})
	v.UseBeside()
	if v.CacheDir != `E:\VodkaCache` {
		t.Fatal("LARP_CACHE_DIR must still win", v.CacheDir)
	}
	none := FindVodka(e, noEnv, nil)
	none.UseBeside()
	if none.CacheHow != "default" {
		t.Fatal("no exe: the default stays", none.CacheDir)
	}
}
