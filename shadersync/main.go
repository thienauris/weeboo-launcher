// ShaderSync saves and restores the GPU driver and GTA V shader caches of a
// rented cloud gaming PC through the launcher's R2 bucket, so GTA V does not
// compile its shaders again every session. Pure Go and Win32: it never starts
// a shell.
package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"golang.org/x/sys/windows"
)

const version = "1.0.1"

func init() { runtime.LockOSThread() } // the window lives on the main thread

func main() {
	if _, err := windows.CreateMutex(nil, false, u16("Local\\ShaderSync-single-instance")); err == windows.ERROR_ALREADY_EXISTS {
		FocusExisting()
		return
	}
	getEnv := RealEnv
	testRoot := os.Getenv("SHADERSYNC_TEST_ROOT") // fake cache folders and a _test key, for trying the exe safely
	if testRoot != "" {
		getEnv = func() Env {
			return Env{LocalAppData: filepath.Join(testRoot, "Local"), Documents: filepath.Join(testRoot, "Docs"), SteamLibs: []string{filepath.Join(testRoot, "Steam")}}
		}
	}
	env := getEnv()
	dataDir := filepath.Join(env.LocalAppData, "ShaderSync")
	log := OpenLogger(dataDir)
	log.Logf("ShaderSync %s starting", version)

	ui := &UI{}
	eng := &Engine{
		Store:       R2{},
		Env:         getEnv,
		StateDir:    dataDir,
		TempDir:     os.TempDir(),
		Logf:        log.Logf,
		GameRunning: RunningGame,
	}
	eng.Report = func(text string) {
		log.Logf("%s", strings.ReplaceAll(strings.TrimSpace(text), "\r\n", "\r\n    "))
		ui.Set(func(u *UI) { u.details = text })
	}
	eng.Progress = func(phase string, done, total int64) {
		ui.Set(func(u *UI) {
			if total > 0 {
				u.prog = int(done * 1000 / total)
				u.progText = fmt.Sprintf("%s: %s of %s (%d%%)", phase, humanBytes(done), humanBytes(total), done*100/total)
			} else {
				u.progText = phase + "..."
			}
		})
	}

	gpu, err := DetectGPU()
	if err != nil {
		log.Logf("GPU detection failed: %v", err)
		ui.gpuText, ui.status = "GPU: unknown", "Could not read the GPU driver from the registry, so the cache cannot be matched. "+err.Error()
	} else {
		eng.Key = CacheKey(gpu)
		if testRoot != "" {
			eng.Key = "_test-" + eng.Key
		}
		ui.ready = true
		ui.gpuText = fmt.Sprintf("%s  |  driver %s", gpu.Name, gpu.Driver)
		log.Logf("GPU %q driver %s (Windows %s), key %s", gpu.Name, gpu.Driver, gpu.WinVer, eng.Key)
	}
	for _, s := range Sources(env) {
		log.Logf("cache folder %-30s %s", s.Token, s.Dir)
	}

	app := &App{ui: ui, eng: eng, log: log}
	ui.OnCommand = app.command
	_, gameRunning := RunningGame()
	if err := ui.Create(!gameRunning); err != nil {
		log.Logf("window: %v", err)
		return
	}
	if ui.ready {
		go app.startup()
	}
	ui.Run()
	log.Logf("quit")
}

// App ties the engine to the window and the game watcher.
type App struct {
	ui  *UI
	eng *Engine
	log *Logger
}

func (a *App) command(id int) {
	switch id {
	case idRestore:
		go a.run("Restore", a.eng.Restore, true)
	case idBackup:
		go a.run("Backup", func() (string, error) { return a.eng.Backup(true) }, true)
	case idLog:
		if err := windows.ShellExecute(windows.Handle(a.ui.hwnd), u16("open"), u16(a.log.Path), nil, nil, swShowNormal); err != nil {
			a.ui.SetStatus("Could not open the log (" + err.Error() + "). It is at " + a.log.Path)
		}
	}
}

// run does one restore or backup, showing progress and the result.
func (a *App) run(what string, fn func() (string, error), notify bool) (string, error) {
	a.ui.Set(func(u *UI) { u.busy, u.status, u.prog, u.progText = true, what+" in progress...", 0, "" })
	msg, err := fn()
	a.ui.Set(func(u *UI) {
		u.busy, u.prog, u.progText = false, 0, ""
		var gr *GameRunningError
		if errors.As(err, &gr) {
			u.status = err.Error() // "Close GTA V first, then Restore (...)"
		} else if err != nil {
			u.status = what + " failed: " + err.Error()
		} else {
			u.status = msg
		}
	})
	if err != nil {
		a.log.Logf("%s failed: %v", what, err)
		if notify && err != ErrBusy {
			a.ui.Notify("ShaderSync: "+what+" failed", err.Error(), true)
		}
	} else if notify {
		a.ui.Notify("ShaderSync", msg, false)
	}
	return msg, err
}

// startup restores the cache, then watches GTA V and backs up after it exits.
func (a *App) startup() {
	if exe, running := RunningGame(); running {
		a.ui.SetStatus("Close GTA V first, then Restore. " + exe + " was already running, so the cache was not restored. It will be backed up after the game exits.")
		a.log.Logf("%s already running at start: restore skipped", exe)
	} else {
		a.run("Restore", a.eng.Restore, true)
	}
	a.watch()
}

func (a *App) watch() {
	seen := false
	for {
		time.Sleep(3 * time.Second)
		exe, running := RunningGame()
		switch {
		case running && !seen:
			seen = true
			a.log.Logf("%s started", exe)
			a.ui.SetStatus(exe + " is running. The shader cache will be backed up after the game exits.")
		case !running && seen:
			// the driver flushes its cache on exit; give it a moment, and make sure the
			// game did not just hand over from PlayGTAV.exe to GTA5.exe
			time.Sleep(20 * time.Second)
			if _, again := RunningGame(); again {
				continue
			}
			seen = false
			a.log.Logf("GTA V exited, backing up")
			a.run("Backup", func() (string, error) { return a.eng.Backup(false) }, true)
		}
	}
}
