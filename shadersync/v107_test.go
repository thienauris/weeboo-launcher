package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// vodkaPC is one rental: its launcher config path, data and cache folders.
func vodkaPC(t *testing.T, root string) SettingsTarget {
	return SettingsTarget{
		Config:   filepath.Join(root, "Roaming", VodkaAppID, "launcher-config.json"),
		DataDir:  filepath.Join(root, "Roaming", VodkaAppID, "data"),
		CacheDir: filepath.Join(root, "Roaming", VodkaAppID, "cache"),
	}
}

func settingsEngine(t *testing.T, store Store, root string, target SettingsTarget) *Engine {
	e := newEngine(t, store, fakeEnv(root), "K/1")
	e.SettingsKey = "shadersync/vodka-settings.json"
	e.VodkaSettings = func() (SettingsTarget, bool) { return target, true }
	return e
}

func TestSettingsRoundTripKeepsSavesAndFolders(t *testing.T) {
	store := &memStore{objs: map[string][]byte{}}
	ra, rb := t.TempDir(), t.TempDir()
	a, b := vodkaPC(t, ra), vodkaPC(t, rb)
	gameA := filepath.Join(ra, "GTA")
	os.MkdirAll(gameA, 0o755)
	cfgA := `{"paths":{"gameDir":` + js(gameA) + `,"dataDir":` + js(a.DataDir) + `,"cacheDir":` + js(a.CacheDir) + `},` +
		`"launch":{"console":"series-x","cardBudget":18446744073709551615,"gameDisplay":"\\\\.\\DISPLAY2"},"activeProfile":"Profile 1"}`
	write(t, a.Config, cfgA)
	write(t, filepath.Join(a.DataDir, VodkaTitleDir, "settings.ini"), "[picture]\ntaa = 0\n")
	write(t, filepath.Join(a.DataDir, VodkaTitleDir, "SGTA80000"), "save of PC A")

	ea := settingsEngine(t, store, ra, a)
	ea.Restore() // nothing in the cloud yet
	if _, err := ea.Backup(false); err != nil {
		t.Fatal(err)
	}
	cloud := string(store.objs["shadersync/vodka-settings.json"])
	if !strings.Contains(cloud, "taa = 0") || strings.Contains(cloud, "save of PC A") {
		t.Fatal("cloud copy must hold settings.ini and no save:", cloud)
	}

	// new rental: the launcher applied its recommended preset, there is a newer save
	gameB := filepath.Join(rb, "Games", "GTA")
	os.MkdirAll(gameB, 0o755)
	write(t, b.Config, `{"paths":{"gameDir":`+js(gameB)+`,"dataDir":`+js(b.DataDir)+`,"cacheDir":`+js(b.CacheDir)+`},"launch":{"console":"series-s","gameDisplay":"\\\\.\\DISPLAY1"}}`)
	write(t, filepath.Join(b.DataDir, VodkaTitleDir, "settings.ini"), "[picture]\ntaa = 1\n")
	write(t, filepath.Join(b.DataDir, VodkaTitleDir, "SGTA80000"), "newer save of PC B")
	eb := settingsEngine(t, store, rb, b)
	msg, err := eb.Restore()
	if err != nil || !strings.Contains(msg, "Vodka settings restored") || !eb.SettingsChanged() {
		t.Fatal(msg, err)
	}
	if got := read(t, filepath.Join(b.DataDir, VodkaTitleDir, "settings.ini")); got != "[picture]\ntaa = 0\n" {
		t.Fatal("settings.ini:", got)
	}
	if got := read(t, filepath.Join(b.DataDir, VodkaTitleDir, "SGTA80000")); got != "newer save of PC B" {
		t.Fatal("a save was touched:", got)
	}
	var c struct {
		Paths  map[string]string
		Launch map[string]json.RawMessage
		Active string `json:"activeProfile"`
	}
	if err := json.Unmarshal([]byte(read(t, b.Config)), &c); err != nil {
		t.Fatal(err)
	}
	if c.Paths["gameDir"] != gameB || string(c.Launch["console"]) != `"series-x"` || c.Active != "Profile 1" {
		t.Fatalf("merged config: %+v", c)
	}
	if string(c.Launch["cardBudget"]) != "18446744073709551615" || string(c.Launch["gameDisplay"]) != `"\\\\.\\DISPLAY1"` {
		t.Fatalf("numbers and this PC's display must be kept: %s %s", c.Launch["cardBudget"], c.Launch["gameDisplay"])
	}
	if !strings.Contains(read(t, b.Config+".before-shadersync"), "series-s") {
		t.Fatal("the replaced config must be kept")
	}
	// restoring again changes nothing
	if msg, _ := eb.Restore(); strings.Contains(msg, "Vodka settings restored") || eb.SettingsChanged() {
		t.Fatal("second restore:", msg)
	}
}

func TestSettingsWithoutLocalConfig(t *testing.T) {
	store := &memStore{objs: map[string][]byte{}}
	rb := t.TempDir()
	b := vodkaPC(t, rb)
	b.CacheDir = filepath.Join(rb, "VodkaCache")
	s := VodkaSettings{LauncherConfig: `{"paths":{"gameDir":"Z:\\gone\\GTA","dataDir":"Z:\\gone\\data","cacheDir":"Z:\\gone\\cache"},"launch":{"console":"series-x","gameDisplay":"x"}}`,
		SettingsINI: "aniso = 16\n"}
	raw, _ := json.Marshal(s)
	store.objs["shadersync/vodka-settings.json"] = raw
	eb := settingsEngine(t, store, rb, b)
	if msg, err := eb.Restore(); err != nil || !strings.Contains(msg, "Vodka settings restored") {
		t.Fatal(msg, err)
	}
	var c struct {
		Paths  map[string]string
		Launch map[string]json.RawMessage
	}
	json.Unmarshal([]byte(read(t, b.Config)), &c)
	if c.Paths["gameDir"] != "" || c.Paths["dataDir"] != b.DataDir || c.Paths["cacheDir"] != b.CacheDir {
		t.Fatalf("folders from the last PC must not be used: %v", c.Paths)
	}
	if _, ok := c.Launch["gameDisplay"]; ok || string(c.Launch["console"]) != `"series-x"` {
		t.Fatalf("launch: %v", c.Launch)
	}
	if read(t, filepath.Join(b.DataDir, VodkaTitleDir, "settings.ini")) != "aniso = 16\n" {
		t.Fatal("settings.ini not restored into this PC's data folder")
	}
}

func TestSettingsGuards(t *testing.T) {
	store := &memStore{objs: map[string][]byte{}}
	old := []byte(`{"saved":"old","settingsIni":"taa = 0\n"}`)
	store.objs["shadersync/vodka-settings.json"] = old
	r := t.TempDir()
	tg := vodkaPC(t, r)
	write(t, filepath.Join(tg.DataDir, VodkaTitleDir, "settings.ini"), "taa = 1\n")
	e := settingsEngine(t, store, r, tg)

	// no restore this session: an automatic backup keeps the cloud copy
	e.BackupSettings(false)
	if string(store.objs["shadersync/vodka-settings.json"]) != string(old) {
		t.Fatal("defaults of a fresh PC replaced the owner's settings")
	}
	// the launcher is open: nothing is written
	e.LauncherRunning = func() (string, bool) { return "vodka-launcher.exe", true }
	if msg := e.RestoreSettings(); !strings.Contains(msg, "launcher is open") {
		t.Fatal(msg)
	}
	if read(t, filepath.Join(tg.DataDir, VodkaTitleDir, "settings.ini")) != "taa = 1\n" {
		t.Fatal("settings written while the launcher was open")
	}
	// Back up now uploads them anyway
	e.BackupSettings(true)
	if !strings.Contains(string(store.objs["shadersync/vodka-settings.json"]), "taa = 1") {
		t.Fatal("forced backup did not upload")
	}
	if n, ok := LauncherRunning([]proc{{name: "vodka.exe"}}); ok {
		t.Fatal("the game is not the launcher:", n)
	}
	if _, ok := LauncherRunning([]proc{{name: "VODKA-Launcher.exe"}}); !ok {
		t.Fatal("launcher not found")
	}
}

func js(s string) string { b, _ := json.Marshal(s); return string(b) }
