package wcs

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

// ErrNotFound is what a Store says of a key it does not have.
var ErrNotFound = errors.New("R2 HTTP 404")

// Object is a file in a Store.
type Object struct {
	Key      string    `xml:"Key"`
	Size     int64     `xml:"Size"`
	Modified time.Time `xml:"LastModified"`
}

// Store is where the saves are. Get writes to file, or returns the content
// when file is "".
type Store interface {
	List(prefix string) ([]Object, error)
	Get(key, file string) ([]byte, error)
	Put(key, file string) error
	Del(key string) error
}

// R2 is the bucket of src/main/r2.js: S3 with SigV4, no SDK.
type R2 struct{ Ctx context.Context }

var r2HTTP = &http.Client{
	Timeout:       30 * time.Minute,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// escape is encodeURIComponent as S3 wants it: only unreserved characters stay.
func escape(s string) string { return strings.ReplaceAll(url.QueryEscape(s), "+", "%20") }

func (r R2) do(method, key string, query [][2]string, file string) (*http.Response, error) {
	host := r2Account + ".r2.cloudflarestorage.com"
	path := "/" + r2Bucket
	if key != "" {
		parts := strings.Split(key, "/")
		for i := range parts {
			parts[i] = escape(parts[i])
		}
		path += "/" + strings.Join(parts, "/")
	}
	q := make([]string, len(query)) // given in the order S3 sorts them
	for i, kv := range query {
		q[i] = escape(kv[0]) + "=" + escape(kv[1])
	}
	qs := strings.Join(q, "&")

	var body io.Reader = http.NoBody
	size, payload := int64(0), sha(nil)
	if file != "" {
		f, err := os.Open(file)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		st, err := f.Stat()
		if err != nil {
			return nil, err
		}
		body, size, payload = f, st.Size(), "UNSIGNED-PAYLOAD"
	}
	ctx := r.Ctx
	if ctx == nil {
		ctx = context.Background()
	}
	u := "https://" + host + path
	if qs != "" {
		u += "?" + qs
	}
	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return nil, err
	}
	req.ContentLength = size

	now := time.Now().UTC().Format("20060102T150405Z")
	const signed = "host;x-amz-content-sha256;x-amz-date"
	canon := strings.Join([]string{method, path, qs, "host:" + host, "x-amz-content-sha256:" + payload, "x-amz-date:" + now, "", signed, payload}, "\n")
	scope := now[:8] + "/auto/s3/aws4_request"
	mac := func(key []byte, s string) []byte {
		h := hmac.New(sha256.New, key)
		h.Write([]byte(s))
		return h.Sum(nil)
	}
	k := mac(mac(mac(mac([]byte("AWS4"+r2Secret), now[:8]), "auto"), "s3"), "aws4_request")
	sig := hex.EncodeToString(mac(k, strings.Join([]string{"AWS4-HMAC-SHA256", now, scope, sha([]byte(canon))}, "\n")))
	req.Header.Set("x-amz-date", now)
	req.Header.Set("x-amz-content-sha256", payload)
	req.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential="+r2Key+"/"+scope+", SignedHeaders="+signed+", Signature="+sig)

	res, err := r2HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode >= 300 {
		b, _ := io.ReadAll(io.LimitReader(res.Body, 200))
		res.Body.Close()
		if res.StatusCode == 404 {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("R2 HTTP %d %s", res.StatusCode, bytes.Join(bytes.Fields(b), []byte(" ")))
	}
	return res, nil
}

// List returns every object whose key starts with prefix.
func (r R2) List(prefix string) (out []Object, err error) {
	for token := ""; ; {
		var q [][2]string
		if token != "" {
			q = append(q, [2]string{"continuation-token", token})
		}
		res, err := r.do("GET", "", append(q, [2]string{"list-type", "2"}, [2]string{"max-keys", "1000"}, [2]string{"prefix", prefix}), "")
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

func (r R2) Get(key, file string) ([]byte, error) {
	res, err := r.do("GET", key, nil, "")
	if err != nil {
		return nil, err
	}
	return readBody(res, file)
}

func (r R2) Put(key, file string) error { return r.send("PUT", key, file) }
func (r R2) Del(key string) error       { return r.send("DELETE", key, "") }

func (r R2) send(method, key, file string) error {
	res, err := r.do(method, key, nil, file)
	if err == nil {
		res.Body.Close()
	}
	return err
}

// readBody reads a response into file, or returns it when file is "".
func readBody(res *http.Response, file string) ([]byte, error) {
	defer res.Body.Close()
	if file == "" {
		return io.ReadAll(res.Body)
	}
	f, err := os.Create(file)
	if err != nil {
		return nil, err
	}
	_, err = io.Copy(f, res.Body)
	return nil, errors.Join(err, f.Close())
}
