//go:build mock

// A mock build talks to a server of its own and to no Steam at all. Its window
// stays out of sight and takes no focus: it walks through the screens, saves a
// picture of each in the directory WEEBOO_SHOTS names, and quits.
package main

import (
	"errors"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo"

	"weeboo-launcher/mygo/internal/mockserver"
)

type mockSteam struct{}

func (mockSteam) FindExe() string              { return `C:\mock\steam.exe` }
func (mockSteam) Kill()                        { log.Print("mock steam: kill") }
func (mockSteam) SetAutoLogin(username string) { log.Print("mock steam: auto login ", username) }
func (mockSteam) Launch(_ string, a []string) error {
	log.Printf("mock steam: launch %q", a)
	return nil
}

type noSecrets struct{}

func (noSecrets) Get(string) ([]byte, error) { return nil, mygo.ErrSecretNotFound }
func (noSecrets) Set(string, []byte) error   { return nil }
func (noSecrets) Delete(string) error        { return nil }

func newEnvironment() environment {
	s := mockserver.Start()
	s.Set("token", 403, `{"code":"incorrect_password"}`)
	u := s.URL
	windowOptions.Hidden, windowOptions.SkipTaskbar = true, true
	windowOptions.X, windowOptions.Y = -4000, -4000
	return environment{
		urls:    endpoints{api: u + "/api", jwt: u + "/token", bot: u + "/get-steam-session", botPlain: u + "/get-steam-session"},
		steam:   mockSteam{},
		secrets: noSecrets{},
		hwid:    "mock",
		onWindow: func(w *mygo.Window) {
			mygo.App.OnQuit(func() { // after main's, which unlocks the account
				for _, c := range s.Calls() {
					log.Printf("mock server: %s %v", c.Path, c.Body)
				}
			})
			go func() {
				if err := walk(w, s, os.Getenv("WEEBOO_SHOTS")); err != nil {
					log.Print("FAIL: ", err)
					mygo.App.Exit(1)
				}
				log.Print("PASS")
				mygo.App.Quit()
			}()
		},
	}
}

func walk(w *mygo.Window, s *mockserver.Server, dir string) error {
	w.ShowInactive()
	run := func(js string) error { _, err := w.Page().Eval(js); return err }
	until := func(what string) error {
		for range 100 {
			if ok, err := mygo.EvalAs[bool](w.Page(), "!!("+what+")"); err == nil && ok {
				return nil
			}
			time.Sleep(100 * time.Millisecond)
		}
		return errors.New("never came true: " + what)
	}
	shot := func(name string) error {
		time.Sleep(700 * time.Millisecond) // animations
		png, err := w.CapturePage()
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dir, name+".png"), png, 0o644)
	}
	const login = `document.querySelector('#login-user').value='nguoichoi'; document.querySelector('#login-pass').value='x'; document.querySelector('#login-form').requestSubmit()`
	const toast = `document.querySelector('#toast-root').textContent`
	for _, step := range []func() error{
		func() error { return until(`isSecureContext && document.querySelector('#login .modal').offsetParent`) },
		func() error { return run(login) },
		func() error { return until(`document.querySelector('#login-error').textContent.includes('Sai')`) },
		func() error { return shot("1-login") },
		func() error {
			s.Set("token", 200, strings.ReplaceAll(`{"token":"T","user_display_name":"Người chơi thử"}`, "T", mockserver.Token))
			return run(login)
		},
		func() error { return until(`document.querySelectorAll('.game-card').length === 3`) },
		func() error { return shot("2-my-games") },
		func() error { return run(`document.querySelector('.play-btn').click()`) },
		func() error { return until(`document.querySelector('#warn .modal').offsetParent`) },
		func() error { return shot("3-save-warning") },
		func() error { return run(`document.querySelector('#warn-cancel').click()`) },
		func() error { return until(`!document.querySelector('#warn .modal').offsetParent`) },
		func() error {
			for _, c := range s.Calls() {
				if c.Path == "play-request" {
					return errors.New("a play was requested without the user's agreement")
				}
			}
			return run(`document.querySelector('.play-btn').click(); document.querySelector('#warn-ok').click()`)
		},
		func() error { return until(`document.querySelector('#btn-stop').offsetParent && ` + toast) },
		func() error { return shot("4-play") },
	} {
		if err := step(); err != nil {
			return err
		}
	}
	return nil // quits with the session running, which has to unlock it
}
