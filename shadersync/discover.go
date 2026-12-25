package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Candidate is a folder "Find caches" thinks may hold a shader cache.
type Candidate struct {
	Dir      string
	Portable string
	Files    int
	Size     int64
	Newest   time.Time
	Reason   string // "name" (folder name) or "files" (cache file extensions)
}

var (
	cacheDirName = regexp.MustCompile(`(?i)cache|shader|pipeline|pso|vkcache|dxvk`)
	// file extensions that on their own say "cache"; .bin only counts inside the picked game folder
	strongCacheExt = map[string]bool{".cache": true, ".pipeline": true, ".vkpc": true, ".dxvk-cache": true, ".nvph": true, ".toc": true, ".foz": true, ".pso": true, ".psocache": true, ".shadercache": true, ".pipelinecache": true, ".dxcache": true}
	// browser, webview, Windows and developer-tool caches: never a game's shader cache
	noiseDir = regexp.MustCompile(`(?i)\\User Data\\|EBWebView|webview2?\\|\\CEF\\|\\Electron\\|npm-cache|\\pip\\|\\uv\\|go-build|\\yarn|\\pnpm|CryptnetUrlCache|\\WebCache|INetCache|TokenBroker|\\Microsoft\\(Windows|Edge|Office|Teams|OneDrive|VisualStudio|vscode)|\\Google\\Chrome|\\Mozilla\\|\\Code\\|Cursor\\|discord\\|Slack\\|Spotify\\|claude|\\NuGet|\\gradle|\\cargo|\\Squirrel|\\Package Cache|\\IconCache|\\thumbcache|\\FontCache`)
	// folder names only Chromium/Electron/CEF apps use (launchers, overlays, chat apps)
	chromiumName = regexp.MustCompile(`(?i)^(code cache|gpucache|dawncache|dawngraphitecache|dawnwebgpucache|grshadercache|graphitedawncache|httpcache|htmlcache|cache_data|cachestorage|scriptcache|service worker|image-cache|node-compile-cache|component_crx_cache|extensions_crx_cache|__pycache__|\.pytest_cache|\.mypy_cache)$`)
	// folders that are never worth walking: huge and never a game's shader cache
	skipDir = regexp.MustCompile(`(?i)^(temp|tmp|packages|node_modules|\.git|winget|crashdumps|windowsapps|package cache|installer|downloaded installations)$`)
)

// ScanRoots are the places "Find caches" looks, plus the picked game folder.
func ScanRoots(e Env, gameFolder string) []string {
	r := []string{e.LocalAppData, e.AppData, e.LocalLow, e.Documents, e.SavedGames, e.ProgramData}
	if gameFolder != "" {
		r = append(r, gameFolder)
	}
	var out []string
	for _, x := range dedupeFold(r) {
		if x != "" {
			out = append(out, x)
		}
	}
	return out
}

// Discover walks the roots for cache folders: a folder whose name says cache,
// shader, pipeline, pso, vkcache or dxvk is one candidate (not walked into
// further), and a folder holding cache-type files is another. Built-in folders
// are left out. It stops after budget, keeping what it found.
func Discover(e Env, gameFolder string, budget time.Duration, progress func(dirs int)) []Candidate {
	deadline := time.Now().Add(budget)
	builtin := map[string]bool{}
	for _, s := range Sources(e) {
		builtin[strings.ToLower(filepath.Clean(s.Dir))] = true
	}
	game := strings.ToLower(filepath.Clean(gameFolder))
	own := strings.ToLower(filepath.Join(e.LocalAppData, "ShaderSync"))
	found := map[string]*Candidate{}
	dirs := 0
	for _, root := range ScanRoots(e, gameFolder) {
		const maxDepth = 8
		base := strings.Count(filepath.Clean(root), `\`)
		filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				if d != nil && d.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			if time.Now().After(deadline) {
				return fs.SkipAll
			}
			low := strings.ToLower(p)
			if d.IsDir() {
				if p == root {
					return nil
				}
				dirs++
				if progress != nil && dirs%500 == 0 {
					progress(dirs)
				}
				if d.Type()&fs.ModeSymlink != 0 || skipDir.MatchString(d.Name()) || low == own || strings.Count(p, `\`)-base > maxDepth {
					return fs.SkipDir
				}
				if builtin[low] || (noiseDir.MatchString(p+`\`) && !strings.HasPrefix(low, game+`\`)) {
					return fs.SkipDir
				}
				if chromiumName.MatchString(d.Name()) || chromiumProfile(filepath.Dir(p)) {
					return fs.SkipDir
				}
				if cacheDirName.MatchString(d.Name()) {
					if c := measure(p); c.Files > 0 {
						c.Reason = "name"
						found[low] = &c
					}
					return fs.SkipDir
				}
				return nil
			}
			ext := strings.ToLower(filepath.Ext(p))
			inGame := game != "." && game != "" && strings.HasPrefix(low, game)
			if !strongCacheExt[ext] && !(ext == ".bin" && inGame) {
				return nil
			}
			dir := filepath.Dir(p)
			k := strings.ToLower(dir)
			if builtin[k] {
				return nil
			}
			c := found[k]
			if c == nil {
				c = &Candidate{Dir: dir, Reason: "files"}
				found[k] = c
			}
			if c.Reason == "files" {
				if info, err := d.Info(); err == nil {
					c.Files++
					c.Size += info.Size()
					if info.ModTime().After(c.Newest) {
						c.Newest = info.ModTime()
					}
				}
			}
			return nil
		})
	}
	var out []Candidate
	for _, c := range found {
		if c.Size == 0 {
			continue
		}
		c.Portable = e.Portable(c.Dir)
		out = append(out, *c)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].Newest.Equal(out[j].Newest) {
			return out[i].Newest.After(out[j].Newest)
		}
		return out[i].Dir < out[j].Dir
	})
	return out
}

// chromiumProfile reports whether dir is a Chromium-style profile (it has a
// GPUCache or Code Cache folder), whose Cache and ShaderCache are a browser's.
func chromiumProfile(dir string) bool {
	return dirExists(filepath.Join(dir, "GPUCache")) || dirExists(filepath.Join(dir, "Code Cache"))
}

// measure counts a folder's files, size and newest change.
func measure(dir string) Candidate {
	c := Candidate{Dir: dir}
	filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if info, err := d.Info(); err == nil && info.Mode().IsRegular() {
			c.Files++
			c.Size += info.Size()
			if info.ModTime().After(c.Newest) {
				c.Newest = info.ModTime()
			}
		}
		return nil
	})
	return c
}

// dirExists reports whether p is a folder.
func dirExists(p string) bool { st, err := os.Stat(p); return err == nil && st.IsDir() }
