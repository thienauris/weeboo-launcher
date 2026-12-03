package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log"
	"maps"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

// Google sign-in works as in the original WeePlay app: the system browser signs in
// with Google and comes back to a server on this machine, and Weeboo's server
// exchanges what Google gave for its own token. Google's tokens and the e-mail
// address are never logged or kept.

const (
	googleAuth   = "https://accounts.google.com/o/oauth2/v2/auth"
	googleClient = "1015634661175-6gdb794uvi9tkvmg6qpm0fsadllloqjo.apps.googleusercontent.com" // of the original app
	googleScope  = "email profile openid https://www.googleapis.com/auth/userinfo.email https://www.googleapis.com/auth/userinfo.profile"
	googleWait   = 3 * time.Minute
)

// Google puts its answer behind the "#", which only the page itself can read.
const googlePage = `<!doctype html><html lang="vi"><meta charset="utf-8"><title>Weeboo Launcher</title>
<body style="background:#0b0e14;color:#e6ebf4;font:18px 'Segoe UI',sans-serif;text-align:center;padding-top:20vh"><p id="m">Đang đăng nhập...</p>
<script>
const answer = location.hash.slice(1) || location.search.slice(1);
history.replaceState(null, '', '/');
fetch('/response', { method: 'POST', body: answer }).then((r) => r.text()).catch(() => 'Launcher không còn chờ đăng nhập. Hãy thử lại từ launcher.')
  .then((t) => { document.getElementById('m').textContent = t; });
</script></body></html>`

var errGoogleStopped = errors.New("Đã huỷ đăng nhập Google.")

func randomText() string {
	b := make([]byte, 32)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// googleTokens is what Google answers.
type googleTokens struct{ id, access, email string }

// LoginGoogle signs in through the browser. Another call, or a password login,
// ends one that still waits.
func (l *Launcher) LoginGoogle() (User, error) {
	ctx, cancel := context.WithTimeout(context.Background(), googleWait)
	defer cancel()
	l.stopGoogle(cancel)
	t, err := l.askGoogle(ctx)
	if err != nil {
		return User{}, err
	}
	// The server does not publish this format: the names are Google's own.
	r := l.call("", "POST", "/auth/google-login", map[string]string{"id_token": t.id, "access_token": t.access, "email": t.email}, callTimeout)
	if ctx.Err() != nil {
		return User{}, errGoogleStopped
	}
	d := r.data()
	token := text(field(d, "token"))
	if token == "" {
		token = text(r.field("token"))
	}
	if r.status != 200 || token == "" {
		// Enough to correct the format by, and no values: they may be personal.
		log.Printf("google-login: code %q, fields %v, data %v", text(r.field("code")), fieldNames(r.json), fieldNames(d))
		return User{}, serverError(r, "đăng nhập Google")
	}
	name := text(field(d, "user_display_name"))
	if name == "" {
		name = text(r.field("user_display_name"))
	}
	if name == "" {
		name = "Tài khoản Google"
	}
	return l.keepLogin(savedLogin{Token: token, Name: name}), nil
}

// stopGoogle ends a sign-in that waits, and remembers how to end the next one.
func (l *Launcher) stopGoogle(next func()) {
	l.mu.Lock()
	old := l.googleStop
	l.googleStop = next
	l.mu.Unlock()
	if old != nil {
		old()
	}
}

func fieldNames(v any) []string {
	m, _ := v.(map[string]any)
	return slices.Sorted(maps.Keys(m))
}

// askGoogle opens the browser and waits for Google's answer.
func (l *Launcher) askGoogle(ctx context.Context) (googleTokens, error) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return googleTokens{}, errors.New("Không mở được cổng để nhận kết quả từ Google.")
	}
	state, nonce := randomText(), randomText()
	challenge := sha256.Sum256([]byte(randomText())) // asked for with the code, which is not used
	type result struct {
		t   googleTokens
		err error
	}
	done := make(chan result, 1)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		_, _ = io.WriteString(w, googlePage)
	})
	mux.HandleFunc("POST /response", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
		q, _ := url.ParseQuery(string(b))
		if q.Get("state") != state { // not the answer to our question
			http.Error(w, "Yêu cầu không hợp lệ.", http.StatusBadRequest)
			return
		}
		t, err := readGoogle(q, nonce)
		msg := "Đã nhận kết quả từ Google. Bạn có thể đóng trang này và quay lại launcher."
		if err != nil {
			msg = err.Error()
		}
		_, _ = io.WriteString(w, msg)
		select {
		case done <- result{t, err}:
		default:
		}
	})
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	defer func() { // lets the page get its answer
		c, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if srv.Shutdown(c) != nil {
			_ = srv.Close()
		}
	}()

	q := url.Values{
		"client_id": {googleClient}, "redirect_uri": {"http://" + ln.Addr().String()}, "response_type": {"code token id_token"},
		"scope": {googleScope}, "state": {state}, "nonce": {nonce}, "prompt": {"select_account"}, "include_granted_scopes": {"true"},
		"code_challenge": {base64.RawURLEncoding.EncodeToString(challenge[:])}, "code_challenge_method": {"S256"},
	}
	if err := l.openURL(googleAuth + "?" + q.Encode()); err != nil {
		return googleTokens{}, errors.New("Không mở được trình duyệt.")
	}
	select {
	case r := <-done:
		return r.t, r.err
	case <-ctx.Done():
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return googleTokens{}, errors.New("Hết thời gian chờ Google. Hãy thử lại.")
		}
		return googleTokens{}, errGoogleStopped
	}
}

// readGoogle takes the tokens from Google's answer. Weeboo's server is who checks
// the ID token's signature.
func readGoogle(q url.Values, nonce string) (t googleTokens, err error) {
	if e := q.Get("error"); e != "" {
		if e == "access_denied" {
			return t, errGoogleStopped
		}
		return t, errors.New("Google từ chối đăng nhập: " + e)
	}
	t.id, t.access = q.Get("id_token"), q.Get("access_token")
	var claims struct{ Nonce, Aud, Email string }
	if parts := strings.Split(t.id, "."); len(parts) == 3 {
		b, _ := base64.RawURLEncoding.DecodeString(parts[1])
		_ = json.Unmarshal(b, &claims)
	}
	if t.access == "" || claims.Nonce != nonce || claims.Aud != googleClient {
		return googleTokens{}, errors.New("Google trả lời không hợp lệ. Hãy thử lại.")
	}
	t.email = claims.Email
	return t, nil
}
