package wcs

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The made-up packs of test_ludusavi.js: hostile or unsupported ones are refused.

type ludPack struct {
	files                       map[string]string // path in mapping.yaml -> file in the pack
	extra, yaml, hash, children string
	backups                     int
	wantError                   string
}

func (p ludPack) stage(t *testing.T) (*manifest, string, error) {
	t.Helper()
	tmp := t.TempDir()
	game := filepath.Join(tmp, "x", "Game")
	put := func(rel string) string {
		f := filepath.Join(game, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, []byte("save"), 0o644); err != nil {
			t.Fatal(err)
		}
		return f
	}
	entries := ""
	for path, rel := range p.files {
		h, err := sha1File(put(rel))
		if err != nil {
			t.Fatal(err)
		}
		if p.hash != "" {
			h = p.hash
		}
		entries += fmt.Sprintf("      %q:\n        hash: %s\n        size: 4\n", path, h)
	}
	if p.extra != "" {
		put(p.extra)
	}
	children := p.children
	if children == "" {
		children = "[]"
	}
	one := "  - name: \".\"\n    when: \"2026-01-01T00:00:00Z\"\n    os: windows\n    files:\n" + entries + "    registry:\n      hash: ~\n    children: " + children + "\n"
	yaml := "---\nname: Game\ndrives:\n  drive-C: \"C:\"\nbackups:\n" + strings.Repeat(one, max(1, p.backups))
	if p.yaml != "" {
		yaml = p.yaml
	}
	if err := os.WriteFile(filepath.Join(game, "mapping.yaml"), []byte(yaml), 0o644); err != nil {
		t.Fatal(err)
	}
	return ludusaviStage(filepath.Join(tmp, "x"), tmp, "999998")
}

func TestHostilePacksAreRefused(t *testing.T) {
	ok := map[string]string{"C:/Users/u/Documents/Game/save.dat": "drive-C/Users/u/Documents/Game/save.dat"}
	for name, p := range map[string]ludPack{
		"path with ..":               {files: map[string]string{"C:/Users/u/Documents/Game/../../../../Windows/x.dll": "drive-C/Users/u/x.dll"}, wantError: "đường dẫn không hợp lệ"},
		"file not in mapping.yaml":   {files: ok, extra: "drive-C/Users/u/Documents/Game/extra.exe", wantError: "không có trong mapping.yaml"},
		"content differs from sha1":  {files: ok, hash: strings.Repeat("0", 40), wantError: "sai size/sha1"},
		"unmappable location":        {files: map[string]string{"C:/Windows/System32/x.dll": "drive-C/Windows/System32/x.dll"}, wantError: "không ánh xạ được"},
		"file straight in Documents": {files: map[string]string{"C:/Users/u/Documents/76561198676356199/save.dat": "drive-C/Users/u/Documents/76561198676356199/save.dat"}, wantError: "quá sát gốc"},
		"userdata of another app":    {files: map[string]string{"C:/Steam/userdata/1/42/remote/s.dat": "drive-C/Steam/userdata/1/42/remote/s.dat"}, wantError: "app khác"},
		"differential chain":         {files: ok, children: "\n      - name: diff", wantError: "không hiểu được"},
		"two backups in one pack":    {files: ok, backups: 2, wantError: "2 bản backup"},
		"unknown mapping.yaml line":  {files: ok, yaml: "---\nname: Game\nsurprise: true\n", wantError: "không hiểu được"},
	} {
		if _, _, err := p.stage(t); err == nil || !strings.Contains(err.Error(), p.wantError) {
			t.Errorf("%s: %v", name, err)
		}
	}
	m, _, err := ludPack{files: ok}.stage(t)
	if err != nil || len(m.Ext) != 1 || m.Ext[0] != (ext{"<home>/Documents/Game", false}) {
		t.Errorf("well-formed pack: %+v %v", m, err)
	}
}

func TestPackForAnotherMachineIsRefused(t *testing.T) {
	m, src, err := ludPack{files: map[string]string{"C:/Steam/steamapps/common/My Game/save.dat": "drive-C/Steam/steamapps/common/My Game/save.dat"}}.stage(t)
	if err != nil {
		t.Fatal(err)
	}
	e := &Engine{Steam: nowhere{}, Bases: map[string]string{}, Folders: Folders{Home: `C:\Users\u`}}
	refused := func(want string) {
		t.Helper()
		if _, err := e.ludusaviTargets(pack{src: src, manifest: m}, "999998", "1001", ""); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%v, want %s", err, want)
		}
	}
	refused("game chưa cài")
	e.Bases["999998"] = `C:\games\Some Other Game`
	refused("khác trong gói")
	m.lud.accounts = []string{"76561198676356199", "76561199670075775"}
	refused("không có tài khoản đang dùng")
}

type nowhere struct{}

func (nowhere) Roots() []string       { return nil }
func (nowhere) Running() bool         { return false }
func (nowhere) ActiveUser() string    { return "" }
func (nowhere) RunningApps() []string { return nil }
