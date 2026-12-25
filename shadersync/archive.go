package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/klauspost/compress/flate"
	"golang.org/x/sys/windows"
)

// tmpSuffix marks a file ShaderSync is still writing; never archived.
const tmpSuffix = ".shadersync-tmp"

// FileRef is one cache file on disk.
type FileRef struct {
	Token string
	Rel   string // backslashes
	Abs   string
	Size  int64
	Mod   time.Time
	// Created is the NTFS creation time (100 ns since 1601), 0 if unknown.
	// Vodka lists DXCache files by it (pipelines\driver-cache-files.txt).
	Created int64
	// Sum is the SHA-256 of the content (hex), "" until hashed or packed.
	Sum string
}

// Name is the file's name inside the zip.
func (f FileRef) Name() string { return f.Token + "/" + filepath.ToSlash(f.Rel) }

// Scan lists the files of every source that exists. Folders it cannot read are
// logged and skipped.
func Scan(srcs []Source, logf func(string, ...any)) []FileRef {
	var out []FileRef
	for _, s := range srcs {
		if st, err := os.Stat(s.Dir); err != nil || !st.IsDir() {
			continue
		}
		filepath.WalkDir(s.Dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				logf("skip %s: %v", p, err)
				if d != nil && d.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			if d.IsDir() || !d.Type().IsRegular() || strings.HasSuffix(p, tmpSuffix) {
				return nil
			}
			rel, err := filepath.Rel(s.Dir, p)
			if err != nil || (s.Match != nil && !s.Match(rel)) {
				return nil
			}
			info, err := d.Info()
			if err != nil {
				logf("skip %s: %v", p, err)
				return nil
			}
			var created int64
			if a, ok := info.Sys().(*syscall.Win32FileAttributeData); ok {
				created = int64(a.CreationTime.HighDateTime)<<32 | int64(a.CreationTime.LowDateTime)
			}
			out = append(out, FileRef{Token: s.Token, Rel: rel, Abs: p, Size: info.Size(), Mod: info.ModTime(), Created: created})
			return nil
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name() < out[j].Name() })
	return out
}

// Fingerprint changes whenever a file is added, removed, resized or rewritten.
func Fingerprint(files []FileRef) string {
	h := sha256.New()
	for _, f := range files {
		fmt.Fprintf(h, "%s|%d|%d\n", strings.ToLower(f.Name()), f.Size, f.Mod.Unix())
	}
	return hex.EncodeToString(h.Sum(nil))[:12]
}

// TotalSize sums the file sizes.
func TotalSize(files []FileRef) (n int64) {
	for _, f := range files {
		n += f.Size
	}
	return n
}

// Files up to this size are read whole before going into the zip, so a read
// error never leaves half an entry behind.
const bufferLimit = 256 << 20

func newZipWriter(w io.Writer) *zip.Writer {
	z := zip.NewWriter(w)
	z.RegisterCompressor(zip.Deflate, func(out io.Writer) (io.WriteCloser, error) {
		return flate.NewWriter(out, flate.BestSpeed)
	})
	return z
}

// WriteZip packs files into dst. Files it cannot open (locked by a running
// driver or app, even with full sharing and backup semantics) are skipped and
// returned in skipped.
func WriteZip(dst string, files []FileRef, progress func(done, total int64), logf func(string, ...any)) (written, skipped []FileRef, err error) {
	out, err := os.Create(dst)
	if err != nil {
		return nil, nil, err
	}
	z := newZipWriter(out)
	total, done := TotalSize(files), int64(0)
	for _, f := range files {
		sum, ok, err := addFile(z, f)
		if err != nil {
			out.Close()
			return nil, nil, err
		}
		if ok != nil {
			skipped = append(skipped, f)
			logf("skip locked/unreadable %s: %v", f.Abs, ok)
		} else {
			f.Sum = sum
			written = append(written, f)
		}
		done += f.Size
		if progress != nil {
			progress(done, total)
		}
	}
	if err := writeMeta(z, written); err != nil {
		out.Close()
		return nil, nil, err
	}
	if err := z.Close(); err != nil {
		out.Close()
		return nil, nil, err
	}
	return written, skipped, out.Close()
}

// MetaToken names ShaderSync's own entries in the zip; MetaCreated lists each
// file's creation time ("<100 ns since 1601> <zip name>" per line).
const (
	MetaToken   = "shadersync-meta"
	MetaCreated = MetaToken + "/created.txt"
)

func writeMeta(z *zip.Writer, files []FileRef) error {
	var b strings.Builder
	for _, f := range files {
		if f.Created > 0 {
			fmt.Fprintf(&b, "%d %s\n", f.Created, f.Name())
		}
	}
	w, err := z.CreateHeader(&zip.FileHeader{Name: MetaCreated, Method: zip.Deflate, Modified: time.Now()})
	if err != nil {
		return err
	}
	_, err = io.WriteString(w, b.String())
	return err
}

// readMeta parses MetaCreated.
func readMeta(f *zip.File) map[string]int64 {
	rc, err := f.Open()
	if err != nil {
		return nil
	}
	defer rc.Close()
	b, err := io.ReadAll(io.LimitReader(rc, 256<<20))
	if err != nil {
		return nil
	}
	m := map[string]int64{}
	for _, line := range strings.Split(string(b), "\n") {
		t, name, ok := strings.Cut(line, " ")
		if n, err := strconv.ParseInt(t, 10, 64); ok && err == nil && n > 0 {
			m[name] = n
		}
	}
	return m
}

// setCreated gives a file back its creation time.
func setCreated(path string, ft int64) error {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	h, err := windows.CreateFile(p, windows.FILE_WRITE_ATTRIBUTES, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	c := windows.Filetime{LowDateTime: uint32(ft), HighDateTime: uint32(ft >> 32)}
	return windows.SetFileTime(h, &c, nil, nil)
}

// ForceDeflate packs every entry with Deflate, as ShaderSync 1.0.9 did (benchmarks).
var ForceDeflate = false

// sampleSize is how much of a file is test-compressed to choose the method.
const sampleSize = 64 << 10

// method picks Deflate when a sample of the file shrinks by at least 10%,
// else Store. Driver caches are mostly compressed already (the owner's 8.05 GB
// packed to 7.99 GB), and stored entries unpack at disk speed. Both methods
// are plain zip, so every ShaderSync version reads the archive.
func method(sample []byte) uint16 {
	if ForceDeflate || len(sample) < 512 {
		return zip.Deflate
	}
	var c countWriter
	w, _ := flate.NewWriter(&c, flate.BestSpeed)
	w.Write(sample)
	w.Close()
	if c.n*10 < int64(len(sample))*9 {
		return zip.Deflate
	}
	return zip.Store
}

type countWriter struct{ n int64 }

func (c *countWriter) Write(b []byte) (int, error) { c.n += int64(len(b)); return len(b), nil }

// addFile returns the content's SHA-256, skip != nil when the file could not
// be read (the zip is still fine), err != nil when the zip itself is broken.
func addFile(z *zip.Writer, f FileRef) (sum string, skip, err error) {
	in, e := openShared(f.Abs)
	if e != nil {
		return "", e, nil
	}
	defer in.Close()
	h := sha256.New()
	hdr := &zip.FileHeader{Name: f.Name(), Method: zip.Deflate, Modified: f.Mod}
	if f.Size <= bufferLimit {
		b, e := io.ReadAll(in)
		if e != nil {
			return "", e, nil
		}
		hdr.Method = method(b[:min(len(b), sampleSize)])
		w, err := z.CreateHeader(hdr)
		if err != nil {
			return "", nil, err
		}
		h.Write(b)
		_, err = io.Copy(w, bytes.NewReader(b))
		return hex.EncodeToString(h.Sum(nil)), nil, err
	}
	head := make([]byte, sampleSize)
	n, e := io.ReadFull(in, head)
	if e != nil && e != io.ErrUnexpectedEOF {
		return "", e, nil
	}
	head = head[:n]
	hdr.Method = method(head)
	w, err := z.CreateHeader(hdr)
	if err != nil {
		return "", nil, err
	}
	if _, e := io.Copy(io.MultiWriter(w, h), io.MultiReader(bytes.NewReader(head), in)); e != nil {
		return "", nil, fmt.Errorf("read %s while packing: %w", f.Abs, e)
	}
	return hex.EncodeToString(h.Sum(nil)), nil, nil
}

// ZipWorkers is how many entries are read or written at once; 0 picks one
// from the number of CPUs.
var ZipWorkers = 0

func zipWorkers() int {
	if ZipWorkers > 0 {
		return ZipWorkers
	}
	return min(max(runtime.NumCPU()*2, 4), 16)
}

// eachEntry runs fn on every entry with zipWorkers goroutines and stops at
// the first error.
func eachEntry(files []*zip.File, fn func(f *zip.File) error) error {
	jobs := make(chan *zip.File)
	var once sync.Once
	var first error
	stop := make(chan struct{})
	var wg sync.WaitGroup
	for w := 0; w < zipWorkers(); w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for f := range jobs {
				if err := fn(f); err != nil {
					once.Do(func() { first = err; close(stop) })
				}
			}
		}()
	}
feed:
	for _, f := range files {
		select {
		case jobs <- f:
		case <-stop:
			break feed
		}
	}
	close(jobs)
	wg.Wait()
	return first
}

// VerifyZip reads every entry, several at once; archive/zip checks each CRC-32 at the end.
func VerifyZip(path string) (entries int, err error) {
	r, err := zip.OpenReader(path)
	if err != nil {
		return 0, err
	}
	defer r.Close()
	err = eachEntry(r.File, func(f *zip.File) error {
		rc, err := f.Open()
		if err != nil {
			return fmt.Errorf("%s: %w", f.Name, err)
		}
		_, err = io.Copy(io.Discard, rc)
		rc.Close()
		if err != nil {
			return fmt.Errorf("%s: %w", f.Name, err)
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	for _, f := range r.File {
		if !strings.HasPrefix(f.Name, MetaToken+"/") {
			entries++
		}
	}
	return entries, nil
}

// safeRel turns a zip path into a relative Windows path, or "" if it would
// leave the target folder.
func safeRel(p string) string {
	if p == "" || strings.ContainsAny(p, ":") || strings.HasPrefix(p, "/") || strings.HasPrefix(p, `\`) {
		return ""
	}
	c := filepath.Clean(filepath.FromSlash(p))
	if c == "." || c == ".." || strings.HasPrefix(c, `..\`) || filepath.IsAbs(c) {
		return ""
	}
	return c
}

// ExtractResult counts what Extract did.
type ExtractResult struct{ Restored, Skipped int }

// ErrDamaged means an entry failed its CRC-32 or could not be decompressed.
var ErrDamaged = errors.New("the archive is damaged, nothing was changed")

// writeErr marks an error writing the destination, not reading the archive.
type writeErr struct{ error }

// Extract writes each entry into the folder of its token, in one pass and
// several entries at once: every entry goes to a temporary file next to its
// destination (archive/zip checks its CRC-32 at the end), and only when the
// whole archive read back intact are the files swapped in. A damaged archive
// therefore changes nothing. Files in use are skipped and logged. Nothing is
// ever deleted.
func Extract(path string, targets map[string]string, progress func(done, total int64), logf func(string, ...any)) (ExtractResult, error) {
	var res ExtractResult
	r, err := zip.OpenReader(path)
	if err != nil {
		return res, err
	}
	defer r.Close()
	var total int64
	for _, f := range r.File {
		total += int64(f.UncompressedSize64)
	}
	report := throttle(progress)
	var done atomic.Int64
	var mu sync.Mutex // guards the maps and counters below
	missing := map[string]bool{}
	var created map[string]int64
	staged := map[string]string{} // zip name -> destination (its temporary file is written)
	var work []*zip.File
	for _, f := range r.File {
		switch {
		case f.Name == MetaCreated:
			created = readMeta(f)
		case strings.HasPrefix(f.Name, MetaToken+"/"), strings.HasSuffix(f.Name, "/"):
		default:
			work = append(work, f)
		}
	}
	err = eachEntry(work, func(f *zip.File) error {
		defer func() { report(done.Add(int64(f.UncompressedSize64)), total) }()
		token, rel, ok := strings.Cut(f.Name, "/")
		dir := targets[token]
		rel = safeRel(rel)
		skip := func(format string, a ...any) {
			mu.Lock()
			res.Skipped++
			mu.Unlock()
			logf(format, a...)
		}
		if !ok || rel == "" {
			skip("skip bad entry %q", f.Name)
			return nil
		}
		if dir == "" {
			mu.Lock()
			first := !missing[token]
			missing[token] = true
			res.Skipped++
			mu.Unlock()
			if first {
				logf("skip %s: that folder does not exist on this machine", token)
			}
			return nil
		}
		dest := filepath.Join(dir, rel)
		if err := stageOne(f, dest); err != nil {
			var we writeErr
			if errors.As(err, &we) {
				skip("skip %s: %v", dest, err)
				return nil
			}
			return fmt.Errorf("%s: %w", f.Name, err)
		}
		mu.Lock()
		staged[f.Name] = dest
		mu.Unlock()
		return nil
	})
	if err != nil {
		for _, dest := range staged {
			os.Remove(dest + tmpSuffix)
		}
		logf("restore stopped, nothing was changed: %v", err)
		return ExtractResult{}, fmt.Errorf("%w (%v)", ErrDamaged, err)
	}
	type item struct{ name, dest string }
	items := make(chan item)
	var wg sync.WaitGroup
	for w := 0; w < zipWorkers(); w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for it := range items {
				if err := replaceFile(it.dest+tmpSuffix, it.dest); err != nil {
					os.Remove(it.dest + tmpSuffix)
					logf("skip %s: %v", it.dest, err)
					mu.Lock()
					res.Skipped++
					mu.Unlock()
					continue
				}
				if ft := created[it.name]; ft > 0 {
					if err := setCreated(it.dest, ft); err != nil {
						logf("could not set the creation time of %s: %v", it.dest, err)
					}
				}
				mu.Lock()
				res.Restored++
				mu.Unlock()
			}
		}()
	}
	for name, dest := range staged {
		items <- item{name, dest}
	}
	close(items)
	wg.Wait()
	return res, nil
}

// stageOne writes an entry to dest+tmpSuffix with the entry's modified time.
// Errors writing are writeErr; anything else is a damaged entry.
func stageOne(f *zip.File, dest string) error {
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return writeErr{err}
	}
	tmp := dest + tmpSuffix
	rc, err := f.Open()
	if err != nil {
		return err
	}
	defer rc.Close()
	out, err := os.Create(tmp)
	if err != nil {
		return writeErr{err}
	}
	_, err = io.Copy(&errWriter{out}, rc) // CRC is checked at EOF
	if cerr := out.Close(); err == nil && cerr != nil {
		err = writeErr{cerr}
	}
	if err != nil {
		os.Remove(tmp)
		return err
	}
	os.Chtimes(tmp, f.Modified, f.Modified)
	return nil
}

// errWriter tags write errors so they are not taken for a damaged archive.
type errWriter struct{ w io.Writer }

func (e *errWriter) Write(b []byte) (int, error) {
	n, err := e.w.Write(b)
	if err != nil {
		err = writeErr{err}
	}
	return n, err
}

// BackupSemantics lets openShared fall back to FILE_FLAG_BACKUP_SEMANTICS with
// SeBackupPrivilege, which reads files another program holds without sharing.
// It only works when ShaderSync runs elevated (an admin token has the privilege).
var BackupSemantics = true

var backupPriv sync.Once

// enableBackupPrivilege turns on SeBackupPrivilege if the token has it; a no-op otherwise.
func enableBackupPrivilege() {
	var tok windows.Token
	if windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_ADJUST_PRIVILEGES|windows.TOKEN_QUERY, &tok) != nil {
		return
	}
	defer tok.Close()
	var luid windows.LUID
	if windows.LookupPrivilegeValue(nil, windows.StringToUTF16Ptr("SeBackupPrivilege"), &luid) != nil {
		return
	}
	tp := windows.Tokenprivileges{PrivilegeCount: 1}
	tp.Privileges[0] = windows.LUIDAndAttributes{Luid: luid, Attributes: windows.SE_PRIVILEGE_ENABLED}
	windows.AdjustTokenPrivileges(tok, false, &tp, 0, nil, nil)
}

// openShared opens a cache file for reading with FILE_SHARE_READ, WRITE and
// DELETE, so files other programs keep open (the driver, a browser, Steam)
// still open. A sharing violation is retried a few times, then tried once more
// with backup semantics. Only if all of that fails is the file skipped.
func openShared(path string) (*os.File, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	const share = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE
	open := func(flags uint32) (windows.Handle, error) {
		return windows.CreateFile(p, windows.GENERIC_READ, share, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL|windows.FILE_FLAG_SEQUENTIAL_SCAN|flags, 0)
	}
	var h windows.Handle
	for attempt := 0; attempt < 4; attempt++ {
		if attempt > 0 {
			time.Sleep(250 * time.Millisecond)
		}
		if h, err = open(0); err == nil {
			return os.NewFile(uintptr(h), path), nil
		}
		if err != windows.ERROR_SHARING_VIOLATION && err != windows.ERROR_LOCK_VIOLATION {
			break
		}
	}
	if BackupSemantics && (err == windows.ERROR_SHARING_VIOLATION || err == windows.ERROR_LOCK_VIOLATION || err == windows.ERROR_ACCESS_DENIED) {
		backupPriv.Do(enableBackupPrivilege)
		if h2, err2 := open(windows.FILE_FLAG_BACKUP_SEMANTICS); err2 == nil {
			return os.NewFile(uintptr(h2), path), nil
		}
	}
	return nil, &os.PathError{Op: "open", Path: path, Err: err}
}

func replaceFile(from, to string) error {
	a, err := windows.UTF16PtrFromString(from)
	if err != nil {
		return err
	}
	b, err := windows.UTF16PtrFromString(to)
	if err != nil {
		return err
	}
	if err := windows.MoveFileEx(a, b, windows.MOVEFILE_REPLACE_EXISTING|windows.MOVEFILE_WRITE_THROUGH); err != nil {
		return errors.New("in use, kept the existing file (" + err.Error() + ")")
	}
	return nil
}
