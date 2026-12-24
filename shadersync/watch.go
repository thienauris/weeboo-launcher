package main

import (
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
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
	var t GameTracker
	return t.Scan(processes(), nil, processPath)
}

type proc struct {
	pid, ppid uint32
	name      string
}

// GameTracker finds the game's processes: a watched exe, every process one
// of them started (directly or further down, kept after its parent exits),
// and every process whose exe lies under one of the game folders. Vodka's
// launcher restarts itself and starts vodka.exe for short jobs, and the game
// may run as a child, so the exe name alone is not enough.
type GameTracker struct {
	// Created gives a process's creation time, zero if unknown; nil for none.
	Created func(pid uint32) time.Time

	mu      sync.Mutex
	pids    map[uint32]string // the game's processes seen last time
	created map[uint32]time.Time
	started time.Time
}

// Started is the creation time of the earliest game process found by the
// last Scan, zero if none or unknown.
func (t *GameTracker) Started() time.Time {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.started
}

// Scan updates the tracker from a process list and returns one game process
// name. pathOf gives a process's exe path; it is asked only when dirs are given.
func (t *GameTracker) Scan(ps []proc, dirs []string, pathOf func(uint32) string) (string, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	set := map[uint32]string{}
	first := ""
	add := func(p proc) {
		if _, ok := set[p.pid]; !ok {
			set[p.pid] = p.name
			if first == "" {
				first = p.name
			}
		}
	}
	for _, p := range ps {
		if IsGameExe(p.name) {
			add(p)
		}
	}
	for _, p := range ps { // still alive from last time (same pid and name)
		if n, ok := t.pids[p.pid]; ok && strings.EqualFold(n, p.name) {
			add(p)
		}
	}
	var clean []string
	for _, d := range dirs {
		if d = strings.TrimSpace(d); d != "" {
			clean = append(clean, filepath.Clean(d))
		}
	}
	if len(clean) > 0 {
		for _, p := range ps {
			if _, ok := set[p.pid]; ok || p.pid <= 4 {
				continue
			}
			if path := pathOf(p.pid); path != "" {
				for _, d := range clean {
					if insideDir(path, d) {
						add(p)
						break
					}
				}
			}
		}
	}
	for grew := true; grew; { // children, grandchildren...
		grew = false
		for _, p := range ps {
			if _, in := set[p.pid]; in || p.pid == p.ppid {
				continue
			}
			if _, parent := set[p.ppid]; parent {
				add(p)
				grew = true
			}
		}
	}
	t.started = time.Time{}
	if t.Created != nil {
		known := map[uint32]time.Time{}
		for pid, name := range set {
			c, ok := t.created[pid]
			if !ok || !strings.EqualFold(t.pids[pid], name) { // new, or the pid was reused
				c = t.Created(pid)
			}
			known[pid] = c
			if !c.IsZero() && (t.started.IsZero() || c.Before(t.started)) {
				t.started = c
			}
		}
		t.created = known
	}
	t.pids = set
	return first, first != ""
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
		out = append(out, proc{pe.ProcessID, pe.ParentProcessID, windows.UTF16ToString(pe.ExeFile[:])})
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

// processCreated is a process's creation time, zero if it cannot be read.
func processCreated(pid uint32) time.Time {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return time.Time{}
	}
	defer windows.CloseHandle(h)
	var c, e, k, u windows.Filetime
	if windows.GetProcessTimes(h, &c, &e, &k, &u) != nil || c.Nanoseconds() <= 0 {
		return time.Time{}
	}
	return time.Unix(0, c.Nanoseconds())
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

// Session turns game-running samples into game sessions. A session ends once
// every game process has been gone for Quiet. One shorter than MinPlay (a
// probe or a restart of Vodka's launcher) is not a game session, but only
// when ShaderSync saw it start: a game already running at the first sample
// always counts. The length runs from the creation time of the earliest game
// process, not from when ShaderSync first saw it.
type Session struct {
	Quiet, MinPlay time.Duration
	ticked         bool
	active         bool
	closing        bool
	pre            bool // already running at the first sample
	name           string
	start, last    time.Time
}

// SessionEvent is what a sample changed.
type SessionEvent int

const (
	SessionNone    SessionEvent = iota
	SessionStarted              // a game process appeared
	SessionClosing              // all game processes just went away; waiting Quiet
	SessionEnded                // gone for Quiet after a real session: back up now
	SessionShort                // gone for Quiet, but it ran less than MinPlay
)

// Tick takes one sample. started is the creation time of the earliest game
// process running now, zero if unknown.
func (s *Session) Tick(running bool, name string, started, now time.Time) SessionEvent {
	first := !s.ticked
	s.ticked = true
	ev := s.tick(running, name, first, now)
	if running && s.active && !started.IsZero() && started.Before(s.start) {
		s.start = started
	}
	return ev
}

func (s *Session) tick(running bool, name string, first bool, now time.Time) SessionEvent {
	switch {
	case running && !s.active:
		s.active, s.closing, s.pre, s.name, s.start, s.last = true, false, first, name, now, now
		return SessionStarted
	case running:
		s.last, s.closing = now, false
		return SessionNone
	case !s.active:
		return SessionNone
	case now.Sub(s.last) < s.Quiet:
		if !s.closing {
			s.closing = true
			return SessionClosing
		}
		return SessionNone
	}
	s.active, s.closing = false, false
	if !s.pre && s.last.Sub(s.start) < s.MinPlay {
		return SessionShort
	}
	return SessionEnded
}

// Name is the game process the session started with.
func (s *Session) Name() string { return s.name }

// Played is how long the game ran, from the earliest game process's creation
// (or first sample) to the last sample seen running.
func (s *Session) Played() time.Duration { return s.last.Sub(s.start) }

// LastSeen is when a game process was last seen.
func (s *Session) LastSeen() time.Time { return s.last }

// Started is when the session's earliest game process started.
func (s *Session) Started() time.Time { return s.start }

// WasRunning reports whether the game was already running when ShaderSync started watching.
func (s *Session) WasRunning() bool { return s.pre }

// launcherNames are the Vodka launcher's exe names (Tauri app "VODKA").
var launcherNames = []string{"vodka-launcher.exe", "vodka launcher.exe"}

// LauncherRunning reports a running Vodka launcher, which keeps its settings
// in memory and would write over restored ones.
func LauncherRunning(ps []proc) (string, bool) {
	for _, p := range ps {
		if containsFold(launcherNames, p.name) {
			return p.name, true
		}
	}
	return "", false
}
