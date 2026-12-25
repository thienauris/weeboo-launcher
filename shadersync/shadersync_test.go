package main

import (
	"archive/zip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func nolog(string, ...any) {}

func write(t *testing.T, p, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestNvidiaVersion(t *testing.T) {
	for in, want := range map[string]string{
		"32.0.15.8157":  "581.57",
		"31.0.15.3667":  "536.67",
		"32.0.15.6094":  "560.94",
		"27.21.14.5671": "456.71",
		"1.2.3":         "1.2.3",
	} {
		if got := NvidiaVersion(in); got != want {
			t.Errorf("NvidiaVersion(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestPickGPU(t *testing.T) {
	g, err := PickGPU([]adapter{
		{"Microsoft Basic Display Adapter", "10.0.1", "Microsoft"},
		{"Parsec Virtual Display Adapter", "0.45", "Parsec"},
		{"Intel(R) UHD Graphics 630", "31.0.101.2145", "Intel Corporation"},
		{"NVIDIA GeForce RTX 5060", "32.0.15.8157", "NVIDIA"},
	})
	if err != nil || g.Name != "NVIDIA GeForce RTX 5060" || g.Driver != "581.57" {
		t.Fatalf("got %+v, %v", g, err)
	}
	g, err = PickGPU([]adapter{{"Intel(R) UHD Graphics 620", "31.0.101.2145", "Intel Corporation"}})
	if err != nil || g.Driver != "31.0.101.2145" {
		t.Fatalf("non-NVIDIA: %+v, %v", g, err)
	}
	if _, err := PickGPU([]adapter{{"Microsoft Basic Display Adapter", "10.0", "Microsoft"}}); err == nil {
		t.Fatal("only a virtual adapter must fail")
	}
}

func TestCacheKey(t *testing.T) {
	if k := CacheKey(GPU{Name: "NVIDIA GeForce RTX 5060", Driver: "581.57"}); k != "NVIDIA-GeForce-RTX-5060/581.57" {
		t.Fatal(k)
	}
	if k := CacheKey(GPU{Name: "Intel(R) UHD Graphics 620", Driver: "31.0.101.2145"}); k != "Intel-UHD-Graphics-620/31.0.101.2145" {
		t.Fatal(k)
	}
	if s := Sanitize(" /..\\ "); s != "unknown" {
		t.Fatal(s)
	}
	when := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	k := ObjectKey("NVIDIA-GeForce-RTX-5060/581.57", when, "abc123def456")
	if k != "shadersync/NVIDIA-GeForce-RTX-5060/581.57/20261224T100000Z-abc123def456.zip" {
		t.Fatal(k)
	}
	ck, stamp, fp, ok := ParseObjectKey(k)
	if !ok || ck != "NVIDIA-GeForce-RTX-5060/581.57" || stamp != "20261224T100000Z" || fp != "abc123def456" {
		t.Fatal(ck, stamp, fp, ok)
	}
	for _, bad := range []string{"shadersync/ShaderSync.exe", "shadersync/a/b/c/d/20261224T100000Z-x.zip", "shadersync/a/b/notastamp-x.zip", "users/1/x.zip"} {
		if _, _, _, ok := ParseObjectKey(bad); ok {
			t.Errorf("%q parsed", bad)
		}
	}
}

func TestParseLibraryFolders(t *testing.T) {
	vdf := `"libraryfolders"
{
	"0"
	{
		"path"		"C:\\Program Files (x86)\\Steam"
		"label"		""
		"apps" { "228980" "1" }
	}
	"1"
	{
		"path"		"D:\\SteamLibrary"
		"apps" { "3240220" "1" }
	}
}`
	got := ParseLibraryFolders(vdf)
	want := []string{`C:\Program Files (x86)\Steam`, `D:\SteamLibrary`}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%q", got)
	}
	if d := dedupeFold([]string{`C:\Steam`, `c:\steam\`, `D:\x`}); len(d) != 2 {
		t.Fatal(d)
	}
}

func TestSources(t *testing.T) {
	root := t.TempDir()
	la := filepath.Join(root, `Users\me\AppData\Local`)
	docs := filepath.Join(root, `Users\me\Documents`)
	lib1, lib2 := filepath.Join(root, "Steam"), filepath.Join(root, "Lib2")
	write(t, filepath.Join(lib2, `steamapps\appmanifest_3240220.acf`), "x")
	srcs := Sources(Env{LocalAppData: la, Documents: docs, SteamLibs: []string{lib1, lib2}})
	m := targets(srcs)
	want := map[string]string{
		"nvidia-dxcache":              filepath.Join(la, `NVIDIA\DXCache`),
		"nvidia-glcache":              filepath.Join(la, `NVIDIA\GLCache`),
		"nvidia-dxcache-locallow":     filepath.Join(root, `Users\me\AppData\LocalLow\NVIDIA\PerDriverVersion\DXCache`),
		"d3dscache":                   filepath.Join(la, `D3DSCache`),
		"steam-shadercache-271590":    filepath.Join(lib1, `steamapps\shadercache\271590`), // not installed: main library
		"steam-shadercache-3240220":   filepath.Join(lib2, `steamapps\shadercache\3240220`),
		"rockstar-docs-gtav-enhanced": filepath.Join(docs, `Rockstar Games\GTAV Enhanced`),
		"rockstar-local-gtav":         filepath.Join(la, `Rockstar Games\GTA V`),
	}
	for k, v := range want {
		if m[k] != v {
			t.Errorf("%s = %q, want %q", k, m[k], v)
		}
	}
	if s := Sources(Env{LocalAppData: la}); len(targets(s)) != 7 { // no Steam, no Documents
		t.Errorf("without Steam and Documents: %v", targets(s))
	}
}

func TestRockstarMatch(t *testing.T) {
	yes := []string{`ShaderCache\a.bin`, `pipelines\x.dat`, `cache.pso`, `GPU\x.psocache`, `shaders_x64.cache`}
	no := []string{`settings.xml`, `Profiles\ABCD\SGTA50000`, `Profiles\shader.bin`, `launcher.log`, `crashdumps\x.dmp`, `commandline.txt`, `x.bin`}
	for _, p := range yes {
		if !RockstarMatch(p) {
			t.Errorf("%q should be cache", p)
		}
	}
	for _, p := range no {
		if RockstarMatch(p) {
			t.Errorf("%q must not be backed up", p)
		}
	}
}

// fakeEnv builds a LocalAppData + Documents + Steam under dir.
func fakeEnv(dir string) Env {
	return Env{LocalAppData: filepath.Join(dir, `Local`), Documents: filepath.Join(dir, `Docs`), SteamLibs: []string{filepath.Join(dir, `Steam`)}}
}

func fillCache(t *testing.T, e Env) {
	write(t, filepath.Join(e.LocalAppData, `NVIDIA\DXCache\0002a938e20dbc89.nvph`), strings.Repeat("nv", 50000))
	write(t, filepath.Join(e.LocalAppData, `NVIDIA\DXCache\0002a938e20dbc89.toc`), "toc")
	write(t, filepath.Join(e.LocalAppData, `D3DSCache\8d45a\x.idx`), "d3d")
	write(t, filepath.Join(e.SteamLibs[0], `steamapps\shadercache\3240220\fozpipelinesv6\steam_pipeline_cache.foz`), "foz")
	write(t, filepath.Join(e.Documents, `Rockstar Games\GTAV Enhanced\settings.xml`), "<Settings/>")
	write(t, filepath.Join(e.Documents, `Rockstar Games\GTAV Enhanced\Profiles\ABC\SGTA50000`), "SAVE")
	write(t, filepath.Join(e.LocalAppData, `Rockstar Games\GTAV Enhanced\ShaderCache\pso.bin`), "pso")
}

func names(files []FileRef) []string {
	var out []string
	for _, f := range files {
		out = append(out, f.Name())
	}
	return out
}

func TestScanAndFingerprint(t *testing.T) {
	e := fakeEnv(t.TempDir())
	fillCache(t, e)
	files := Scan(Sources(e), nolog)
	want := []string{
		"d3dscache/8d45a/x.idx",
		"nvidia-dxcache/0002a938e20dbc89.nvph",
		"nvidia-dxcache/0002a938e20dbc89.toc",
		"rockstar-local-gtav-enhanced/ShaderCache/pso.bin",
		"steam-shadercache-3240220/fozpipelinesv6/steam_pipeline_cache.foz",
	}
	if got := names(files); !reflect.DeepEqual(got, want) {
		t.Fatalf("saves and settings must stay out:\n%q", got)
	}
	fp := Fingerprint(files)
	if fp2 := Fingerprint(Scan(Sources(e), nolog)); fp2 != fp {
		t.Fatal("fingerprint not stable")
	}
	write(t, filepath.Join(e.LocalAppData, `D3DSCache\8d45a\new.val`), "v")
	if Fingerprint(Scan(Sources(e), nolog)) == fp {
		t.Fatal("a new file must change the fingerprint")
	}
}

func TestZipRoundTrip(t *testing.T) {
	src, dst := fakeEnv(t.TempDir()), fakeEnv(t.TempDir())
	fillCache(t, src)
	files := Scan(Sources(src), nolog)
	zipPath := filepath.Join(t.TempDir(), "c.zip")
	var last int64
	written, skipped, err := WriteZip(zipPath, files, func(d, _ int64) { last = d }, nolog)
	if err != nil || len(skipped) != 0 || len(written) != len(files) || last != TotalSize(files) {
		t.Fatal(err, skipped, len(written), last)
	}
	if n, err := VerifyZip(zipPath); err != nil || n != len(files) {
		t.Fatal(n, err)
	}
	// the destination already has a cache file that the backup replaces, and one it does not know
	write(t, filepath.Join(dst.LocalAppData, `NVIDIA\DXCache\0002a938e20dbc89.toc`), "old toc")
	write(t, filepath.Join(dst.LocalAppData, `NVIDIA\DXCache\keep.me`), "mine")
	res, err := Extract(zipPath, targets(Sources(dst)), nil, nolog)
	if err != nil || res.Restored != len(files) || res.Skipped != 0 {
		t.Fatal(res, err)
	}
	if read(t, filepath.Join(dst.LocalAppData, `NVIDIA\DXCache\0002a938e20dbc89.toc`)) != "toc" {
		t.Fatal("not replaced")
	}
	if read(t, filepath.Join(dst.LocalAppData, `NVIDIA\DXCache\keep.me`)) != "mine" {
		t.Fatal("restore must never delete other cache files")
	}
	if read(t, filepath.Join(dst.SteamLibs[0], `steamapps\shadercache\3240220\fozpipelinesv6\steam_pipeline_cache.foz`)) != "foz" {
		t.Fatal("steam cache not restored")
	}
	// mtimes come back too, so the restored set fingerprints the same as the source
	got := Scan(Sources(dst), nolog)
	var same []FileRef
	for _, f := range got {
		if !strings.HasSuffix(f.Rel, "keep.me") {
			same = append(same, f)
		}
	}
	if Fingerprint(same) != Fingerprint(files) {
		t.Fatal("restored files differ from the source")
	}
}

func TestZipSkipsLockedFile(t *testing.T) {
	BackupSemantics = false // as on a non-elevated run
	defer func() { BackupSemantics = true }()
	e := fakeEnv(t.TempDir())
	fillCache(t, e)
	locked := filepath.Join(e.LocalAppData, `NVIDIA\DXCache\0002a938e20dbc89.toc`)
	h, err := windows.CreateFile(u16(locked), windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, 0, 0) // no sharing
	if err != nil {
		t.Fatal(err)
	}
	files := Scan(Sources(e), nolog)
	zipPath := filepath.Join(t.TempDir(), "c.zip")
	written, skipped, err := WriteZip(zipPath, files, nil, nolog)
	if err != nil || len(skipped) != 1 || len(written) != len(files)-1 {
		t.Fatal(err, skipped, len(written))
	}
	sum := Summary(Sources(e), written, skipped)
	if !strings.Contains(sum, `NVIDIA DXCache\0002a938e20dbc89.toc`) || !strings.Contains(sum, "Skipped, locked by another program (1)") {
		t.Fatal("summary must name the skipped file:\n" + sum)
	}
	if _, err := VerifyZip(zipPath); err != nil {
		t.Fatal(err)
	}
	// restoring over the locked file keeps it and restores the rest
	res, err := Extract(zipPath, targets(Sources(e)), nil, nolog)
	if err != nil || res.Restored != len(written) {
		t.Fatal(res, err)
	}
	windows.CloseHandle(h)
	srcZip := filepath.Join(t.TempDir(), "full.zip")
	WriteZip(srcZip, Scan(Sources(e), nolog), nil, nolog)
	h, _ = windows.CreateFile(u16(locked), windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, 0, 0)
	res, _ = Extract(srcZip, targets(Sources(e)), nil, nolog)
	windows.CloseHandle(h)
	if res.Skipped != 1 || read(t, locked) != "toc" {
		t.Fatal("locked file must be skipped and left intact", res)
	}
	if _, err := os.Stat(locked + tmpSuffix); err == nil {
		t.Fatal("temp file left behind")
	}
}

func TestExtractRejectsEscapes(t *testing.T) {
	zipPath := filepath.Join(t.TempDir(), "evil.zip")
	f, _ := os.Create(zipPath)
	z := zip.NewWriter(f)
	for _, n := range []string{"d3dscache/../../evil.txt", "d3dscache/C:/evil.txt", "unknown-token/x", "d3dscache/ok.bin"} {
		w, _ := z.Create(n)
		io.WriteString(w, "x")
	}
	z.Close()
	f.Close()
	e := fakeEnv(t.TempDir())
	res, err := Extract(zipPath, targets(Sources(e)), nil, nolog)
	if err != nil || res.Restored != 1 || res.Skipped != 3 {
		t.Fatal(res, err)
	}
	if _, err := os.Stat(filepath.Join(e.LocalAppData, "..", "evil.txt")); err == nil {
		t.Fatal("zip slip")
	}
	for _, p := range []string{"..", `a\..\..\b`, "/abs", `\abs`, "C:x"} {
		if safeRel(p) != "" {
			t.Errorf("safeRel(%q) allowed", p)
		}
	}
	// a damaged archive fails verification
	b, _ := os.ReadFile(zipPath)
	for i := 40; i < 60; i++ {
		b[i] ^= 0xff
	}
	bad := filepath.Join(t.TempDir(), "bad.zip")
	os.WriteFile(bad, b, 0o644)
	if _, err := VerifyZip(bad); err == nil {
		t.Fatal("damaged zip passed verification")
	}
}

// memStore is a bucket in memory.
type memStore struct {
	mu   sync.Mutex
	objs map[string][]byte
	n    int
}

func (m *memStore) List(prefix string) ([]Object, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Object
	for k, v := range m.objs {
		if strings.HasPrefix(k, prefix) {
			out = append(out, Object{Key: k, Size: int64(len(v))})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out, nil
}
func (m *memStore) Get(key, file string, _ int64, _ func(int64, int64)) error {
	m.mu.Lock()
	b, ok := m.objs[key]
	m.mu.Unlock()
	if !ok {
		return ErrNotFound
	}
	return os.WriteFile(file, b, 0o644)
}
func (m *memStore) Put(key, file string, _ func(int64, int64)) error {
	b, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	m.mu.Lock()
	m.objs[key] = b
	m.mu.Unlock()
	return nil
}
func (m *memStore) Del(key string) error { m.mu.Lock(); delete(m.objs, key); m.mu.Unlock(); return nil }

func newEngine(t *testing.T, store Store, env Env, key string) *Engine {
	return &Engine{Store: store, Env: func() Env { return env }, Key: key, StateDir: filepath.Join(env.LocalAppData, "ShaderSync"),
		TempDir: t.TempDir(), Logf: func(f string, a ...any) { t.Logf(f, a...) }, GameRunning: func() (string, bool) { return "", false }}
}

func TestEngineRoundTrip(t *testing.T) {
	store := &memStore{objs: map[string][]byte{}}
	key := "NVIDIA-GeForce-RTX-5060/581.57"
	a := fakeEnv(t.TempDir())
	fillCache(t, a)
	ea := newEngine(t, store, a, key)

	if msg, err := ea.Restore(); err != nil || !strings.HasPrefix(msg, "No cloud cache") {
		t.Fatal(msg, err)
	}
	if _, err := ea.Backup(false); err != nil {
		t.Fatal(err) // first backup ever is allowed without a restore
	}
	if msg, _ := ea.Backup(false); !strings.Contains(msg, "unchanged") {
		t.Fatal("second backup must be skipped:", msg)
	}

	// next rental: empty machine, restore, play, back up
	b := fakeEnv(t.TempDir())
	eb := newEngine(t, store, b, key)
	write(t, filepath.Join(b.LocalAppData, `D3DSCache\other\y`), "y")
	if _, err := eb.Backup(false); err == nil || !strings.Contains(err.Error(), "did not restore") {
		t.Fatal("automatic backup before a restore must not replace the cloud copy", err)
	}
	if _, err := eb.Restore(); err != nil {
		t.Fatal(err)
	}
	if read(t, filepath.Join(b.LocalAppData, `NVIDIA\DXCache\0002a938e20dbc89.toc`)) != "toc" {
		t.Fatal("not restored")
	}
	if msg, _ := eb.Backup(false); !strings.Contains(msg, "unchanged") {
		t.Fatal("nothing played, nothing changed:", msg)
	}
	for i := 0; i < 4; i++ {
		write(t, filepath.Join(b.LocalAppData, fmt.Sprintf(`NVIDIA\DXCache\new%d.nvph`, i)), "n")
		time.Sleep(1100 * time.Millisecond) // object keys have one-second stamps
		if _, err := eb.Backup(false); err != nil {
			t.Fatal(err)
		}
	}
	v, _ := eb.Versions()
	if len(v) != Keep {
		t.Fatalf("keeps %d backups, want %d", len(v), Keep)
	}

	// another driver version never sees these
	ec := newEngine(t, store, fakeEnv(t.TempDir()), "NVIDIA-GeForce-RTX-5060/590.01")
	if msg, _ := ec.Restore(); !strings.HasPrefix(msg, "No cloud cache") {
		t.Fatal(msg)
	}

	// a game that is running blocks both
	eb.GameRunning = func() (string, bool) { return "GTA5_Enhanced.exe", true }
	if _, err := eb.Restore(); err == nil || !strings.HasPrefix(err.Error(), "Close the game first, then Restore") {
		t.Fatal("restore while the game runs:", err)
	}
	if _, err := eb.Backup(true); err == nil {
		t.Fatal("backup while the game runs")
	}
}

func TestEngineFallsBackOnDamagedDownload(t *testing.T) {
	store := &memStore{objs: map[string][]byte{}}
	key := "GPU/1.0"
	a := fakeEnv(t.TempDir())
	fillCache(t, a)
	if _, err := newEngine(t, store, a, key).Backup(true); err != nil {
		t.Fatal(err)
	}
	store.objs[Prefix+key+"/29991231T000000Z-broken.zip"] = []byte("PK not a zip")
	b := fakeEnv(t.TempDir())
	write(t, filepath.Join(b.LocalAppData, `NVIDIA\DXCache\0002a938e20dbc89.toc`), "mine")
	msg, err := newEngine(t, store, b, key).Restore()
	if err != nil || !strings.HasPrefix(msg, "Restored") {
		t.Fatal(msg, err)
	}
}

func TestIsGameExe(t *testing.T) {
	for _, n := range []string{"GTA5.exe", "GTA5_Enhanced.exe", "gta5_enhanced_be.exe", "PlayGTAV.exe", "GTA5_BE.exe"} {
		if !IsGameExe(n) {
			t.Error(n)
		}
	}
	if IsGameExe("GTA5Launcher.exe") || IsGameExe("steam.exe") {
		t.Error("false positive")
	}
	if _, running := RunningGame(); running {
		t.Log("GTA V seems to be running on this PC")
	}
}

// Files another program keeps open (the driver writing its cache, a browser,
// Steam) are still copied, as long as it allows any sharing.
func TestZipReadsFilesHeldOpen(t *testing.T) {
	e := fakeEnv(t.TempDir())
	fillCache(t, e)
	held := filepath.Join(e.LocalAppData, `NVIDIA\DXCache\0002a938e20dbc89.toc`)
	// like a writer that shares read and write but not delete
	h, err := windows.CreateFile(u16(held), windows.GENERIC_READ|windows.GENERIC_WRITE, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(h)
	files := Scan(Sources(e), nolog)
	written, skipped, err := WriteZip(filepath.Join(t.TempDir(), "c.zip"), files, nil, nolog)
	if err != nil || len(skipped) != 0 || len(written) != len(files) {
		t.Fatal(err, skipped)
	}
}

// With no sharing at all, backup semantics still reads the file when the
// process is elevated; otherwise the file is skipped.
func TestZipExclusiveLockBackupSemantics(t *testing.T) {
	e := fakeEnv(t.TempDir())
	fillCache(t, e)
	locked := filepath.Join(e.LocalAppData, `NVIDIA\DXCache\0002a938e20dbc89.toc`)
	h, err := windows.CreateFile(u16(locked), windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	files := Scan(Sources(e), nolog)
	_, skipped, err := WriteZip(filepath.Join(t.TempDir(), "c.zip"), files, nil, nolog)
	windows.CloseHandle(h)
	elevated := windows.GetCurrentProcessToken().IsElevated()
	t.Logf("elevated=%v skipped=%d", elevated, len(skipped))
	if err != nil || (elevated && len(skipped) != 0) || (!elevated && len(skipped) != 1) {
		t.Fatal(err, skipped)
	}
}

func TestSummary(t *testing.T) {
	e := fakeEnv(t.TempDir())
	fillCache(t, e)
	srcs := Sources(e)
	sum := Summary(srcs, Scan(srcs, nolog), nil)
	for _, want := range []string{"NVIDIA DXCache                 2 files       98 KB", "D3DSCache                      1 files         3 B", "Steam shadercache 3240220      1 files         3 B", `LocalAppData\Rockstar Games\GTAV Enhanced     1 files`} {
		if !strings.Contains(sum, want) {
			t.Errorf("summary misses %q:\n%s", want, sum)
		}
	}
	if strings.Contains(sum, "Skipped") {
		t.Error(sum)
	}
}
