package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// Source is one cache folder. Token names it inside the zip, so a backup
// restores into the same kind of folder on a machine whose paths differ
// (another user name, Steam on another drive).
type Source struct {
	Token string
	Label string // short name for the window, e.g. "NVIDIA DXCache"
	Dir   string
	// Match picks the files to keep (rel uses backslashes). nil keeps every file.
	Match func(rel string) bool
}

// Env is where this machine keeps things.
type Env struct {
	LocalAppData string
	Documents    string
	SteamLibs    []string // library roots, the Steam install first
	// Roots that "Find caches" scans and that ticked folders are stored relative to.
	AppData     string
	LocalLow    string
	SavedGames  string
	ProgramData string
	UserProfile string
}

// Steam app ids: GTA V Legacy and GTA V Enhanced.
var steamApps = []string{"271590", "3240220"}

// GTA V folders that may hold a game-side shader or pipeline cache. Rockstar does
// not document one, so only cache-named files inside them are taken (see Match).
var rockstarDirs = []struct{ token, base, rel string }{
	{"rockstar-local-gtav", "local", `Rockstar Games\GTA V`},
	{"rockstar-local-gtav-enhanced", "local", `Rockstar Games\GTAV Enhanced`},
	{"rockstar-local-gta-v-enhanced", "local", `Rockstar Games\GTA V Enhanced`},
	{"rockstar-docs-gtav", "docs", `Rockstar Games\GTA V`},
	{"rockstar-docs-gtav-enhanced", "docs", `Rockstar Games\GTAV Enhanced`},
}

var (
	shaderName = regexp.MustCompile(`(?i)shader|pipeline|pso`)
	shaderExt  = map[string]bool{".pso": true, ".psocache": true, ".pipelinecache": true, ".shadercache": true, ".dxcache": true}
	// never saves, profiles, settings, logs or crash dumps
	notCache = regexp.MustCompile(`(?i)(^|\\)(profiles|saves?|savegames?|logs?|crash\w*|minidumps?)(\\|$)|\.(xml|ini|cfg|json|sav|log|dmp|txt)$`)
)

// RockstarMatch keeps a file inside a GTA V folder only when its own name or a
// parent folder name says shader, pipeline or PSO cache.
func RockstarMatch(rel string) bool {
	if notCache.MatchString(rel) {
		return false
	}
	if shaderExt[strings.ToLower(filepath.Ext(rel))] {
		return true
	}
	return shaderName.MatchString(rel)
}

// Sources lists every cache folder this machine has or may get.
func Sources(e Env) []Source {
	la := e.LocalAppData
	low := filepath.Join(filepath.Dir(la), "LocalLow")
	s := []Source{
		{Token: "nvidia-dxcache", Label: "NVIDIA DXCache", Dir: filepath.Join(la, `NVIDIA\DXCache`)},
		{Token: "nvidia-glcache", Label: "NVIDIA GLCache", Dir: filepath.Join(la, `NVIDIA\GLCache`)},
		{Token: "nvidia-dxcache-locallow", Label: "NVIDIA DXCache (LocalLow)", Dir: filepath.Join(low, `NVIDIA\PerDriverVersion\DXCache`)},
		{Token: "d3dscache", Label: "D3DSCache", Dir: filepath.Join(la, `D3DSCache`)},
	}
	for _, app := range steamApps {
		if lib := steamLibFor(e.SteamLibs, app); lib != "" {
			s = append(s, Source{Token: "steam-shadercache-" + app, Label: "Steam shadercache " + app, Dir: filepath.Join(lib, `steamapps\shadercache`, app)})
		}
	}
	for _, r := range rockstarDirs {
		base := la
		if r.base == "docs" {
			base = e.Documents
		}
		if base == "" {
			continue
		}
		s = append(s, Source{Token: r.token, Label: map[string]string{"local": "LocalAppData", "docs": "Documents"}[r.base] + `\` + r.rel, Dir: filepath.Join(base, r.rel), Match: RockstarMatch})
	}
	return s
}

// steamLibFor is the library that has the app (its manifest or shader cache),
// else the Steam install itself.
func steamLibFor(libs []string, app string) string {
	for _, l := range libs {
		for _, p := range []string{`steamapps\appmanifest_` + app + `.acf`, `steamapps\shadercache\` + app} {
			if _, err := os.Stat(filepath.Join(l, p)); err == nil {
				return l
			}
		}
	}
	if len(libs) > 0 {
		return libs[0]
	}
	return ""
}

var vdfPath = regexp.MustCompile(`"path"\s+"((?:[^"\\]|\\.)*)"`)

// ParseLibraryFolders reads the library roots out of libraryfolders.vdf.
func ParseLibraryFolders(vdf string) []string {
	var out []string
	for _, m := range vdfPath.FindAllStringSubmatch(vdf, -1) {
		p := strings.ReplaceAll(m[1], `\\`, `\`)
		out = append(out, filepath.Clean(p))
	}
	return out
}

// SteamLibraries finds Steam (registry) and its libraries (libraryfolders.vdf).
func SteamLibraries() []string {
	var roots []string
	if k, err := registry.OpenKey(registry.CURRENT_USER, `Software\Valve\Steam`, registry.QUERY_VALUE); err == nil {
		if p, _, err := k.GetStringValue("SteamPath"); err == nil && p != "" {
			roots = append(roots, filepath.Clean(p))
		}
		k.Close()
	}
	for _, key := range []string{`SOFTWARE\WOW6432Node\Valve\Steam`, `SOFTWARE\Valve\Steam`} {
		if k, err := registry.OpenKey(registry.LOCAL_MACHINE, key, registry.QUERY_VALUE); err == nil {
			if p, _, err := k.GetStringValue("InstallPath"); err == nil && p != "" {
				roots = append(roots, filepath.Clean(p))
			}
			k.Close()
		}
	}
	var libs []string
	for _, r := range roots {
		libs = append(libs, r)
		if b, err := os.ReadFile(filepath.Join(r, `steamapps\libraryfolders.vdf`)); err == nil {
			libs = append(libs, ParseLibraryFolders(string(b))...)
		}
	}
	return dedupeFold(libs)
}

func dedupeFold(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, p := range in {
		k := strings.ToLower(filepath.Clean(p))
		if !seen[k] {
			seen[k] = true
			out = append(out, p)
		}
	}
	return out
}

// RealEnv is this machine.
func RealEnv() Env {
	e := Env{LocalAppData: os.Getenv("LOCALAPPDATA"), SteamLibs: SteamLibraries()}
	if p, err := windows.KnownFolderPath(windows.FOLDERID_LocalAppData, 0); err == nil {
		e.LocalAppData = p
	}
	for _, f := range []struct {
		id  *windows.KNOWNFOLDERID
		dst *string
	}{
		{windows.FOLDERID_Documents, &e.Documents},
		{windows.FOLDERID_RoamingAppData, &e.AppData},
		{windows.FOLDERID_LocalAppDataLow, &e.LocalLow},
		{windows.FOLDERID_SavedGames, &e.SavedGames},
		{windows.FOLDERID_ProgramData, &e.ProgramData},
		{windows.FOLDERID_Profile, &e.UserProfile},
	} {
		if p, err := windows.KnownFolderPath(f.id, 0); err == nil {
			*f.dst = p
		}
	}
	return e
}
