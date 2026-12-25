package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Config is what the owner chose: the extra cache folders and the game to watch.
// It is kept next to the exe and in the bucket, so the next rental knows it.
type Config struct {
	// Folders are ticked in "Find caches", stored portably ("%LOCALAPPDATA%\Vodka\shaders").
	Folders []string `json:"folders"`
	// GameExes are the process names to watch, lower case. Empty means DefaultGameExes.
	GameExes []string `json:"gameExes,omitempty"`
	// VodkaOff turns the built-in Vodka profile off; VodkaSeen remembers that a
	// Vodka install was found, so the next rental restores its cache even before
	// vodka.exe is found there.
	VodkaOff  bool `json:"vodkaOff,omitempty"`
	VodkaSeen bool `json:"vodkaSeen,omitempty"`
	// VodkaCacheBeside remembers that the cache sat in a "cache" folder beside
	// vodka.exe, so a fresh install elsewhere gets it restored there too.
	VodkaCacheBeside bool `json:"vodkaCacheBeside,omitempty"`
	// VodkaCache is the Vodka cache folder the last PC used, portable
	// ("%APPDATA%\app.skuza.vodka\cache" or "%VODKA%\cache" beside vodka.exe).
	VodkaCache string `json:"vodkaCache,omitempty"`
	// VodkaExe and VodkaVersion are the vodka.exe found last time (portable) and
	// its version, so a fresh rental where the launcher has not run yet still
	// finds the exe, or at least uses the same cache key.
	VodkaExe     string `json:"vodkaExe,omitempty"`
	VodkaVersion string `json:"vodkaVersion,omitempty"`
	// VodkaBuild is the VODKA-BUILD-ID of that vodka.exe: the remembered version
	// is only used for the same build.
	VodkaBuild string `json:"vodkaBuild,omitempty"`
	// VodkaGameDir is the game's folder from the launcher settings (portable):
	// any process running from it counts as the game.
	VodkaGameDir string `json:"vodkaGameDir,omitempty"`
	// GamePath is the exe the owner picked, GameFolder the folder picked in "Find caches".
	// Both are portable and used to find the Vodka version.
	GamePath   string `json:"gamePath,omitempty"`
	GameFolder string `json:"gameFolder,omitempty"`
	UpdatedAt  string `json:"updatedAt"`
}

// ConfigKey is the config's place in the bucket.
const ConfigKey = Prefix + "config.json"

// Exes returns the process names to watch.
func (c Config) Exes() []string {
	if len(c.GameExes) == 0 {
		return DefaultGameExes
	}
	return c.GameExes
}

// LoadConfigFile reads a config; a missing or broken file gives ok=false.
func LoadConfigFile(path string) (Config, bool) {
	var c Config
	b, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(b, &c) != nil {
		return Config{}, false
	}
	return c, true
}

// SaveConfigFile writes a config atomically.
func SaveConfigFile(path string, c Config) error {
	b, _ := json.MarshalIndent(c, "", "  ")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + tmpSuffix
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return replaceFile(tmp, path)
}

// Newer picks the config saved last.
func Newer(a Config, aok bool, b Config, bok bool) (Config, bool) {
	switch {
	case aok && bok:
		if b.UpdatedAt > a.UpdatedAt {
			return b, true
		}
		return a, true
	case aok:
		return a, true
	case bok:
		return b, true
	}
	return Config{}, false
}

// ConfigPath is ShaderSync.json next to the exe, or in dataDir when the exe's
// folder is not writable.
func ConfigPath(dataDir string) string {
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		probe := filepath.Join(dir, ".shadersync-write-test"+tmpSuffix)
		if f, err := os.Create(probe); err == nil {
			f.Close()
			os.Remove(probe)
			return filepath.Join(dir, "ShaderSync.json")
		}
	}
	return filepath.Join(dataDir, "ShaderSync.json")
}

// roots lists the known folders a path is stored relative to, longest first so
// %LOCALAPPDATA% wins over %USERPROFILE%.
func (e Env) roots() [][2]string {
	r := [][2]string{
		{"%LOCALAPPDATA%", e.LocalAppData},
		{"%APPDATA%", e.AppData},
		{"%LOCALAPPDATALOW%", e.LocalLow},
		{"%DOCUMENTS%", e.Documents},
		{"%SAVEDGAMES%", e.SavedGames},
		{"%PROGRAMDATA%", e.ProgramData},
		{"%USERPROFILE%", e.UserProfile},
	}
	var out [][2]string
	for _, x := range r {
		if x[1] != "" {
			out = append(out, x)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return len(out[i][1]) > len(out[j][1]) })
	return out
}

// Portable writes a path relative to a known folder, so it still points to the
// right place on a rental machine with another user name.
func (e Env) Portable(p string) string {
	p = filepath.Clean(p)
	for _, r := range e.roots() {
		root := filepath.Clean(r[1])
		if strings.EqualFold(p, root) {
			return r[0]
		}
		if len(p) > len(root) && strings.EqualFold(p[:len(root)], root) && p[len(root)] == '\\' {
			return r[0] + p[len(root):]
		}
	}
	return p
}

// Expand turns a portable path back into a path on this machine. A root this
// machine does not have gives "".
func (e Env) Expand(p string) string {
	if !strings.HasPrefix(p, "%") {
		return p
	}
	name, rest, _ := strings.Cut(p[1:], "%")
	for _, r := range e.roots() {
		if strings.EqualFold(r[0], "%"+name+"%") {
			return filepath.Clean(r[1] + rest)
		}
	}
	return ""
}

// ExtraToken names a ticked folder inside the zip; the same portable path gives
// the same token on every machine.
func ExtraToken(portable string) string {
	h := sha256.Sum256([]byte(strings.ToLower(portable)))
	return "extra-" + hex.EncodeToString(h[:])[:10]
}

// AllSources is the built-in folders plus the ticked ones. A ticked folder that
// is already built in, or that this machine cannot place, is left out.
// more (the Vodka cache) come right after the built-in folders.
func AllSources(e Env, folders []string, more ...Source) []Source {
	s := Sources(e)
	seen := map[string]bool{}
	for _, x := range s {
		seen[strings.ToLower(filepath.Clean(x.Dir))] = true
	}
	for _, x := range more {
		if k := strings.ToLower(filepath.Clean(x.Dir)); x.Dir != "" && !seen[k] {
			seen[k] = true
			s = append(s, x)
		}
	}
	for _, f := range folders {
		dir := e.Expand(f)
		if dir == "" || seen[strings.ToLower(dir)] {
			continue
		}
		seen[strings.ToLower(dir)] = true
		s = append(s, Source{Token: ExtraToken(f), Label: f, Dir: dir})
	}
	return s
}

// SameFile dedupes Scan results when ticked folders overlap: the first source wins.
func dedupeFiles(files []FileRef) []FileRef {
	seen := map[string]bool{}
	out := files[:0]
	for _, f := range files {
		k := strings.ToLower(f.Abs)
		if !seen[k] {
			seen[k] = true
			out = append(out, f)
		}
	}
	return out
}

/* ---------- Vodka version ---------- */

var (
	vodkaName   = regexp.MustCompile(`(?i)vodka`)
	versionText = regexp.MustCompile(`\d+(\.\d+)+[\w.+-]*`)
	versionDLL  = windows.NewLazySystemDLL("version.dll")
	pVerSize    = versionDLL.NewProc("GetFileVersionInfoSizeW")
	pVerInfo    = versionDLL.NewProc("GetFileVersionInfoW")
	pVerQuery   = versionDLL.NewProc("VerQueryValueW")
)

// FileVersion reads an exe's fixed file version ("0.8.1"); "" if it has none.
func FileVersion(path string) string {
	p := u16(path)
	n, _, _ := pVerSize.Call(uintptr(unsafe.Pointer(p)), 0)
	if n == 0 {
		return ""
	}
	buf := make([]byte, n)
	if r, _, _ := pVerInfo.Call(uintptr(unsafe.Pointer(p)), 0, n, uintptr(unsafe.Pointer(&buf[0]))); r == 0 {
		return ""
	}
	var fixed *windows.VS_FIXEDFILEINFO
	var ln uint32
	if r, _, _ := pVerQuery.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(u16(`\`))), uintptr(unsafe.Pointer(&fixed)), uintptr(unsafe.Pointer(&ln))); r == 0 || fixed == nil {
		return ""
	}
	v := []uint32{fixed.FileVersionMS >> 16, fixed.FileVersionMS & 0xffff, fixed.FileVersionLS >> 16, fixed.FileVersionLS & 0xffff}
	if v[0]|v[1]|v[2]|v[3] == 0 {
		return ""
	}
	parts := []string{}
	for i, x := range v {
		if i == 3 && x == 0 {
			break
		}
		parts = append(parts, itoa(int(x)))
	}
	return strings.Join(parts, ".")
}

func itoa(n int) string {
	if n < 10 {
		return string(rune('0' + n))
	}
	return itoa(n/10) + string(rune('0'+n%10))
}

// versionFile reads a version written in a small text or JSON file.
func versionFile(dir string) string {
	for _, name := range []string{"vodka.version", "VERSION", "version.txt", "version.json", "vodka.json"} {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil || len(b) > 64<<10 {
			continue
		}
		text := string(b)
		if strings.HasSuffix(name, ".json") {
			var v struct {
				Version string `json:"version"`
			}
			if json.Unmarshal(b, &v) != nil {
				continue
			}
			text = v.Version
		}
		if m := versionText.FindString(text); m != "" && len(m) <= 32 {
			return m
		}
	}
	return ""
}

// VodkaVersion finds the Vodka exe in the picked game exe's folder or the picked
// game folder (and one level below), and reads its file version, or a version
// file next to it. "" when there is no Vodka or no version.
func VodkaVersion(dirs ...string) (version, from string) {
	var exes []string
	for _, d := range dirs {
		if d == "" {
			continue
		}
		for _, pat := range []string{"*.exe", `*\*.exe`} {
			m, _ := filepath.Glob(filepath.Join(d, pat))
			for _, x := range m {
				if vodkaName.MatchString(filepath.Base(x)) {
					exes = append(exes, x)
				}
			}
		}
	}
	for _, x := range exes {
		if v := FileVersion(x); v != "" {
			return v, x
		}
		if v := versionFile(filepath.Dir(x)); v != "" {
			return v, filepath.Dir(x)
		}
	}
	// a Vodka folder without a versioned exe may still carry a version file
	for _, d := range dirs {
		if d != "" && vodkaName.MatchString(d) {
			if v := versionFile(d); v != "" {
				return v, d
			}
		}
	}
	return "", ""
}

func nowStamp() string { return time.Now().UTC().Format(time.RFC3339) }
