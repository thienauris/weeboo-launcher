package main

import (
	"crypto/rand"
	"fmt"
	mrand "math/rand"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

// TestExtractBench packs N small files (SHADERSYNC_EXTRACT_BENCH=114000) and
// times 1.0.9's restore (deflate, verify pass, one writer) against 1.0.10's
// (store when incompressible, one checked pass with parallel writers).
func TestExtractBench(t *testing.T) {
	n, _ := strconv.Atoi(os.Getenv("SHADERSYNC_EXTRACT_BENCH"))
	if n <= 0 {
		t.Skip("set SHADERSYNC_EXTRACT_BENCH=<files>")
	}
	root := t.TempDir()
	src := filepath.Join(root, "src")
	rng := mrand.New(mrand.NewSource(1))
	var total int64
	for i := 0; i < n; i++ {
		b := make([]byte, 1024+rng.Intn(14*1024))
		rand.Read(b)
		p := filepath.Join(src, fmt.Sprintf("%03d", i%500), fmt.Sprintf("%08x.bin", i))
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, b, 0o644)
		total += int64(len(b))
	}
	files := Scan([]Source{{Token: "c", Dir: src}}, nolog)
	t.Logf("%d files, %s", len(files), humanBytes(total))
	defer func() { ForceDeflate, ZipWorkers = false, 0 }()
	for _, c := range []struct {
		name    string
		deflate bool
		workers int
		verify  bool
	}{{"1.0.9: deflate, verify pass, 1 writer", true, 1, true}, {"store, one pass, 1 writer", false, 1, false}, {"store, one pass, 4 writers", false, 4, false}, {"1.0.10: store, one pass, parallel", false, 0, false}} {
		ForceDeflate = c.deflate
		z := filepath.Join(root, "a.zip")
		start := time.Now()
		if _, _, err := WriteZip(z, files, nil, nolog); err != nil {
			t.Fatal(err)
		}
		pack := time.Since(start)
		st, _ := os.Stat(z)
		dst := filepath.Join(root, "dst-"+strconv.Itoa(c.workers)+strconv.FormatBool(c.deflate))
		ZipWorkers = c.workers
		start = time.Now()
		if c.verify {
			if _, err := VerifyZip(z); err != nil {
				t.Fatal(err)
			}
		}
		res, err := Extract(z, map[string]string{"c": dst}, nil, nolog)
		if err != nil || res.Restored != n {
			t.Fatal(res, err)
		}
		t.Logf("%-40s archive %s, pack %.1f s, verify+unpack %.1f s", c.name, humanBytes(st.Size()), pack.Seconds(), time.Since(start).Seconds())
		os.Remove(z)
	}
}
