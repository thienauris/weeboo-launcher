//go:build mock

// A mock build talks to a server and a save store of its own, and to no Steam at
// all. Its window stays out of sight and takes no focus: it walks through the
// screens, saves a picture of each in the directory WEEBOO_SHOTS names, and quits.
// With WEEBOO_DIALOGS set it asks the questions about saves instead, in real
// dialogs for something outside to look at and close.
package main

import (
	"context"
	"errors"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"

	"weeboo-launcher/mygo/internal/mocksaves"
	"weeboo-launcher/mygo/internal/mockserver"
	"weeboo-launcher/mygo/wcs"
)

// mockSteam knows one user, mock_steam, whose account is 1001.
type mockSteam struct {
	root string

	mu      sync.Mutex
	running bool
	apps    []string
}

func (s *mockSteam) Roots() []string    { return []string{s.root} }
func (s *mockSteam) FindExe() string    { return `C:\mock\steam.exe` }
func (s *mockSteam) Running() bool      { s.mu.Lock(); defer s.mu.Unlock(); return s.running }
func (s *mockSteam) ActiveUser() string { return "1001" }
func (s *mockSteam) RunningApps() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.apps)
}
func (s *mockSteam) Kill()                    { log.Print("mock steam: kill"); s.set(false) }
func (s *mockSteam) SetAutoLogin(u string)    { log.Print("mock steam: auto login ", u) }
func (s *mockSteam) AutoLogin() string        { return "mock_steam" }
func (s *mockSteam) ClearActiveUser()         {}
func (s *mockSteam) set(on bool, a ...string) { s.mu.Lock(); s.running, s.apps = on, a; s.mu.Unlock() }
func (s *mockSteam) Launch(_ string, a []string) error {
	log.Printf("mock steam: launch %q", a)
	s.set(true, a[len(a)-1])
	return nil
}

type noSecrets struct{}

func (noSecrets) Get(string) ([]byte, error) { return nil, mygo.ErrSecretNotFound }
func (noSecrets) Set(string, []byte) error   { return nil }
func (noSecrets) Delete(string) error        { return nil }

// mockMachine is what the walk changes behind the launcher's back.
type mockMachine struct {
	server *mockserver.Server
	store  *mocksaves.Dir
	steam  *mockSteam
	dir    string
	other  bool
	asked  int
}

func (m *mockMachine) save(appID, body string) error {
	f := filepath.Join(m.steam.root, "userdata", "1001", appID, "remote", "slot1.sav")
	return errors.Join(os.MkdirAll(filepath.Dir(f), 0o755), os.WriteFile(f, []byte(body), 0o644))
}

func newEnvironment() environment {
	dir, err := os.MkdirTemp("", "weeboo-mock-")
	if err != nil {
		log.Fatal(err)
	}
	m := &mockMachine{server: mockserver.Start(), store: &mocksaves.Dir{Path: filepath.Join(dir, "r2")}, steam: &mockSteam{root: filepath.Join(dir, "steam")}, dir: dir}
	m.server.Set("token", 403, `{"code":"incorrect_password"}`)
	vdf := `"Accounts" { "mock_steam" { "SteamID" "76561197960266729" } }`
	if err := errors.Join(os.MkdirAll(filepath.Join(dir, `steam\config`), 0o755), os.MkdirAll(filepath.Join(dir, `steam\userdata`), 0o755),
		os.WriteFile(filepath.Join(dir, `steam\config\config.vdf`), []byte(vdf), 0o644)); err != nil {
		log.Fatal(err)
	}
	for i := range 4 {
		m.store.Seed("620", map[string]string{"remote/slot1.sav": strings.Repeat("chapter ", 900-200*i), "wcs.json": `{"ext":[]}`}, time.Duration(20+30*i)*time.Hour)
	}
	u := m.server.URL
	windowOptions.Hidden, windowOptions.SkipTaskbar = true, true
	windowOptions.X, windowOptions.Y = -4000, -4000
	env := environment{
		urls:  endpoints{api: u + "/api", jwt: u + "/token", bot: u + "/get-steam-session", botPlain: u + "/get-steam-session"},
		steam: m.steam, secrets: noSecrets{}, hwid: "mock", speed: 50,
		store: func(context.Context) wcs.Store { return m.store },
		web: func(context.Context) func(string, string) ([]byte, error) {
			return func(string, string) ([]byte, error) { return nil, errors.New("offline") }
		},
		folders:     wcs.Folders{Home: filepath.Join(dir, "home"), Local: filepath.Join(dir, "lad")},
		other:       func() bool { return m.other },
		keepAccount: func(string) {},
		openURL:     func(string) error { return errors.New("a mock build opens no browser") },
		notify:      func(text string) { log.Print("notification: ", text) },
		onWindow: func(w *mygo.Window, l *Launcher) {
			mygo.App.OnQuit(func() { // after main's, which unlocks the account
				for _, c := range m.server.Calls() {
					log.Printf("mock server: %s %v", c.Path, c.Body)
				}
				_ = os.RemoveAll(dir)
			})
			go func() {
				fn := m.walk
				if os.Getenv("WEEBOO_DIALOGS") != "" {
					fn = m.dialogs
				}
				if err := fn(w, l); err != nil {
					log.Print("FAIL: ", err)
					mygo.App.Exit(1)
				}
				log.Print("PASS")
				mygo.App.Quit()
			}()
		},
	}
	if os.Getenv("WEEBOO_DIALOGS") == "" {
		env.ask = func(message, detail string, buttons ...string) int {
			log.Printf("asked: %s %q -> %s", message, buttons, buttons[0])
			m.asked++
			return 0
		}
	}
	return env
}

func (m *mockMachine) walk(w *mygo.Window, _ *Launcher) error {
	w.ShowInactive()
	run := func(js string) func() error {
		return func() error { _, err := w.Page().Eval(js); return err }
	}
	until := func(what string) func() error {
		return func() error {
			for range 150 {
				if ok, err := mygo.EvalAs[bool](w.Page(), "!!("+what+")"); err == nil && ok {
					return nil
				}
				time.Sleep(100 * time.Millisecond)
			}
			return errors.New("never came true: " + what)
		}
	}
	shot := func(name string) func() error {
		return func() error {
			if _, err := w.Page().Eval(`document.querySelectorAll('.toast').forEach((t, i, all) => { if (i < all.length - 1) t.remove(); })`); err != nil {
				return err
			}
			time.Sleep(700 * time.Millisecond) // animations
			png, err := w.CapturePage()
			if err != nil {
				return err
			}
			return os.WriteFile(filepath.Join(os.Getenv("WEEBOO_SHOTS"), name+".png"), png, 0o644)
		}
	}
	do := func(fn func()) func() error { return func() error { fn(); return nil } }
	const (
		login = `document.querySelector('#login-user').value='nguoichoi'; document.querySelector('#login-pass').value='x'; document.querySelector('#login-form').requestSubmit()`
		log_  = `document.querySelector('#cs-log').textContent`
		files = `document.querySelectorAll('.cs-file').length`
	)
	for i, step := range []func() error{
		until(`isSecureContext && document.querySelector('#login .modal').offsetParent`),
		run(login),
		until(`document.querySelector('#login-error').textContent.includes('Sai')`),
		shot("1-login"),
		do(func() {
			m.server.Set("token", 200, `{"token":"`+mockserver.Token+`","user_display_name":"Người chơi thử"}`)
		}),
		run(login),
		until(`document.querySelectorAll('.game-card').length === 3`),
		shot("2-my-games"),

		// a new machine: the save comes from the cloud, without a question
		run(`document.querySelector('.play-btn').click()`),
		until(`document.querySelector('#btn-stop').offsetParent && ` + log_ + `.includes('khôi phục save')`),
		shot("3-play"),
		func() error {
			if m.asked > 0 {
				return errors.New("a new machine was asked something")
			}
			return m.save("620", strings.Repeat("chapter ", 1200))
		},

		// X hides, and the game's exit is still backed up
		func() error {
			time.Sleep(400 * time.Millisecond)
			w.Close()
			time.Sleep(300 * time.Millisecond)
			if w.IsDestroyed() || w.IsVisible() {
				return errors.New("X did not hide the window")
			}
			m.steam.set(true)
			return nil
		},
		until(log_ + `.includes('Đã tự sao lưu')`),
		do(w.ShowInactive),

		run(`document.querySelector('[data-screen=cloudsave]').click()`),
		until(files + ` === 5`),
		shot("4-cloud-save"),
		run(`document.querySelectorAll('.cs-delete')[4].click()`),
		until(files + ` === 4`),
		run(`document.querySelectorAll('.cs-restore')[2].click()`),
		until(`document.querySelector('#cs-status').textContent.includes('Đã khôi phục 1 file')`),
		do(func() { m.other = true }),
		until(`document.querySelector('#other').offsetParent`),
		shot("5-other-launcher"),
		do(func() { m.other = false }),
	} {
		if err := step(); err != nil {
			return errors.Join(err, errors.New("step "+string(rune('a'+i))))
		}
	}
	return nil // quits with the rental running, which has to unlock it
}

// dialogs asks every question about saves. Closing a dialog changes nothing.
func (m *mockMachine) dialogs(w *mygo.Window, l *Launcher) error {
	play := func() {
		l.op.Lock()
		defer l.op.Unlock()
		_, err := l.launchGame("mock_steam", "x", "620", "Portal 2")
		log.Print(err)
	}
	if err := m.save("620", strings.Repeat("new game ", 300)); err != nil {
		return err
	}
	play() // which save?
	m.store.Break(true, false)
	play() // the sync failed
	m.store.Break(false, false)
	_, _ = l.Backup("620") // make it the main one?
	v, err := l.saves.Versions("620")
	if err != nil {
		return err
	}
	_, _ = l.Restore("620", v[0].ID)
	_, _ = l.DeleteVersion("620", v[0].ID)
	_, _ = l.DeleteGame("620")
	l.watch.Watch(true)
	m.steam.set(true, "620")
	l.watch.Poll()
	play() // a game runs
	l.mayQuit()
	_ = os.RemoveAll(m.dir)
	log.Print("PASS")
	mygo.App.Exit(0) // the question of a quit was asked already
	return nil
}
