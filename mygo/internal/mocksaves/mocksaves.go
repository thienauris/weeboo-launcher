// Package mocksaves stands in for the save bucket, so that tests and mock builds
// never touch a real save.
package mocksaves

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"weeboo-launcher/mygo/wcs"
)

// Dir is a wcs.Store in a folder: an object's key is its path.
type Dir struct {
	Path string

	mu          sync.Mutex
	down, noPut bool
	puts        []string
}

// Break makes every request fail, or only uploads.
func (d *Dir) Break(all, puts bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.down, d.noPut = all, puts
}

// Puts are the keys uploaded so far.
func (d *Dir) Puts() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.puts...)
}

func (d *Dir) up() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.down {
		return errors.New("R2 unreachable")
	}
	return nil
}

func (d *Dir) file(key string) string { return filepath.Join(d.Path, filepath.FromSlash(key)) }

func (d *Dir) List(prefix string) (out []wcs.Object, err error) {
	if err := d.up(); err != nil {
		return nil, err
	}
	return out, filepath.WalkDir(d.Path, func(p string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(d.Path, p)
		st, err := e.Info()
		if key := filepath.ToSlash(rel); err == nil && strings.HasPrefix(key, prefix) {
			out = append(out, wcs.Object{Key: key, Size: st.Size(), Modified: st.ModTime()})
		}
		return err
	})
}

func (d *Dir) Get(key, file string) ([]byte, error) {
	if err := d.up(); err != nil {
		return nil, err
	}
	b, err := os.ReadFile(d.file(key))
	if err != nil {
		return nil, wcs.ErrNotFound
	}
	if file == "" {
		return b, nil
	}
	return nil, os.WriteFile(file, b, 0o644)
}

func (d *Dir) Put(key, file string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.down || d.noPut {
		return errors.New("R2 refused the upload")
	}
	b, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(d.file(key)), 0o755); err != nil {
		return err
	}
	d.puts = append(d.puts, key)
	return os.WriteFile(d.file(key), b, 0o644)
}

func (d *Dir) Del(key string) error {
	if err := d.up(); err != nil {
		return err
	}
	return os.Remove(d.file(key))
}

// Seed stores a version made of these files and returns its ID.
func (d *Dir) Seed(appID string, files map[string]string, age time.Duration) string {
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	t := time.Now().Add(-age).UTC()
	for n, body := range files {
		w, _ := z.CreateHeader(&zip.FileHeader{Name: n, Method: zip.Deflate, Modified: t})
		_, _ = w.Write([]byte(body))
	}
	_ = z.Close()
	id := fmt.Sprintf("%s%03dZ-%x", t.Format("20060102T150405"), t.Nanosecond()/1e6, sha256.Sum256(buf.Bytes()))[:28]
	f := d.file("users/639/games/steam-" + appID + "/versions/" + id + ".zip")
	if err := errors.Join(os.MkdirAll(filepath.Dir(f), 0o755), os.WriteFile(f, buf.Bytes(), 0o644), os.Chtimes(f, t, t)); err != nil {
		panic(err)
	}
	return id
}
