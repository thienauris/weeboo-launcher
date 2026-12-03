package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"strings"
)

// electronSettings is what the trial reads of the Electron launcher's
// settings.json. It never writes that file.
type electronSettings struct {
	Hwid      any       `json:"hwid"`
	AutoLogin autoLogin `json:"autoLogin"`

	HiddenApps       []string `json:"hiddenApps"`
	LastSteamAccount any      `json:"lastSteamAccount"`
}

type autoLogin struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

func readElectronSettings(path string) (s electronSettings) {
	b, err := os.ReadFile(path)
	if err != nil {
		return s
	}
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.UseNumber()
	if err := dec.Decode(&s); err != nil {
		log.Printf("settings.json: %v", err)
	}
	return s
}

// hwid is getHwid() of main.js. A machine the Electron launcher never ran on
// has no id yet: the trial then makes its own and keeps it in dir.
func hwid(s electronSettings, dir string) string {
	id := text(s.Hwid)
	if id == "" {
		file := filepath.Join(dir, "hwid")
		b, _ := os.ReadFile(file)
		id = string(b)
		if id == "" {
			raw := make([]byte, 16)
			rand.Read(raw)
			id = hex.EncodeToString(raw)
			if err := os.WriteFile(file, []byte(id), 0o600); err != nil {
				log.Printf("hwid: %v", err)
			}
		}
	}
	sum := sha256.Sum256([]byte(id))
	return hex.EncodeToString(sum[:])[:32]
}
