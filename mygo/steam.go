package main

import (
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"weeboo-launcher/mygo/wcs"
)

// steam is what the launcher does to Steam on the machine.
type steam interface {
	wcs.Steam
	FindExe() string // "" when Steam is not installed
	Kill()
	SetAutoLogin(username string)
	AutoLogin() string
	ClearActiveUser()
	Launch(exe string, args []string) error
}

// realSteam is the Steam control of main.js and wcs.js.
type realSteam struct{}

const steamKey = `Software\Valve\Steam`

func readString(root registry.Key, path, name string) string {
	k, err := registry.OpenKey(root, path, registry.QUERY_VALUE)
	if err != nil {
		return ""
	}
	defer k.Close()
	v, _, _ := k.GetStringValue(name)
	return v
}

func readInt(path, name string) uint64 {
	k, err := registry.OpenKey(registry.CURRENT_USER, path, registry.QUERY_VALUE)
	if err != nil {
		return 0
	}
	defer k.Close()
	v, _, _ := k.GetIntegerValue(name)
	return v
}

func installPath() string {
	return readString(registry.LOCAL_MACHINE, `SOFTWARE\WOW6432Node\Valve\Steam`, "InstallPath")
}

func steamPath() string {
	return strings.ReplaceAll(readString(registry.CURRENT_USER, steamKey, "SteamPath"), "/", `\`)
}

func (realSteam) FindExe() string {
	for _, dir := range []string{installPath(), steamPath(), `C:\Program Files (x86)\Steam`} {
		exe := filepath.Join(dir, "steam.exe")
		if _, err := os.Stat(exe); dir != "" && err == nil {
			return exe
		}
	}
	return ""
}

func (realSteam) Roots() (out []string) {
	for _, dir := range []string{steamPath(), installPath()} {
		if dir != "" {
			out = append(out, dir)
		}
	}
	for c := 'C'; c <= 'Z'; c++ { // rented machines keep it in odd places
		for _, dir := range []string{`Games\Steams`, `Games\Steam`, `Steams`, `Steam`, `Program Files (x86)\Steam`} {
			out = append(out, string(c)+`:\`+dir)
		}
	}
	return out
}

func (realSteam) Running() bool {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return true // never write to a save on a guess
	}
	defer windows.CloseHandle(snap)
	p := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
	for err = windows.Process32First(snap, &p); err == nil; err = windows.Process32Next(snap, &p) {
		if strings.EqualFold(windows.UTF16ToString(p.ExeFile[:]), "steam.exe") {
			return true
		}
	}
	return false
}

func (realSteam) ActiveUser() string {
	if u := readInt(steamKey+`\ActiveProcess`, "ActiveUser"); u != 0 {
		return strconv.FormatUint(u, 10)
	}
	return ""
}

func (realSteam) RunningApps() (out []string) {
	k, err := registry.OpenKey(registry.CURRENT_USER, steamKey+`\Apps`, registry.ENUMERATE_SUB_KEYS)
	if err != nil {
		return nil
	}
	defer k.Close()
	ids, _ := k.ReadSubKeyNames(-1)
	for _, id := range ids {
		if readInt(steamKey+`\Apps\`+id, "Running") == 1 {
			out = append(out, id)
		}
	}
	return out
}

func (realSteam) Kill() {
	cmd := exec.Command("taskkill", "/IM", "steam.exe", "/T", "/F")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	_ = cmd.Run() // fails when Steam is not running
}

func setValue(path string, set func(registry.Key) error) {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, path, registry.SET_VALUE)
	if err == nil {
		err = set(k)
		k.Close()
	}
	if err != nil {
		log.Printf("steam registry: %v", err)
	}
}

func (realSteam) SetAutoLogin(username string) {
	setValue(steamKey, func(k registry.Key) error { return k.SetStringValue("AutoLoginUser", username) })
	setValue(steamKey, func(k registry.Key) error { return k.SetDWordValue("RememberPassword", 1) })
}

func (realSteam) AutoLogin() string {
	return readString(registry.CURRENT_USER, steamKey, "AutoLoginUser")
}

func (realSteam) ClearActiveUser() {
	setValue(steamKey+`\ActiveProcess`, func(k registry.Key) error { return k.SetDWordValue("ActiveUser", 0) })
}

func (realSteam) Launch(exe string, args []string) error {
	cmd := exec.Command(exe, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.DETACHED_PROCESS | windows.CREATE_NEW_PROCESS_GROUP}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

/* ---------- the Electron launcher ---------- */

var procFindWindowEx = windows.NewLazySystemDLL("user32.dll").NewProc("FindWindowExW")

// electronRunning tells whether the Electron launcher runs. Its single-instance
// lock is a message window named after its data folder, whatever its exe is called.
func electronRunning(userData string) bool {
	class, _ := windows.UTF16PtrFromString("Chrome_MessageWindow")
	title, err := windows.UTF16PtrFromString(userData)
	if err != nil {
		return false
	}
	const messageOnly = ^uintptr(2) // HWND_MESSAGE
	h, _, _ := procFindWindowEx.Call(messageOnly, 0, uintptr(unsafe.Pointer(class)), uintptr(unsafe.Pointer(title)))
	return h != 0
}
