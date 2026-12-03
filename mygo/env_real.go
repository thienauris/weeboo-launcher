//go:build !mock

package main

import (
	"cmp"
	"context"
	"log"
	"os"
	"path/filepath"

	"github.com/egoist/mygo"

	"weeboo-launcher/mygo/wcs"
)

func newEnvironment() environment {
	dir, err := mygo.App.Path(mygo.PathUserData)
	if err != nil {
		log.Print(err)
	}
	electron := filepath.Join(os.Getenv("APPDATA"), "Weeboo Launcher")
	s := readElectronSettings(filepath.Join(electron, "settings.json"))
	accountFile := filepath.Join(dir, "steam-account")
	last, _ := os.ReadFile(accountFile)
	return environment{
		urls: liveEndpoints, steam: realSteam{}, secrets: mygo.Secrets, settings: s, hwid: hwid(s, dir),
		store: func(ctx context.Context) wcs.Store { return wcs.R2{Ctx: ctx} }, web: wcs.FetchWeb, folders: wcs.SystemFolders(),
		other:       func() bool { return electronRunning(electron) },
		lastAccount: cmp.Or(string(last), text(s.LastSteamAccount)),
		openURL:     mygo.Shell.OpenExternal,
		keepAccount: func(a string) {
			if err := os.WriteFile(accountFile, []byte(a), 0o600); err != nil {
				log.Print(err)
			}
		},
	}
}
