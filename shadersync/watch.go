package main

import (
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// GameExes are the GTA V processes, lower case.
//   - GTA5.exe: GTA V Legacy (Steam 271590, Epic, Rockstar).
//   - GTA5_BE.exe: Legacy's BattlEye launcher (BattlEye was added to Legacy in Sept 2024).
//   - GTA5_Enhanced.exe, GTA5_Enhanced_BE.exe: GTA V Enhanced (Steam 3240220) and its BattlEye launcher.
//   - PlayGTAV.exe: the bootstrapper both editions start through.
var GameExes = []string{"gta5.exe", "gta5_be.exe", "gta5_enhanced.exe", "gta5_enhanced_be.exe", "playgtav.exe"}

// IsGameExe reports whether a process name is one of GameExes.
func IsGameExe(name string) bool {
	name = strings.ToLower(name)
	for _, g := range GameExes {
		if name == g {
			return true
		}
	}
	return false
}

// RunningGame returns the name of a running GTA V process, if any.
func RunningGame() (string, bool) {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return "", false
	}
	defer windows.CloseHandle(snap)
	var pe windows.ProcessEntry32
	pe.Size = uint32(unsafe.Sizeof(pe))
	for err = windows.Process32First(snap, &pe); err == nil; err = windows.Process32Next(snap, &pe) {
		if name := windows.UTF16ToString(pe.ExeFile[:]); IsGameExe(name) {
			return name, true
		}
	}
	return "", false
}
