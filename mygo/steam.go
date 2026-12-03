package main

import (
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// steam is what the launcher does to Steam on the machine.
type steam interface {
	FindExe() string // "" when Steam is not installed
	Kill()
	SetAutoLogin(username string)
	Launch(exe string, args []string) error
}

// realSteam is the Steam control of main.js.
type realSteam struct{}

const steamKey = `Software\Valve\Steam`

func (realSteam) FindExe() string {
	read := func(root registry.Key, path, name string) string {
		k, err := registry.OpenKey(root, path, registry.QUERY_VALUE)
		if err != nil {
			return ""
		}
		defer k.Close()
		v, _, _ := k.GetStringValue(name)
		return v
	}
	for _, dir := range []string{
		read(registry.LOCAL_MACHINE, `SOFTWARE\WOW6432Node\Valve\Steam`, "InstallPath"),
		strings.ReplaceAll(read(registry.CURRENT_USER, steamKey, "SteamPath"), "/", `\`),
		`C:\Program Files (x86)\Steam`,
	} {
		if dir == "" {
			continue
		}
		exe := filepath.Join(dir, "steam.exe")
		if _, err := os.Stat(exe); err == nil {
			return exe
		}
	}
	return ""
}

func (realSteam) Kill() {
	cmd := exec.Command("taskkill", "/IM", "steam.exe", "/T", "/F")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	_ = cmd.Run() // fails when Steam is not running
}

func (realSteam) SetAutoLogin(username string) {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, steamKey, registry.SET_VALUE)
	if err != nil {
		log.Printf("steam registry: %v", err)
		return
	}
	defer k.Close()
	if err := k.SetStringValue("AutoLoginUser", username); err != nil {
		log.Printf("steam registry: %v", err)
	}
	if err := k.SetDWordValue("RememberPassword", 1); err != nil {
		log.Printf("steam registry: %v", err)
	}
}

func (realSteam) Launch(exe string, args []string) error {
	cmd := exec.Command(exe, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.DETACHED_PROCESS | windows.CREATE_NEW_PROCESS_GROUP}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}
