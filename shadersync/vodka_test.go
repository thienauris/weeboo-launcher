package main

import (
	"path/filepath"
	"strings"
	"testing"
)

func noEnv(string) string { return "" }

// noRunning hides the processes of the machine running the tests.
func noRunning(t *testing.T) {
	f := runningExePaths
	runningExePaths = func() []string { return nil }
	t.Cleanup(func() { runningExePaths = f })
}

func launcherConfig(t *testing.T, path, cache, data, exe string) {
	t.Helper()
	j := func(s string) string { return strings.ReplaceAll(s, `\`, `\\`) }
	write(t, path, "\xef\xbb\xbf"+`{"paths":{"gameDir":"G:\\Games\\GTA VI","larpExe":"`+j(exe)+`","dataDir":"`+j(data)+`","cacheDir":"`+j(cache)+`"},"launch":{"dstorageCacheGb":null},"activeProfile":"Default"}`)
}

func TestLarpCacheOrder(t *testing.T) {
	noRunning(t)
	e := fullEnv(t.TempDir())
	install := filepath.Join(t.TempDir(), "VODKA")
	exe := filepath.Join(install, "vodka.exe")
	write(t, exe, "MZ")
	launcherDefault := filepath.Join(e.AppData, `app.skuza.vodka\cache`)

	// nothing exists yet: the launcher's default
	v := FindVodka(e, noEnv, []string{install})
	if v.Exe != exe || v.CacheDir != launcherDefault || !strings.HasPrefix(v.CacheHow, DefaultHow) || v.DataDir != filepath.Join(e.AppData, `app.skuza.vodka\data`) {
		t.Fatalf("%+v", v)
	}
	// e. vodka.exe's own default, when it exists
	write(t, filepath.Join(e.LocalAppData, `larp\cache\shaders\a`), "x")
	if v = FindVodka(e, noEnv, []string{install}); v.CacheDir != filepath.Join(e.LocalAppData, `larp\cache`) {
		t.Fatalf("%+v", v)
	}
	// d. a cache folder beside vodka.exe (portable install) wins over that
	write(t, filepath.Join(install, `cache\shaders\a.bin`), "x")
	if v = FindVodka(e, noEnv, []string{install}); v.CacheDir != filepath.Join(install, "cache") || v.CacheHow != BesideHow {
		t.Fatalf("%+v", v)
	}
	// c. the launcher's default folder, when it exists, wins over beside
	write(t, filepath.Join(launcherDefault, `shaders\a`), "x")
	if v = FindVodka(e, noEnv, []string{install}); v.CacheDir != launcherDefault || v.CacheHow != DefaultHow {
		t.Fatalf("%+v", v)
	}
	// b. LARP_CACHE_DIR wins over all of those
	env := func(k string) string {
		if k == "LARP_CACHE_DIR" {
			return ` E:\VodkaCache `
		}
		return ""
	}
	if v = FindVodka(e, env, []string{install}); v.CacheDir != `E:\VodkaCache` || v.CacheHow != "LARP_CACHE_DIR" {
		t.Fatalf("%+v", v)
	}
	// a. the launcher's own setting wins over everything
	launcherConfig(t, filepath.Join(e.AppData, `app.skuza.vodka\launcher-config.json`), `F:\FastSSD\VodkaCache`, `F:\VodkaData`, exe)
	if v = FindVodka(e, env, []string{install}); v.CacheDir != `F:\FastSSD\VodkaCache` || v.CacheHow != LauncherHow || v.DataDir != `F:\VodkaData` {
		t.Fatalf("%+v", v)
	}
}

// The owner's cloud PC: the launcher settings name vodka.exe on G: and the
// cache in %APPDATA%\app.skuza.vodka\cache.
func TestLauncherConfig(t *testing.T) {
	noRunning(t)
	e := fullEnv(t.TempDir())
	g := t.TempDir()
	exe := filepath.Join(g, `Games\GTA VI\VODKA\vodka.exe`)
	write(t, exe, "MZ")
	write(t, filepath.Join(filepath.Dir(exe), "VERSION"), "0.9.2")
	cache := filepath.Join(e.AppData, `app.skuza.vodka\cache`)
	data := filepath.Join(e.AppData, `app.skuza.vodka\data`)
	launcherConfig(t, filepath.Join(e.AppData, `app.skuza.vodka\launcher-config.json`), cache, data, exe)
	v := FindVodka(e, noEnv, nil) // nothing picked, nothing running: the settings find vodka.exe
	if v.Exe != exe || v.Version != "0.9.2" || v.CacheDir != cache || v.CacheHow != LauncherHow || v.DataDir != data {
		t.Fatalf("%+v", v)
	}
	if p := v.PortableCache(e); p != `%APPDATA%\app.skuza.vodka\cache` {
		t.Fatal(p)
	}
	// a portable launcher keeps launcher-config.json beside itself; it wins
	write(t, filepath.Join(g, `Launcher\vodka-launcher.exe`), "MZ")
	launcherConfig(t, filepath.Join(g, `Launcher\launcher-config.json`), filepath.Join(g, "PortableCache"), "", exe)
	runningExePaths = func() []string { return []string{filepath.Join(g, `Launcher\vodka-launcher.exe`)} }
	if v = FindVodka(e, noEnv, nil); v.CacheDir != filepath.Join(g, "PortableCache") || v.LauncherConfig != filepath.Join(g, `Launcher\launcher-config.json`) {
		t.Fatalf("%+v", v)
	}
	// a broken settings file is skipped
	runningExePaths = func() []string { return nil }
	write(t, filepath.Join(e.AppData, `app.skuza.vodka\launcher-config.json`), "{not json")
	if v = FindVodka(e, noEnv, []string{filepath.Dir(exe)}); v.CacheHow == LauncherHow || v.LauncherConfig != "" {
		t.Fatalf("%+v", v)
	}
}

func TestFindVodkaExe(t *testing.T) {
	noRunning(t)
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
	noRunning(t)
	e := fullEnv(t.TempDir())
	v := FindVodka(e, noEnv, nil)
	cache, data := `%APPDATA%\app.skuza.vodka\cache`, `%APPDATA%\app.skuza.vodka\data`
	m := targets(AllSources(e, []string{cache, data}, v.Source(true)))
	if m[VodkaCacheToken] != e.Expand(cache) {
		t.Fatal(m)
	}
	if _, dup := m[ExtraToken(cache)]; dup {
		t.Fatal("ticking the Vodka cache again must not add it twice")
	}
	if m[ExtraToken(data)] == "" {
		t.Fatal("a ticked data folder is backed up")
	}
	for _, x := range AllSources(e, nil, v.Source(true)) {
		if strings.Contains(strings.ToLower(x.Dir), `vodka\data`) {
			t.Fatal("app.skuza.vodka\\data must not be backed up unless ticked")
		}
	}
	if !insideDir(filepath.Join(v.CacheDir, "shaders"), v.CacheDir) || insideDir(v.CacheDir+"2", v.CacheDir) {
		t.Fatal("insideDir")
	}
}

func TestVodkaBigSubs(t *testing.T) {
	cache := t.TempDir()
	write(t, filepath.Join(cache, `shaders\s1`), "shader")
	write(t, filepath.Join(cache, `pipelines\p1`), "pipe")
	write(t, filepath.Join(cache, `dstorage\data.bin`), "0123456789")
	write(t, filepath.Join(cache, `images\GTA6.exe`), "01234")
	write(t, filepath.Join(cache, `warm-manifest-v1.bin`), "m")
	subs := VodkaSubs(cache)
	var names []string
	for _, s := range subs {
		names = append(names, s.Name)
	}
	if strings.Join(names, ",") != "shaders,pipelines,dstorage,images,files" || subs[2].Size != 10 || !subs[2].Big || subs[0].Big {
		t.Fatalf("%+v", subs)
	}
	if !subs[3].Skip || subs[2].Skip {
		t.Fatalf("images is skipped, dstorage is not: %+v", subs)
	}
	if !BigFits(subs) {
		t.Fatal("10 bytes fit under 2 GB")
	}
	v := VodkaInfo{CacheDir: cache}
	check := func(big bool, want map[string]bool) {
		t.Helper()
		keep := v.Source(big).Match
		for rel, w := range want {
			if keep(rel) != w {
				t.Error(big, rel, w)
			}
		}
	}
	// dstorage fits: only images is left out
	check(true, map[string]bool{`shaders\s1`: true, `pipelines\p1`: true, `warm-manifest-v1.bin`: true, `dstorage\data.bin`: true, `Images\GTA6.exe`: false, `images`: true})
	defer func(l int64) { VodkaBigLimit = l }(VodkaBigLimit)
	VodkaBigLimit = 10
	if BigFits(subs) || bigSize(cache) != 10 {
		t.Fatal("10 bytes do not fit under 10")
	}
	check(false, map[string]bool{`shaders\s1`: true, `pipelines\p1`: true, `warm-manifest-v1.bin`: true, `dstorage\data.bin`: false, `images\GTA6.exe`: false, `dstorage`: true})
	line := subsLine(subs, false, func(string) bool { return false })
	if line != "Backed up: shaders 6 B, pipelines 4 B, files 1 B  |  Not backed up (tick in Find caches): dstorage 10 B (over 2 GB), images 5 B (Vodka rebuilds it)" {
		t.Fatal(line)
	}
	line = subsLine(subs, true, func(n string) bool { return n == "images" })
	if line != "Backed up: shaders 6 B, pipelines 4 B, dstorage 10 B, images 5 B (ticked), files 1 B" {
		t.Fatal(line)
	}
}

// The cache restores on a rental where Vodka's launcher has not run yet into
// %APPDATA%\app.skuza.vodka\cache, the folder the launcher will use there,
// together with the NVIDIA DXCache, under the vodka-keyed backup.
func TestEngineVodkaProfile(t *testing.T) {
	noRunning(t)
	store := &memStore{objs: map[string][]byte{}}
	key := "NVIDIA-GeForce-RTX-4060/617.42/vodka-0.9.2"
	a := fullEnv(t.TempDir())
	install := filepath.Join(t.TempDir(), "VODKA")
	write(t, filepath.Join(install, "vodka.exe"), "MZ")
	ac := filepath.Join(a.AppData, `app.skuza.vodka\cache`)
	write(t, filepath.Join(ac, `shaders\s1.dxil`), "shader")
	write(t, filepath.Join(ac, `pipelines\p1`), "pipeline")
	write(t, filepath.Join(ac, `dstorage\data.bin`), "decoded-textures")
	write(t, filepath.Join(a.AppData, `app.skuza.vodka\data\saves\slot1`), "SAVE")
	write(t, filepath.Join(a.LocalAppData, `NVIDIA\DXCache\x.nvph`), "nv")
	va := FindVodka(a, noEnv, []string{install})
	if va.CacheDir != ac {
		t.Fatalf("%+v", va)
	}
	ea := newEngine(t, store, a, key)
	ea.Profile = func() []Source { return []Source{va.Source(false)} } // dstorage + images too big
	if _, err := ea.Backup(true); err != nil {
		t.Fatal(err)
	}
	for k, b := range store.objs {
		if strings.Contains(string(b), "slot1") || strings.Contains(string(b), "data.bin") {
			t.Fatal("saves and the big dstorage folder must not be in the backup", k)
		}
	}

	b := fullEnv(t.TempDir())
	vb := FindVodka(b, noEnv, nil) // not installed yet on this rental
	eb := newEngine(t, store, b, key)
	eb.Profile = func() []Source { return []Source{vb.Source(true)} }
	if _, err := eb.Restore(); err != nil {
		t.Fatal(err)
	}
	bc := filepath.Join(b.AppData, `app.skuza.vodka\cache`)
	if read(t, filepath.Join(bc, `shaders\s1.dxil`)) != "shader" || read(t, filepath.Join(bc, `pipelines\p1`)) != "pipeline" {
		t.Fatal("Vodka cache not restored")
	}
	if read(t, filepath.Join(b.LocalAppData, `NVIDIA\DXCache\x.nvph`)) != "nv" {
		t.Fatal("DXCache not restored with it")
	}
}

// A fresh PC where nothing says where the cache goes uses the folder the last
// PC used, stored portably in the settings.
func TestUseRemembered(t *testing.T) {
	noRunning(t)
	e := fullEnv(t.TempDir())
	install := filepath.Join(t.TempDir(), "Other", "VODKA")
	write(t, filepath.Join(install, "vodka.exe"), "MZ")
	v := FindVodka(e, noEnv, []string{install})
	v.UseRemembered(e, `%VODKA%\cache`)
	if v.CacheDir != filepath.Join(install, "cache") || v.CacheHow != RememberHow {
		t.Fatal("remembered beside not applied", v.CacheDir, v.CacheHow)
	}
	v = FindVodka(e, noEnv, []string{install})
	v.UseRemembered(e, `%APPDATA%\app.skuza.vodka\cache`)
	if v.CacheDir != filepath.Join(e.AppData, `app.skuza.vodka\cache`) {
		t.Fatal(v.CacheDir)
	}
	v = FindVodka(e, noEnv, []string{install})
	v.UseRemembered(e, `Q:\No\Such\Drive\cache`)
	if !strings.HasPrefix(v.CacheHow, DefaultHow) {
		t.Fatal("a custom folder this PC lacks is not used", v.CacheDir)
	}
	// anything found on this PC wins over the remembered folder
	write(t, filepath.Join(install, `cache\x`), "x")
	v = FindVodka(e, noEnv, []string{install})
	v.UseRemembered(e, `%APPDATA%\app.skuza.vodka\cache`)
	if v.CacheHow != BesideHow {
		t.Fatal(v.CacheHow)
	}
	// and a cache beside vodka.exe is stored relative to it
	if p := v.PortableCache(e); p != `%VODKA%\cache` {
		t.Fatal(p)
	}
}
