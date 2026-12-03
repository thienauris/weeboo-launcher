package wcs

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Ludusavi packs were written by the old Weeboo client: everything on R2 before
// 2026-10. A pack holds <Game>/mapping.yaml and either one nested
// <Game>/backup-<stamp>.zip or the files below <Game>/drive-X/, at their path on
// the machine that made it. Some have registry.reg, which is never restored.
//
// A pack is staged again in the wcs.json layout. Nothing is written to a path
// copied from the pack: every file must match one of these rules, or all of the
// pack is refused.
//
//	.../userdata/<account>/<this app>/remote/...      the remote folder of the current account
//	.../userdata/<account>/760/remote/<this app>/...  the game's screenshots, current account
//	.../steamapps/common/<folder>/...                 <base>, which must have the same name here
//	X:/Users/Public/...                               <winPublic>
//	X:/Users/<user>/...                               <home>
//	X:/ProgramData/...                                <winProgramData>
//
// An account's folder, a SteamID64 or the number where the manifest has
// <storeUserId>, becomes the current account's. A pack of several accounts is
// restored as it is, and only for one of them.
type ludusavi struct {
	remote, shots, registry bool
	baseDir                 string
	from                    string   // the single account the pack is of
	accounts                []string // when there are several
}

// ludAccount stands for the account's folder in a staged pack.
const ludAccount = "__WCS_ACCOUNT_ID__"

func ludRefuse(format string, a ...any) error {
	return fmt.Errorf("gói Ludusavi: "+format+" - không ghi gì", a...)
}

/* ---------- mapping.yaml ---------- */

type ludMapping struct {
	drives  map[string]string // lower-case "c:" -> "drive-C"
	backups []ludBackup
}

type ludBackup struct {
	name, os           string
	files              []ludFile
	registry, children bool
}

type ludFile struct {
	path, sha1 string
	size       int64

	src  string
	seg  []string // the path without its drive
	root string
	rest []string
	ids  map[int]bool // segments of rest that are accounts
}

func yamlString(s string) (string, error) {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, `"`) {
		var v string
		err := json.Unmarshal([]byte(s), &v)
		return v, err
	}
	if strings.HasPrefix(s, "'") && len(s) > 1 {
		return strings.ReplaceAll(s[1:len(s)-1], "''", "'"), nil
	}
	return s, nil
}

var (
	yDrives   = regexp.MustCompile(`^drives:\s*(\{\})?\s*$`)
	yBackups  = regexp.MustCompile(`^backups:\s*$`)
	yDrive    = regexp.MustCompile(`^ {2}([\w-]+):\s*(.+)$`)
	yBackup   = regexp.MustCompile(`^ {2}- name:\s*(.+)$`)
	yOS       = regexp.MustCompile(`^ {4}os:\s*(.+)$`)
	yFiles    = regexp.MustCompile(`^ {4}files:\s*(\{\})?\s*$`)
	yRegistry = regexp.MustCompile(`^ {4}registry:\s*$`)
	yChildren = regexp.MustCompile(`^ {4}children:\s*(\[\])?\s*$`)
	yRegHash  = regexp.MustCompile(`^ {6}hash:\s*(.+)$`)
	yFile     = regexp.MustCompile(`^ {6}(\S.*):\s*$`)
	yHash     = regexp.MustCompile(`^ {8}hash:\s*([0-9a-f]{40})\s*$`)
	ySize     = regexp.MustCompile(`^ {8}size:\s*(\d+)\s*$`)
)

// parseLudusavi reads mapping.yaml as Ludusavi writes it. Any line outside that
// fixed shape refuses the pack.
func parseLudusavi(text string) (ludMapping, error) {
	out := ludMapping{drives: map[string]string{}}
	section := ""
	var b *ludBackup
	var f *ludFile
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		var m []string
		is := func(re *regexp.Regexp) bool { m = re.FindStringSubmatch(line); return m != nil }
		var err error
		switch {
		case strings.TrimSpace(line) == "" || line == "---" || strings.HasPrefix(line, "name:"):
		case is(yDrives):
			section = "drives"
		case is(yBackups):
			section = "backups"
		case section == "drives" && is(yDrive):
			var letter string
			letter, err = yamlString(m[2])
			out.drives[strings.ToLower(letter)] = m[1]
		case section != "drives" && section != "" && is(yBackup):
			out.backups = append(out.backups, ludBackup{})
			b, f, section = &out.backups[len(out.backups)-1], nil, "backup"
			b.name, err = yamlString(m[1])
		case b != nil && strings.HasPrefix(line, "    when:"):
		case b != nil && is(yOS):
			b.os, err = yamlString(m[1])
		case b != nil && is(yFiles):
			section = "files"
		case b != nil && is(yRegistry):
			section = "registry"
		case b != nil && is(yChildren):
			b.children = b.children || m[1] == ""
			section = "children"
		case section == "registry" && is(yRegHash):
			b.registry = strings.TrimSpace(m[1]) != "~"
		case section == "files" && is(yFile):
			b.files = append(b.files, ludFile{size: -1})
			f = &b.files[len(b.files)-1]
			f.path, err = yamlString(m[1])
		case section == "files" && f != nil && is(yHash):
			f.sha1 = m[1]
		case section == "files" && f != nil && is(ySize):
			f.size, err = strconv.ParseInt(m[1], 10, 64)
		default:
			err = fmt.Errorf("lạ")
		}
		if err != nil {
			return out, ludRefuse("mapping.yaml có dòng không hiểu được (%q)", fmt.Sprintf("%.60s", strings.TrimSpace(line)))
		}
	}
	return out, nil
}

/* ---------- staging ---------- */

var (
	mappingRe   = regexp.MustCompile(`(?i)(^|\\)mapping\.yaml$`)
	ludZipRe    = regexp.MustCompile(`^backup-[\w.-]+\.zip$`)
	ludZipAnyRe = regexp.MustCompile(`(?i)^backup-[^\\]*\.zip$`)
	ludPathRe   = regexp.MustCompile(`^([A-Za-z]:)/(.+)$`)
	ludDriveRe  = regexp.MustCompile(`^drive-[\w-]+$`)
	segmentRe   = regexp.MustCompile(`^[^<>:"|?*\\/\x00-\x1f]+$`) // no separators, drives or wildcards
)

func isNumber(s string) bool { return appIDRe.MatchString(s) }

// ludusaviStage stages the pack extracted at ex below tmp, in the wcs.json layout.
// It returns no manifest when it is not a Ludusavi pack.
func ludusaviStage(ex, tmp, appID string) (*manifest, string, error) {
	var maps []file
	for _, f := range walk(ex) {
		if mappingRe.MatchString(f.rel) {
			maps = append(maps, f)
		}
	}
	if len(maps) == 0 {
		return nil, "", nil
	}
	files, l, err := readLudusavi(ex, tmp, maps)
	if err != nil {
		return nil, "", err
	}
	if err := l.rootFiles(files, appID); err != nil {
		return nil, "", err
	}
	l.findAccounts(files, appID)
	stage := filepath.Join(tmp, "s")
	m := &manifest{Ext: []ext{}, lud: l}
	return m, stage, m.stageFiles(files, stage)
}

// readLudusavi checks that the pack is exactly what its mapping.yaml lists: the
// same paths, sizes and sha1.
func readLudusavi(ex, tmp string, maps []file) ([]ludFile, *ludusavi, error) {
	if len(maps) > 1 || strings.Count(maps[0].rel, `\`) != 1 {
		return nil, nil, ludRefuse("mapping.yaml không nằm ở <Game>/mapping.yaml")
	}
	game := filepath.Dir(maps[0].abs)
	text, err := os.ReadFile(maps[0].abs)
	if err != nil {
		return nil, nil, err
	}
	m, err := parseLudusavi(string(text))
	if err != nil {
		return nil, nil, err
	}
	if len(m.backups) != 1 {
		return nil, nil, ludRefuse("có %d bản backup trong một gói (chỉ hỗ trợ đúng 1 bản full)", len(m.backups))
	}
	b := m.backups[0]
	if b.children {
		return nil, nil, ludRefuse("có bản differential (children) - chưa hỗ trợ")
	}
	if b.os != "" && b.os != "windows" {
		return nil, nil, ludRefuse("bản backup của hệ điều hành %q", b.os)
	}
	root := game
	if b.name != "." {
		if !ludZipRe.MatchString(b.name) || !exists(filepath.Join(game, b.name)) {
			return nil, nil, ludRefuse("không thấy file backup %q", b.name)
		}
		root = filepath.Join(tmp, "l")
		if err := unzip(filepath.Join(game, b.name), root); err != nil {
			return nil, nil, err
		}
	}
	l := &ludusavi{registry: exists(filepath.Join(root, "registry.reg"))}
	if b.registry != l.registry {
		return nil, nil, ludRefuse("mapping.yaml và registry.reg không khớp nhau")
	}
	actual := map[string]file{}
	for _, f := range walk(root) {
		if f.rel != "registry.reg" && !(root == game && (strings.EqualFold(f.rel, "mapping.yaml") || ludZipAnyRe.MatchString(f.rel))) {
			actual[strings.ToLower(f.rel)] = f
		}
	}
	for i := range b.files {
		f := &b.files[i]
		p := ludPathRe.FindStringSubmatch(f.path)
		drive := ""
		if p != nil {
			drive, f.seg = m.drives[strings.ToLower(p[1])], strings.Split(p[2], "/")
		}
		if !ludDriveRe.MatchString(drive) || slices.ContainsFunc(f.seg, func(s string) bool {
			return !segmentRe.MatchString(s) || s == "." || s == ".." || s == ludAccount
		}) {
			return nil, nil, ludRefuse("đường dẫn không hợp lệ trong mapping.yaml (%q)", f.path)
		}
		rel := strings.ToLower(drive + `\` + strings.Join(f.seg, `\`))
		a, ok := actual[rel]
		if !ok {
			return nil, nil, ludRefuse("thiếu file %q so với mapping.yaml", f.path)
		}
		if !inside(root, a.abs) {
			return nil, nil, ludRefuse("file %q nằm ngoài gói", f.path)
		}
		if h, err := sha1File(a.abs); err != nil || a.size != f.size || f.sha1 != "" && h != f.sha1 {
			return nil, nil, ludRefuse("file %q sai size/sha1 so với mapping.yaml", f.path)
		}
		delete(actual, rel)
		f.src = a.abs
	}
	for _, f := range actual {
		return nil, nil, ludRefuse("có %d file không có trong mapping.yaml (vd %q)", len(actual), f.rel)
	}
	if len(b.files) == 0 {
		if l.registry {
			return nil, nil, ludRefuse("gói chỉ chứa dữ liệu registry (registry.reg), không có file save nào; launcher không khôi phục registry")
		}
		return nil, nil, ludRefuse("gói không có file nào")
	}
	return b.files, l, nil
}

// rootFiles gives every file its root by the rules above.
func (l *ludusavi) rootFiles(files []ludFile, appID string) error {
	for i := range files {
		f := &files[i]
		low := make([]string, len(f.seg)+5) // room to look past the end
		for j, s := range f.seg {
			low[j] = strings.ToLower(s)
		}
		n, u, c := len(f.seg), slices.Index(low, "userdata"), slices.Index(low, "common")
		switch {
		case u >= 0 && isNumber(low[u+1]) && low[u+2] == "760" && low[u+3] == "remote" && low[u+4] == appID && n > u+5:
			f.root, f.rest = "shots", f.seg[u+5:]
			l.shots = true
		case u >= 0 && isNumber(low[u+1]) && isNumber(low[u+2]):
			if low[u+2] != appID || low[u+3] != "remote" || n < u+5 {
				return ludRefuse("%q là dữ liệu Steam userdata của app khác hoặc nằm ngoài thư mục remote", f.path)
			}
			f.root, f.rest = "remote", f.seg[u+4:]
			l.remote = true
		case c >= 1 && low[c-1] == "steamapps" && n > c+2:
			if l.baseDir != "" && !strings.EqualFold(l.baseDir, f.seg[c+1]) {
				return ludRefuse("file nằm trong hai thư mục cài game khác nhau")
			}
			l.baseDir, f.root, f.rest = f.seg[c+1], "<base>", f.seg[c+2:]
		case low[0] == "users" && n > 2:
			f.root, f.rest = "<home>", f.seg[2:]
			if low[1] == "public" {
				f.root = "<winPublic>"
			}
		case low[0] == "programdata" && n > 1:
			f.root, f.rest = "<winProgramData>", f.seg[1:]
		default:
			return ludRefuse("không ánh xạ được %q sang máy này (không thuộc thư mục người dùng, thư mục cài game hay Steam userdata)", f.path)
		}
	}
	return nil
}

// ludManifestPaths are the game's manifest paths, with the roots of rootFiles.
func ludManifestPaths(appID string) (out [][]string) {
	roots := map[string][]string{
		"<winDocuments>": {"<home>", "Documents"}, "<winAppData>": {"<home>", "AppData", "Roaming"}, "<winLocalAppData>": {"<home>", "AppData", "Local"},
		"<home>": {"<home>"}, "<base>": {"<base>"}, "<winPublic>": {"<winPublic>"}, "<winProgramData>": {"<winProgramData>"},
	}
	for _, p := range savePaths()[appID] {
		segs := strings.Split(p, "/")
		if r := roots[segs[0]]; r != nil {
			out = append(out, slices.Concat(r, segs[1:]))
		}
	}
	return out
}

// findAccounts finds the account folders, and marks them when all are of one account.
func (l *ludusavi) findAccounts(files []ludFile, appID string) {
	paths := ludManifestPaths(appID)
	var ids []string
	for i := range files {
		f := &files[i]
		f.ids = map[int]bool{}
		if f.root == "remote" || f.root == "shots" {
			continue
		}
		folders := len(f.rest) - 1
		for j, s := range f.rest[:folders] {
			if steamIDRe.MatchString(s) {
				f.ids[j] = true
			}
		}
		for _, p := range paths {
			if p[0] != f.root {
				continue
			}
			for j := 0; j < len(p)-1 && j < folders; j++ {
				if p[j+1] == "<storeUserId>" {
					if !isNumber(f.rest[j]) {
						break
					}
					f.ids[j] = true
				} else if !wildcard(p[j+1]).MatchString(f.rest[j]) {
					break
				}
			}
		}
		for j, s := range f.rest {
			if f.ids[j] && !slices.Contains(ids, s) {
				ids = append(ids, s)
			}
		}
	}
	switch {
	case len(ids) == 1:
		l.from = ids[0]
		for _, f := range files {
			for j := range f.ids {
				f.rest[j] = ludAccount
			}
		}
	case len(ids) > 1:
		l.accounts = ids
	}
}

// stageFiles moves the files to where the manifest says. Files of the user go by
// game folder, never wider, and files of the install folder one by one: what is
// there gets copied before it is overwritten, and that must not be the game.
func (m *manifest) stageFiles(files []ludFile, stage string) error {
	groups := map[string]int{}
	for _, f := range files {
		to := filepath.Join(stage, f.root, filepath.Join(f.rest...))
		if f.root != "remote" && f.root != "shots" {
			depth := 2
			switch {
			case f.root == "<base>":
				depth = len(f.rest)
			case f.root == "<winProgramData>":
				depth = 1
			case strings.EqualFold(f.rest[0], "appdata") || len(f.rest) > 1 && strings.EqualFold(f.rest[1], "my games"):
				depth = 3
			}
			if f.root != "<base>" {
				for j := range f.ids {
					if j < depth {
						return ludRefuse("thư mục tài khoản nằm quá sát gốc trong %q", f.path)
					}
				}
			}
			single := len(f.rest) <= depth
			key, below := f.root+"/"+strings.Join(f.rest[:min(depth, len(f.rest))], "/"), f.rest[len(f.rest)-1:]
			if !single {
				below = f.rest[depth:]
			}
			i, ok := groups[key]
			if ok && single {
				return ludRefuse("hai file trùng đích %q", key)
			}
			if !ok {
				i = len(m.Ext)
				groups[key] = i
				m.Ext = append(m.Ext, ext{key, single})
			}
			to = filepath.Join(stage, "ext", strconv.Itoa(i), filepath.Join(below...))
		}
		if !inside(stage, to) {
			return ludRefuse("%q thoát khỏi thư mục tạm", f.path)
		}
		if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
			return err
		}
		if err := os.Rename(f.src, to); err != nil { // keeps the file's time
			return err
		}
	}
	return nil
}

// ludusaviTargets is where a staged pack goes on this machine. dir may be "" when
// it is only to compare.
func (e *Engine) ludusaviTargets(p pack, appID, account, dir string) (out []target, err error) {
	l, current := p.manifest.lud, id64(account)
	if l.accounts != nil && !slices.Contains(l.accounts, account) && !slices.Contains(l.accounts, current) {
		return nil, ludRefuse("gói chứa save của %d tài khoản (%s), không có tài khoản đang dùng (%s / %s)", len(l.accounts), strings.Join(l.accounts, ", "), account, current)
	}
	rename := func(s string) string {
		switch {
		case s != ludAccount:
			return s
		case steamIDRe.MatchString(l.from):
			return current
		}
		return account
	}
	base := ""
	if l.baseDir != "" {
		if base = e.installDir(appID); base == "" {
			return nil, errNotInstalled
		}
		if !strings.EqualFold(filepath.Base(base), l.baseDir) {
			return nil, ludRefuse("thư mục cài game trên máy này (%q) khác trong gói (%q)", filepath.Base(base), l.baseDir)
		}
	}
	if l.remote && dir != "" {
		out = append(out, target{from: filepath.Join(p.src, "remote"), dest: filepath.Join(dir, "remote"), rename: rename})
	}
	if l.shots && dir != "" {
		out = append(out, target{from: filepath.Join(p.src, "shots"), dest: filepath.Join(filepath.Dir(dir), "760", "remote", appID), rename: rename})
	}
	for i, x := range p.manifest.Ext {
		segs := strings.Split(x.Path, "/")
		for j := range segs {
			segs[j] = rename(segs[j])
		}
		root, dest := e.resolvePath(segs[0], account, base), e.resolvePath(strings.Join(segs, "/"), account, base)
		if !filepath.IsAbs(root) || !inside(root, dest) {
			return nil, ludRefuse("đích %q không nằm trong thư mục cho phép", x.Path)
		}
		t := target{from: filepath.Join(p.src, "ext", strconv.Itoa(i)), dest: dest, file: x.File, rename: rename}
		if t.file {
			t.from = filepath.Join(t.from, names(t.from)[0])
		}
		out = append(out, t)
	}
	return out, nil
}
