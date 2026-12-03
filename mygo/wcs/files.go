package wcs

import (
	"archive/zip"
	"cmp"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
	"unsafe"

	"github.com/klauspost/compress/zstd"
	"golang.org/x/sys/windows"
)

// file is a file of a save; rel is its path in the folder it was found in.
type file struct {
	rel, abs string
	size     int64
	mtime    time.Time
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

// walk lists the files under dir.
func walk(dir string) (out []file) {
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() {
			rel, _ := filepath.Rel(dir, p)
			out = append(out, file{rel, p, st.Size(), st.ModTime()})
		}
		return nil
	})
	return out
}

func newest(files []file) file {
	return slices.MaxFunc(files, func(a, b file) int { return a.mtime.Compare(b.mtime) })
}

func totalBytes(files []file) (n int64) {
	for _, f := range files {
		n += f.size
	}
	return n
}

func sha(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }

func hashFile(h hash.Hash, path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func sha256File(path string) (string, error) { return hashFile(sha256.New(), path) }
func sha1File(path string) (string, error)   { return hashFile(sha1.New(), path) }

// contentHash is of the contents only, no names: account folders are renamed
// between accounts.
func contentHash(files []file) (string, error) {
	var shas []string
	for _, f := range files {
		s, err := sha256File(f.abs)
		if err != nil {
			return "", err
		}
		shas = append(shas, s)
	}
	return joinHashes(shas), nil
}

func joinHashes(shas []string) string {
	slices.Sort(shas)
	return sha([]byte(strings.Join(shas, ",")))
}

var procCopyFile = windows.NewLazySystemDLL("kernel32.dll").NewProc("CopyFileW")

// copyFile is the CopyFileW that Node uses: it keeps the file's times.
func copyFile(from, to string) error {
	a, err := windows.UTF16PtrFromString(longPath(from))
	if err != nil {
		return err
	}
	b, err := windows.UTF16PtrFromString(longPath(to))
	if err != nil {
		return err
	}
	if r, _, err := procCopyFile.Call(uintptr(unsafe.Pointer(a)), uintptr(unsafe.Pointer(b)), 0); r == 0 {
		return fmt.Errorf("chép %s: %w", filepath.Base(from), err)
	}
	return nil
}

func longPath(p string) string {
	if len(p) < 240 || !filepath.IsAbs(p) || strings.HasPrefix(p, `\\`) {
		return p
	}
	return `\\?\` + filepath.Clean(p)
}

// copyAll copies a file, or a folder with its files.
func copyAll(from, to string) error {
	st, err := os.Stat(from)
	if err != nil {
		return err
	}
	if !st.IsDir() {
		return copyFile(from, to)
	}
	if err := os.MkdirAll(to, 0o755); err != nil {
		return err
	}
	for _, f := range walk(from) {
		dest := filepath.Join(to, f.rel)
		if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			return err
		}
		if err := copyFile(f.abs, dest); err != nil {
			return err
		}
	}
	return nil
}

// inside tells whether child is below parent.
func inside(parent, child string) bool {
	p, err1 := filepath.Abs(parent)
	c, err2 := filepath.Abs(child)
	return err1 == nil && err2 == nil && strings.HasPrefix(strings.ToLower(c), strings.ToLower(strings.TrimSuffix(p, `\`))+`\`)
}

/* ---------- zip ---------- */

// Ludusavi packs are zstd inside.
func init() { zip.RegisterDecompressor(zstd.ZipMethodWinZip, zstd.ZipDecompressor()) }

// zipFile adds a file to z and returns the sha256 of what was added, which is
// what counts when the game still writes to it.
func zipFile(z *zip.Writer, name string, f file) (string, error) {
	src, err := os.Open(f.abs)
	if err != nil {
		return "", err
	}
	defer src.Close()
	w, err := z.CreateHeader(&zip.FileHeader{Name: filepath.ToSlash(name), Method: zip.Deflate, Modified: f.mtime})
	if err != nil {
		return "", err
	}
	h := sha256.New()
	if _, err := io.Copy(io.MultiWriter(w, h), src); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// unzip extracts as the tar.exe of Windows does, which the Electron launcher
// uses: names that are not UTF-8 are in the OEM code page, characters
// Windows forbids become "_", and file times are kept.
func unzip(path, dest string) error {
	if err := extract(path, dest); err != nil {
		return fmt.Errorf("giải nén thất bại: %w", err)
	}
	return nil
}

func extract(path, dest string) error {
	z, err := zip.OpenReader(path)
	if err != nil && !errors.Is(err, zip.ErrInsecurePath) { // names are checked below
		return err
	}
	defer z.Close()
	if err := os.MkdirAll(dest, 0o755); err != nil {
		return err
	}
	for _, f := range z.File {
		name := f.Name
		if !utf8.ValidString(name) {
			name = fromOEM(name)
		}
		name = strings.Map(func(r rune) rune {
			if strings.ContainsRune(`?*"<>|`, r) {
				return '_'
			}
			return r
		}, strings.ReplaceAll(name, `\`, "/"))
		rel := filepath.Clean(filepath.FromSlash(name))
		if !filepath.IsLocal(rel) || slices.Contains(strings.Split(name, "/"), "..") {
			return fmt.Errorf("đường dẫn không hợp lệ %q", f.Name)
		}
		to := filepath.Join(dest, rel)
		switch {
		case strings.HasSuffix(name, "/") || f.Mode().IsDir():
			err = os.MkdirAll(to, 0o755)
		case !f.Mode().IsRegular():
			err = fmt.Errorf("%q không phải file thường", f.Name)
		default:
			err = extractFile(f, to)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func extractFile(f *zip.File, to string) error {
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		return err
	}
	r, err := f.Open()
	if err != nil {
		return err
	}
	defer r.Close()
	w, err := os.Create(to)
	if err != nil {
		return err
	}
	_, err = io.Copy(w, r) // checks the CRC
	if err := cmp.Or(err, w.Close()); err != nil {
		return err
	}
	t := f.Modified
	if !hasUnixTime(f.Extra) { // DOS times are local ones
		t = time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), t.Second(), 0, time.Local)
	}
	return os.Chtimes(to, t, t)
}

func hasUnixTime(extra []byte) bool {
	for len(extra) >= 4 {
		tag, size := binary.LittleEndian.Uint16(extra), int(binary.LittleEndian.Uint16(extra[2:]))
		if tag == 0x5455 || tag == 0x000a || tag == 0x5855 {
			return true
		}
		if len(extra) < 4+size {
			return false
		}
		extra = extra[4+size:]
	}
	return false
}

func fromOEM(s string) string {
	const cpOEM = 1
	b := []byte(s)
	buf := make([]uint16, len(b)+1)
	n, err := windows.MultiByteToWideChar(cpOEM, 0, &b[0], int32(len(b)), &buf[0], int32(len(buf)))
	if err != nil {
		return s
	}
	return windows.UTF16ToString(buf[:n])
}
