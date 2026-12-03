package wcs

import (
	"errors"
	"log"
	"slices"
	"sync"
	"time"
)

// Event types.
const (
	GameStart    = "game-start"
	GameExit     = "game-exit"
	CloudChecked = "sync"   // a game started from Steam was compared with the cloud
	CloudNewer   = "newer"  // ... and the cloud has another save
	BackedUp     = "backup" // or not, see Err
	GaveUp       = "backup-giveup"
)

// Event is something the Watcher saw or did.
type Event struct {
	Type, AppID string
	Backup      Backup
	Err         error
}

// Watcher backs up every Steam game when it exits, not only those started from
// the launcher: a rental account has many. It never writes to the save of a game
// that runs.
type Watcher struct {
	Engine *Engine
	Hidden func() []string // apps to ignore
	// Other tells whether the Electron launcher runs too, which then does the
	// backups: see elsewhere.
	Other func() bool
	Emit  func(Event)

	poll  sync.Mutex // one look at a time
	mu    sync.Mutex // guards what follows
	on    bool
	games map[string]*game
}

// States of a game.
const (
	Running   = "running"
	BackingUp = "backup"
	Failed    = "failed"
)

type game struct {
	state   string
	account string
	side    bool // the session is not based on the latest save
	saved   bool // already backed up right before the launcher closes it
	done    chan struct{}
	ok      bool // once done
}

// Run looks at Steam every 10 seconds, for ever.
func (w *Watcher) Run() {
	for {
		w.Engine.Sleep(10 * time.Second)
		if w.Engine.Ctx != nil && w.Engine.Ctx.Err() != nil {
			return
		}
		w.Poll()
	}
}

// Watch turns the watcher on or off. Off, the games it watches still get their backup.
func (w *Watcher) Watch(on bool) {
	w.mu.Lock()
	w.on = on
	w.mu.Unlock()
}

// Poll looks at what runs now.
func (w *Watcher) Poll() {
	w.poll.Lock()
	defer w.poll.Unlock()
	w.mu.Lock()
	on, idle := w.on, !w.on && len(w.games) == 0
	w.mu.Unlock()
	if idle {
		return
	}
	hidden := w.Hidden()
	now := slices.DeleteFunc(w.Engine.Steam.RunningApps(), func(id string) bool { return slices.Contains(hidden, id) })
	if len(now) > 0 && !w.Engine.Steam.Running() { // a killed Steam leaves them behind
		now = nil
	}
	user := w.Engine.Steam.ActiveUser() // whoever is logged in while the game runs owns the save
	type exit struct {
		id string
		g  *game
	}
	var started, ended []exit
	w.mu.Lock()
	if w.games == nil {
		w.games = map[string]*game{}
	}
	for _, id := range now {
		g := w.games[id]
		if g != nil && g.state == Running {
			g.saved = false
		}
		if !on || g != nil && g.state != Failed {
			continue
		}
		g = &game{state: Running, account: user, side: w.Engine.takeHeld(id)}
		w.games[id] = g
		started = append(started, exit{id, g})
	}
	for id, g := range w.games {
		if g.state == Running && !slices.Contains(now, id) {
			ended = append(ended, exit{id, g})
		}
	}
	w.mu.Unlock()
	for _, x := range started {
		w.Emit(Event{Type: GameStart, AppID: x.id})
		if !x.g.side { // or the user already chose to play without sync
			go w.checkStarted(x.id, x.g)
		}
	}
	for _, x := range ended {
		w.finish(x.id, x.g, 20*time.Second, 10*time.Second, 30*time.Second, time.Minute)
	}
}

// checkStarted compares the save of a game that started with the cloud.
func (w *Watcher) checkStarted(appID string, g *game) {
	e := w.Engine
	account := e.Resolve(appID, Who{Account: g.account})
	if account == "" {
		return
	}
	c, err := e.compare(appID, account)
	if err != nil {
		w.Emit(Event{Type: CloudChecked, AppID: appID, Err: err})
		return
	}
	if c.state == noCloud || c.state == keep && len(c.options) == 1 {
		w.mu.Lock()
		running := g.state == Running
		w.mu.Unlock()
		if c.hash != nil && running {
			err = e.writeBase(appID, account, &record{c.latest.ID, c.hash, len(c.local), totalBytes(c.local), c.side})
		}
		w.Emit(Event{Type: CloudChecked, AppID: appID, Err: err})
		return
	}
	w.mu.Lock()
	g.side = true
	w.mu.Unlock()
	if c.rec != nil && c.rec.VersionID == c.latest.ID { // survives a restart of the launcher
		_ = e.writeBase(appID, account, nil)
	}
	w.Emit(Event{Type: CloudNewer, AppID: appID})
}

// backupOnce returns true when the save is in the cloud, or there is none.
func (w *Watcher) backupOnce(appID string, g *game) bool {
	w.mu.Lock()
	who, side := Who{Account: g.account}, g.side
	w.mu.Unlock()
	b, err := w.Engine.Backup(appID, who, Auto, side)
	w.Emit(Event{Type: BackedUp, AppID: appID, Backup: b, Err: err})
	return err == nil || errors.Is(err, ErrNoSave)
}

// finish backs up a game that exited. The first delay lets it flush its save.
func (w *Watcher) finish(appID string, g *game, delays ...time.Duration) {
	w.mu.Lock()
	g.state, g.done = BackingUp, make(chan struct{})
	ok := g.saved
	w.mu.Unlock()
	w.Emit(Event{Type: GameExit, AppID: appID})
	exited := time.Now().UTC()
	go func() {
		for i, d := range delays {
			if ok {
				break
			}
			w.Engine.Sleep(d)
			ok = i == 0 && w.elsewhere(appID, exited) || w.backupOnce(appID, g)
		}
		if !ok {
			w.Emit(Event{Type: GaveUp, AppID: appID})
		}
		w.mu.Lock()
		g.ok, g.state = ok, Failed
		if ok && w.games[appID] == g {
			delete(w.games, appID)
		}
		close(g.done)
		w.mu.Unlock()
	}()
}

// elsewhere waits for the Electron launcher, when it runs too, to back the game
// up: it watches the same games. It may not (0.4.1 only watches what it started),
// so without a new version after 5 minutes this launcher does it.
func (w *Watcher) elsewhere(appID string, exited time.Time) bool {
	since := exited.Format("20060102T150405")
	for range 20 {
		if !w.Other() {
			return false
		}
		vs, err := w.Engine.Versions(appID)
		if err != nil {
			log.Printf("versions of %s: %v", appID, err)
		}
		for _, v := range vs {
			if stamp(v.ID) >= since {
				return true
			}
		}
		w.Engine.Sleep(15 * time.Second)
	}
	return false
}

// Open are the games that run or whose backup is not finished, with their state.
func (w *Watcher) Open() map[string]string {
	w.Poll()
	w.mu.Lock()
	defer w.mu.Unlock()
	out := map[string]string{}
	for id, g := range w.games {
		out[id] = g.state
	}
	return out
}

// Finish gets the games' saves into the cloud within d, and tells whether all are.
// It never waits longer: an upload can stall for ages.
func (w *Watcher) Finish(apps []string, d time.Duration) bool {
	results := make(chan bool, len(apps))
	for _, id := range apps {
		go func() { results <- w.finishNow(id) }()
	}
	late := make(chan struct{})
	go func() { w.Engine.Sleep(d); close(late) }()
	all := true
	for range apps {
		select {
		case ok := <-results:
			all = all && ok
		case <-late:
			return false
		}
	}
	return all
}

func (w *Watcher) finishNow(appID string) bool {
	w.mu.Lock()
	g := w.games[appID]
	var state string
	if g != nil {
		state = g.state
	}
	w.mu.Unlock()
	switch state {
	case "":
		return true
	case Running:
		ok := w.backupOnce(appID, g)
		w.mu.Lock()
		g.saved = ok
		w.mu.Unlock()
		return ok
	case Failed:
		w.finish(appID, g, 0)
	}
	w.mu.Lock()
	done := g.done
	w.mu.Unlock()
	<-done
	return g.ok
}
