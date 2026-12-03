package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"weeboo-launcher/mygo/internal/mocksaves"
	"weeboo-launcher/mygo/internal/mockserver"
	"weeboo-launcher/mygo/wcs"
)

type fakeSteam struct {
	missing  bool
	fail     bool
	did      []string
	onKill   func()
	launched []string
}

func (f *fakeSteam) Roots() []string       { return nil }
func (f *fakeSteam) Running() bool         { return false }
func (f *fakeSteam) ActiveUser() string    { return "" }
func (f *fakeSteam) RunningApps() []string { return nil }
func (f *fakeSteam) AutoLogin() string     { return "" }
func (f *fakeSteam) ClearActiveUser()      {}

func (f *fakeSteam) FindExe() string {
	if f.missing {
		return ""
	}
	return "steam.exe"
}
func (f *fakeSteam) Kill() {
	f.did = append(f.did, "kill")
	if f.onKill != nil {
		f.onKill()
	}
}
func (f *fakeSteam) SetAutoLogin(u string) { f.did = append(f.did, "autologin "+u) }
func (f *fakeSteam) Launch(exe string, args []string) error {
	f.did = append(f.did, "launch")
	f.launched = args
	if f.fail {
		return errors.New("no")
	}
	return nil
}

type memSecrets map[string][]byte

func (m memSecrets) Get(k string) ([]byte, error) {
	if v, ok := m[k]; ok {
		return v, nil
	}
	return nil, errors.New("not found")
}
func (m memSecrets) Set(k string, v []byte) error { m[k] = v; return nil }
func (m memSecrets) Delete(k string) error        { delete(m, k); return nil }

func setup(t *testing.T) (*Launcher, *mockserver.Server, *fakeSteam) {
	s := mockserver.Start()
	t.Cleanup(s.Close)
	f := &fakeSteam{}
	store := &mocksaves.Dir{Path: t.TempDir()}
	l := newLauncher(environment{
		steam: f, secrets: memSecrets{}, hwid: "HW", speed: 1000, other: func() bool { return false },
		urls:  endpoints{api: s.URL + "/api", jwt: s.URL + "/token", bot: s.URL + "/get-steam-session", botPlain: s.URL + "/plain/get-steam-session"},
		store: func(context.Context) wcs.Store { return store },
		web: func(context.Context) func(string, string) ([]byte, error) {
			return func(string, string) ([]byte, error) { return nil, errors.New("offline") }
		},
		keepAccount: func(string) {}, notify: func(string) {},
	})
	l.beat = time.Hour
	return l, s, f
}

// ready logs in and lists the games.
func ready(t *testing.T) (*Launcher, *mockserver.Server, *fakeSteam) {
	l, s, f := setup(t)
	if _, err := l.Login("me", "pw"); err != nil {
		t.Fatal(err)
	}
	if g, err := l.Games(); err != nil || len(g) != 3 {
		t.Fatal(g, err)
	}
	return l, s, f
}

// trace is what the server was asked after login and my-games.
func trace(s *mockserver.Server) (out []string) {
	for _, c := range s.Calls()[2:] {
		out = append(out, fmt.Sprint(c.Path, c.Body))
	}
	return out
}

func check(t *testing.T, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}

const (
	playRequest = "play-requestmap[hwid:HW post_id:101]"
	lockOnline  = "account-statusmap[action:lock_online order_id:9001]"
	getAccount  = "get-accountmap[order_id:9001]"
	botSession  = "get-steam-sessionmap[order_id:9001]"
	playtime    = "update-playtimemap[order_id:9001 played_minutes:1]"
	unlock      = "account-statusmap[action:unlock_online order_id:9001]"
)

func TestPlayAndStop(t *testing.T) {
	l, s, f := ready(t)
	if _, err := l.Play("101"); err != nil {
		t.Fatal(err)
	}
	check(t, f.did, []string{"kill", "autologin mock_steam", "launch"})
	check(t, f.launched, []string{"-login", "mock_steam", `mock pass "1"`, "-applaunch", "620"})
	if st := l.Status(); !st.Playing || st.Game != "Portal 2" || st.Stage != "" {
		t.Errorf("%+v", st)
	}
	check(t, l.Stop(), "")
	check(t, trace(s), []string{playRequest, lockOnline, getAccount, playtime, unlock})
	check(t, l.Status(), Status{})
}

func TestNoSteamAsksNothing(t *testing.T) {
	l, s, f := ready(t)
	f.missing = true
	if _, err := l.Play("101"); err == nil || len(trace(s)) != 0 {
		t.Error(err, trace(s))
	}
}

func TestBotFallbacks(t *testing.T) {
	for name, c := range map[string]struct {
		bot      int
		wantBot  int
		wantArgs []string
	}{
		"bot":      {200, 1, []string{"-login", "bot_steam", "bot-pass", "-applaunch", "620"}},
		"redirect": {301, 2, nil}, // both URLs end in the same path, so both redirect
		"down":     {500, 1, []string{"-applaunch", "620"}},
	} {
		t.Run(name, func(t *testing.T) {
			l, s, f := ready(t)
			s.Set("get-account", 200, `{"success":false}`)
			if c.bot != 200 {
				s.Set("get-steam-session", c.bot, `{}`)
			}
			if _, err := l.Play("101"); err != nil {
				t.Fatal(err)
			}
			if n := strings.Count(strings.Join(trace(s), "\n"), botSession); n != c.wantBot {
				t.Errorf("%d bot calls, want %d", n, c.wantBot)
			}
			if c.wantArgs != nil {
				check(t, f.launched, c.wantArgs)
			}
		})
	}
}

func TestFailuresAfterTheLockUnlock(t *testing.T) {
	t.Run("steam does not start", func(t *testing.T) {
		l, s, f := ready(t)
		f.fail = true
		if _, err := l.Play("101"); err == nil {
			t.Error("no error")
		}
		check(t, trace(s), []string{playRequest, lockOnline, getAccount, unlock})
	})
	t.Run("the user cancels at a question about saves", func(t *testing.T) {
		l, s, f := ready(t)
		l.saves.Store.(*mocksaves.Dir).Seed("620", map[string]string{"slot1": "x"}, time.Hour)
		l.ask = func(_, _ string, buttons ...string) int { return len(buttons) - 1 }
		if _, err := l.Play("101"); !errors.Is(err, errCancelled) {
			t.Error(err)
		}
		check(t, trace(s), []string{playRequest, lockOnline, getAccount, unlock})
		if strings.Contains(strings.Join(f.launched, " "), "-applaunch") {
			t.Error("the game was started")
		}
	})
	t.Run("the lock names no account", func(t *testing.T) {
		l, s, _ := ready(t)
		s.Set("account-status:lock_online", 200, `{"success":true}`)
		if _, err := l.Play("101"); err == nil {
			t.Error("no error")
		}
		check(t, trace(s), []string{playRequest, lockOnline, unlock})
	})
	t.Run("the app quits meanwhile", func(t *testing.T) {
		l, s, f := ready(t)
		quit := make(chan struct{})
		f.onKill = func() {
			go func() { l.quit(); close(quit) }()
			for !l.quitting.Load() {
				time.Sleep(time.Millisecond)
			}
		}
		if _, err := l.Play("101"); err == nil {
			t.Error("no error")
		}
		<-quit
		check(t, f.did, []string{"kill"})
		check(t, trace(s), []string{playRequest, lockOnline, getAccount, unlock})
	})
}

func TestRefusedBeforeTheLock(t *testing.T) {
	l, s, _ := ready(t)
	s.Set("play-request", 200, `{"success":false,"message":"Hết lượt"}`)
	if _, err := l.Play("101"); err == nil || err.Error() != "Hết lượt" {
		t.Error(err)
	}
	s.Set("play-request", 200, `{"success":true,"data":{"order_id":9001}}`)
	s.Set("account-status:lock_online", 200, `{"success":false,"message":"Đang có người chơi"}`)
	if _, err := l.Play("101"); err == nil || err.Error() != "Đang có người chơi" {
		t.Error(err)
	}
	check(t, trace(s), []string{playRequest, playRequest, lockOnline})
}

func TestQuitUnlocksAndHeartbeatStops(t *testing.T) {
	l, s, _ := ready(t)
	l.beat = 20 * time.Millisecond
	if _, err := l.Play("101"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	l.quit()
	time.Sleep(50 * time.Millisecond) // a heartbeat on its way
	n := len(trace(s))
	time.Sleep(100 * time.Millisecond)
	all := strings.Join(trace(s), "\n")
	if len(trace(s)) != n || !strings.Contains(all, "heartbeatmap[order_id:9001 ping_minutes:1]") || !strings.Contains(all, unlock) {
		t.Error(all)
	}
}

func TestAnotherGameEndsTheFirst(t *testing.T) {
	l, s, _ := ready(t)
	for _, id := range []string{"101", "102"} {
		if _, err := l.Play(id); err != nil {
			t.Fatal(err)
		}
	}
	check(t, trace(s)[3:6], []string{playtime, unlock, "play-requestmap[hwid:HW post_id:102]"})
}

func TestUnlockIsTriedTwiceThenReported(t *testing.T) {
	l, s, _ := ready(t)
	s.Set("account-status:unlock_online", 500, ``)
	if _, err := l.Play("101"); err != nil {
		t.Fatal(err)
	}
	if l.Stop() == "" || strings.Count(strings.Join(trace(s), "\n"), unlock) != 2 {
		t.Error(trace(s))
	}
}

func TestExpiredTokenDuringASession(t *testing.T) {
	l, s, _ := ready(t)
	l.settings.AutoLogin = autoLogin{"me", "pw"}
	if _, err := l.Play("101"); err != nil {
		t.Fatal(err)
	}
	l.login.Token = "old"
	check(t, l.Stop(), "")
	c := s.Calls()
	if last := c[len(c)-1]; last.Token != mockserver.Token || last.Body["action"] != "unlock_online" {
		t.Error(last)
	}
}

// restart is a new launcher that shares only what l saved.
func restart(l *Launcher) *Launcher {
	return &Launcher{http: l.http, urls: l.urls, secrets: l.secrets, saves: l.saves, watch: l.watch}
}

func TestBoot(t *testing.T) {
	l, s, _ := setup(t)
	check(t, l.Boot(), User{})

	l.settings.AutoLogin = autoLogin{"me", "pw"}
	check(t, l.Boot(), User{Name: "Người chơi thử"})

	// A restart finds the saved login, and replaces it once it expired.
	again := restart(l)
	check(t, again.Boot(), User{Name: "Người chơi thử"})
	s.Set("profile-stats", 403, `{"code":"jwt_auth_invalid_token"}`)
	again = restart(l)
	check(t, again.Boot(), User{})
	check(t, len(l.secrets.(memSecrets)), 0)

	s.Set("token", 403, `{}`)
	l.login = savedLogin{}
	if u := l.Boot(); u.Name != "" || u.Error == "" {
		t.Error(u)
	}
	s.Close()
	if _, err := l.Login("me", "pw"); err == nil || !strings.Contains(err.Error(), "kết nối") {
		t.Error(err)
	}
}

func TestSettingsAndHwid(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "settings.json")
	if err := os.WriteFile(file, []byte(`{"hwid":"abc","autoLogin":{"username":"u","password":"p"},"lang":"vi"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	s := readElectronSettings(file)
	check(t, s.AutoLogin, autoLogin{"u", "p"})
	sum := sha256.Sum256([]byte("abc"))
	check(t, hwid(s, dir), hex.EncodeToString(sum[:16]))

	none := readElectronSettings(filepath.Join(dir, "missing.json"))
	id := hwid(none, dir)
	check(t, len(id), 32)
	check(t, hwid(none, dir), id) // the same at the next start
}
