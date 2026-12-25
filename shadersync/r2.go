package main

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// The same bucket and keys as the launcher's cloud saves (src/main/r2.js, mygo/wcs/r2key.go).
const (
	r2Account = "36bf2606338b94295f8985b83b488dfe"
	r2Bucket  = "weeboo-cloud-saves"
	r2Key     = "8b09d70d5b9b711936573ceec1cb7300"
	r2Secret  = "45dfb6239d6f107390b05a6b57a5a897c2467d089e93b2f90942ab93247c735e"
)

// ErrNotFound is a 404 from the bucket.
var ErrNotFound = errors.New("R2 HTTP 404")

// Object is a file in the bucket.
type Object struct {
	Key      string    `xml:"Key"`
	Size     int64     `xml:"Size"`
	Modified time.Time `xml:"LastModified"`
}

// Store is the bucket as ShaderSync uses it; tests swap in a fake.
type Store interface {
	List(prefix string) ([]Object, error)
	Get(key, file string, size int64, progress func(done, total int64)) error
	Put(key, file string, progress func(done, total int64)) error
	Del(key string) error
}

// R2 talks S3 SigV4 to Cloudflare R2, no SDK.
type R2 struct {
	Ctx      context.Context
	PartSize int64 // multipart part size; uploads larger than one part go multipart
}

var r2HTTP = &http.Client{
	Timeout:       0, // big bodies; each request has its own context deadline instead
	Transport:     r2Transport(true),
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// r2Transport keeps enough connections for parallel parts. With separate
// (HTTP/1.1) connections each range gets its own TCP stream; over HTTP/2
// they would all share one.
func r2Transport(separate bool) *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.MaxIdleConns = 64
	t.MaxIdleConnsPerHost = 64
	t.ReadBufferSize, t.WriteBufferSize = 256<<10, 256<<10
	if separate {
		t.ForceAttemptHTTP2 = false
		t.TLSNextProto = map[string]func(string, *tls.Conn) http.RoundTripper{}
	}
	return t
}

func escape(s string) string { return strings.ReplaceAll(url.QueryEscape(s), "+", "%20") }

// r2TestURL replaces the endpoint in tests ("" = R2).
var r2TestURL = ""

func r2Host() string { return r2Account + ".r2.cloudflarestorage.com" }

func objectPath(key string) string {
	p := "/" + r2Bucket
	if key != "" {
		parts := strings.Split(key, "/")
		for i := range parts {
			parts[i] = escape(parts[i])
		}
		p += "/" + strings.Join(parts, "/")
	}
	return p
}

func canonQuery(q map[string]string) string {
	keys := make([]string, 0, len(q))
	for k := range q {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]string, len(keys))
	for i, k := range keys {
		out[i] = escape(k) + "=" + escape(q[k])
	}
	return strings.Join(out, "&")
}

func hmacSHA(key []byte, s string) []byte {
	h := hmac.New(sha256.New, key)
	h.Write([]byte(s))
	return h.Sum(nil)
}

func shaHex(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }

func signingKey(date string) []byte {
	return hmacSHA(hmacSHA(hmacSHA(hmacSHA([]byte("AWS4"+r2Secret), date), "auto"), "s3"), "aws4_request")
}

func (r R2) ctx() context.Context {
	if r.Ctx != nil {
		return r.Ctx
	}
	return context.Background()
}

// do sends one signed request. body may be nil; payload is its sha256 hex or
// UNSIGNED-PAYLOAD. extra headers are sent unsigned (Range, Content-Type).
func (r R2) do(method, key string, q map[string]string, body io.Reader, size int64, payload string, extra map[string]string, timeout time.Duration) (*http.Response, error) {
	if payload == "" {
		payload = shaHex(nil)
	}
	path, qs := objectPath(key), canonQuery(q)
	u := "https://" + r2Host() + path
	if r2TestURL != "" {
		u = r2TestURL + path
	}
	if qs != "" {
		u += "?" + qs
	}
	ctx, cancel := context.WithTimeout(r.ctx(), timeout)
	if body == nil {
		body = http.NoBody
	}
	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		cancel()
		return nil, err
	}
	req.ContentLength = size
	now := time.Now().UTC().Format("20060102T150405Z")
	const signed = "host;x-amz-content-sha256;x-amz-date"
	canon := strings.Join([]string{method, path, qs, "host:" + r2Host(), "x-amz-content-sha256:" + payload, "x-amz-date:" + now, "", signed, payload}, "\n")
	scope := now[:8] + "/auto/s3/aws4_request"
	sig := hex.EncodeToString(hmacSHA(signingKey(now[:8]), strings.Join([]string{"AWS4-HMAC-SHA256", now, scope, shaHex([]byte(canon))}, "\n")))
	req.Header.Set("x-amz-date", now)
	req.Header.Set("x-amz-content-sha256", payload)
	req.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential="+r2Key+"/"+scope+", SignedHeaders="+signed+", Signature="+sig)
	for k, v := range extra {
		req.Header.Set(k, v)
	}
	res, err := r2HTTP.Do(req)
	if err != nil {
		cancel()
		return nil, err
	}
	if res.StatusCode >= 300 {
		b, _ := io.ReadAll(io.LimitReader(res.Body, 300))
		res.Body.Close()
		cancel()
		if res.StatusCode == 404 {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("R2 HTTP %d %s", res.StatusCode, bytes.Join(bytes.Fields(b), []byte(" ")))
	}
	res.Body = &cancelBody{res.Body, cancel}
	return res, nil
}

type cancelBody struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (c *cancelBody) Close() error { err := c.ReadCloser.Close(); c.cancel(); return err }

func drain(res *http.Response, err error) error {
	if err == nil {
		io.Copy(io.Discard, res.Body)
		res.Body.Close()
	}
	return err
}

// List returns every object whose key starts with prefix.
func (r R2) List(prefix string) ([]Object, error) {
	var out []Object
	for token := ""; ; {
		q := map[string]string{"list-type": "2", "max-keys": "1000", "prefix": prefix}
		if token != "" {
			q["continuation-token"] = token
		}
		res, err := r.do("GET", "", q, nil, 0, "", nil, time.Minute)
		if err != nil {
			return nil, err
		}
		var page struct {
			Contents              []Object
			NextContinuationToken string
		}
		err = xml.NewDecoder(res.Body).Decode(&page)
		res.Body.Close()
		if err != nil {
			return nil, err
		}
		out = append(out, page.Contents...)
		if token = page.NextContinuationToken; token == "" {
			return out, nil
		}
	}
}

// Parallel transfers: R2 limits each connection, so big archives are moved as
// many byte ranges (download) or multipart parts (upload) at once.
var (
	ParallelParts = 12              // requests in flight
	RangePart     = int64(32 << 20) // download range size
	partRetries   = 10              // tries per range or part, with growing pauses (about 4 min in all)
)

// Get downloads key into file. With a known size of at least two ranges it
// fetches ParallelParts ranges at once into a file of the final size, each
// range retried and resumed on its own after a dropped connection.
func (r R2) Get(key, file string, size int64, progress func(done, total int64)) error {
	if size >= 2*RangePart && ParallelParts > 1 {
		err := r.getParallel(key, file, size, progress)
		if !errors.Is(err, errNoRanges) {
			return err
		}
	}
	return r.GetSingle(key, file, size, progress)
}

var errNoRanges = errors.New("server ignored the byte range")

// throttle calls fn at most every 200 ms, and always for the final value.
func throttle(fn func(done, total int64)) func(done, total int64) {
	if fn == nil {
		return func(int64, int64) {}
	}
	var mu sync.Mutex
	var next time.Time
	return func(done, total int64) {
		mu.Lock()
		defer mu.Unlock()
		if now := time.Now(); now.After(next) || done == total {
			next = now.Add(200 * time.Millisecond)
			fn(done, total)
		}
	}
}

// pause is the wait before try n (1-based) of a range or part.
var pause = func(n int) time.Duration { return min(time.Duration(1<<min(n, 5))*time.Second, 30*time.Second) }

func (r R2) getParallel(key, file string, size int64, progress func(done, total int64)) error {
	f, err := os.OpenFile(file, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := f.Truncate(size); err != nil { // the whole size up front
		return err
	}
	ctx, cancel := context.WithCancel(r.ctx())
	defer cancel()
	rc := r
	rc.Ctx = ctx
	report := throttle(progress)
	var done atomic.Int64
	parts := int((size + RangePart - 1) / RangePart)
	jobs := make(chan int, parts)
	for i := 0; i < parts; i++ {
		jobs <- i
	}
	close(jobs)
	var once sync.Once
	var first error
	fail := func(err error) { once.Do(func() { first = err; cancel() }) }
	var wg sync.WaitGroup
	for w := 0; w < min(ParallelParts, parts); w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			buf := make([]byte, 1<<20)
			for i := range jobs {
				if ctx.Err() != nil {
					return
				}
				off := int64(i) * RangePart
				ln := min(RangePart, size-off)
				if err := rc.getRange(key, f, off, ln, buf, &done, size, report); err != nil {
					fail(err)
					return
				}
			}
		}()
	}
	wg.Wait()
	if first != nil {
		return first
	}
	if err := r.ctx().Err(); err != nil {
		return err
	}
	report(size, size)
	return nil
}

// getRange fetches bytes off..off+ln-1 into f, resuming where a dropped try stopped.
func (r R2) getRange(key string, f *os.File, off, ln int64, buf []byte, done *atomic.Int64, total int64, report func(int64, int64)) error {
	var got int64
	var last error
	for try := 1; try <= partRetries; try++ {
		if try > 1 {
			select {
			case <-time.After(pause(try - 1)):
			case <-r.ctx().Done():
				return r.ctx().Err()
			}
		}
		res, err := r.do("GET", key, nil, nil, 0, "", map[string]string{"Range": fmt.Sprintf("bytes=%d-%d", off+got, off+ln-1)}, 15*time.Minute)
		if err != nil {
			if errors.Is(err, ErrNotFound) || r.ctx().Err() != nil {
				return err
			}
			last = err
			continue
		}
		if res.StatusCode != http.StatusPartialContent {
			res.Body.Close()
			return errNoRanges
		}
		for got < ln {
			n, err := res.Body.Read(buf[:min(int64(len(buf)), ln-got)])
			if n > 0 {
				if _, werr := f.WriteAt(buf[:n], off+got); werr != nil {
					res.Body.Close()
					return werr
				}
				got += int64(n)
				report(done.Add(int64(n)), total)
			}
			if err != nil {
				if err != io.EOF || got < ln {
					last = err
				}
				break
			}
		}
		res.Body.Close()
		if got == ln {
			return nil
		}
		if last == nil {
			last = fmt.Errorf("range ended early: %d of %d bytes", got, ln)
		}
	}
	return fmt.Errorf("download of bytes %d-%d failed: %w", off, off+ln-1, last)
}

// GetSingle downloads key over one connection, resuming with a Range request
// after a dropped connection. size is the expected length (0 = unknown).
func (r R2) GetSingle(key, file string, size int64, progress func(done, total int64)) error {
	f, err := os.Create(file)
	if err != nil {
		return err
	}
	defer f.Close()
	var done int64
	var last error
	for attempt := 0; attempt < 5; attempt++ {
		if attempt > 0 {
			time.Sleep(time.Duration(attempt*2) * time.Second)
		}
		var extra map[string]string
		if done > 0 {
			extra = map[string]string{"Range": "bytes=" + strconv.FormatInt(done, 10) + "-"}
		}
		res, err := r.do("GET", key, nil, nil, 0, "", extra, 6*time.Hour)
		if err != nil {
			if err == ErrNotFound {
				return err
			}
			last = err
			continue
		}
		if done > 0 && res.StatusCode != http.StatusPartialContent { // server ignored Range: start over
			done = 0
			f.Truncate(0)
		}
		if _, err := f.Seek(done, io.SeekStart); err != nil {
			res.Body.Close()
			return err
		}
		n, err := io.Copy(f, &progressReader{r: res.Body, done: &done, total: size, fn: progress})
		res.Body.Close()
		_ = n
		if err == nil {
			if size > 0 && done != size {
				return fmt.Errorf("download incomplete: %d of %d bytes", done, size)
			}
			return nil
		}
		last = err
	}
	return fmt.Errorf("download failed: %w", last)
}

// countReader reports each read's size to fn and adds it to n.
type countReader struct {
	r  io.Reader
	n  *int64
	fn func(int64)
}

func (c *countReader) Read(b []byte) (int, error) {
	k, err := c.r.Read(b)
	if k > 0 {
		*c.n += int64(k)
		c.fn(int64(k))
	}
	return k, err
}

type progressReader struct {
	r     io.Reader
	done  *int64
	total int64
	fn    func(done, total int64)
	next  time.Time
}

func (p *progressReader) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	*p.done += int64(n)
	if p.fn != nil && (time.Now().After(p.next) || err != nil) {
		p.fn(*p.done, p.total)
		p.next = time.Now().Add(200 * time.Millisecond)
	}
	return n, err
}

const defaultPart = 64 << 20

// Put uploads file. Big files go multipart: each part is retried on its own and
// a failed upload is aborted, so the bucket never holds a partial object.
func (r R2) Put(key, file string, progress func(done, total int64)) error {
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	part := r.PartSize
	if part <= 0 {
		part = defaultPart
	}
	size := st.Size()
	var done int64
	if size <= part {
		return retry(3, func() error {
			done = 0
			pr := &progressReader{r: io.NewSectionReader(f, 0, size), done: &done, total: size, fn: progress}
			return drain(r.do("PUT", key, nil, pr, size, "UNSIGNED-PAYLOAD", map[string]string{"Content-Type": "application/zip"}, 2*time.Hour))
		})
	}

	res, err := r.do("POST", key, map[string]string{"uploads": ""}, nil, 0, "", map[string]string{"Content-Type": "application/zip"}, time.Minute)
	if err != nil {
		return err
	}
	var init struct{ UploadId string }
	err = xml.NewDecoder(res.Body).Decode(&init)
	res.Body.Close()
	if err != nil || init.UploadId == "" {
		return fmt.Errorf("start multipart upload: %v", err)
	}
	abort := func() { // also after ctx was cancelled, so no parts are left behind
		bg := r
		bg.Ctx = nil
		drain(bg.do("DELETE", key, map[string]string{"uploadId": init.UploadId}, nil, 0, "", nil, time.Minute))
	}

	type cpart struct {
		PartNumber int
		ETag       string
	}
	count := int((size + part - 1) / part)
	parts := make([]cpart, count)
	ctx, cancel := context.WithCancel(r.ctx())
	defer cancel()
	rc := r
	rc.Ctx = ctx
	report := throttle(progress)
	var sent atomic.Int64
	jobs := make(chan int, count)
	for i := 0; i < count; i++ {
		jobs <- i
	}
	close(jobs)
	var once sync.Once
	var first error
	var wg sync.WaitGroup
	for w := 0; w < min(max(ParallelParts, 1), count); w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				if ctx.Err() != nil {
					return
				}
				n, off := i+1, int64(i)*part
				ln := min(part, size-off)
				var etag string
				var err error
				for try := 1; try <= partRetries; try++ {
					if try > 1 {
						select {
						case <-time.After(pause(try - 1)):
						case <-ctx.Done():
						}
					}
					if ctx.Err() != nil {
						err = ctx.Err()
						break
					}
					var mine int64
					pr := &countReader{r: io.NewSectionReader(f, off, ln), n: &mine, fn: func(d int64) { report(sent.Add(d), size) }}
					var res *http.Response
					res, err = rc.do("PUT", key, map[string]string{"partNumber": strconv.Itoa(n), "uploadId": init.UploadId}, pr, ln, "UNSIGNED-PAYLOAD", nil, time.Hour)
					if err == nil {
						etag = res.Header.Get("ETag")
						err = drain(res, nil)
					}
					if err == nil {
						break
					}
					sent.Add(-mine) // this part is sent again
				}
				if err != nil {
					once.Do(func() { first = fmt.Errorf("upload part %d: %w", n, err); cancel() })
					return
				}
				parts[i] = cpart{n, etag}
			}
		}()
	}
	wg.Wait()
	if first == nil {
		first = r.ctx().Err()
	}
	if first != nil {
		abort()
		return first
	}
	var b strings.Builder
	b.WriteString("<CompleteMultipartUpload>")
	for _, p := range parts {
		fmt.Fprintf(&b, "<Part><PartNumber>%d</PartNumber><ETag>%s</ETag></Part>", p.PartNumber, xmlEscape(p.ETag))
	}
	b.WriteString("</CompleteMultipartUpload>")
	body := []byte(b.String())
	err = retry(3, func() error {
		return drain(r.do("POST", key, map[string]string{"uploadId": init.UploadId}, bytes.NewReader(body), int64(len(body)), shaHex(body), nil, 10*time.Minute))
	})
	if err != nil {
		abort()
	}
	return err
}

// PutCtx is Put that stops when ctx is cancelled (an unfinished multipart
// upload is aborted).
func (r R2) PutCtx(ctx context.Context, key, file string, progress func(done, total int64)) error {
	r.Ctx = ctx
	return r.Put(key, file, progress)
}

func xmlEscape(s string) string {
	var b bytes.Buffer
	xml.EscapeText(&b, []byte(s))
	return b.String()
}

// ListUploads lists unfinished multipart uploads under prefix.
func (r R2) ListUploads(prefix string) ([]Upload, error) {
	var out []Upload
	for keyMarker, idMarker := "", ""; ; {
		q := map[string]string{"uploads": "", "prefix": prefix, "max-uploads": "1000"}
		if keyMarker != "" {
			q["key-marker"], q["upload-id-marker"] = keyMarker, idMarker
		}
		res, err := r.do("GET", "", q, nil, 0, "", nil, time.Minute)
		if err != nil {
			return nil, err
		}
		var page struct {
			Upload             []Upload
			IsTruncated        bool
			NextKeyMarker      string
			NextUploadIdMarker string
		}
		err = xml.NewDecoder(res.Body).Decode(&page)
		res.Body.Close()
		if err != nil {
			return nil, err
		}
		out = append(out, page.Upload...)
		if !page.IsTruncated || page.NextKeyMarker == "" {
			return out, nil
		}
		keyMarker, idMarker = page.NextKeyMarker, page.NextUploadIdMarker
	}
}

// AbortUpload aborts one unfinished multipart upload and frees its parts.
func (r R2) AbortUpload(key, id string) error {
	return drain(r.do("DELETE", key, map[string]string{"uploadId": id}, nil, 0, "", nil, time.Minute))
}

// Del deletes key.
func (r R2) Del(key string) error {
	return drain(r.do("DELETE", key, nil, nil, 0, "", nil, time.Minute))
}

// Presign makes a GET URL anyone can open until it expires (at most 7 days).
func Presign(key string, expires time.Duration) string {
	now := time.Now().UTC().Format("20060102T150405Z")
	scope := now[:8] + "/auto/s3/aws4_request"
	q := map[string]string{
		"X-Amz-Algorithm":     "AWS4-HMAC-SHA256",
		"X-Amz-Credential":    r2Key + "/" + scope,
		"X-Amz-Date":          now,
		"X-Amz-Expires":       strconv.Itoa(int(expires.Seconds())),
		"X-Amz-SignedHeaders": "host",
	}
	path, qs := objectPath(key), canonQuery(q)
	canon := strings.Join([]string{"GET", path, qs, "host:" + r2Host(), "", "host", "UNSIGNED-PAYLOAD"}, "\n")
	sig := hex.EncodeToString(hmacSHA(signingKey(now[:8]), strings.Join([]string{"AWS4-HMAC-SHA256", now, scope, shaHex([]byte(canon))}, "\n")))
	return "https://" + r2Host() + path + "?" + qs + "&X-Amz-Signature=" + sig
}

func retry(n int, fn func() error) error {
	var err error
	for i := 0; i < n; i++ {
		if i > 0 {
			time.Sleep(time.Duration(i*2) * time.Second)
		}
		if err = fn(); err == nil {
			return nil
		}
	}
	return err
}
