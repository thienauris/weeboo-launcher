package main

import (
	"crypto/rand"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestR2RoundTrip backs up a fake cache to the real bucket under a test key,
// restores it on a second fake machine, then deletes the test key.
// Run: $env:SHADERSYNC_R2 = "1"; go test -run R2 -v
func TestR2RoundTrip(t *testing.T) {
	if os.Getenv("SHADERSYNC_R2") == "" {
		t.Skip("set SHADERSYNC_R2=1 to use the real bucket")
	}
	key := fmt.Sprintf("_test-%d/0.0", time.Now().UnixNano())
	store := R2{PartSize: 5 << 20} // R2's smallest part, so the 12 MB file goes multipart
	t.Cleanup(func() {
		objs, _ := store.List(Prefix + key + "/")
		for _, o := range objs {
			store.Del(o.Key)
		}
		if left, _ := store.List(Prefix + key + "/"); len(left) != 0 {
			t.Errorf("test key not cleaned up: %v", left)
		}
	})

	a := fakeEnv(t.TempDir())
	fillCache(t, a)
	big := make([]byte, 12<<20)
	rand.Read(big) // incompressible, so the zip stays above one part
	write(t, filepath.Join(a.LocalAppData, `NVIDIA\DXCache\big.nvph`), string(big))
	ea := newEngine(t, store, a, key)
	var phases []string
	ea.Progress = func(p string, d, tot int64) {
		if len(phases) == 0 || phases[len(phases)-1] != p {
			phases = append(phases, p)
		}
	}
	msg, err := ea.Backup(false)
	if err != nil {
		t.Fatal(err)
	}
	t.Log(msg, phases)
	v, err := ea.Versions()
	if err != nil || len(v) != 1 || v[0].Size < 12<<20 {
		t.Fatal(v, err)
	}

	b := fakeEnv(t.TempDir())
	eb := newEngine(t, store, b, key)
	if msg, err = eb.Restore(); err != nil {
		t.Fatal(err)
	}
	t.Log(msg)
	if read(t, filepath.Join(b.LocalAppData, `NVIDIA\DXCache\big.nvph`)) != string(big) {
		t.Fatal("big file differs after the round trip")
	}

	// a presigned URL serves the object to a plain browser-style GET
	res, err := http.Get(Presign(v[0].Key, 10*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	n, _ := io.Copy(io.Discard, res.Body)
	res.Body.Close()
	if res.StatusCode != 200 || n != v[0].Size {
		t.Fatalf("presigned GET: %d, %d bytes", res.StatusCode, n)
	}
	if _, err := store.List(Prefix + key + "/"); err != nil || !strings.HasPrefix(v[0].Key, Prefix+key) {
		t.Fatal(err)
	}
}

// TestR2CleanTestKeys deletes every leftover test key (shadersync/_test-*), such
// as the ones a run with SHADERSYNC_TEST_ROOT leaves.
// Run: $env:SHADERSYNC_R2 = "1"; go test -run CleanTestKeys -v
func TestR2CleanTestKeys(t *testing.T) {
	if os.Getenv("SHADERSYNC_R2") == "" {
		t.Skip("set SHADERSYNC_R2=1 to use the real bucket")
	}
	objs, err := R2{}.List(Prefix + "_test-")
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range objs {
		if err := (R2{}).Del(o.Key); err != nil {
			t.Error(err)
		}
		t.Log("deleted", o.Key)
	}
	if left, _ := (R2{}).List(Prefix + "_test-"); len(left) != 0 {
		t.Fatal("left:", left)
	}
}

// TestR2PublishExe uploads the built exe to shadersync/ShaderSync.exe.
// Run: $env:SHADERSYNC_R2 = "1"; $env:SHADERSYNC_PUBLISH = "D:\dev\shadersync\ShaderSync.exe"; go test -count=1 -run PublishExe -v
func TestR2PublishExe(t *testing.T) {
	exe := os.Getenv("SHADERSYNC_PUBLISH")
	if os.Getenv("SHADERSYNC_R2") == "" || exe == "" {
		t.Skip("set SHADERSYNC_R2=1 and SHADERSYNC_PUBLISH=<exe>")
	}
	if err := (R2{}).Put(Prefix+"ShaderSync.exe", exe, nil); err != nil {
		t.Fatal(err)
	}
	t.Log("7-day link:", Presign(Prefix+"ShaderSync.exe", 7*24*time.Hour))
}

// TestR2Inventory lists the whole bucket (read only): every ShaderSync object,
// unfinished uploads, and the total size per top-level prefix.
// Run: $env:SHADERSYNC_R2 = "1"; go test -count=1 -run Inventory -v
func TestR2Inventory(t *testing.T) {
	if os.Getenv("SHADERSYNC_R2") == "" {
		t.Skip("set SHADERSYNC_R2=1 to use the real bucket")
	}
	r := R2{}
	all, err := r.List("")
	if err != nil {
		t.Fatal(err)
	}
	var total int64
	per := map[string][2]int64{}
	for _, o := range all {
		total += o.Size
		top, _, _ := strings.Cut(o.Key, "/")
		p := per[top]
		per[top] = [2]int64{p[0] + 1, p[1] + o.Size}
		if strings.HasPrefix(o.Key, Prefix) {
			t.Logf("object %-100s %12d  %s", o.Key, o.Size, o.Modified.Format(time.RFC3339))
		}
	}
	for k, v := range per {
		t.Logf("prefix %-30s %6d objects %s", k+"/", v[0], humanBytes(v[1]))
	}
	t.Logf("bucket total: %d objects, %s (%d bytes)", len(all), humanBytes(total), total)
	ups, err := r.ListUploads("")
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range ups {
		t.Logf("unfinished upload %s started %s", u.Key, u.Initiated.Format(time.RFC3339))
	}
	t.Logf("%d unfinished uploads", len(ups))
}

// TestR2UploadProgress lists the parts of each unfinished upload (read only).
func TestR2UploadProgress(t *testing.T) {
	if os.Getenv("SHADERSYNC_R2") == "" {
		t.Skip("set SHADERSYNC_R2=1 to use the real bucket")
	}
	r := R2{}
	ups, err := r.ListUploads(Prefix)
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range ups {
		res, err := r.do("GET", u.Key, map[string]string{"uploadId": u.ID, "max-parts": "1000"}, nil, 0, "", nil, time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		var page struct {
			Part []struct {
				PartNumber   int
				Size         int64
				LastModified time.Time
			}
		}
		err = xml.NewDecoder(res.Body).Decode(&page)
		res.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		var n int64
		var last time.Time
		for _, p := range page.Part {
			n += p.Size
			if p.LastModified.After(last) {
				last = p.LastModified
			}
		}
		t.Logf("%s: %d parts, %s uploaded, last part %s", u.Key, len(page.Part), humanBytes(n), last.Format(time.RFC3339))
	}
}

// TestR2DeleteBackups deletes the backups named in SHADERSYNC_DELETE
// (comma-separated). Only shader-cache backup zips are accepted, never
// config.json, ShaderSync.exe or anything outside shadersync/.
func TestR2DeleteBackups(t *testing.T) {
	list := os.Getenv("SHADERSYNC_DELETE")
	if os.Getenv("SHADERSYNC_R2") == "" || list == "" {
		t.Skip("set SHADERSYNC_R2=1 and SHADERSYNC_DELETE=<keys>")
	}
	for _, k := range strings.Split(list, ",") {
		k = strings.TrimSpace(k)
		if _, _, _, ok := ParseObjectKey(k); !ok || !strings.HasSuffix(k, ".zip") {
			t.Fatalf("refusing %q: not a ShaderSync backup", k)
		}
		objs, err := R2{}.List(k)
		if err != nil || len(objs) != 1 || objs[0].Key != k {
			t.Fatalf("%q not found: %v %v", k, objs, err)
		}
		if err := (R2{}).Del(k); err != nil {
			t.Fatal(err)
		}
		t.Logf("deleted %s (%s)", k, humanBytes(objs[0].Size))
	}
}

// TestR2Settings sends the Vodka settings through the real bucket under a test key.
func TestR2Settings(t *testing.T) {
	if os.Getenv("SHADERSYNC_R2") == "" {
		t.Skip("set SHADERSYNC_R2=1 to use the real bucket")
	}
	store := R2{}
	key := fmt.Sprintf("%s_test-%d-vodka-settings.json", Prefix, time.Now().UnixNano())
	t.Cleanup(func() { store.Del(key); store.Del(strings.TrimSuffix(key, ".json") + ".manifest.json") })
	ra, rb := t.TempDir(), t.TempDir()
	a, b := vodkaPC(t, ra), vodkaPC(t, rb)
	write(t, a.Config, `{"paths":{"dataDir":`+js(a.DataDir)+`},"launch":{"console":"series-x"}}`)
	write(t, filepath.Join(a.DataDir, VodkaTitleDir, "settings.ini"), "taa = 0\n")
	ea := settingsEngine(t, store, ra, a)
	ea.SettingsKey = key
	if msg := ea.RestoreSettings(); msg != "" {
		t.Fatal(msg)
	}
	ea.BackupSettings(false)
	os.RemoveAll(ra) // another PC: the last PC's folders do not exist here
	eb := settingsEngine(t, store, rb, b)
	eb.SettingsKey = key
	if msg := eb.RestoreSettings(); msg != "Vodka settings restored." {
		t.Fatal(msg)
	}
	if read(t, filepath.Join(b.DataDir, VodkaTitleDir, "settings.ini")) != "taa = 0\n" || !strings.Contains(read(t, b.Config), "series-x") {
		t.Fatal("not restored")
	}
}

// TestR2Saves sends saves through the real bucket under a test key: upload,
// unchanged skip, restore onto an empty PC, newer local kept. The key is deleted after.
func TestR2Saves(t *testing.T) {
	if os.Getenv("SHADERSYNC_R2") == "" {
		t.Skip("set SHADERSYNC_R2=1 to use the real bucket")
	}
	store := R2{}
	skey := fmt.Sprintf("_test-%d-saves/%s", time.Now().UnixNano(), VodkaTitleDir)
	t.Cleanup(func() {
		objs, _ := store.List(Prefix + skey + "/")
		for _, o := range objs {
			store.Del(o.Key)
		}
		store.Del(Prefix + skey + "-settings.json")
		store.Del(Prefix + skey + "-settings.manifest.json")
		if left, _ := store.List(Prefix + skey); len(left) != 0 {
			t.Errorf("test key not cleaned up: %v", left)
		}
	})
	mk := func(root string) (*Engine, string) {
		e, dir := savesEngine(t, store, root)
		e.SavesKey, e.SettingsKey = skey, Prefix+skey+"-settings.json"
		return e, dir
	}
	t0 := time.Date(2026, 12, 24, 18, 16, 0, 0, time.Local)
	ea, sa := mk(t.TempDir())
	writeAt(t, filepath.Join(sa, `0009000000000001\SARC0000\data`), "gone fishing 3%", t0)
	ea.Restore()
	if msg := ea.BackupSaves(false); !strings.Contains(msg, "Saves uploaded") {
		t.Fatal(msg)
	}
	if msg := ea.BackupSaves(false); msg != "" || !strings.HasSuffix(ea.Parts()["Saves"].Upload, "unchanged") {
		t.Fatal("second backup must be skipped:", msg)
	}
	objs, _ := store.List(Prefix + skey + "/")
	if len(objs) != 2 {
		t.Fatalf("want the archive and its manifest: %+v", objs)
	}
	eb, sb := mk(t.TempDir())
	if msg := eb.RestoreSaves(); !strings.Contains(msg, "Saves restored") || read(t, filepath.Join(sb, `0009000000000001\SARC0000\data`)) != "gone fishing 3%" {
		t.Fatal(msg)
	}
	ec, sc := mk(t.TempDir())
	writeAt(t, filepath.Join(sc, `0009000000000001\SARC0000\data`), "newer", t0.Add(time.Hour))
	if msg := ec.RestoreSaves(); msg != "Local saves are newer than the cloud copy; kept local." {
		t.Fatal(msg)
	}
}

// TestR2Bench measures single-stream against parallel transfer speed with a
// random test object, then deletes it. Run: SHADERSYNC_R2=1 SHADERSYNC_BENCH=512 (MB).
func TestR2Bench(t *testing.T) {
	mb, _ := strconv.Atoi(os.Getenv("SHADERSYNC_BENCH"))
	if os.Getenv("SHADERSYNC_R2") == "" || mb <= 0 {
		t.Skip("set SHADERSYNC_R2=1 and SHADERSYNC_BENCH=<MB>")
	}
	dir := t.TempDir()
	src := filepath.Join(dir, "src.bin")
	f, _ := os.Create(src)
	io.CopyN(f, rand.Reader, int64(mb)<<20)
	f.Close()
	size := int64(mb) << 20
	key := fmt.Sprintf("%s_test-bench-%d.bin", Prefix, time.Now().UnixNano())
	t.Cleanup(func() {
		R2{}.Del(key)
		if objs, _ := (R2{}).List(Prefix + "_test-bench"); len(objs) != 0 {
			t.Errorf("left: %v", objs)
		}
		uploads, _ := (R2{}).ListUploads(Prefix + "_test-bench")
		for _, u := range uploads {
			R2{}.AbortUpload(u.Key, u.ID)
		}
	})
	defer func(p int, h *http.Client) { ParallelParts = p; r2HTTP = h }(ParallelParts, r2HTTP)
	rate := func(d time.Duration) string {
		return fmt.Sprintf("%.1f MB/s (%.1f s)", float64(size)/(1<<20)/d.Seconds(), d.Seconds())
	}
	for _, n := range []int{1, 8} {
		ParallelParts = n
		start := time.Now()
		if err := (R2{}).Put(key, src, nil); err != nil {
			t.Fatal(err)
		}
		t.Logf("upload   %2d parts in flight (64 MB parts): %s", n, rate(time.Since(start)))
	}
	dst := filepath.Join(dir, "dst.bin")
	start := time.Now()
	if err := (R2{}).GetSingle(key, dst, size, nil); err != nil {
		t.Fatal(err)
	}
	t.Logf("download single stream:                  %s", rate(time.Since(start)))
	for _, c := range []struct {
		n     int
		http2 bool
	}{{8, false}, {12, false}, {16, false}, {12, true}} {
		ParallelParts = c.n
		r2HTTP = &http.Client{Transport: r2Transport(!c.http2), CheckRedirect: r2HTTP.CheckRedirect}
		start := time.Now()
		if err := (R2{}).Get(key, dst, size, nil); err != nil {
			t.Fatal(err)
		}
		t.Logf("download %2d ranges in flight (32 MB, http2 %v): %s", c.n, c.http2, rate(time.Since(start)))
	}
	a, _ := fileSHA256(src)
	b, _ := fileSHA256(dst)
	if a != b {
		t.Fatal("downloaded file differs")
	}
}
