// ShaderSync saves and restores GPU driver and game shader caches of a rented
// cloud gaming PC through the launcher's R2 bucket, so the game does not compile
// its shaders again every session. Pure Go and Win32: it never starts a shell.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/windows"
)

const version = "1.0.10"

func init() { runtime.LockOSThread() } // the window lives on the main thread

func main() {
	if _, err := windows.CreateMutex(nil, false, u16("Local\\ShaderSync-single-instance")); err == windows.ERROR_ALREADY_EXISTS {
		FocusExisting()
		return
	}
	getEnv := RealEnv
	testRoot := os.Getenv("SHADERSYNC_TEST_ROOT") // fake folders and _test keys, for trying the exe safely
	if testRoot != "" {
		getEnv = func() Env {
			j := func(p string) string { return filepath.Join(testRoot, p) }
			return Env{LocalAppData: j("Local"), Documents: j("Docs"), SteamLibs: []string{j("Steam")}, AppData: j("Roaming"),
				LocalLow: j("LocalLow"), SavedGames: j("SavedGames"), ProgramData: j("ProgramData"), UserProfile: testRoot}
		}
	}
	env := getEnv()
	dataDir := filepath.Join(env.LocalAppData, "ShaderSync")
	log := OpenLogger(dataDir)
	log.Logf("ShaderSync %s starting", version)

	ui := &UI{}
	app := &App{ui: ui, log: log, env: getEnv, store: R2{}, cfgPath: ConfigPath(dataDir), cfgKey: ConfigKey, getenv: os.Getenv}
	if testRoot != "" {
		app.keyPrefix = "_test-"
		app.cfgKey = Prefix + "_test-config.json"
		app.cfgPath = filepath.Join(testRoot, "ShaderSync.json")
	}
	app.games.Created = processCreated
	app.eng = &Engine{
		Store:       app.store,
		Env:         getEnv,
		StateDir:    dataDir,
		TempDir:     os.TempDir(),
		Logf:        log.Logf,
		GameRunning: app.gameRunning,
		Folders:     app.folders,
		Profile:     app.profile,
		SettingsKey: Prefix + app.keyPrefix + "vodka-settings.json",
		LauncherRunning: func() (string, bool) {
			return LauncherRunning(processes())
		},
	}
	app.eng.VodkaSettings = app.settingsTarget
	app.eng.SavesKey = app.keyPrefix + "saves/" + VodkaTitleDir
	app.eng.OnParts = func(p map[string]PartStatus) { ui.Set(func(u *UI) { u.parts = partLines(p) }) }
	ui.parts = partLines(app.eng.Parts())
	app.eng.Report = func(text string) {
		log.Logf("%s", strings.ReplaceAll(strings.TrimSpace(text), "\r\n", "\r\n    "))
		ui.Set(func(u *UI) { u.details = text })
	}
	var meter Meter
	var meterMu sync.Mutex
	app.eng.Progress = func(phase string, done, total int64) {
		meterMu.Lock()
		text := meter.Text(phase, done, total, time.Now())
		meterMu.Unlock()
		ui.Set(func(u *UI) {
			if total > 0 {
				u.prog = int(done * 1000 / total)
				u.progText = text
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
		app.gpu, app.gpuOK = gpu, true
		ui.gpuText = fmt.Sprintf("%s  |  driver %s", gpu.Name, gpu.Driver)
		ui.status = "Loading settings..."
		log.Logf("GPU %q driver %s (Windows %s)", gpu.Name, gpu.Driver, gpu.WinVer)
	}
	ui.gameText = "Game: " + strings.Join(GameExes(), ", ")

	ui.OnCommand = app.command
	ui.find.OnCommand = app.findCommand
	_, gameRunning := RunningGame()
	if err := ui.Create(!gameRunning); err != nil {
		log.Logf("window: %v", err)
		return
	}
	if app.gpuOK {
		go app.startup()
	}
	ui.Run()
	log.Logf("quit")
}

// App ties the engine, the settings and the window together.
type App struct {
	ui        *UI
	eng       *Engine
	log       *Logger
	env       func() Env
	store     Store
	gpu       GPU
	gpuOK     bool
	keyPrefix string // "_test-" in test mode

	cfgMu       sync.Mutex
	cfg         Config
	vodka       VodkaInfo
	vodkaActive bool
	getenv      func(string) string
	cfgPath     string
	cfgKey      string
	scanMu      sync.Mutex
	games       GameTracker
	gameDirs    []string // folders whose processes count as the game
}

// gameRunning reports a running game process (see GameTracker).
func (a *App) gameRunning() (string, bool) {
	a.cfgMu.Lock()
	dirs := append([]string(nil), a.gameDirs...)
	a.cfgMu.Unlock()
	return a.games.Scan(processes(), dirs, processPath)
}

func (a *App) config() Config {
	a.cfgMu.Lock()
	defer a.cfgMu.Unlock()
	c := a.cfg
	c.Folders = append([]string(nil), a.cfg.Folders...)
	c.GameExes = append([]string(nil), a.cfg.GameExes...)
	return c
}

func (a *App) folders() []string { return a.config().Folders }

// profile is the Vodka cache when the Vodka profile is on.
func (a *App) profile() []Source {
	a.cfgMu.Lock()
	defer a.cfgMu.Unlock()
	if !a.vodkaActive || a.vodka.CacheDir == "" {
		return nil
	}
	return []Source{a.vodka.Source(bigSize(a.vodka.CacheDir) < VodkaBigLimit)}
}

// partLines are the window's lines for the shader cache, settings and saves.
func partLines(p map[string]PartStatus) [3]string {
	var out [3]string
	for i, n := range PartNames {
		out[i] = p[n].Line(n)
	}
	return out
}

// settingsTarget is where the Vodka launcher keeps its settings here.
func (a *App) settingsTarget() (SettingsTarget, bool) {
	a.cfgMu.Lock()
	v, active := a.vodka, a.vodkaActive
	a.cfgMu.Unlock()
	if !active {
		return SettingsTarget{}, false
	}
	cfg := v.LauncherConfig
	if cfg == "" {
		env := a.env()
		if env.AppData == "" {
			return SettingsTarget{}, false
		}
		cfg = filepath.Join(env.AppData, VodkaAppID, "launcher-config.json")
	}
	return SettingsTarget{Config: cfg, DataDir: v.DataDir, CacheDir: v.CacheDir}, true
}

// restore restores the Vodka settings and the cache, then reads the restored
// launcher settings again (game folder, data folder).
func (a *App) restore() (string, error) {
	msg, err := a.eng.Restore()
	if a.eng.SettingsChanged() {
		a.applyConfig()
	}
	return msg, err
}

// bigSize is the size of the cache's dstorage folder (VodkaBigSubs).
func bigSize(cache string) int64 {
	var n int64
	for _, b := range VodkaBigSubs {
		n += measure(filepath.Join(cache, b)).Size
	}
	return n
}

// loadConfig takes the newer of the file next to the exe and the bucket copy.
func (a *App) loadConfig() {
	local, lok := LoadConfigFile(a.cfgPath)
	var remote Config
	rok := false
	if tmp, err := os.MkdirTemp("", "shadersync-cfg-"); err == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		store := a.store
		if r, ok := store.(R2); ok {
			r.Ctx = ctx
			store = r
		}
		p := filepath.Join(tmp, "config.json")
		if err := store.Get(a.cfgKey, p, 0, nil); err == nil {
			remote, rok = LoadConfigFile(p)
		} else if err != ErrNotFound {
			a.log.Logf("could not read the settings from the cloud: %v", err)
		}
		cancel()
		os.RemoveAll(tmp)
	}
	c, ok := Newer(local, lok, remote, rok)
	if ok {
		a.log.Logf("settings: %d extra folders, game %v (local %v, cloud %v)", len(c.Folders), c.Exes(), lok, rok)
	}
	a.cfgMu.Lock()
	a.cfg = c
	a.cfgMu.Unlock()
}

// saveConfig writes the settings next to the exe and to the bucket.
func (a *App) saveConfig() {
	a.cfgMu.Lock()
	a.cfg.UpdatedAt = nowStamp()
	c := a.cfg
	a.cfgMu.Unlock()
	if err := SaveConfigFile(a.cfgPath, c); err != nil {
		a.log.Logf("could not save %s: %v", a.cfgPath, err)
	}
	tmp, err := os.MkdirTemp("", "shadersync-cfg-")
	if err != nil {
		return
	}
	defer os.RemoveAll(tmp)
	p := filepath.Join(tmp, "config.json")
	if SaveConfigFile(p, c) == nil {
		if err := a.store.Put(a.cfgKey, p, nil); err != nil {
			a.log.Logf("could not save the settings to the cloud: %v", err)
			a.ui.SetStatus("Settings saved on this PC, but not to the cloud: " + err.Error())
			return
		}
	}
	a.log.Logf("settings saved (%s and the cloud)", a.cfgPath)
}

// applyConfig sets the watched game, the Vodka profile and the cache key from
// the settings.
func (a *App) applyConfig() {
	c := a.config()
	env := a.env()
	var dirs []string
	if p := env.Expand(c.GamePath); p != "" {
		dirs = append(dirs, filepath.Dir(p))
	}
	if p := env.Expand(c.GameFolder); p != "" {
		dirs = append(dirs, p)
	}
	if p := env.Expand(c.VodkaExe); p != "" {
		dirs = append(dirs, filepath.Dir(p))
	}
	v := FindVodka(env, a.getenv, dirs)
	if v.Version == "" && c.VodkaVersion != "" && !c.VodkaOff {
		switch {
		case v.Exe == "" || !fileExists(v.Exe):
			v.Version, v.VersionFrom = c.VodkaVersion, "the last PC (vodka.exe not found here yet)"
		case v.Build != "" && v.Build == c.VodkaBuild:
			v.Version, v.VersionFrom = c.VodkaVersion, "the last PC (same vodka.exe build)"
		}
	}
	remembered := c.VodkaCache
	if remembered == "" && c.VodkaCacheBeside { // 1.0.3 settings
		remembered = `%VODKA%\cache`
	}
	v.UseRemembered(env, remembered)
	active := !c.VodkaOff && (v.Exe != "" || c.VodkaSeen || strings.TrimSpace(a.getenv("LARP_CACHE_DIR")) != "")
	exes := c.Exes()
	if active && !containsFold(exes, "vodka.exe") {
		exes = append(exes, "vodka.exe") // the game process, also when the launcher was picked
	}
	SetGameExes(exes)
	a.cfgMu.Lock()
	a.vodka, a.vodkaActive = v, active
	save := v.Exe != "" && !a.cfg.VodkaSeen
	if save {
		a.cfg.VodkaSeen = true
	}
	a.gameDirs = nil
	if v.GameDir != "" {
		if p := env.Portable(v.GameDir); !strings.EqualFold(p, a.cfg.VodkaGameDir) {
			a.cfg.VodkaGameDir = p
			save = true
		}
	}
	if g := env.Expand(a.cfg.VodkaGameDir); active && g != "" {
		a.gameDirs = append(a.gameDirs, g)
	}
	if p := env.Portable(v.Exe); v.Exe != "" && fileExists(v.Exe) && !strings.EqualFold(p, a.cfg.VodkaExe) {
		a.cfg.VodkaExe = p
		save = true
	}
	if v.Version != "" && v.VersionFrom != "" && !strings.HasPrefix(v.VersionFrom, "the last PC") && (v.Version != a.cfg.VodkaVersion || v.Build != a.cfg.VodkaBuild) {
		a.cfg.VodkaVersion, a.cfg.VodkaBuild = v.Version, v.Build
		save = true
	}
	if p := v.PortableCache(env); active && p != "" && v.CacheHow != RememberHow && !strings.HasSuffix(v.CacheHow, "not created yet") && !strings.EqualFold(p, a.cfg.VodkaCache) {
		a.cfg.VodkaCache = p // so the next rental restores it to the same place
		save = true
	}
	a.cfgMu.Unlock()

	tag := v.Version
	if tag == "" && active && v.Build != "" {
		tag = "build-" + shortBuild(v.Build) // no version anywhere: the build still separates caches
	}
	key := a.keyPrefix + CacheKeyVodka(a.gpu, tag)
	fallback := ""
	if tag != "" {
		fallback = a.keyPrefix + CacheKey(a.gpu)
	}
	a.eng.SetKeys(key, fallback)
	game := "Game: " + strings.Join(GameExes(), ", ")
	if v.Version != "" {
		game += "  |  Vodka " + v.Version
		a.log.Logf("Vodka %s (from %s)", v.Version, v.VersionFrom)
	} else if active && v.Build != "" {
		game += "  |  Vodka build " + shortBuild(v.Build) + " (version not found)"
	} else if active {
		game += "  |  Vodka version not found"
	}
	if v.Build != "" {
		a.log.Logf("Vodka build %s", v.Build)
	}
	a.log.Logf("cache key %s, watching %v", key, GameExes())
	var more []Source
	if active {
		more = append(more, v.Source(true))
		a.log.Logf("Vodka profile on: exe %q, cache %s (%s), data %s (not backed up unless ticked), launcher settings %q", v.Exe, v.CacheDir, v.CacheHow, v.DataDir, v.LauncherConfig)
	}
	for _, s := range AllSources(env, c.Folders, more...) {
		a.log.Logf("cache folder %-30s %s", s.Token, s.Dir)
	}
	a.ui.Set(func(u *UI) {
		u.gameText, u.vodkaText, u.vodkaSubs = game, vodkaLine(v, active, c.VodkaOff, "measuring..."), ""
	})
	if active {
		go a.measureVodka()
	}
	if save {
		a.saveConfig()
	}
}

// measureVodka shows the Vodka cache's size and each subfolder's in the window.
func (a *App) measureVodka() {
	a.cfgMu.Lock()
	v, active := a.vodka, a.vodkaActive
	ticked := append([]string(nil), a.cfg.Folders...)
	a.cfgMu.Unlock()
	if !active {
		return
	}
	size, subsText := "not created yet", ""
	if dirExists(v.CacheDir) {
		m := measure(v.CacheDir)
		size = fmt.Sprintf("%s, %d files", humanBytes(m.Size), m.Files)
		subs := VodkaSubs(v.CacheDir)
		subsText = subsLine(subs, BigFits(subs), func(name string) bool {
			for _, f := range ticked {
				if insideDir(filepath.Join(v.CacheDir, name), a.env().Expand(f)) {
					return true
				}
			}
			return false
		})
		a.log.Logf("Vodka cache %s: %s", v.CacheDir, subsText)
	}
	a.ui.Set(func(u *UI) { u.vodkaText, u.vodkaSubs = vodkaLine(v, true, false, size), subsText })
}

// subsLine lists the cache's subfolders with their sizes and whether they
// are backed up.
func subsLine(subs []VodkaSub, bigFits bool, ticked func(string) bool) string {
	var in, out []string
	for _, s := range subs {
		t := s.Name + " " + humanBytes(s.Size)
		switch {
		case !s.Skip && (!s.Big || bigFits):
			in = append(in, t)
		case ticked(s.Name):
			in = append(in, t+" (ticked)")
		case s.Skip:
			out = append(out, t+" (Vodka rebuilds it)")
		default:
			out = append(out, t+" (over 2 GB)")
		}
	}
	if len(in)+len(out) == 0 {
		return "Empty"
	}
	line := "Backed up: " + strings.Join(in, ", ")
	if len(out) > 0 {
		line += "  |  Not backed up (tick in Find caches): " + strings.Join(out, ", ")
	}
	return line
}

// vodkaLine is the window's Vodka line, so the owner can check the cache path.
func vodkaLine(v VodkaInfo, active, off bool, size string) string {
	switch {
	case off:
		return "Vodka profile: off (Game... to turn it on)"
	case !active:
		return "Vodka: not found. Pick vodka.exe with Game... to back up its shader cache."
	}
	return fmt.Sprintf("Vodka cache: %s  |  %s  |  %s", v.CacheDir, size, v.CacheHow)
}

// shortBuild is the commit part of a build ID ("3c0e1f2a9b7d-20261220..." -> "3c0e1f2a9b7d").
func shortBuild(id string) string {
	if c, _, ok := strings.Cut(id, "-"); ok && c != "" {
		id = c
	}
	if len(id) > 16 {
		id = id[:16]
	}
	return id
}

func containsFold(list []string, s string) bool {
	for _, x := range list {
		if strings.EqualFold(x, s) {
			return true
		}
	}
	return false
}

func (a *App) command(id int) {
	switch id {
	case idRestore:
		go a.run("Restore", a.restore, true)
	case idBackup:
		go a.backup("Back up now pressed", true)
	case idLog:
		if err := windows.ShellExecute(windows.Handle(a.ui.hwnd), u16("open"), u16(a.log.Path), nil, nil, swShowNormal); err != nil {
			a.ui.SetStatus("Could not open the log (" + err.Error() + "). It is at " + a.log.Path)
		}
	case idGame:
		a.gameMenu()
	case idFind:
		a.ui.ShowFind()
		go a.scan()
	}
}

const (
	idGamePick     = 301
	idGameDefaults = 302
	idGameVodka    = 303
	idGameRunning  = 400
)

// gameMenu lets the owner pick the game exe or a running program. Window thread.
func (a *App) gameMenu() {
	apps := RunningApps()
	var running []MenuItem
	for i, p := range apps {
		if i >= 60 {
			break
		}
		title := p.Title
		if len(title) > 50 {
			title = title[:50] + "..."
		}
		running = append(running, MenuItem{ID: idGameRunning + i, Text: p.Name + "  -  " + strings.ReplaceAll(title, "&", "&&")})
	}
	if len(running) == 0 {
		running = []MenuItem{{ID: 1, Text: "(no programs with a window)", Disabled: true}}
	}
	cmd := a.ui.PopupMenu([]MenuItem{
		{ID: idGamePick, Text: "Pick the game exe..."},
		{Text: "Choose from running programs", Sub: running},
		{},
		{ID: idGameVodka, Text: vodkaToggleText(a.config().VodkaOff)},
		{ID: idGameDefaults, Text: "Use the GTA V defaults"},
	})
	env := a.env()
	switch {
	case cmd == idGamePick:
		p := a.ui.PickFile(a.ui.hwnd, "Pick the game exe (for example the Vodka or game launcher exe)")
		if p != "" {
			a.setGame(env.Portable(p), filepath.Base(p))
		}
	case cmd == idGameDefaults:
		a.setGame("", "")
	case cmd == idGameVodka:
		a.cfgMu.Lock()
		a.cfg.VodkaOff = !a.cfg.VodkaOff
		off := a.cfg.VodkaOff
		a.cfgMu.Unlock()
		go func() {
			a.applyConfig()
			a.saveConfig()
			if off {
				a.ui.SetStatus("Vodka profile off: the Vodka cache is no longer backed up.")
			} else {
				a.ui.SetStatus("Vodka profile on: the Vodka cache is backed up with the driver cache.")
			}
		}()
	case cmd >= idGameRunning && cmd < idGameRunning+len(apps):
		p := apps[cmd-idGameRunning]
		path := p.Path
		if path != "" {
			path = env.Portable(path)
		}
		a.setGame(path, p.Name)
	}
}

func vodkaToggleText(off bool) string {
	if off {
		return "Turn the Vodka profile on"
	}
	return "Turn the Vodka profile off"
}

func (a *App) setGame(portablePath, exe string) {
	a.cfgMu.Lock()
	a.cfg.GamePath = portablePath
	if exe == "" {
		a.cfg.GameExes = nil
	} else {
		a.cfg.GameExes = []string{strings.ToLower(exe)}
	}
	a.cfgMu.Unlock()
	go func() {
		a.applyConfig()
		a.saveConfig()
		a.ui.SetStatus("Now watching " + strings.Join(GameExes(), ", ") + ". The cache is backed up after it exits.")
	}()
}

// scan runs "Find caches" and fills its list.
func (a *App) scan() {
	if !a.scanMu.TryLock() {
		return
	}
	defer a.scanMu.Unlock()
	c := a.config()
	env := a.env()
	game := env.Expand(c.GameFolder)
	a.ui.SetFind(nil, "Scanning for cache folders...", true)
	start := time.Now()
	cands := Discover(env, game, 3*time.Minute, func(n int) {
		a.ui.SetFind(nil, fmt.Sprintf("Scanning for cache folders... %d folders looked at", n), true)
	})
	ticked := map[string]bool{}
	for _, f := range c.Folders {
		ticked[strings.ToLower(f)] = true
	}
	a.cfgMu.Lock()
	v, active := a.vodka, a.vodkaActive
	a.cfgMu.Unlock()
	var rows []FindRow
	listed := map[string]bool{}
	if t, ok := a.settingsTarget(); ok { // synced on their own; shown for information only
		if d := SavesDir(t); d != "" {
			m := measure(d)
			m.Dir, m.Portable, m.Reason = d, env.Portable(d), "SAVES: synced separately (info only)"
			rows = append(rows, FindRow{Candidate: m, Checked: true, Info: true})
			listed[strings.ToLower(m.Portable)] = true
		}
	}
	if active && v.CacheDir != "" { // left out by default: offered unticked
		offer := append([]string(nil), VodkaSkipSubs...)
		if bigSize(v.CacheDir) >= VodkaBigLimit {
			offer = append(offer, VodkaBigSubs...)
		}
		for _, b := range offer {
			d := filepath.Join(v.CacheDir, b)
			if !dirExists(d) {
				continue
			}
			m := measure(d)
			m.Portable, m.Reason = env.Portable(d), "vodka "+b
			rows = append(rows, FindRow{Candidate: m, Checked: ticked[strings.ToLower(m.Portable)]})
			listed[strings.ToLower(m.Portable)] = true
		}
	}
	for _, cd := range cands {
		if active && v.CacheDir != "" && insideDir(cd.Dir, v.CacheDir) {
			continue // already backed up by the Vodka profile
		}
		rows = append(rows, FindRow{Candidate: cd, Checked: ticked[strings.ToLower(cd.Portable)]})
		listed[strings.ToLower(cd.Portable)] = true
	}
	for _, f := range c.Folders { // ticked earlier but not found now: keep them tickable
		if !listed[strings.ToLower(f)] {
			rows = append(rows, FindRow{Candidate: Candidate{Dir: env.Expand(f), Portable: f}, Checked: true})
		}
	}
	where := "Scanned %LOCALAPPDATA%, %APPDATA%, LocalLow, Documents, Saved Games and ProgramData"
	if game != "" {
		where += " and " + game
	}
	if active {
		where = "Vodka cache " + v.CacheDir + " is always included. " + where
	}
	status := fmt.Sprintf("%s in %.0f s: %d folders, newest first. Tick the ones that hold the game's or Vodka's shader cache, then Save. NVIDIA DXCache/GLCache, D3DSCache and Steam shadercache are always included.",
		where, time.Since(start).Seconds(), len(rows))
	a.log.Logf("find caches: %d candidates", len(rows))
	a.ui.SetFind(rows, status, false)
}

func (a *App) findCommand(id int, rows []FindRow) {
	switch id {
	case idFindRescan:
		go a.scan()
	case idFindAdd:
		p := a.ui.PickFolder(a.ui.find.hwnd, "Pick the Vodka or game folder. It is scanned too, and the Vodka version is read from it.")
		if p == "" {
			return
		}
		a.cfgMu.Lock()
		a.cfg.GameFolder = a.env().Portable(p)
		a.cfgMu.Unlock()
		go func() {
			a.applyConfig()
			a.saveConfig()
			a.scan()
		}()
	case idFindSave:
		var picked []string
		for _, r := range rows {
			if r.Checked && !r.Info {
				picked = append(picked, r.Portable)
			}
		}
		a.cfgMu.Lock()
		a.cfg.Folders = picked
		a.cfgMu.Unlock()
		go func() {
			a.saveConfig()
			a.applyConfig()
			msg := fmt.Sprintf("Saved %d extra cache folders. They are restored and backed up from now on, on this PC and the next rental.", len(picked))
			a.ui.SetStatus(msg)
			a.ui.SetFind(nil, msg, false)
		}()
	}
}

// run does one restore or backup, showing progress and the result.
func (a *App) run(what string, fn func() (string, error), notify bool) (string, error) {
	return a.runWhy(what, "", fn, notify)
}

// runWhy is run with the reason the job started (shown in the window), "" for none.
func (a *App) runWhy(what, why string, fn func() (string, error), notify bool) (string, error) {
	msg, err := a.runJob(what, why, fn)
	if busy := (*BusyError)(nil); errors.As(err, &busy) {
		// another job holds the engine: say so, leave its progress alone
		a.log.Logf("%s pressed while %s", what, busy.Error())
		a.ui.SetStatus(busy.Error() + ".")
		return "", err
	}
	if err != nil {
		a.log.Logf("%s failed: %v", what, err)
		if notify {
			a.ui.Notify("ShaderSync: "+what+" failed", err.Error(), true)
		}
	} else if notify {
		a.ui.Notify("ShaderSync", msg, false)
	}
	return msg, err
}

// runJob runs fn with the progress bar and shows its result.
func (a *App) runJob(what, why string, fn func() (string, error)) (string, error) {
	label := what + " in progress..."
	if why != "" {
		label = what + " in progress (" + why + ")..."
	}
	if a.eng.Busy() { // do not touch the running job's progress
		return fn()
	}
	a.ui.Set(func(u *UI) { u.busy, u.status, u.prog, u.progText = true, label, 0, "" })
	msg, err := fn()
	if errors.Is(err, ErrBusy) {
		return msg, err
	}
	go a.measureVodka() // a restore may have just created it
	a.ui.Set(func(u *UI) {
		u.busy, u.prog, u.progText = false, 0, ""
		var gr *GameRunningError
		if errors.As(err, &gr) {
			u.status = err.Error() // "Close the game first, then Restore (...)"
		} else if err != nil {
			u.status = what + " failed: " + err.Error()
		} else {
			u.status = msg
		}
		if why != "" && err == nil {
			u.status += " (" + why + ")"
		}
	})
	return msg, err
}

// startup loads the settings, restores the cache, then watches the game and
// backs up after it exits.
func (a *App) startup() {
	a.loadConfig()
	a.applyConfig()
	a.ui.Set(func(u *UI) { u.ready = true })
	if exe, running := a.gameRunning(); running {
		a.ui.SetStatus("Close the game first, then Restore. " + exe + " was already running, so the cache was not restored. It will be backed up after the game exits.")
		a.log.Logf("%s already running at start: restore skipped", exe)
	} else {
		a.run("Restore", a.restore, true)
	}
	a.watch()
}

// Waits of the game watch: a session ends once every game process has been
// gone for SessionQuiet, and one shorter than SessionMinPlay is not backed up.
var (
	SessionQuiet   = 60 * time.Second
	SessionMinPlay = 2 * time.Minute
)

func (a *App) watch() {
	s := Session{Quiet: SessionQuiet, MinPlay: SessionMinPlay}
	for {
		time.Sleep(3 * time.Second)
		exe, running := a.gameRunning()
		now := time.Now()
		switch s.Tick(running, exe, a.games.Started(), now) {
		case SessionStarted:
			if s.WasRunning() {
				a.log.Logf("%s was already running when ShaderSync started (since %s); it is backed up when it exits", exe, s.Started().Format("15:04:05"))
			} else {
				a.log.Logf("%s started", exe)
			}
			a.ui.SetStatus(exe + " is running. The shader cache will be backed up after the game exits.")
		case SessionClosing:
			a.log.Logf("game processes gone at %s; backing up if they stay gone for %s", s.LastSeen().Format("15:04:05"), SessionQuiet)
			a.ui.SetStatus(fmt.Sprintf("Game closed at %s. Backing up in %d s if it stays closed.", s.LastSeen().Format("15:04"), int(SessionQuiet.Seconds())))
		case SessionShort:
			a.log.Logf("%s ran only %s (less than %s): not a game session, no backup", s.Name(), s.Played().Round(time.Second), SessionMinPlay)
			a.ui.SetStatus(fmt.Sprintf("%s ran only %s, so nothing was backed up.", s.Name(), s.Played().Round(time.Second)))
		case SessionEnded:
			why := fmt.Sprintf("Game exited at %s after %s", s.LastSeen().Format("15:04"), playedText(s.Played()))
			if s.WasRunning() {
				why += ", running since before ShaderSync started"
			}
			a.backup(why, false)
		}
	}
}

// playedText is a session length: whole minutes, or seconds under a minute.
func playedText(d time.Duration) string {
	if d < time.Minute {
		return d.Round(time.Second).String()
	}
	return d.Round(time.Minute).String()
}

// backup runs a backup and says why it started, in the window and the log.
func (a *App) backup(reason string, force bool) {
	a.log.Logf("backup started: %s", reason)
	a.runWhy("Backup", reason, func() (string, error) { return a.eng.Backup(force) }, true)
}
