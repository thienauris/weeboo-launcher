package wcs

import (
	"archive/zip"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// ErrNoSave means that the game has no save on this machine.
var ErrNoSave = errors.New("không thấy file save nào (userdata/remote rỗng và không có thư mục save ngoài)")

// manifest is the wcs.json of a pack: remote/ (Steam Cloud), ext/<i>/ (other
// folders, by their path with placeholders). The rest is of a Ludusavi pack that
// was staged the same way, see ludusavi.go.
type manifest struct {
	Ext     []ext  `json:"ext"`
	AppID   string `json:"appId"`
	Account string `json:"account"`

	lud *ludusavi
}

type ext struct {
	Path string `json:"p"`
	File bool   `json:"file"`
}

// Kinds of backup.
const (
	Auto     = ""     // becomes the latest save only when it goes on from it
	MainSave = "main" // the user said that it is the latest save
	OldSave  = "old-" // a copy of a save about to be replaced
)

// Backup is a save that was put in the cloud.
type Backup struct {
	ID        string
	Account   string
	Files     int
	Side      bool // stored next to the latest save, not as the latest
	Unchanged bool // the cloud had it already
}

// Backup puts the local save in the cloud. An Auto backup that does not go on from
// the latest save, or any with side, is stored next to it as "side-".
func (e *Engine) Backup(appID string, w Who, kind string, side bool) (b Backup, err error) {
	account := e.Resolve(appID, w)
	if account == "" {
		return b, errors.New("không xác định được account Steam (mở Steam qua nút Chơi một lần)")
	}
	sources := e.collect(account, appID)
	files, rec := allFiles(sources), e.readBase(appID, account)
	if len(files) == 0 {
		return b, ErrNoSave
	}
	var versions []Version
	apart := false
	if kind == Auto {
		if versions, err = e.Versions(appID); err != nil {
			return b, err
		}
		for _, v := range versions {
			if v.Main() {
				apart = side || !continues(rec, v, files)
				break
			}
		}
	}
	tmp, err := os.MkdirTemp("", "wcs-backup-")
	if err != nil {
		return b, err
	}
	defer os.RemoveAll(tmp)
	pack := filepath.Join(tmp, "up.zip")
	hash, err := writePack(pack, appID, account, sources)
	if err != nil {
		return b, fmt.Errorf("nén thất bại: %w", err)
	}
	b = Backup{Account: account, Files: len(files), Side: apart}
	if apart && rec != nil && rec.Hash != nil && *rec.Hash == hash { // nothing new was played
		b.ID, b.Side, b.Unchanged = rec.VersionID, false, true
		return b, nil
	}
	prefix := kind
	if kind == MainSave {
		prefix = ""
	}
	if apart {
		prefix = "side-"
	}
	if b.ID, err = e.upload(appID, pack, prefix); err != nil {
		return b, err
	}
	switch {
	case apart:
		if rec == nil {
			rec = &record{}
		}
		rec.Side = b.ID
		err = e.writeBase(appID, account, rec)
	case kind != OldSave:
		err = e.writeBase(appID, account, &record{b.ID, &hash, len(files), totalBytes(files), newestSide(versions)})
	}
	return b, err
}

// writePack writes the sources into a zip and returns the hash of what it holds.
func writePack(path, appID, account string, sources []source) (string, error) {
	f, err := os.Create(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	z := zip.NewWriter(f)
	m := manifest{Ext: []ext{}, AppID: appID, Account: account}
	var shas []string
	for _, s := range sources {
		if len(s.files) == 0 {
			continue
		}
		dir := "remote"
		if s.key != "remote" {
			dir = "ext/" + strconv.Itoa(len(m.Ext))
			m.Ext = append(m.Ext, ext{s.key, s.isFile})
		}
		for _, f := range s.files {
			h, err := zipFile(z, dir+"/"+f.rel, f)
			if err != nil {
				return "", err
			}
			shas = append(shas, h)
		}
	}
	b, err := json.Marshal(m)
	if err != nil {
		return "", err
	}
	w, err := z.Create("wcs.json")
	if err != nil {
		return "", err
	}
	if _, err := w.Write(b); err != nil {
		return "", err
	}
	if err := z.Close(); err != nil {
		return "", err
	}
	return joinHashes(shas), f.Close()
}

// pack is a downloaded and extracted version.
type pack struct {
	tmp, src string
	files    []file
	versions []Version
	manifest *manifest // nil: src holds the files of the remote folder
}

func (p pack) close() { os.RemoveAll(p.tmp) }

// fetch downloads, checks and extracts a version. The caller closes the pack.
func (e *Engine) fetch(appID, id string) (p pack, err error) {
	if p.versions, err = e.Versions(appID); err != nil {
		return p, err
	}
	var v Version
	for _, x := range p.versions {
		if x.ID == id {
			v = x
		}
	}
	if v.ID == "" {
		return p, fmt.Errorf("không thấy version %s trên cloud", id)
	}
	if p.tmp, err = os.MkdirTemp("", "wcs-restore-"); err != nil {
		return p, err
	}
	defer func() {
		if err != nil {
			p.close()
		}
	}()
	file, ex := filepath.Join(p.tmp, "v.zip"), filepath.Join(p.tmp, "x")
	if err := e.downloadChecked(appID, v, file); err != nil {
		return p, err
	}
	if err := unzip(file, ex); err != nil {
		return p, err
	}
	return p, p.recognize(ex, appID)
}

// recognize finds out which of the four layouts the pack has: wcs.json, Ludusavi,
// a nested 'remote' folder (the first wcs), or the files alone.
func (p *pack) recognize(ex, appID string) error {
	p.src = ex
	if b, err := os.ReadFile(filepath.Join(ex, "wcs.json")); err == nil {
		p.manifest = &manifest{}
		if err := json.Unmarshal(b, p.manifest); err != nil {
			return fmt.Errorf("wcs.json hỏng: %w", err)
		}
		for _, f := range walk(ex) {
			if f.rel != "wcs.json" {
				p.files = append(p.files, f)
			}
		}
	} else {
		m, stage, err := ludusaviStage(ex, p.tmp, appID)
		if err != nil {
			return err
		}
		if m != nil {
			p.src, p.manifest = stage, m
		} else if p.src, err = remoteIn(ex); err != nil {
			return err
		}
		p.files = walk(p.src)
	}
	if len(p.files) == 0 {
		return errors.New("gói không có file nào - từ chối khôi phục")
	}
	return nil
}

func remoteIn(ex string) (string, error) {
	var remotes []string
	folders := false
	_ = filepath.WalkDir(ex, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() && p != ex {
			folders = true
			if d.Name() == "remote" {
				remotes = append(remotes, p)
			}
		}
		return nil
	})
	switch {
	case len(remotes) == 1:
		return remotes[0], nil
	case len(remotes) == 0 && !folders:
		return ex, nil
	}
	return "", fmt.Errorf("gói có %d thư mục 'remote' - không nhận dạng được", len(remotes))
}

// Restored is a version that was written to this machine.
type Restored struct {
	Account  string
	Files    int
	Registry bool // the pack also has registry data, which is not restored
}

// target is a folder or file of a pack and where it goes.
type target struct {
	from, dest string
	file       bool
	rename     func(string) string // of path segments; nil: the SteamID64 folder
}

// targets is where every part of the pack goes on this machine. Nothing has been
// written when it fails.
func (e *Engine) targets(p pack, appID, account, dir string) (out []target, err error) {
	remote := filepath.Join(dir, "remote")
	if p.manifest == nil {
		return []target{{from: p.src, dest: remote}}, nil
	}
	if p.manifest.lud != nil {
		return e.ludusaviTargets(p, appID, account, dir)
	}
	if from := filepath.Join(p.src, "remote"); exists(from) {
		out = append(out, target{from: from, dest: remote})
	}
	base := ""
	for i, x := range p.manifest.Ext {
		t := target{from: filepath.Join(p.src, "ext", strconv.Itoa(i)), file: x.File}
		if !exists(t.from) {
			continue
		}
		if strings.HasPrefix(x.Path, "<base>") && base == "" {
			if base = e.installDir(appID); base == "" {
				return nil, errNotInstalled
			}
		}
		if t.dest = e.resolvePath(x.Path, account, base); !filepath.IsAbs(t.dest) {
			return nil, fmt.Errorf("không biết %q nằm ở đâu trên máy này - không ghi gì", x.Path)
		}
		if t.file {
			t.from = filepath.Join(t.from, names(t.from)[0])
		}
		out = append(out, t)
	}
	return out, nil
}

var errNotInstalled = errors.New("game chưa cài trên máy này - không biết thư mục để khôi phục save")

// write copies the target's files, after a .wcsbak-<ts> copy of what is there.
func (t target) write(account, ts string) (int, error) {
	if exists(t.dest) {
		if err := copyAll(t.dest, t.dest+".wcsbak-"+ts); err != nil {
			return 0, err
		}
	}
	list, rename := walk(t.from), t.rename
	if t.file {
		st, err := os.Stat(t.from)
		if err != nil {
			return 0, err
		}
		list = []file{{"", t.from, st.Size(), st.ModTime()}}
	} else if err := os.MkdirAll(t.dest, 0o755); err != nil {
		return 0, err
	}
	if rename == nil {
		rename = steamIDRemapper(list, id64(account))
	}
	for _, f := range list {
		to := t.dest
		if !t.file {
			if to = filepath.Join(t.dest, mapPath(f.rel, rename)); !inside(t.dest, to) {
				return 0, fmt.Errorf("đường dẫn %s thoát khỏi thư mục đích - không ghi", f.rel)
			}
		}
		if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
			return 0, err
		}
		if err := copyFile(f.abs, to); err != nil {
			return 0, err
		}
		if st, err := os.Stat(to); err != nil || st.Size() != f.size {
			return 0, fmt.Errorf("ghi %s sai kích thước", filepath.Base(to))
		}
	}
	return len(list), nil
}

// Restore writes a version over the local save. Steam must be closed.
func (e *Engine) Restore(appID, id string, w Who) (r Restored, err error) {
	if e.Steam.Running() {
		return r, errors.New("Steam đang chạy - phải thoát Steam hẳn trước khi khôi phục")
	}
	if r.Account = e.Resolve(appID, w); r.Account == "" {
		return r, errors.New("không xác định được account Steam")
	}
	p, err := e.fetch(appID, id)
	if err != nil {
		return r, err
	}
	defer p.close()
	if e.Steam.Running() { // the download can take minutes
		return r, errors.New("Steam vừa được mở lại trong lúc tải - không ghi gì")
	}
	if e.Ctx != nil && e.Ctx.Err() != nil {
		return r, e.Ctx.Err()
	}
	dir, err := e.gameDir(r.Account, appID, true)
	if err != nil {
		return r, err
	}
	targets, err := e.targets(p, appID, r.Account, dir)
	if err != nil {
		return r, err
	}
	// a restore that dies halfway must not leave a half-written save marked as good
	if err := e.writeBase(appID, r.Account, nil); err != nil {
		return r, err
	}
	ts := time.Now().UTC().Format("20060102150405")
	for _, t := range targets {
		n, err := t.write(r.Account, ts)
		if err != nil {
			return r, err
		}
		r.Files += n
	}
	if rc := filepath.Join(dir, "remotecache.vdf"); exists(rc) { // Steam builds it again
		if err := os.Rename(rc, rc+".wcsbak-"+ts); err != nil {
			return r, err
		}
	}
	r.Registry = p.manifest != nil && p.manifest.lud != nil && p.manifest.lud.registry
	// whatever version was picked now stands in for the latest one: the next Play
	// keeps it, and the next backup is a normal one
	latest := latestOf(p.versions)
	now := allFiles(e.collect(r.Account, appID))
	hash, err := contentHash(now)
	if err != nil {
		return r, err
	}
	return r, e.writeBase(appID, r.Account, &record{latest.ID, &hash, len(now), totalBytes(now), newestSide(p.versions)})
}

// latestOf is the latest save; vs must not be empty.
func latestOf(vs []Version) Version {
	for _, v := range vs {
		if v.Main() {
			return v
		}
	}
	return vs[0]
}

/* ---------- which save to play with ---------- */

// Option is a save that the user could want. ID is LocalSave or a version's.
type Option struct {
	ID    string
	Time  time.Time
	Bytes int64
	Side  bool
}

// LocalSave is the Option of the save on this machine.
const LocalSave = "local"

// What the local save is, next to the cloud.
const (
	noCloud = "no-cloud"
	keep    = "keep"    // it goes on from the latest version
	replace = "restore" // there is none, or an untouched copy of an older version
	ask     = "ask"
)

type comparison struct {
	state   string
	options []Option // more than one = the user decides
	latest  Version
	rec     *record
	local   []file
	hash    *string // of the local save, when the latest version is the same
	side    string
}

// compare looks at the local save and the cloud, writing nothing. It does not use
// file dates: one new config file makes a fresh machine look newer.
func (e *Engine) compare(appID, account string) (c comparison, err error) {
	versions, err := e.Versions(appID)
	if err != nil {
		return c, err
	}
	if len(versions) == 0 {
		return comparison{state: noCloud}, nil
	}
	c.latest, c.rec, c.side = latestOf(versions), e.readBase(appID, account), newestSide(versions)
	c.local = allFiles(e.collect(account, appID))
	latestBytes := c.latest.Size
	if continues(c.rec, c.latest, c.local) {
		c.state = keep
	} else {
		p, err := e.fetch(appID, c.latest.ID)
		if err != nil {
			return c, err
		}
		defer p.close()
		latestBytes = totalBytes(p.files)
		if p.manifest != nil && p.manifest.lud != nil {
			// also what is where the pack would go: collect can miss that
			dir, _ := e.gameDir(account, appID, false)
			targets, err := e.targets(p, appID, account, dir)
			if err != nil {
				return c, err
			}
			seen := map[string]bool{}
			for _, f := range c.local {
				seen[strings.ToLower(f.abs)] = true
			}
			for _, t := range targets {
				here := walk(t.dest) // of a file: itself
				for _, f := range here {
					if !seen[strings.ToLower(f.abs)] {
						c.local = append(c.local, f)
					}
				}
			}
		}
		hash, err := contentHash(c.local)
		if err != nil {
			return c, err
		}
		cloud, err := contentHash(p.files)
		if err != nil {
			return c, err
		}
		switch {
		case len(c.local) == 0:
			c.state = replace
		case hash == cloud:
			c.state, c.hash = keep, &hash
		case continues(c.rec, c.latest, c.local):
			c.state = keep
		case c.rec != nil && c.rec.Hash != nil && *c.rec.Hash == hash && stamp(c.latest.ID) > stamp(c.rec.VersionID):
			c.state = replace
		default:
			c.state = ask
		}
	}
	if c.state != replace {
		c.options = append(c.options, Option{ID: LocalSave, Time: newest(c.local).mtime, Bytes: totalBytes(c.local)})
	}
	if c.state != keep {
		c.options = append(c.options, Option{ID: c.latest.ID, Time: c.latest.Created, Bytes: latestBytes})
	}
	// a side session newer than the latest save may hold hours of play: never skip it silently
	for _, v := range versions {
		if v.ID == c.latest.ID {
			break
		}
		if v.Side() {
			if len(c.options) == 0 || c.rec == nil || c.rec.Side != v.ID {
				c.options = append(c.options, Option{v.ID, v.Created, v.Size, true})
			}
			break
		}
	}
	return c, nil
}

// Synced is the result of a Sync. Ask is set when only the user can tell which
// save is the real one: call Sync again with the ID picked.
type Synced struct {
	Ask []Option
	Restored
}

// Sync readies the save before the game starts, with Steam closed.
func (e *Engine) Sync(appID, account, choice string) (s Synced, err error) {
	c, err := e.compare(appID, account)
	if err != nil {
		return s, err
	}
	if len(c.options) > 1 && choice == "" {
		return Synced{Ask: c.options}, nil
	}
	pick := choice
	if pick == "" && len(c.options) > 0 {
		pick = c.options[0].ID
	}
	switch {
	case pick == LocalSave:
		// hash nil after a choice: this content is not in the cloud yet, so it must never be replaced without asking
		if choice != "" || c.hash != nil {
			side := c.side
			if choice == "" {
				side = ""
				if c.rec != nil {
					side = c.rec.Side
				}
			}
			err = e.writeBase(appID, account, &record{c.latest.ID, c.hash, len(c.local), totalBytes(c.local), side})
		}
	case pick != "":
		// the .wcsbak-* copy is gone once a rented PC is reset, so the replaced save goes to the cloud first
		if c.state != replace && len(allFiles(e.collect(account, appID))) > 0 {
			if _, err := e.Backup(appID, Who{Account: account}, OldSave, false); err != nil {
				return s, err
			}
		}
		s.Restored, err = e.Restore(appID, pick, Who{Account: account})
	}
	if err == nil {
		e.takeHeld(appID)
	}
	return s, err
}
