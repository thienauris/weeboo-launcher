package main

import (
	"crypto/rand"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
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
