package main

import (
	"os"
	"path/filepath"
	"strings"
)

// Vodka keeps translated shaders, driver pipeline blobs and warm-manifest-v1.bin
// in its cache folder. From its README (git.gtahub.st/skuza/vodka): "On Windows
// they default to %LOCALAPPDATA%\larp\data and %LOCALAPPDATA%\larp\cache. If a
// data or cache folder already exists beside vodka.exe, as in a portable
// installation, that folder is used instead." LARP_CACHE_DIR and LARP_DATA_DIR
// override both. The data folder holds saves and settings, so it is never backed
// up unless the owner ticks it in "Find caches".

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
	CacheHow    string // why: "LARP_CACHE_DIR", "beside vodka.exe" or "default"
	DataDir     string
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

// larpDir resolves a Vodka folder the way Vodka does: the environment variable,
// else an existing folder beside vodka.exe, else %LOCALAPPDATA%\larp\<name>.
func larpDir(env Env, getenv func(string) string, exe, envVar, name string) (dir, how string) {
	if v := strings.TrimSpace(getenv(envVar)); v != "" {
		return filepath.Clean(v), envVar
	}
	if exe != "" {
		if p := filepath.Join(filepath.Dir(exe), name); dirExists(p) {
			return p, BesideHow
		}
	}
	if env.LocalAppData == "" {
		return "", ""
	}
	return filepath.Join(env.LocalAppData, "larp", name), "default"
}

// FindVodka finds vodka.exe, its version and its cache and data folders. dirs
// are the picked game exe's folder and the picked game folder.
func FindVodka(env Env, getenv func(string) string, dirs []string) VodkaInfo {
	var v VodkaInfo
	v.Exe = findVodkaExe(env, dirs)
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
	v.CacheDir, v.CacheHow = larpDir(env, getenv, v.Exe, "LARP_CACHE_DIR", "cache")
	v.DataDir, _ = larpDir(env, getenv, v.Exe, "LARP_DATA_DIR", "data")
	return v
}

// BesideHow marks a cache folder found or remembered beside vodka.exe.
const BesideHow = "beside vodka.exe"

// UseBeside puts the cache beside vodka.exe when the last PC had it there but
// this one has no such folder yet (a fresh install). Restoring it there makes
// Vodka find it, just as it did on the PC that backed it up. LARP_CACHE_DIR
// still wins.
func (v *VodkaInfo) UseBeside() {
	if v.Exe == "" || v.CacheHow != "default" {
		return
	}
	v.CacheDir, v.CacheHow = filepath.Join(filepath.Dir(v.Exe), "cache"), BesideHow+" (as on the last PC)"
}

// Source is the Vodka cache as a backup source.
func (v VodkaInfo) Source() Source {
	return Source{Token: VodkaCacheToken, Label: "Vodka cache", Dir: v.CacheDir}
}

// insideDir reports whether p is dir or inside it.
func insideDir(p, dir string) bool {
	p, dir = strings.ToLower(filepath.Clean(p)), strings.ToLower(filepath.Clean(dir))
	return p == dir || strings.HasPrefix(p, dir+`\`)
}
