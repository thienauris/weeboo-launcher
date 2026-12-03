package wcs

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	userPrefix  = "users/639/"
	gamesPrefix = userPrefix + "games/"
	releases    = "https://github.com/thienauris/weeboo-launcher/releases/download/saves/"
	releaseAPI  = "https://api.github.com/repos/thienauris/weeboo-launcher/releases/tags/saves"
)

// Version is a save in the cloud. Its ID is <time>Z-<sha8>. "side-" in front means
// a session that was not based on the latest save, "old-" a local save the user
// chose to replace. Neither is ever restored on its own.
type Version struct {
	ID      string
	Created time.Time
	Size    int64
}

var prefixRe = regexp.MustCompile(`^\D+-`)

// stamp is the ID without its prefix, so that IDs sort by time.
func stamp(id string) string { return prefixRe.ReplaceAllString(id, "") }

// Side tells whether the version is of a session kept apart.
func (v Version) Side() bool { return strings.HasPrefix(v.ID, "side-") }

// Old tells whether the version is a save that was replaced.
func (v Version) Old() bool { return strings.HasPrefix(v.ID, "old-") }

// Main tells whether the version is neither.
func (v Version) Main() bool { return !v.Side() && !v.Old() }

func versionKey(appID, id string) string {
	return gamesPrefix + "steam-" + appID + "/versions/" + id + ".zip"
}

var versionRe = regexp.MustCompile(`/((?:side-|old-)?\d{8}T\d{6}\d*Z-[0-9a-f]{8})\.zip$`)

// Versions lists a game's versions, newest first.
func (e *Engine) Versions(appID string) ([]Version, error) {
	objs, err := retry(e, func() ([]Object, error) { return e.Store.List(gamesPrefix + "steam-" + appID + "/versions/") })
	if err != nil {
		return nil, err
	}
	var out []Version
	for _, o := range objs {
		if m := versionRe.FindStringSubmatch(o.Key); m != nil {
			out = append(out, Version{m[1], o.Modified, o.Size})
		}
	}
	// packs made by hand (pack_manual_save.js) on the GitHub release "saves"
	if b, err := e.Web(releaseAPI, ""); err == nil {
		var rel struct {
			Assets []struct {
				Name    string
				Size    int64
				Updated time.Time `json:"updated_at"`
			}
		}
		_ = json.Unmarshal(b, &rel)
		re := regexp.MustCompile(`^steam-` + appID + `-(manual-[0-9]{8}Z-[0-9a-f]{8})[.]zip$`)
		for _, a := range rel.Assets {
			if m := re.FindStringSubmatch(a.Name); m != nil {
				out = append(out, Version{m[1], a.Updated, a.Size})
			}
		}
	}
	slices.SortStableFunc(out, func(a, b Version) int { return strings.Compare(stamp(b.ID), stamp(a.ID)) })
	return out, nil
}

func newestSide(vs []Version) string {
	if i := slices.IndexFunc(vs, Version.Side); i >= 0 {
		return vs[i].ID
	}
	return ""
}

var (
	cloudAppRe = regexp.MustCompile(`/steam-(\d+)/versions/.+\.zip$`)
	appNamesMu sync.Mutex
	appNames   map[string]string
)

// CloudApps are the games with a save in the cloud, by app id.
func (e *Engine) CloudApps() (map[string]string, error) {
	objs, err := retry(e, func() ([]Object, error) { return e.Store.List(gamesPrefix + "steam-") })
	if err != nil {
		return nil, err
	}
	appNamesMu.Lock()
	defer appNamesMu.Unlock()
	if appNames == nil { // kept there since the Steam store does not answer rented machines
		appNames = map[string]string{}
		if b, err := e.Store.Get(userPrefix+"appnames.json", ""); err == nil {
			_ = json.Unmarshal(b, &appNames)
		}
	}
	out := map[string]string{}
	for _, o := range objs {
		m := cloudAppRe.FindStringSubmatch(o.Key)
		if m == nil || m[1] == "999999" || out[m[1]] != "" { // 999999 = the fake app of test_wcs.js
			continue
		}
		id := m[1]
		if appNames[id] == "" {
			if b, err := e.Web("https://store.steampowered.com/api/appdetails?appids="+id+"&filters=basic", ""); err == nil {
				var r map[string]struct{ Data struct{ Name string } }
				if json.Unmarshal(b, &r) == nil {
					appNames[id] = r[id].Data.Name
				}
			}
		}
		out[id] = cmp.Or(appNames[id], "App "+id)
	}
	return out, nil
}

// Hidden are the app ids the user hid with ✕ in the Electron launcher: they are
// neither listed nor backed up.
func (e *Engine) Hidden() ([]string, error) {
	b, err := e.Store.Get(userPrefix+"hidden.json", "")
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var h struct{ HiddenApps []string }
	err = json.Unmarshal(b, &h)
	return h.HiddenApps, err
}

func (e *Engine) download(appID, id, dest string) error {
	_, err := retry(e, func() ([]byte, error) {
		if strings.HasPrefix(id, "manual-") {
			return e.Web(releases+"steam-"+appID+"-"+id+".zip", dest)
		}
		return e.Store.Get(versionKey(appID, id), dest)
	})
	return err
}

// upload stores a save pack and returns its new version ID.
func (e *Engine) upload(appID, zip, prefix string) (string, error) {
	h, err := sha256File(zip)
	if err != nil {
		return "", err
	}
	now := time.Now().UTC()
	id := fmt.Sprintf("%s%s%03dZ-%s", prefix, now.Format("20060102T150405"), now.Nanosecond()/1e6, h[:8])
	_, err = retry(e, func() (any, error) { return nil, e.Store.Put(versionKey(appID, id), zip) })
	return id, err
}

/* ---------- deleting, only ever at the user's request ---------- */

var (
	appIDRe     = regexp.MustCompile(`^\d+$`)
	versionIDRe = regexp.MustCompile(`^[\w.-]+$`)
)

func (e *Engine) deleteKeys(appID string, match func(rest string) bool) (int, error) {
	if !appIDRe.MatchString(appID) { // or the prefix would cover other games
		return 0, fmt.Errorf("appId không hợp lệ: %q", appID)
	}
	prefix := gamesPrefix + "steam-" + appID + "/"
	objs, err := retry(e, func() ([]Object, error) { return e.Store.List(prefix) })
	if err != nil {
		return 0, err
	}
	n := 0
	for _, o := range objs {
		if rest, ok := strings.CutPrefix(o.Key, prefix); ok && match(rest) {
			if _, err := retry(e, func() (any, error) { return nil, e.Store.Del(o.Key) }); err != nil {
				return n, err
			}
			n++
		}
	}
	return n, nil
}

// DeleteVersion deletes one version, and the metadata the old Render API kept of it.
func (e *Engine) DeleteVersion(appID, id string) error {
	if !versionIDRe.MatchString(id) {
		return fmt.Errorf("versionId không hợp lệ: %q", id)
	}
	if strings.HasPrefix(id, "manual-") {
		return errors.New(`bản manual nằm trên GitHub Release "saves", launcher không xoá được`)
	}
	n, err := e.deleteKeys(appID, func(rest string) bool {
		return rest == "versions/"+id+".zip" || strings.HasPrefix(rest, "metadata/"+id+".")
	})
	if err == nil && n == 0 {
		err = fmt.Errorf("không thấy bản %s trên đám mây", id)
	}
	return err
}

// DeleteApp deletes every save of a game and returns how many files that were.
func (e *Engine) DeleteApp(appID string) (int, error) {
	return e.deleteKeys(appID, func(string) bool { return true })
}

/* ---------- checking a download ---------- */

// expected is what the zip of a version must hash to. Versions of Weeboo's old
// Render API end in a random id; their hash is in a metadata file beside them.
// All others end in the first 8 digits of it.
type expected struct {
	sha  string
	size *int64 // nil = unknown
}

var (
	fullShaRe  = regexp.MustCompile(`^[0-9a-f]{64}$`)
	shortShaRe = regexp.MustCompile(`^[0-9a-f]{8,64}$`)
)

func (e *Engine) expectedHash(appID, id string) (expected, error) {
	byName := expected{sha: strings.ToLower(id[strings.LastIndex(id, "-")+1:])}
	if strings.HasPrefix(id, "manual-") {
		return byName, nil
	}
	b, err := retry(e, func() ([]byte, error) {
		b, err := e.Store.Get(gamesPrefix+"steam-"+appID+"/metadata/"+id+".json", "")
		if errors.Is(err, ErrNotFound) { // only this means that there is none
			return nil, nil
		}
		return b, err
	})
	if err != nil {
		return expected{}, fmt.Errorf("không đọc được metadata của bản %s: %w - không ghi gì", id, err)
	}
	if b == nil {
		return byName, nil
	}
	var m struct {
		Sha256    string // the API wrote sha256 too: json takes any case
		SizeBytes *int64
	}
	if json.Unmarshal(b, &m) != nil || !fullShaRe.MatchString(strings.ToLower(m.Sha256)) {
		return expected{}, fmt.Errorf("metadata của bản %s không có sha256 hợp lệ - không ghi gì", id)
	}
	return expected{strings.ToLower(m.Sha256), m.SizeBytes}, nil
}

// verifyZip names exactly what is wrong with a download.
func verifyZip(v Version, size int64, hash string, want expected) error {
	var bad []string
	if size != v.Size {
		bad = append(bad, fmt.Sprintf("size tải về %d byte ≠ cloud %d byte", size, v.Size))
	}
	if want.size != nil && size != *want.size {
		bad = append(bad, fmt.Sprintf("size tải về %d byte ≠ metadata %d byte", size, *want.size))
	}
	if !shortShaRe.MatchString(want.sha) || !strings.HasPrefix(hash, want.sha) {
		bad = append(bad, fmt.Sprintf("sha256 tải về %.16s ≠ %.16s", hash, want.sha))
	}
	if bad != nil {
		return fmt.Errorf("bản %s không khớp: %s - không ghi gì", v.ID, strings.Join(bad, "; "))
	}
	return nil
}

func (e *Engine) downloadChecked(appID string, v Version, dest string) error {
	want, err := e.expectedHash(appID, v.ID)
	if err != nil {
		return err
	}
	if err := e.download(appID, v.ID, dest); err != nil {
		return err
	}
	st, err := os.Stat(dest)
	if err != nil {
		return err
	}
	h, err := sha256File(dest)
	if err != nil {
		return err
	}
	return verifyZip(v, st.Size(), h, want)
}
