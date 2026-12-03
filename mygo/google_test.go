package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
)

// browser stands in for the user's browser and Google: change may alter the answer.
func browser(t *testing.T, change func(q url.Values, claims map[string]string)) func(string) error {
	return func(page string) error {
		u, err := url.Parse(page)
		if err != nil {
			return err
		}
		ask := u.Query()
		back := ask.Get("redirect_uri")
		if u.Host != "accounts.google.com" || ask.Get("client_id") != googleClient || !strings.HasPrefix(back, "http://127.0.0.1:") ||
			ask.Get("response_type") != "code token id_token" || ask.Get("client_secret") != "" {
			t.Errorf("asked Google for %v", ask)
		}
		claims := map[string]string{"nonce": ask.Get("nonce"), "aud": googleClient, "email": "someone@example.com"}
		q := url.Values{"state": {ask.Get("state")}, "access_token": {"ACCESS"}}
		if change != nil {
			change(q, claims)
		}
		b, _ := json.Marshal(claims)
		q.Set("id_token", "x."+base64.RawURLEncoding.EncodeToString(b)+".x")
		go func() {
			if r, err := http.Get(back); err != nil || r.StatusCode != 200 {
				t.Errorf("the page: %v", err)
			}
			r, err := http.Post(back+"/response", "text/plain", strings.NewReader(q.Encode()))
			if err != nil {
				return // the launcher stopped waiting
			}
			_, _ = io.Copy(io.Discard, r.Body)
			r.Body.Close()
		}()
		return nil
	}
}

func TestGoogleLogin(t *testing.T) {
	for what, reply := range map[string]string{
		"flat":   `{"token":"mock-token","user_display_name":"Người chơi thử"}`,
		"nested": `{"success":true,"data":{"token":"mock-token","user_display_name":"Người chơi thử"}}`,
	} {
		l, s, _ := setup(t)
		s.Set("google-login", 200, reply)
		l.openURL = browser(t, nil)
		u, err := l.LoginGoogle()
		if err != nil {
			t.Fatal(what, err)
		}
		check(t, u, User{Name: "Người chơi thử"})
		c := s.Calls()[0]
		if c.Path != "google-login" || c.Body["access_token"] != "ACCESS" || c.Body["email"] != "someone@example.com" || !strings.HasPrefix(c.Body["id_token"].(string), "x.") {
			t.Errorf("%s: sent %+v", what, c)
		}
		// a restart finds it, as after a password login, and nothing of Google's is kept
		check(t, restart(l).Boot(), User{Name: "Người chơi thử"})
		kept := string(l.secrets.(memSecrets)[secretKey])
		if strings.Contains(kept, "ACCESS") || strings.Contains(kept, "example.com") {
			t.Error("kept", kept)
		}
	}
}

func TestGoogleRefused(t *testing.T) {
	var out bytes.Buffer
	log.SetOutput(&out)
	defer log.SetOutput(os.Stderr)
	l, s, _ := setup(t)
	l.openURL = browser(t, nil)
	s.Set("google-login", 403, `{"code":"otp_required","message":"Nhập mã OTP gửi tới someone@example.com"}`)
	if _, err := l.LoginGoogle(); err == nil || !strings.Contains(err.Error(), "OTP") { // what the server wants is shown, not skipped
		t.Error(err)
	}
	for _, secret := range []string{"ACCESS", "example.com", "x.ey"} {
		if strings.Contains(out.String(), secret) {
			t.Errorf("%s is in the log: %s", secret, out.String())
		}
	}
	if !strings.Contains(out.String(), "otp_required") {
		t.Error("the log does not help:", out.String())
	}
	check(t, l.saved(), savedLogin{})
}

func TestGoogleAnswerIsChecked(t *testing.T) {
	for what, change := range map[string]func(url.Values, map[string]string){
		"another sign-in's token": func(_ url.Values, c map[string]string) { c["nonce"] = "other" },
		"another app's token":     func(_ url.Values, c map[string]string) { c["aud"] = "other" },
		"no access token":         func(q url.Values, _ map[string]string) { q.Del("access_token") },
		"the user refused":        func(q url.Values, _ map[string]string) { q.Set("error", "access_denied") },
	} {
		l, s, _ := setup(t)
		l.openURL = browser(t, change)
		if _, err := l.LoginGoogle(); err == nil || len(s.Calls()) != 0 {
			t.Error(what, err, s.Calls())
		}
	}
}

func TestGoogleWaitEnds(t *testing.T) {
	l, _, _ := setup(t)
	waiting := make(chan struct{})
	l.openURL = func(page string) error {
		// an answer with the wrong state is not for us
		u, _ := url.Parse(page)
		r, err := http.Post(u.Query().Get("redirect_uri")+"/response", "text/plain", strings.NewReader("state=wrong&access_token=x"))
		if err != nil || r.StatusCode != 400 {
			t.Error("accepted a wrong state", err)
		}
		close(waiting)
		return nil
	}
	ended := make(chan error)
	go func() { _, err := l.LoginGoogle(); ended <- err }()
	<-waiting
	if _, err := l.Login("me", "pw"); err != nil {
		t.Fatal(err)
	}
	if err := <-ended; !errors.Is(err, errGoogleStopped) {
		t.Error(err)
	}
	check(t, l.saved().Username, "me")
}
