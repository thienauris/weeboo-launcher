// Package wcs is the cloud save of the Weeboo launcher: src/main/wcs.js 0.4.2 in
// Go. Both launchers share the bucket, the save packs and the base records, so a
// change to a format or a rule has to be made in both.
//
// The rules: check before writing, never delete a version unless the user asks,
// restore only while Steam is closed, keep a copy of what is overwritten.
package wcs

import (
	"cmp"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Steam is what the saves need to know of the machine's Steam.
type Steam interface {
	Roots() []string       // where Steam may be installed
	Running() bool         // steam.exe runs
	ActiveUser() string    // the account id that is logged in; a killed Steam leaves its last one behind
	RunningApps() []string // the apps Steam says are running; a killed Steam leaves these behind too
}

// Folders are the machine's folders that hold saves.
type Folders struct{ Home, Local, Roaming, ProgramData, Public, Windows string }

// SystemFolders returns the folders of the current user.
func SystemFolders() Folders {
	home, _ := os.UserHomeDir()
	return Folders{home, os.Getenv("LOCALAPPDATA"), os.Getenv("APPDATA"), os.Getenv("ProgramData"), os.Getenv("PUBLIC"), os.Getenv("WINDIR")}
}

// Engine backs saves up and restores them.
type Engine struct {
	Steam   Steam
	Store   Store
	Folders Folders
	Ctx     context.Context // ends waits, never a write to a save
	Speed   time.Duration   // tests: how many times faster to wait
	// Web gets a page outside the store, into file or, for "", as the result.
	Web func(url, file string) ([]byte, error)
	// Bases are install folders by app id, in place of Steam's (tests).
	Bases map[string]string

	mu   sync.Mutex
	held map[string]bool
	rec  sync.Mutex // the base records
}

// Who says whose save is meant. The zero value is whoever Steam knows.
type Who struct{ Account, Username, Remembered string }

// Sleep waits d, or until the launcher closes.
func (e *Engine) Sleep(d time.Duration) {
	var closing <-chan struct{}
	if e.Ctx != nil {
		closing = e.Ctx.Done()
	}
	select {
	case <-time.After(d / max(1, e.Speed)):
	case <-closing:
	}
}

func retry[T any](e *Engine, fn func() (T, error)) (v T, err error) {
	for range 3 {
		if v, err = fn(); err == nil || e.Ctx != nil && e.Ctx.Err() != nil {
			return v, err
		}
		e.Sleep(3 * time.Second)
	}
	return v, err
}

// FetchWeb returns the Web of a real launcher.
func FetchWeb(ctx context.Context) func(url, file string) ([]byte, error) {
	return func(url, file string) ([]byte, error) {
		c := http.Client{Timeout: 20 * time.Second}
		if file != "" {
			c.Timeout = 30 * time.Minute
		}
		req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", "weeboo-launcher")
		res, err := c.Do(req)
		if err != nil {
			return nil, err
		}
		if res.StatusCode != 200 {
			res.Body.Close()
			return nil, fmt.Errorf("HTTP %d", res.StatusCode)
		}
		return readBody(res, file)
	}
}

/* ---------- Steam accounts ---------- */

const steamID64 = 76561197960265728

func id64(account string) string {
	n, err := strconv.ParseUint(account, 10, 64)
	if err != nil {
		return ""
	}
	return strconv.FormatUint(n+steamID64, 10)
}

func (e *Engine) roots() (out []string) {
	for _, p := range e.Steam.Roots() {
		if exists(filepath.Join(p, "userdata")) && !slices.ContainsFunc(out, func(x string) bool { return strings.EqualFold(x, p) }) {
			out = append(out, p)
		}
	}
	return out
}

var accountFiles = []struct {
	name string
	re   *regexp.Regexp
}{
	{"loginusers.vdf", regexp.MustCompile(`"(?P<id>\d{17})"\s*\{[^}]*?"AccountName"\s+"(?P<name>[^"]+)"`)},
	{"config.vdf", regexp.MustCompile(`"(?P<name>[^"]+)"\s*\{\s*"SteamID"\s+"(?P<id>\d{17})"`)},
}

// AccountByUsername finds a Steam user's account id in Steam's own files, so it
// is known before Steam starts. Either file can be missing.
func (e *Engine) AccountByUsername(username string) string {
	if username == "" {
		return ""
	}
	for _, r := range e.roots() {
		for _, f := range accountFiles {
			b, _ := os.ReadFile(filepath.Join(r, "config", f.name))
			for _, m := range f.re.FindAllStringSubmatch(string(b), -1) {
				if strings.EqualFold(m[f.re.SubexpIndex("name")], username) {
					n, _ := strconv.ParseUint(m[f.re.SubexpIndex("id")], 10, 64)
					return strconv.FormatUint(n-steamID64, 10)
				}
			}
		}
	}
	return ""
}

// Resolve returns the account meant by w, or "". A known username only ever
// gives the account Steam itself recorded for it: whoever is logged in, or was
// seen last, may be somebody else.
func (e *Engine) Resolve(appID string, w Who) string {
	if w.Account != "" {
		return w.Account
	}
	if w.Username != "" {
		return e.AccountByUsername(w.Username)
	}
	if e.Steam.Running() {
		if a := e.Steam.ActiveUser(); a != "" {
			return a
		}
	}
	if w.Remembered != "" || appID == "" {
		return w.Remembered
	}
	var found []string
	for _, r := range e.roots() {
		for _, a := range names(filepath.Join(r, "userdata")) {
			if exists(filepath.Join(r, "userdata", a, appID)) && !slices.Contains(found, a) {
				found = append(found, a)
			}
		}
	}
	if len(found) == 1 {
		return found[0]
	}
	return ""
}

func names(dir string) (out []string) {
	es, _ := os.ReadDir(dir)
	for _, e := range es {
		out = append(out, e.Name())
	}
	return out
}

// gameDir is the app's userdata folder, "" when there is none and create is not set.
func (e *Engine) gameDir(account, appID string, create bool) (string, error) {
	roots := e.roots()
	for _, r := range roots {
		if g := filepath.Join(r, "userdata", account, appID); exists(g) {
			return g, nil
		}
	}
	if !create {
		return "", nil
	}
	if len(roots) == 0 {
		return "", errors.New("không thấy thư mục userdata của Steam")
	}
	// a brand-new machine: the root where most other accounts have this app
	best, most := roots[0], -1
	for _, r := range roots {
		n := 0
		for _, a := range names(filepath.Join(r, "userdata")) {
			if exists(filepath.Join(r, "userdata", a, appID)) {
				n++
			}
		}
		if n > most {
			best, most = r, n
		}
	}
	g := filepath.Join(best, "userdata", account, appID)
	return g, os.MkdirAll(g, 0o755)
}

/* ---------- where a game keeps its saves ---------- */

//go:embed savepaths.json
var savePathsJSON []byte

// savePaths is the Ludusavi manifest (gen_savepaths.js) and, as in wcs.js, the
// games it lacks or has wrong.
var savePaths = sync.OnceValue(func() map[string][]string {
	m := map[string][]string{}
	if err := json.Unmarshal(savePathsJSON, &m); err != nil {
		panic(err)
	}
	m["4115450"] = []string{"<base>/ProjectPBZ/Saved/SaveGames"}
	m["2420110"] = []string{"<winDocuments>/Horizon Forbidden West Complete Edition"}
	m["2358720"] = []string{"<base>/b1/Saved/SaveGames", "<winLocalAppData>/b1/Saved/Config/Windows"}
	return m
})

// placeholders gives what the manifest's placeholders stand for. <base> is the
// game's install folder, and missing when base is "".
func (e *Engine) placeholders(account, base string) map[string]string {
	m := map[string]string{
		"<home>": e.Folders.Home, "<winLocalAppData>": e.Folders.Local, "<winAppData>": e.Folders.Roaming,
		"<winDocuments>": filepath.Join(e.Folders.Home, "Documents"), "<winProgramData>": e.Folders.ProgramData,
		"<winPublic>": e.Folders.Public, "<winDir>": e.Folders.Windows,
		"<storeUserId>": account, "<storeUserId64>": id64(account), "<base>": base,
	}
	for k, v := range m {
		if v == "" {
			delete(m, k)
		}
	}
	return m
}

var libraryPath = regexp.MustCompile(`"path"\s+"([^"]+)"`)

// libs are all steamapps folders: those of each root and of its extra libraries.
func (e *Engine) libs() (out []string) {
	add := func(p string) {
		if !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	for _, r := range e.roots() {
		add(filepath.Join(r, "steamapps"))
		b, _ := os.ReadFile(filepath.Join(r, "steamapps", "libraryfolders.vdf"))
		for _, m := range libraryPath.FindAllStringSubmatch(string(b), -1) {
			add(filepath.Join(strings.ReplaceAll(m[1], `\\`, `\`), "steamapps"))
		}
	}
	return out
}

var (
	installDirRe = regexp.MustCompile(`"installdir"\s+"([^"]+)"`)
	appNameRe    = regexp.MustCompile(`"name"\s+"([^"]+)"`)
	manifestRe   = regexp.MustCompile(`^appmanifest_(\d+)\.acf$`)
)

func (e *Engine) installDir(appID string) string {
	if b := e.Bases[appID]; b != "" {
		return b
	}
	for _, lib := range e.libs() {
		b, _ := os.ReadFile(filepath.Join(lib, "appmanifest_"+appID+".acf"))
		if m := installDirRe.FindSubmatch(b); m != nil {
			if d := filepath.Join(lib, "common", string(m[1])); exists(d) {
				return d
			}
		}
	}
	return ""
}

// Installed are the installed games that the account has run, by app id. Rented
// machines have hundreds of others installed.
func (e *Engine) Installed(w Who) map[string]string {
	out := map[string]string{}
	account := e.Resolve("", w)
	if account == "" {
		return out
	}
	roots := e.roots()
	for _, lib := range e.libs() {
		for _, n := range names(lib) {
			m := manifestRe.FindStringSubmatch(n)
			if m == nil || m[1] == "228980" || !slices.ContainsFunc(roots, func(r string) bool { return exists(filepath.Join(r, "userdata", account, m[1])) }) {
				continue // 228980 = Steamworks redistributables
			}
			if b, err := os.ReadFile(filepath.Join(lib, n)); err == nil {
				out[m[1]] = m[1]
				if nm := appNameRe.FindSubmatch(b); nm != nil {
					out[m[1]] = string(nm[1])
				}
			}
		}
	}
	return out
}

// wildcard turns a manifest path segment, with "*" for anything, into a pattern.
func wildcard(seg string) *regexp.Regexp {
	return regexp.MustCompile(`(?i)^` + strings.ReplaceAll(regexp.QuoteMeta(seg), `\*`, `.*`) + `$`)
}

var placeholderRe = regexp.MustCompile(`^<\w+>$`)

// place is a manifest path on this machine. ph keeps the placeholders, so that a
// pack can be restored for another user or account.
type place struct{ ph, abs string }

func (e *Engine) expand(path, account, base string) []place {
	ph := e.placeholders(account, base)
	at := []place{{}}
	for _, seg := range strings.Split(path, "/") {
		if ph[seg] == "" && placeholderRe.MatchString(seg) {
			return nil
		}
		var next []place
		for _, c := range at {
			if strings.Contains(seg, "*") {
				re := wildcard(seg)
				for _, n := range names(c.abs) {
					if re.MatchString(n) {
						next = append(next, place{c.ph + "/" + n, filepath.Join(c.abs, n)})
					}
				}
				continue
			}
			segs := []string{seg}
			if seg == "<storeUserId>" { // the folder may be the account id or the SteamID64
				segs = append(segs, "<storeUserId64>")
			}
			for _, s := range segs {
				p := place{s, cmp.Or(ph[s], s)}
				if c.ph != "" {
					p = place{c.ph + "/" + s, filepath.Clean(c.abs + `\` + p.abs)}
				}
				next = append(next, p)
			}
		}
		at = next
	}
	// the manifest also has remarks and half paths: those are not absolute
	return slices.DeleteFunc(at, func(c place) bool { return !filepath.IsAbs(c.abs) || !exists(c.abs) })
}

// source is a folder or file that belongs to a game's save.
type source struct {
	key    string // "remote" (Steam Cloud), or a path with placeholders
	abs    string
	isFile bool
	files  []file
}

// collect finds everything that counts as the game's save on this machine.
func (e *Engine) collect(account, appID string) (out []source) {
	add := func(key, abs string) {
		st, err := os.Stat(abs)
		if err != nil {
			return
		}
		s := source{key: key, abs: abs, isFile: !st.IsDir()}
		if s.isFile {
			s.files = []file{{filepath.Base(abs), abs, st.Size(), st.ModTime()}}
		} else {
			s.files = walk(abs)
		}
		out = append(out, s)
	}
	if dir, _ := e.gameDir(account, appID, false); dir != "" {
		add("remote", filepath.Join(dir, "remote"))
	}
	paths, base := savePaths()[appID], ""
	if slices.ContainsFunc(paths, func(p string) bool { return strings.HasPrefix(p, "<base>") }) {
		base = e.installDir(appID)
	}
	for _, p := range paths {
		for _, m := range e.expand(p, account, base) {
			add(m.ph, m.abs)
		}
	}
	return out
}

func allFiles(sources []source) (out []file) {
	for _, s := range sources {
		out = append(out, s.files...)
	}
	return out
}

// resolvePath is where a path with placeholders is on this machine.
func (e *Engine) resolvePath(p, account, base string) string {
	ph := e.placeholders(account, base)
	segs := strings.Split(p, "/")
	for i, s := range segs {
		segs[i] = cmp.Or(ph[s], s)
	}
	return strings.Join(segs, `\`)
}

var steamIDRe = regexp.MustCompile(`^7656119\d{10}$`)

// steamIDRemapper renames the SteamID64 folder of a pack to the current account's:
// a rental account has another one each time. Only when the pack has exactly one.
func steamIDRemapper(files []file, current string) func(string) string {
	var ids []string
	for _, f := range files {
		for _, s := range strings.Split(f.rel, `\`) {
			if steamIDRe.MatchString(s) && !slices.Contains(ids, s) {
				ids = append(ids, s)
			}
		}
	}
	return func(s string) string {
		if len(ids) == 1 && s == ids[0] {
			return current
		}
		return s
	}
}

func mapPath(rel string, fn func(string) string) string {
	segs := strings.Split(rel, `\`)
	for i := range segs {
		segs[i] = fn(segs[i])
	}
	return strings.Join(segs, `\`)
}

// Local is a game's save on this machine.
type Local struct {
	Account, Dir string
	Files        int
	Newest       time.Time
}

// Status looks at the local save.
func (e *Engine) Status(appID string, w Who) Local {
	l := Local{Account: e.Resolve(appID, w)}
	if l.Account == "" {
		return l
	}
	sources := e.collect(l.Account, appID)
	var dirs []string
	for _, s := range sources {
		dirs = append(dirs, s.abs)
	}
	l.Dir = strings.Join(dirs, " ; ")
	if files := allFiles(sources); len(files) > 0 {
		l.Files, l.Newest = len(files), newest(files).mtime
	}
	return l
}

/* ---------- base records ---------- */

// record says which cloud version a local save is based on, per machine, account
// and game. Hash is of content that is safely in the cloud, nil when it is not.
// Side is the newest side version already dealt with. No record = we do not know
// where the save came from. Both launchers read and write these files.
type record struct {
	VersionID string  `json:"versionId,omitempty"`
	Hash      *string `json:"hash"`
	Files     int     `json:"files"`
	Bytes     int64   `json:"bytes"`
	Side      string  `json:"side,omitempty"`
}

func (e *Engine) basePath(appID string) string {
	return filepath.Join(e.Folders.Local, "WeebooLauncher", "save-"+appID+".json")
}

func (e *Engine) readBases(appID string) map[string]json.RawMessage {
	m := map[string]json.RawMessage{}
	b, _ := os.ReadFile(e.basePath(appID))
	if json.Unmarshal(b, &m) != nil || m == nil {
		m = map[string]json.RawMessage{}
	}
	return m
}

func (e *Engine) readBase(appID, account string) (r *record) {
	e.rec.Lock()
	defer e.rec.Unlock()
	if json.Unmarshal(e.readBases(appID)[account], &r) != nil {
		return nil
	}
	return r
}

// writeBase keeps r as the account's record; nil removes it.
func (e *Engine) writeBase(appID, account string, r *record) error {
	e.rec.Lock()
	defer e.rec.Unlock()
	m := e.readBases(appID)
	delete(m, account)
	if r != nil {
		b, err := json.Marshal(r)
		if err != nil {
			return err
		}
		m[account] = b
	}
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	p := e.basePath(appID)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(p+".tmp", b, 0o644); err != nil {
		return err
	}
	return os.Rename(p+".tmp", p)
}

// continues tells whether files go on from the latest version. A save that lost
// half its files or bytes since the record was written does not (game
// reinstalled, new game).
func continues(r *record, latest Version, files []file) bool {
	return r != nil && r.VersionID == latest.ID && len(files) > 0 &&
		len(files)*2 >= r.Files && totalBytes(files)*2 >= r.Bytes
}

// Hold keeps the session about to start from becoming the main save: the sync
// failed and the user plays anyway. With no account known, for all of them.
func (e *Engine) Hold(appID, account string) {
	e.mu.Lock()
	if e.held == nil {
		e.held = map[string]bool{}
	}
	e.held[appID] = true
	e.mu.Unlock()
	if account != "" {
		_ = e.writeBase(appID, account, nil)
	} else {
		_ = os.Remove(e.basePath(appID))
	}
}

func (e *Engine) takeHeld(appID string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	h := e.held[appID]
	delete(e.held, appID)
	return h
}
