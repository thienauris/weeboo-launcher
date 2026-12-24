package main

import (
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// DefaultGameExes are watched until the owner picks a game, lower case.
//   - GTA5.exe: GTA V Legacy (Steam 271590, Epic, Rockstar).
//   - GTA5_BE.exe: Legacy's BattlEye launcher (BattlEye was added to Legacy in Sept 2024).
//   - GTA5_Enhanced.exe, GTA5_Enhanced_BE.exe: GTA V Enhanced (Steam 3240220) and its BattlEye launcher.
//   - PlayGTAV.exe: the bootstrapper both editions start through.
var DefaultGameExes = []string{"gta5.exe", "gta5_be.exe", "gta5_enhanced.exe", "gta5_enhanced_be.exe", "playgtav.exe"}

var (
	gameMu   sync.RWMutex
	gameExes = DefaultGameExes
)

// SetGameExes changes the watched process names (nil restores the defaults).
func SetGameExes(names []string) {
	var list []string
	for _, n := range names {
		if n = strings.ToLower(strings.TrimSpace(filepath.Base(n))); n != "" && n != "." {
			list = append(list, n)
		}
	}
	if len(list) == 0 {
		list = DefaultGameExes
	}
	gameMu.Lock()
	gameExes = list
	gameMu.Unlock()
}

// GameExes returns the watched process names.
func GameExes() []string {
	gameMu.RLock()
	defer gameMu.RUnlock()
	return append([]string(nil), gameExes...)
}

// IsGameExe reports whether a process name is watched.
func IsGameExe(name string) bool {
	name = strings.ToLower(name)
	for _, g := range GameExes() {
		if name == g {
			return true
		}
	}
	return false
}

// RunningGame returns the name of a running watched process, if any.
func RunningGame() (string, bool) {
	for _, p := range processes() {
		if IsGameExe(p.name) {
			return p.name, true
		}
	}
	return "", false
}

type proc struct {
	pid  uint32
	name string
}

func processes() []proc {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil
	}
	defer windows.CloseHandle(snap)
	var out []proc
	var pe windows.ProcessEntry32
	pe.Size = uint32(unsafe.Sizeof(pe))
	for err = windows.Process32First(snap, &pe); err == nil; err = windows.Process32Next(snap, &pe) {
		out = append(out, proc{pe.ProcessID, windows.UTF16ToString(pe.ExeFile[:])})
	}
	return out
}

// RunningApp is a program with a visible window, for "choose from running programs".
type RunningApp struct {
	Name, Path, Title string
}

var (
	pEnumWindows              = user32.NewProc("EnumWindows")
	pIsWindowVisible          = user32.NewProc("IsWindowVisible")
	pGetWindowThreadProcessId = user32.NewProc("GetWindowThreadProcessId")
	pGetWindowTextW           = user32.NewProc("GetWindowTextW")
	pGetWindow                = user32.NewProc("GetWindow")
)

// RunningApps lists programs that show a top-level window, by name.
func RunningApps() []RunningApp {
	titles := map[uint32]string{}
	cb := windowsCallback(func(h uintptr) {
		if v, _, _ := pIsWindowVisible.Call(h); v == 0 {
			return
		}
		if owner, _, _ := pGetWindow.Call(h, 4); owner != 0 { // GW_OWNER: skip dialogs
			return
		}
		var buf [256]uint16
		n, _, _ := pGetWindowTextW.Call(h, uintptr(unsafe.Pointer(&buf[0])), 256)
		if n == 0 {
			return
		}
		var pid uint32
		pGetWindowThreadProcessId.Call(h, uintptr(unsafe.Pointer(&pid)))
		if _, ok := titles[pid]; !ok {
			titles[pid] = windows.UTF16ToString(buf[:n])
		}
	})
	pEnumWindows.Call(cb, 0)
	self := uint32(windows.GetCurrentProcessId())
	seen := map[string]bool{}
	var out []RunningApp
	for _, p := range processes() {
		t, ok := titles[p.pid]
		low := strings.ToLower(p.name)
		if !ok || p.pid == self || seen[low] || low == "explorer.exe" || low == "applicationframehost.exe" || low == "textinputhost.exe" {
			continue
		}
		seen[low] = true
		out = append(out, RunningApp{Name: p.name, Path: processPath(p.pid), Title: t})
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	return out
}

func processPath(pid uint32) string {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return ""
	}
	defer windows.CloseHandle(h)
	var buf [windows.MAX_LONG_PATH]uint16
	n := uint32(len(buf))
	if windows.QueryFullProcessImageName(h, 0, &buf[0], &n) != nil {
		return ""
	}
	return windows.UTF16ToString(buf[:n])
}

var (
	enumMu sync.Mutex
	enumFn func(uintptr)
	enumCB uintptr
)

// windowsCallback returns one reusable EnumWindows callback (Go can only make a
// limited number of callbacks) that forwards to fn.
func windowsCallback(fn func(uintptr)) uintptr {
	enumMu.Lock()
	defer enumMu.Unlock()
	enumFn = fn
	if enumCB == 0 {
		enumCB = newCallback(func(h, _ uintptr) uintptr { enumFn(h); return 1 })
	}
	return enumCB
}

var newCallback = syscall.NewCallback
