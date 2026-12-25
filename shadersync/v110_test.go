package main

import (
	"bytes"
	"crypto/rand"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// fakeR2 serves one object with byte ranges and takes multipart uploads. The
// first try of every third range drops the connection halfway; part 2 fails once.
type fakeR2 struct {
	mu       sync.Mutex
	obj      []byte
	parts    map[int][]byte
	rangeHit map[string]int
	failed   bool
	inFlight atomic.Int32
	peak     atomic.Int32
	ranges   atomic.Int32
}

func (f *fakeR2) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	n := f.inFlight.Add(1)
	defer f.inFlight.Add(-1)
	for p := f.peak.Load(); n > p && !f.peak.CompareAndSwap(p, n); p = f.peak.Load() {
	}
	time.Sleep(5 * time.Millisecond) // let requests overlap
	q := r.URL.Query()
	switch {
	case r.Method == "GET":
		rg := r.Header.Get("Range")
		if rg == "" {
			w.Write(f.obj)
			return
		}
		f.ranges.Add(1)
		var a, b int
		fmt.Sscanf(rg, "bytes=%d-%d", &a, &b)
		part := strconv.Itoa(a / int(RangePart))
		f.mu.Lock()
		f.rangeHit[part]++
		first := f.rangeHit[part] == 1
		f.mu.Unlock()
		body := f.obj[a : b+1]
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		w.WriteHeader(http.StatusPartialContent)
		if first && (a/int(RangePart))%3 == 0 && len(body) > 1 {
			w.Write(body[:len(body)/2])
			w.(http.Flusher).Flush()
			conn, _, _ := w.(http.Hijacker).Hijack()
			conn.Close()
			return
		}
		w.Write(body)
	case r.Method == "POST" && q.Has("uploads"):
		io.WriteString(w, "<InitiateMultipartUploadResult><UploadId>u1</UploadId></InitiateMultipartUploadResult>")
	case r.Method == "PUT" && q.Get("partNumber") != "":
		n, _ := strconv.Atoi(q.Get("partNumber"))
		b, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		defer f.mu.Unlock()
		if n == 2 && !f.failed {
			f.failed = true
			http.Error(w, "try again", 500)
			return
		}
		f.parts[n] = b
		w.Header().Set("ETag", fmt.Sprintf(`"%d"`, n))
	case r.Method == "POST" && q.Get("uploadId") != "":
		f.mu.Lock()
		var keys []int
		for k := range f.parts {
			keys = append(keys, k)
		}
		sort.Ints(keys)
		var all []byte
		for _, k := range keys {
			all = append(all, f.parts[k]...)
		}
		f.obj = all
		f.mu.Unlock()
	default:
		http.Error(w, "unexpected "+r.Method+" "+r.URL.String(), 400)
	}
}

func withFakeR2(t *testing.T, f *fakeR2) {
	srv := httptest.NewTLSServer(f)
	oldURL, oldHTTP, oldRange, oldPause, oldPar := r2TestURL, r2HTTP, RangePart, pause, ParallelParts
	r2TestURL, r2HTTP = srv.URL, srv.Client()
	RangePart, ParallelParts = 64<<10, 8
	pause = func(int) time.Duration { return 10 * time.Millisecond }
	t.Cleanup(func() {
		srv.Close()
		r2TestURL, r2HTTP, RangePart, pause, ParallelParts = oldURL, oldHTTP, oldRange, oldPause, oldPar
	})
}

func TestParallelDownloadResumes(t *testing.T) {
	obj := make([]byte, 3<<20+12345)
	rand.Read(obj)
	f := &fakeR2{obj: obj, parts: map[int][]byte{}, rangeHit: map[string]int{}}
	withFakeR2(t, f)
	dst := filepath.Join(t.TempDir(), "a.zip")
	var last atomic.Int64
	if err := (R2{}).Get("k", dst, int64(len(obj)), func(d, _ int64) { last.Store(d) }); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(dst)
	if !bytes.Equal(got, obj) {
		t.Fatal("downloaded file differs")
	}
	if f.peak.Load() < 4 {
		t.Fatal("ranges were not fetched in parallel, peak", f.peak.Load())
	}
	if last.Load() != int64(len(obj)) {
		t.Fatal("progress ended at", last.Load())
	}
	parts := (len(obj) + int(RangePart) - 1) / int(RangePart)
	if int(f.ranges.Load()) <= parts {
		t.Fatal("dropped ranges were not resumed")
	}
}

func TestParallelUpload(t *testing.T) {
	src := make([]byte, 5<<20+777)
	rand.Read(src)
	p := filepath.Join(t.TempDir(), "up.zip")
	os.WriteFile(p, src, 0o644)
	f := &fakeR2{parts: map[int][]byte{}, rangeHit: map[string]int{}}
	withFakeR2(t, f)
	var last atomic.Int64
	if err := (R2{PartSize: 512 << 10}).Put("k", p, func(d, _ int64) { last.Store(d) }); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(f.obj, src) {
		t.Fatal("uploaded object differs")
	}
	if f.peak.Load() < 4 {
		t.Fatal("parts were not sent in parallel, peak", f.peak.Load())
	}
	if last.Load() != int64(len(src)) {
		t.Fatal("progress ended at", last.Load(), "after a retried part")
	}
}

func TestExtractDamagedChangesNothing(t *testing.T) {
	src := t.TempDir()
	for i := 0; i < 50; i++ {
		write(t, filepath.Join(src, fmt.Sprintf("f%02d", i)), strings.Repeat(fmt.Sprint(i), 3000))
	}
	z := filepath.Join(t.TempDir(), "a.zip")
	if _, _, err := WriteZip(z, Scan([]Source{{Token: "c", Dir: src}}, nolog), nil, nolog); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(z)
	i := bytes.Index(b, []byte("f40")) // damage the data of a late entry
	for j := i + 60; j < i+90; j++ {
		b[j] ^= 0xff
	}
	os.WriteFile(z, b, 0o644)
	dst := t.TempDir()
	write(t, filepath.Join(dst, "f00"), "old")
	if _, err := Extract(z, map[string]string{"c": dst}, nil, nolog); err == nil {
		t.Fatal("damage not found")
	}
	if read(t, filepath.Join(dst, "f00")) != "old" {
		t.Fatal("a file was replaced from a damaged archive")
	}
	if left, _ := filepath.Glob(filepath.Join(dst, "*"+tmpSuffix)); len(left) != 0 {
		t.Fatal("temporary files left:", left)
	}
}

func TestStoreIncompressible(t *testing.T) {
	random := make([]byte, 100<<10)
	rand.Read(random)
	if method(random) != 0 { // zip.Store
		t.Fatal("random data should be stored")
	}
	if method(bytes.Repeat([]byte("shader "), 20000)) != 8 { // zip.Deflate
		t.Fatal("text should be deflated")
	}
}

func TestMeterText(t *testing.T) {
	var m Meter
	t0 := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	m.Text("Downloading", 0, 1000<<20, t0)
	s := m.Text("Downloading", 400<<20, 1000<<20, t0.Add(10*time.Second))
	if !strings.Contains(s, "40.0 MB/s") || !strings.Contains(s, "about 15 s left") {
		t.Fatal(s)
	}
	if s := m.Text("Unpacking", 0, 10, t0.Add(11*time.Second)); strings.Contains(s, "MB/s") {
		t.Fatal("a new phase starts a new speed:", s)
	}
	if nFiles(1) != "1 file" || nFiles(2) != "2 files" {
		t.Fatal(nFiles(1))
	}
}

// A newer cache under another Vodka key (another PC read another version) is
// the one restored, and the next verified backup removes every older copy.
func TestRestoreNewestAcrossKeys(t *testing.T) {
	store := &memStore{objs: map[string][]byte{}}
	plain := "NVIDIA-GeForce-RTX-4060/617.42"
	a := fakeEnv(t.TempDir())
	write(t, filepath.Join(a.LocalAppData, `NVIDIA\DXCache\old.nvph`), "old")
	ea := newEngine(t, store, a, plain+"/vodka-0.9.1")
	ea.Fallback = plain
	if _, err := ea.Backup(true); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1100 * time.Millisecond)
	b := fakeEnv(t.TempDir())
	write(t, filepath.Join(b.LocalAppData, `NVIDIA\DXCache\new.nvph`), "new")
	eb := newEngine(t, store, b, plain+"/vodka-0.9.2")
	eb.Fallback = plain
	if _, err := eb.Backup(true); err != nil {
		t.Fatal(err)
	}
	if n := len(zipsUnder(store, plain)); n != 1 {
		t.Fatal("a verified backup must leave one cache for the GPU and driver, got", n)
	}
	// PC a (reading 0.9.1) backs up again later: the newest is now under 0.9.1
	time.Sleep(1100 * time.Millisecond)
	write(t, filepath.Join(a.LocalAppData, `NVIDIA\DXCache\more.nvph`), "more")
	if _, err := ea.Backup(true); err != nil {
		t.Fatal(err)
	}
	newest := zipsUnder(store, plain)
	if len(newest) != 1 || !strings.Contains(newest[0], "/vodka-0.9.1/") {
		t.Fatal(newest)
	}
	// a rental that reads 0.9.2 restores the newest (0.9.1 key), not by its own key
	c := fakeEnv(t.TempDir())
	ec := newEngine(t, store, c, plain+"/vodka-0.9.2")
	ec.Fallback = plain
	if _, err := ec.Restore(); err != nil {
		t.Fatal(err)
	}
	if read(t, filepath.Join(c.LocalAppData, `NVIDIA\DXCache\old.nvph`)) != "old" {
		t.Fatal("restored the wrong archive")
	}
	// unchanged since restore: nothing uploaded, although its own key has no backup
	if msg, err := ec.Backup(false); err != nil || !strings.Contains(msg, "unchanged") {
		t.Fatal(msg, err)
	}
}

func zipsUnder(s *memStore, prefix string) []string {
	var out []string
	objs, _ := s.List(Prefix + prefix + "/")
	for _, o := range objs {
		if strings.HasSuffix(o.Key, ".zip") {
			out = append(out, o.Key)
		}
	}
	return out
}
