package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Vodka keeps translated shaders (shaders), driver pipeline blobs (pipelines),
// decoded DirectStorage results (dstorage), patched game images (images) and
// warm-manifest-v1.bin in its cache folder. The launcher passes the folder set
// in Settings > Launcher > Folders ("Shader cache"), stored as paths.cacheDir in
// launcher-config.json; by default %APPDATA%\app.skuza.vodka\cache. vodka.exe
// alone uses LARP_CACHE_DIR, a cache folder beside it, or
// %LOCALAPPDATA%\larp\cache (git.gtahub.st/skuza/vodka, read only). The data
// folder holds saves and settings, so it is never backed up unless the owner
// ticks it in "Find caches".

// VodkaCacheToken names the Vodka cache inside the zip. It is the same wherever
// the cache lives, so a backup made from a portable install restores into
// whatever folder Vodka will use on the next rental.
const VodkaCacheToken = "vodka-cache"

// VodkaInfo is what ShaderSync knows about the Vodka install on this machine.
type VodkaInfo struct {
	Exe         string // vodka.exe, "" if not found
	Version     string
	VersionFrom string
	CacheDir    string // where Vodka reads and writes its cache
	CacheHow    string // why, see larpDir
	DataDir     string
	// GameDir is the game's folder from the launcher settings ("Game"), "" if unknown.
	GameDir string
	// Build is the VODKA-BUILD-ID stamped into vodka.exe, "" if none.
	Build string
	// LauncherConfig is the launcher-config.json that was read, "" if none.
	LauncherConfig string
}

// runningExePaths lists the full paths of running processes; tests replace it.
var runningExePaths = func() []string {
	var out []string
	for _, p := range processes() {
		if vodkaName.MatchString(p.name) {
			if path := processPath(p.pid); path != "" {
				out = append(out, path)
			}
		}
	}
	return out
}

// findVodkaExe looks for vodka.exe in dirs (and one level below), next to a
// running Vodka process, and in %LOCALAPPDATA%\Programs\*. vodka-launcher.exe
// counts too: the README says to keep it beside vodka.exe.
func findVodkaExe(env Env, dirs []string) string {
	var cands []string
	for _, d := range dirs {
		if d == "" {
			continue
		}
		cands = append(cands, filepath.Join(d, "vodka.exe"))
		m, _ := filepath.Glob(filepath.Join(d, "*", "vodka.exe"))
		cands = append(cands, m...)
		cands = append(cands, filepath.Join(d, "vodka-launcher.exe"))
	}
	for _, p := range runningExePaths() {
		cands = append(cands, filepath.Join(filepath.Dir(p), "vodka.exe"), p)
	}
	if env.LocalAppData != "" {
		m, _ := filepath.Glob(filepath.Join(env.LocalAppData, "Programs", "*", "vodka.exe"))
		cands = append(cands, m...)
	}
	for _, c := range cands {
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			if strings.EqualFold(filepath.Base(c), "vodka.exe") {
				return c
			}
		}
	}
	for _, c := range cands { // only the launcher was found: vodka.exe belongs beside it
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			return filepath.Join(filepath.Dir(c), "vodka.exe")
		}
	}
	return ""
}

// VodkaAppID is the launcher's Tauri identifier. Its settings live in
// %APPDATA%\app.skuza.vodka\launcher-config.json, or beside a portable
// launcher (launcher/src-tauri: main.rs base_dir, config.rs Config::load).
const VodkaAppID = "app.skuza.vodka"

// VodkaBigSubs are cache subfolders that can hold many GB: dstorage is the
// decoded DirectStorage texture store (BCPack results, 16 GiB cap by default,
// keyed by the game file's path, size and time). It is backed up only while
// under VodkaBigLimit, or when ticked.
var VodkaBigSubs = []string{"dstorage"}

// VodkaSkipSubs are never backed up unless ticked: images holds the patched
// copies of the game exe and its DLLs, which Vodka makes again at every launch.
var VodkaSkipSubs = []string{"images"}

// VodkaBigLimit is the size of VodkaBigSubs still backed up by default.
var VodkaBigLimit int64 = 2 << 30

// launcherPaths is the "paths" object of launcher-config.json.
type launcherPaths struct {
	GameDir  string `json:"gameDir"`
	LarpExe  string `json:"larpExe"`
	DataDir  string `json:"dataDir"`
	CacheDir string `json:"cacheDir"`
}

// readLauncherConfig parses one launcher-config.json; ok is false when the
// file is missing or not JSON.
func readLauncherConfig(path string) (launcherPaths, bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return launcherPaths{}, false
	}
	var c struct {
		Paths launcherPaths `json:"paths"`
	}
	if json.Unmarshal(bytes.TrimPrefix(b, []byte("\xef\xbb\xbf")), &c) != nil {
		return launcherPaths{}, false
	}
	return c.Paths, true
}

// launcherConfigFiles lists where the launcher may keep its settings, in the
// launcher's own order: beside a portable launcher first, then %APPDATA%.
func launcherConfigFiles(env Env, dirs []string, exe string) []string {
	var out []string
	add := func(d string) {
		if d != "" {
			out = append(out, filepath.Join(d, "launcher-config.json"))
		}
	}
	for _, p := range runningExePaths() {
		add(filepath.Dir(p))
	}
	if exe != "" {
		add(filepath.Dir(exe))
		add(filepath.Dir(filepath.Dir(exe)))
	}
	for _, d := range dirs {
		add(d)
	}
	if env.AppData != "" {
		add(filepath.Join(env.AppData, VodkaAppID))
	}
	return out
}

// larpDir resolves Vodka's cache or data folder:
//  1. the folder set in the Vodka launcher's settings,
//  2. the LARP_CACHE_DIR / LARP_DATA_DIR environment variable,
//  3. %APPDATA%\app.skuza.vodka\<name>, the launcher's default, if it exists,
//  4. <name> beside vodka.exe (portable install), if it exists,
//  5. %LOCALAPPDATA%\larp\<name>, vodka.exe's own default, if it exists,
//  6. else the launcher's default, which is what a fresh launcher will use.
func larpDir(env Env, getenv func(string) string, exe, configured, envVar, name string) (dir, how string) {
	if c := strings.TrimSpace(configured); c != "" {
		return filepath.Clean(c), LauncherHow
	}
	if v := strings.TrimSpace(getenv(envVar)); v != "" {
		return filepath.Clean(v), envVar
	}
	launcher := ""
	if env.AppData != "" {
		launcher = filepath.Join(env.AppData, VodkaAppID, name)
		if dirExists(launcher) {
			return launcher, DefaultHow
		}
	}
	if exe != "" {
		if p := filepath.Join(filepath.Dir(exe), name); dirExists(p) {
			return p, BesideHow
		}
	}
	if env.LocalAppData != "" {
		if p := filepath.Join(env.LocalAppData, "larp", name); dirExists(p) {
			return p, "vodka.exe default"
		}
	}
	if launcher == "" {
		return "", ""
	}
	return launcher, DefaultHow + ", not created yet"
}

// Ways the cache folder was found, shown in the window.
const (
	LauncherHow = "Vodka launcher settings"
	BesideHow   = "beside vodka.exe"
	DefaultHow  = "launcher default"
	RememberHow = "as on the last PC"
)

// FindVodka finds vodka.exe, its version and its cache and data folders. dirs
// are the picked game exe's folder and the picked game folder.
func FindVodka(env Env, getenv func(string) string, dirs []string) VodkaInfo {
	var v VodkaInfo
	var lc launcherPaths
	files := launcherConfigFiles(env, dirs, "")
	for _, f := range files {
		if c, ok := readLauncherConfig(f); ok {
			lc, v.LauncherConfig = c, f
			break
		}
	}
	if p := strings.TrimSpace(lc.LarpExe); p != "" && strings.EqualFold(filepath.Base(p), "vodka.exe") && fileExists(p) {
		v.Exe = filepath.Clean(p)
	} else {
		v.Exe = findVodkaExe(env, dirs)
	}
	if v.LauncherConfig == "" && v.Exe != "" { // a portable launcher beside vodka.exe
		for _, f := range launcherConfigFiles(Env{}, nil, v.Exe) {
			if c, ok := readLauncherConfig(f); ok {
				lc, v.LauncherConfig = c, f
				break
			}
		}
	}
	if v.Exe != "" {
		if ver := FileVersion(v.Exe); ver != "" {
			v.Version, v.VersionFrom = ver, v.Exe
		} else if ver := versionFile(filepath.Dir(v.Exe)); ver != "" {
			v.Version, v.VersionFrom = ver, filepath.Dir(v.Exe)
		}
	}
	if v.Version == "" {
		v.Version, v.VersionFrom = VodkaVersion(dirs...)
	}
	if g := strings.TrimSpace(lc.GameDir); g != "" {
		v.GameDir = filepath.Clean(g)
	}
	v.CacheDir, v.CacheHow = larpDir(env, getenv, v.Exe, lc.CacheDir, "LARP_CACHE_DIR", "cache")
	v.DataDir, _ = larpDir(env, getenv, v.Exe, lc.DataDir, "LARP_DATA_DIR", "data")
	if v.Exe != "" {
		v.Build = BuildID(v.Exe)
	}
	if v.Version == "" {
		var logDirs []string
		for _, base := range []string{env.LocalAppData, env.AppData} {
			if base != "" {
				logDirs = append(logDirs, filepath.Join(base, VodkaAppID, "logs"))
			}
		}
		if v.LauncherConfig != "" {
			logDirs = append(logDirs, filepath.Join(filepath.Dir(v.LauncherConfig), "logs"))
		}
		logDirs = append(logDirs, v.DataDir)
		if ver, from := LogVersion(v.Build, logDirs...); ver != "" {
			v.Version, v.VersionFrom = ver, from
		}
	}
	return v
}

// buildMarker precedes the build identity Vodka stamps into vodka.exe
// (apps/larp/src/main.rs: "VODKA-BUILD-ID:<commit>-<time>;").
var buildMarker = []byte("VODKA-BUILD-ID:")

// BuildID reads the build identity from vodka.exe, "" if it has none.
func BuildID(exe string) string {
	f, err := os.Open(exe)
	if err != nil {
		return ""
	}
	defer f.Close()
	const chunk, keep = 4 << 20, 96 // keep: marker + the longest id + ';'
	buf := make([]byte, keep+chunk)
	carry := 0
	for {
		n, err := io.ReadFull(f, buf[carry:])
		data := buf[:carry+n]
		end := err != nil
		for off := 0; ; {
			i := bytes.Index(data[off:], buildMarker)
			if i < 0 {
				break
			}
			start := off + i + len(buildMarker)
			rest := data[start:min(len(data), start+65)]
			if j := bytes.IndexByte(rest, ';'); j > 0 && buildIDText.Match(rest[:j]) {
				return string(rest[:j])
			}
			off = start
		}
		if end {
			return ""
		}
		carry = copy(buf, data[len(data)-keep:])
	}
}

var buildIDText = regexp.MustCompile(`^[0-9A-Za-z._-]+$`)

// logLine is the line Vodka logs at every start (apps/larp/src/main.rs):
// vodka build version="0.9.2" build="VODKA-BUILD-ID:<id>;"
var logLine = regexp.MustCompile(`vodka build version="([0-9][^"]{0,31})"(?:[^\n]*?build="VODKA-BUILD-ID:([^;"]+);?")?`)

// LogVersion finds the Vodka version in the newest *.log files of dirs. With
// a build ID, a line naming another build (an older Vodka) is skipped.
func LogVersion(build string, dirs ...string) (version, from string) {
	type logFile struct {
		path string
		mod  time.Time
	}
	var logs []logFile
	for _, d := range dirs {
		ents, _ := os.ReadDir(d)
		for _, e := range ents {
			if e.IsDir() || !strings.EqualFold(filepath.Ext(e.Name()), ".log") {
				continue
			}
			if fi, err := e.Info(); err == nil {
				logs = append(logs, logFile{filepath.Join(d, e.Name()), fi.ModTime()})
			}
		}
	}
	sort.Slice(logs, func(i, j int) bool { return logs[i].mod.After(logs[j].mod) })
	for _, l := range logs {
		b := tail(l.path, 8<<20)
		ms := logLine.FindAllSubmatch(b, -1)
		for i := len(ms) - 1; i >= 0; i-- { // newest line first
			ver, lb := string(ms[i][1]), string(ms[i][2])
			if build != "" && lb != "" && lb != build {
				continue
			}
			return ver, l.path
		}
	}
	return "", ""
}

// tail reads at most the last n bytes of a file.
func tail(path string, n int64) []byte {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil
	}
	off := max(0, st.Size()-n)
	b := make([]byte, st.Size()-off)
	if _, err := f.ReadAt(b, off); err != nil && err != io.EOF {
		return nil
	}
	return b
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

// PortableCache is the cache folder as stored in the settings: relative to
// %APPDATA% and the other known folders, or to vodka.exe ("%VODKA%\cache").
func (v VodkaInfo) PortableCache(env Env) string {
	if v.CacheDir == "" {
		return ""
	}
	if v.Exe != "" && insideDir(v.CacheDir, filepath.Dir(v.Exe)) {
		rel, _ := filepath.Rel(filepath.Dir(v.Exe), v.CacheDir)
		return filepath.Join("%VODKA%", rel)
	}
	return env.Portable(v.CacheDir)
}

// UseRemembered applies the cache folder the last PC used (from the settings)
// when nothing on this PC says where it is yet: no launcher setting, no
// LARP_CACHE_DIR and no existing cache folder. Restoring it there makes the
// launcher or Vodka find it, as on the PC that backed it up.
func (v *VodkaInfo) UseRemembered(env Env, portable string) {
	if portable == "" || !strings.HasSuffix(v.CacheHow, "not created yet") {
		return
	}
	var dir string
	if rest, ok := strings.CutPrefix(portable, "%VODKA%"); ok {
		if v.Exe == "" {
			return
		}
		dir = filepath.Join(filepath.Dir(v.Exe), rest)
	} else {
		dir = env.Expand(portable)
		if filepath.IsAbs(portable) && !dirExists(filepath.Dir(dir)) {
			return // a custom folder on a drive or path this PC does not have
		}
	}
	if dir != "" {
		v.CacheDir, v.CacheHow = filepath.Clean(dir), RememberHow
	}
}

// VodkaSub is one subfolder of the Vodka cache, measured.
type VodkaSub struct {
	Name  string
	Size  int64
	Files int
	Big   bool // one of VodkaBigSubs
	Skip  bool // one of VodkaSkipSubs
}

// VodkaSubs measures each subfolder of the cache, plus the loose files at its
// top ("files"). Known folders come first in a fixed order.
func VodkaSubs(cache string) []VodkaSub {
	ents, err := os.ReadDir(cache)
	if err != nil {
		return nil
	}
	order := map[string]int{"shaders": 1, "pipelines": 2, "dstorage": 3, "images": 4}
	var subs []VodkaSub
	var loose VodkaSub
	loose.Name = "files"
	for _, e := range ents {
		if e.IsDir() {
			m := measure(filepath.Join(cache, e.Name()))
			subs = append(subs, VodkaSub{Name: e.Name(), Size: m.Size, Files: m.Files, Big: isBigSub(e.Name()), Skip: isSkipSub(e.Name())})
		} else if fi, err := e.Info(); err == nil {
			loose.Size += fi.Size()
			loose.Files++
		}
	}
	sort.SliceStable(subs, func(i, j int) bool {
		oi, oj := order[strings.ToLower(subs[i].Name)], order[strings.ToLower(subs[j].Name)]
		if oi == 0 {
			oi = 99
		}
		if oj == 0 {
			oj = 99
		}
		if oi != oj {
			return oi < oj
		}
		return strings.ToLower(subs[i].Name) < strings.ToLower(subs[j].Name)
	})
	if loose.Files > 0 {
		subs = append(subs, loose)
	}
	return subs
}

func isBigSub(name string) bool { return inFold(VodkaBigSubs, name) }

func isSkipSub(name string) bool { return inFold(VodkaSkipSubs, name) }

func inFold(list []string, name string) bool {
	for _, b := range list {
		if strings.EqualFold(name, b) {
			return true
		}
	}
	return false
}

// BigFits reports whether dstorage stays under VodkaBigLimit,
// so they are backed up by default.
func BigFits(subs []VodkaSub) bool {
	var n int64
	for _, s := range subs {
		if s.Big {
			n += s.Size
		}
	}
	return n < VodkaBigLimit
}

// Source is the Vodka cache as a backup source. images is always left out,
// dstorage too without big (the owner can still tick them in "Find caches").
func (v VodkaInfo) Source(big bool) Source {
	s := Source{Token: VodkaCacheToken, Label: "Vodka cache", Dir: v.CacheDir}
	s.Match = func(rel string) bool {
		first, _, sub := strings.Cut(rel, `\`)
		return !sub || !(isSkipSub(first) || (!big && isBigSub(first)))
	}
	return s
}

// insideDir reports whether p is dir or inside it.
func insideDir(p, dir string) bool {
	p, dir = strings.ToLower(filepath.Clean(p)), strings.ToLower(filepath.Clean(dir))
	return p == dir || strings.HasPrefix(p, dir+`\`)
}
