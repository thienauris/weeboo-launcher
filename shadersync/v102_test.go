package main

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fullEnv is a fake machine with every root "Find caches" scans.
func fullEnv(dir string) Env {
	j := func(p string) string { return filepath.Join(dir, p) }
	return Env{LocalAppData: j(`Users\me\AppData\Local`), AppData: j(`Users\me\AppData\Roaming`), LocalLow: j(`Users\me\AppData\LocalLow`),
		Documents: j(`Users\me\Documents`), SavedGames: j(`Users\me\Saved Games`), ProgramData: j(`ProgramData`), UserProfile: j(`Users\me`),
		SteamLibs: []string{j("Steam")}}
}

func TestPortablePaths(t *testing.T) {
	a, b := fullEnv(`C:\a`), fullEnv(`D:\other`)
	for in, want := range map[string]string{
		`C:\a\Users\me\AppData\Local\Vodka\shaders`: `%LOCALAPPDATA%\Vodka\shaders`,
		`C:\a\Users\me\AppData\LocalLow\X`:          `%LOCALAPPDATALOW%\X`,
		`c:\A\users\me\documents\Vodka`:             `%DOCUMENTS%\Vodka`,
		`C:\a\Users\me\Saved Games\GTA VI`:          `%SAVEDGAMES%\GTA VI`,
		`C:\a\Users\me\.vodka\cache`:                `%USERPROFILE%\.vodka\cache`,
		`C:\a\ProgramData\Vodka`:                    `%PROGRAMDATA%\Vodka`,
		`E:\Games\Vodka\cache`:                      `E:\Games\Vodka\cache`,
		`C:\a\Users\me\AppData\LocalX`:              `%USERPROFILE%\AppData\LocalX`,
	} {
		got := a.Portable(in)
		if got != want {
			t.Errorf("Portable(%q) = %q, want %q", in, got, want)
		}
	}
	if got := b.Expand(`%LOCALAPPDATA%\Vodka\shaders`); got != `D:\other\Users\me\AppData\Local\Vodka\shaders` {
		t.Error(got)
	}
	if got := b.Expand(`E:\Games\x`); got != `E:\Games\x` {
		t.Error(got)
	}
	if got := (Env{}).Expand(`%SAVEDGAMES%\x`); got != "" {
		t.Error("unknown root must not expand:", got)
	}
}

func TestAllSourcesExtras(t *testing.T) {
	e := fullEnv(t.TempDir())
	folders := []string{`%LOCALAPPDATA%\Vodka\shaders`, `%LOCALAPPDATA%\NVIDIA\DXCache`, `E:\Games\Vodka\cache`}
	s := AllSources(e, folders)
	m := targets(s)
	if m[ExtraToken(folders[0])] != filepath.Join(e.LocalAppData, `Vodka\shaders`) || m[ExtraToken(folders[2])] != `E:\Games\Vodka\cache` {
		t.Fatal(m)
	}
	if _, dup := m[ExtraToken(folders[1])]; dup {
		t.Fatal("a ticked built-in folder must not be added twice")
	}
	if ExtraToken(`%LOCALAPPDATA%\Vodka\Shaders`) != ExtraToken(folders[0]) {
		t.Fatal("token must not depend on case")
	}
}

func TestDiscover(t *testing.T) {
	root := t.TempDir()
	e := fullEnv(root)
	game := filepath.Join(root, `Games\Vodka`)
	old := time.Now().Add(-48 * time.Hour)
	put := func(p, body string, mod time.Time) {
		write(t, p, body)
		os.Chtimes(p, mod, mod)
	}
	put(filepath.Join(e.LocalAppData, `Vodka\ShaderCache\a.bin`), "aaaa", time.Now())
	put(filepath.Join(e.LocalAppData, `Vodka\ShaderCache\sub\b.bin`), "bb", time.Now())
	put(filepath.Join(e.AppData, `SomeApp\GPUCache\data_0`), "c", old)                // Chromium cache: hidden
	put(filepath.Join(e.AppData, `SomeApp\ShaderCache\data_0`), "c", old)             // beside GPUCache: a browser's, hidden
	put(filepath.Join(e.LocalAppData, `Thorium\User Data\Default\Cache\f`), "c", old) // browser profile: hidden
	put(filepath.Join(e.AppData, `Launcher\shader_cache\s.bin`), "s", old)            // a plain app shader cache: listed
	put(filepath.Join(e.LocalLow, `Studio\Game\state\x.vkpc`), "vk", old.Add(time.Hour))
	put(filepath.Join(e.Documents, `My Games\notes.txt`), "no", time.Now())
	put(filepath.Join(e.LocalAppData, `NVIDIA\DXCache\x.nvph`), "builtin", time.Now()) // always included, not listed
	put(filepath.Join(e.LocalAppData, `Temp\shadercache\x`), "temp", time.Now())       // Temp is skipped
	put(filepath.Join(game, `data\g.bin`), "game", time.Now().Add(-time.Hour))         // .bin counts in the game folder
	put(filepath.Join(e.AppData, `Other\data\h.bin`), "no", time.Now())                // .bin elsewhere does not
	put(filepath.Join(e.ProgramData, `Vodka\pipelines\p.dat`), "pp", old.Add(2*time.Hour))

	got := Discover(e, game, time.Minute, nil)
	var names []string
	for _, c := range got {
		names = append(names, c.Portable)
	}
	want := []string{
		`%LOCALAPPDATA%\Vodka\ShaderCache`,
		filepath.Join(game, "data"),
		`%PROGRAMDATA%\Vodka\pipelines`,
		`%LOCALAPPDATALOW%\Studio\Game\state`,
		`%APPDATA%\Launcher\shader_cache`,
	}
	if strings.Join(names, "|") != strings.Join(want, "|") {
		t.Fatalf("got\n%s\nwant\n%s", strings.Join(names, "\n"), strings.Join(want, "\n"))
	}
	if got[0].Files != 2 || got[0].Size != 6 || got[0].Reason != "name" {
		t.Fatalf("%+v", got[0])
	}
}

func TestConfigFileAndNewer(t *testing.T) {
	p := filepath.Join(t.TempDir(), "ShaderSync.json")
	if _, ok := LoadConfigFile(p); ok {
		t.Fatal("missing file")
	}
	c := Config{Folders: []string{`%LOCALAPPDATA%\Vodka\shaders`}, GameExes: []string{"vodka.exe"}, UpdatedAt: "2026-12-24T10:00:00Z"}
	if err := SaveConfigFile(p, c); err != nil {
		t.Fatal(err)
	}
	got, ok := LoadConfigFile(p)
	if !ok || got.Folders[0] != c.Folders[0] || got.Exes()[0] != "vodka.exe" {
		t.Fatal(got, ok)
	}
	if (Config{}).Exes()[0] != "gta5.exe" {
		t.Fatal("GTA V is the default")
	}
	cloud := Config{Folders: []string{"x"}, UpdatedAt: "2026-12-25T10:00:00Z"}
	if n, _ := Newer(got, true, cloud, true); n.Folders[0] != "x" {
		t.Fatal("newer cloud config wins")
	}
	if n, ok := Newer(Config{}, false, cloud, true); !ok || n.Folders[0] != "x" {
		t.Fatal("cloud only")
	}
	os.WriteFile(p, []byte("{broken"), 0o644)
	if _, ok := LoadConfigFile(p); ok {
		t.Fatal("broken file must be ignored")
	}
}

func TestGameExes(t *testing.T) {
	defer SetGameExes(nil)
	SetGameExes([]string{`D:\Games\Vodka\Vodka.exe`})
	if !IsGameExe("VODKA.EXE") || IsGameExe("GTA5.exe") {
		t.Fatal(GameExes())
	}
	SetGameExes(nil)
	if !IsGameExe("GTA5_Enhanced.exe") {
		t.Fatal("defaults")
	}
}

func TestVodkaVersion(t *testing.T) {
	dir := t.TempDir()
	if v, _ := VodkaVersion(dir); v != "" {
		t.Fatal("no vodka:", v)
	}
	// a version file next to the Vodka exe (the exe here has no version resource)
	vd := filepath.Join(dir, "vodka-rdna")
	write(t, filepath.Join(vd, "vodka-rdna.exe"), "MZ not a real exe")
	write(t, filepath.Join(vd, "VERSION"), "v0.8.2-rdna\n")
	if v, _ := VodkaVersion(dir); v != "0.8.2-rdna" {
		t.Fatal("version file:", v)
	}
	// the exe's own file version wins: this test binary carries ShaderSync's version resource
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ex := filepath.Join(t.TempDir(), "Vodka.exe")
	in, _ := os.Open(self)
	out, _ := os.Create(ex)
	io.Copy(out, in)
	in.Close()
	out.Close()
	if v, from := VodkaVersion(filepath.Dir(ex)); v != version || from != ex {
		t.Fatalf("file version = %q from %q, want %q", v, from, version)
	}
	g := GPU{Name: "NVIDIA GeForce RTX 4060", Driver: "617.42"}
	if k := CacheKeyVodka(g, "0.8.2-rdna"); k != "NVIDIA-GeForce-RTX-4060/617.42/vodka-0.8.2-rdna" {
		t.Fatal(k)
	}
	if k := CacheKeyVodka(g, ""); k != "NVIDIA-GeForce-RTX-4060/617.42" {
		t.Fatal(k)
	}
	ck, _, _, ok := ParseObjectKey(ObjectKey("NVIDIA-GeForce-RTX-4060/617.42/vodka-0.8.2", time.Now(), "abc"))
	if !ok || ck != "NVIDIA-GeForce-RTX-4060/617.42/vodka-0.8.2" {
		t.Fatal(ck, ok)
	}
}

// A ticked folder restores into the same place on a rental with another user
// name, and a gpu/driver key never sees the backups of a gpu/driver/vodka key.
func TestEngineExtraFolders(t *testing.T) {
	store := &memStore{objs: map[string][]byte{}}
	folders := []string{`%LOCALAPPDATA%\Vodka\shaders`}
	a := fullEnv(t.TempDir())
	write(t, filepath.Join(a.LocalAppData, `Vodka\shaders\pso.bin`), "vodka pso")
	ea := newEngine(t, store, a, "GPU/1.0/vodka-0.8.1")
	ea.Folders = func() []string { return folders }
	if _, err := ea.Backup(true); err != nil {
		t.Fatal(err)
	}
	if msg, _ := newEngine(t, store, fullEnv(t.TempDir()), "GPU/1.0").Restore(); !strings.HasPrefix(msg, "No cloud cache") {
		t.Fatal("gpu/driver must not restore a vodka-keyed backup:", msg)
	}
	b := fullEnv(t.TempDir())
	eb := newEngine(t, store, b, "GPU/1.0/vodka-0.8.1")
	eb.Folders = func() []string { return folders }
	if _, err := eb.Restore(); err != nil {
		t.Fatal(err)
	}
	if read(t, filepath.Join(b.LocalAppData, `Vodka\shaders\pso.bin`)) != "vodka pso" {
		t.Fatal("extra folder not restored")
	}
}
