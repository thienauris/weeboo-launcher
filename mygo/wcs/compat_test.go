package wcs_test

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"weeboo-launcher/mygo/internal/mocksaves"
	"weeboo-launcher/mygo/wcs"
)

// These tests run the Electron launcher's own wcs.js next to the Go code, each on a
// machine of its own in a temp folder, with a store that both share. They need
// node, and WCS_JS to name a checkout of the launcher, 0.4.2 or later.
//
//	$env:WCS_JS = "<folder>"; go test ./wcs
//	$env:WCS_R2 = "1"; go test ./wcs -run OldPacks -timeout 60m   # reads the real bucket

type box struct {
	t          *testing.T
	dir, store string
	bases      map[string]string
}

func newBox(t *testing.T, store string) *box {
	t.Helper()
	if os.Getenv("WCS_JS") == "" {
		t.Skip("WCS_JS is not set")
	}
	b := &box{t, t.TempDir(), store, map[string]string{}}
	if err := os.MkdirAll(filepath.Join(b.dir, `steam\userdata`), 0o755); err != nil {
		t.Fatal(err)
	}
	return b
}

func (b *box) install(appID, folder string) {
	b.bases[appID] = filepath.Join(b.dir, "bases", folder)
	j, _ := json.Marshal(b.bases)
	if err := errors.Join(os.MkdirAll(b.bases[appID], 0o755), os.WriteFile(filepath.Join(b.dir, "bases.json"), j, 0o644)); err != nil {
		b.t.Fatal(err)
	}
}

type noSteam struct{ root string }

func (s noSteam) Roots() []string     { return []string{s.root} }
func (noSteam) Running() bool         { return false }
func (noSteam) ActiveUser() string    { return "" }
func (noSteam) RunningApps() []string { return nil }

func (b *box) engine() *wcs.Engine {
	home := filepath.Join(b.dir, "home")
	return &wcs.Engine{
		Steam: noSteam{filepath.Join(b.dir, "steam")}, Store: &mocksaves.Dir{Path: b.store}, Bases: b.bases, Speed: 1000,
		Folders: wcs.Folders{Home: home, Local: filepath.Join(b.dir, "lad"), Roaming: filepath.Join(home, `AppData\Roaming`),
			ProgramData: filepath.Join(b.dir, "programdata"), Public: filepath.Join(b.dir, "public")},
		Web: func(string, string) ([]byte, error) { return nil, errors.New("offline") },
	}
}

// js calls a function of wcs.js on this machine.
func (b *box) js(command string, args ...any) map[string]any {
	b.t.Helper()
	a, _ := json.Marshal(args)
	out, err := exec.Command("node", "testdata/wcs.cjs", os.Getenv("WCS_JS"), b.dir, b.store, command, string(a)).Output()
	var r map[string]any
	if err != nil || json.Unmarshal(out, &r) != nil {
		b.t.Fatalf("wcs.js %s: %v %s", command, err, out)
	}
	return r
}

func (b *box) write(rel, body string) {
	b.t.Helper()
	f := filepath.Join(b.dir, rel)
	old := time.Date(2021, 3, 4, 5, 6, 7, 0, time.UTC)
	if err := errors.Join(os.MkdirAll(filepath.Dir(f), 0o755), os.WriteFile(f, []byte(body), 0o644), os.Chtimes(f, old, old)); err != nil {
		b.t.Fatal(err)
	}
}

// files are all files of the machine with their content and time, without the base
// records and what was only there for the test.
func (b *box) files() map[string]string {
	out := map[string]string{}
	err := filepath.WalkDir(b.dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || d.Name() == "bases.json" || strings.HasPrefix(p, filepath.Join(b.dir, "lad", "WeebooLauncher")) {
			return err
		}
		body, err := os.ReadFile(p)
		st, _ := os.Stat(p)
		rel, _ := filepath.Rel(b.dir, p)
		out[rel] = fmt.Sprintf("%x %s", sha256.Sum256(body), st.ModTime().UTC().Format(time.DateTime))
		return err
	})
	if err != nil {
		b.t.Error(err)
	}
	return out
}

// record is the machine's base record, as both launchers understand it.
func (b *box) record(appID, account string) string {
	raw, _ := os.ReadFile(filepath.Join(b.dir, `lad\WeebooLauncher\save-`+appID+".json"))
	var m map[string]map[string]any
	_ = json.Unmarshal(raw, &m)
	return fmt.Sprint(m[account])
}

func same(t *testing.T, what string, a, b *box) {
	t.Helper()
	fa, fb := a.files(), b.files()
	if !maps.Equal(fa, fb) {
		for _, k := range slices.Sorted(maps.Keys(fa)) {
			if fa[k] != fb[k] {
				t.Errorf("%s: %s: Go %q, JS %q", what, k, fa[k], fb[k])
			}
		}
		for k := range fb {
			if fa[k] == "" {
				t.Errorf("%s: only JS wrote %s", what, k)
			}
		}
	}
}

const (
	raider, wukong = "750920", "2358720"
	me, you        = "716090471", "123456789"
)

func steamID(account string) string {
	n, _ := strconv.ParseUint(account, 10, 64)
	return strconv.FormatUint(n+76561197960265728, 10)
}

// played is a machine with saves in every kind of place.
func played(t *testing.T, store string) *box {
	b := newBox(t, store)
	b.install(wukong, "BlackMythWukong")
	b.write(`steam\userdata\`+me+`\`+raider+`\remote\slot.sav`, strings.Repeat("cloud ", 5000))
	b.write(`steam\userdata\`+me+`\`+raider+`\remote\sub dir\a & b (1).sav`, "x")
	b.write(`steam\userdata\`+me+`\`+raider+`\remote\empty.sav`, "")
	b.write(`home\Documents\Shadow of the Tomb Raider\`+steamID(me)+`\save1.dat`, "tomb")
	b.write(`bases\BlackMythWukong\b1\Saved\SaveGames\`+steamID(me)+`\ArchiveSaveFile.1.sav`, "monkey")
	b.write(`lad\b1\Saved\Config\Windows\GameUserSettings.ini`, "config")
	return b
}

func (b *box) backup(appID string) string {
	b.t.Helper()
	r, err := b.engine().Backup(appID, wcs.Who{Account: me}, wcs.Auto, false)
	if err != nil {
		b.t.Fatal(err)
	}
	return r.ID
}

// restoreBoth restores a version with Go and with wcs.js, on two new machines.
func restoreBoth(t *testing.T, store, appID, version, account, folder string) (g, j *box, goErr error, js map[string]any) {
	t.Helper()
	g, j = newBox(t, store), newBox(t, store)
	if folder != "" {
		g.install(appID, folder)
		j.install(appID, folder)
	}
	_, goErr = g.engine().Restore(appID, version, wcs.Who{Account: account})
	js = j.js("restore", appID, version, map[string]string{"account": account})
	return g, j, goErr, js
}

func TestPacksRestoreTheSame(t *testing.T) {
	for _, appID := range []string{raider, wukong} {
		store := t.TempDir()
		b := played(t, store)
		versions := map[string]string{"made by Go": b.backup(appID)}
		r := b.js("backup", appID, map[string]string{"account": me, "kind": "main"})
		versions["made by JS"], _ = r["versionId"].(string)
		for what, v := range versions {
			for _, account := range []string{me, you} {
				folder := ""
				if appID == wukong {
					folder = "BlackMythWukong"
				}
				g, j, err, js := restoreBoth(t, store, appID, v, account, folder)
				if err != nil || js["error"] != nil {
					t.Fatal(what, err, js)
				}
				same(t, appID+" "+what+" for "+account, g, j)
				if n := len(g.files()); n < 2 {
					t.Errorf("%s: only %d files restored", what, n)
				}
				if a, b := g.record(appID, account), j.record(appID, account); a != b || a == "map[]" {
					t.Errorf("%s: base record: Go %s, JS %s", what, a, b)
				}
			}
		}
	}
}

func TestNamesOutsideTheCodePage(t *testing.T) { // the tar.exe of Windows writes these as "?", Go keeps them
	store := t.TempDir()
	b := newBox(t, store)
	b.write(`steam\userdata\`+me+`\`+raider+`\remote\tiến trình.sav`, "a")
	b.write(`steam\userdata\`+me+`\`+raider+`\remote\存档.sav`, "b")
	g, j, err, js := restoreBoth(t, store, raider, b.backup(raider), me, "")
	if err != nil || js["error"] != nil {
		t.Fatal(err, js)
	}
	same(t, "unicode names, made by Go", g, j)
	if !maps.Equal(g.files(), b.files()) {
		t.Error(g.files(), b.files())
	}
	v, _ := b.js("backup", raider, map[string]string{"account": me, "kind": "main"})["versionId"].(string)
	g, j, err, js = restoreBoth(t, store, raider, v, me, "")
	if err != nil || js["error"] != nil {
		t.Fatal(err, js)
	}
	same(t, "unicode names, made by JS", g, j)
}

func TestBaseRecordsAreShared(t *testing.T) {
	slot := `steam\userdata\` + me + `\` + raider + `\remote\slot.sav`
	goOn := func(b *box) { // goes on from the latest version: no question, nothing written
		t.Helper()
		if s, err := b.engine().Sync(raider, me, ""); err != nil || s.Ask != nil || s.Files != 0 {
			t.Errorf("Go: %+v %v", s, err)
		}
		if r := b.js("sync", raider, map[string]string{"account": me}); r["action"] != "skip" || r["reason"] != "keep" {
			t.Error("JS:", r)
		}
	}
	for _, by := range []string{"Go", "JS"} {
		store := t.TempDir()
		b := played(t, store)
		backup := func() string {
			if by == "Go" {
				return b.backup(raider)
			}
			v, _ := b.js("backup", raider, map[string]string{"account": me})["versionId"].(string)
			return v
		}
		backup()
		b.write(slot, strings.Repeat("cloud ", 5001)) // played on
		goOn(b)
		// the next backup of either is a normal one
		if r, err := b.engine().Backup(raider, wcs.Who{Account: me}, wcs.Auto, false); err != nil || r.Side {
			t.Errorf("after %s: %+v %v", by, r, err)
		}
		if r := b.js("backup", raider, map[string]string{"account": me}); r["side"] != false {
			t.Errorf("after %s: %v", by, r)
		}
		goOn(b)
		// a session kept apart is a question to both, and settled for both
		side, err := b.engine().Backup(raider, wcs.Who{Account: me}, wcs.Auto, true)
		if err != nil || !side.Side && !side.Unchanged {
			t.Error(side, err)
		}
		b.write(slot, strings.Repeat("apart ", 5000))
		if by == "Go" {
			_, _ = b.engine().Backup(raider, wcs.Who{Account: me}, wcs.Auto, true)
		} else {
			b.js("backup", raider, map[string]any{"account": me, "side": true})
		}
		goOn(b) // it is this machine's own side version
		other := newBox(t, store)
		s, err := other.engine().Sync(raider, me, "")
		r := other.js("sync", raider, map[string]string{"account": me})
		if o, _ := r["options"].([]any); err != nil || len(s.Ask) != 2 || len(o) != 2 || !s.Ask[1].Side {
			t.Errorf("another machine: Go %+v %v, JS %v", s, err, r)
		}
	}
}

/* ---------- the old packs, all real ones ---------- */

// ludusaviGames is the table of test_ludusavi.js.
var ludusaviGames = []struct{ app, account, folder string }{
	{"750920", me, ""}, {"242640", me, ""}, {"698670", me, ""},
	{"1659420", me, "Uncharted Legacy of Thieves Collection"},
	{"2050650", me, "RESIDENT EVIL 4  BIOHAZARD RE4"},
	{"3764200", me, "RESIDENT EVIL requiem BIOHAZARD requiem"},
	{"2358720", "1709810047", "BlackMythWukong"}, // two accounts in one pack: 76561199670075775 is one
	{"1057090", me, ""},
}

func TestOldPacks(t *testing.T) {
	if os.Getenv("WCS_R2") == "" {
		t.Skip("WCS_R2 is not set")
	}
	r2 := wcs.R2{} // only List and Get are called
	restored, refused, files := 0, 0, 0
	for _, g := range ludusaviGames {
		prefix := "users/639/games/steam-" + g.app + "/"
		objs, err := r2.List(prefix)
		if err != nil {
			t.Fatal(err)
		}
		for _, o := range objs {
			name, ok := strings.CutPrefix(o.Key, prefix+"versions/")
			id, isZip := strings.CutSuffix(name, ".zip")
			if !ok || !isZip {
				continue
			}
			t.Run(g.app+"/"+id, func(t *testing.T) {
				store := t.TempDir()
				for _, key := range []string{o.Key, prefix + "metadata/" + id + ".json"} {
					f := filepath.Join(store, filepath.FromSlash(key))
					_ = os.MkdirAll(filepath.Dir(f), 0o755)
					if _, err := r2.Get(key, f); err != nil && !errors.Is(err, wcs.ErrNotFound) {
						t.Fatal(err)
					}
				}
				a, b, goErr, js := restoreBoth(t, store, g.app, id, g.account, g.folder)
				same(t, id, a, b)
				if (goErr != nil) != (js["error"] != nil) {
					t.Fatalf("Go %v, JS %v", goErr, js)
				}
				if goErr != nil {
					refused++
					if !strings.Contains(goErr.Error(), "chỉ chứa dữ liệu registry") || goErr.Error() != js["error"] || len(a.files()) != 0 {
						t.Errorf("Go %v\nJS %v", goErr, js["error"])
					}
					return
				}
				restored++
				files += len(a.files())
				if x, y := a.record(g.app, g.account), b.record(g.app, g.account); x != y {
					t.Errorf("base record: Go %s, JS %s", x, y)
				}
			})
		}
	}
	t.Logf("%d versions restored (%d files), %d refused", restored, files, refused)
}
