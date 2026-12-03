//go:build !mock

package main

import (
	"log"
	"os"
	"path/filepath"

	"github.com/egoist/mygo"
)

func newEnvironment() environment {
	dir, err := mygo.App.Path(mygo.PathUserData)
	if err != nil {
		log.Print(err)
	}
	s := readElectronSettings(filepath.Join(os.Getenv("APPDATA"), "Weeboo Launcher", "settings.json"))
	return environment{urls: liveEndpoints, steam: realSteam{}, secrets: mygo.Secrets, settings: s, hwid: hwid(s, dir)}
}
