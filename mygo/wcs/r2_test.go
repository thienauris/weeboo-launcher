package wcs

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// Tests never upload to the real bucket, so this checks what would be sent.
func TestR2Put(t *testing.T) {
	old := r2HTTP.Transport
	defer func() { r2HTTP.Transport = old }()
	var got *http.Request
	body := ""
	r2HTTP.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
		b, _ := io.ReadAll(r.Body)
		got, body = r, string(b)
		return &http.Response{StatusCode: 200, Body: http.NoBody}, nil
	})
	f := filepath.Join(t.TempDir(), "x")
	if err := os.WriteFile(f, []byte("zip"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := (R2{}).Put("users/639/a b.zip", f); err != nil {
		t.Fatal(err)
	}
	if got.Method != "PUT" || body != "zip" || got.ContentLength != 3 || !strings.HasSuffix(got.URL.EscapedPath(), "/users/639/a%20b.zip") ||
		got.Header.Get("x-amz-content-sha256") != "UNSIGNED-PAYLOAD" || !strings.Contains(got.Header.Get("Authorization"), "Signature=") {
		t.Error(got.Method, body, got.ContentLength, got.URL.EscapedPath())
	}
}
