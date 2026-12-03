package main

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"weeboo-launcher/mygo/internal/mocksaves"
	"weeboo-launcher/mygo/wcs"
)

// These are the cases of test_saves.js 0.4.2, with the same expected outcomes:
// never lose real progress, never let a fresh save replace it. Steam, its registry
// and the bucket are fakes in a temp folder; waits are 50 times faster.

const (
	app, otherApp = "999991", "888888"
	alice, bob    = "1001", "1002" // userdata account ids
)

// 50 times faster, the real 3 minutes are too short for a backup on a busy machine.
func init() { backupWait = time.Hour }

type saves map[string]string

var (
	progress = saves{"slot1": strings.Repeat("REAL PROGRESS ", 200), "slot2": strings.Repeat("REAL PROGRESS TOO ", 200)}
	fresh    = saves{"slot1": "fresh"}
	more     = "MORE " + progress["slot1"]
)

// world is the simulated machine. It is also its Steam.
type world struct {
	t   *testing.T
	l   *Launcher
	dir string
	r2  *mocksaves.Dir
	env environment

	logins sync.WaitGroup // that Steam is still busy with

	mu                       sync.Mutex
	running, otherOpen       bool
	noLogin, noConfig, noVdf bool
	active, autoLogin        string
	apps                     map[string]bool
	log                      []string
	uploadsAtKill            []int // how many uploads were done each time Steam was closed
	events                   []wcs.Event
	asked                    []string
	answers                  []string
	release                  string
	onGame                   func()
}

// tempDir is t.TempDir for a launcher, whose last background work may still have
// a file open when the test ends.
func tempDir(t *testing.T) string {
	dir, err := os.MkdirTemp("", "weeboo-test-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for range 100 {
			if err = os.RemoveAll(dir); err == nil {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Error(err)
	})
	return dir
}

func machine(t *testing.T) *world {
	t.Parallel()
	dir := tempDir(t)
	w := &world{t: t, dir: dir, r2: &mocksaves.Dir{Path: filepath.Join(dir, "r2")}, apps: map[string]bool{}}
	for _, d := range []string{"r2", `steam\userdata`, `steam\config`, "lad"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	w.env = environment{
		steam: w, secrets: memSecrets{}, speed: 50,
		store: func(context.Context) wcs.Store { return w.r2 },
		web: func(context.Context) func(string, string) ([]byte, error) {
			return func(url, _ string) ([]byte, error) {
				if w.release == "" || !strings.HasSuffix(url, "/tags/saves") {
					return nil, errors.New("offline")
				}
				return []byte(w.release), nil
			}
		},
		folders:     wcs.Folders{Home: filepath.Join(dir, "home"), Local: filepath.Join(dir, "lad")},
		other:       func() bool { w.mu.Lock(); defer w.mu.Unlock(); return w.otherOpen },
		keepAccount: func(string) {}, notify: func(string) {},
		ask: func(message, detail string, buttons ...string) int {
			w.mu.Lock()
			defer w.mu.Unlock()
			w.asked = append(w.asked, message+"\n"+detail)
			if len(w.answers) == 0 {
				return len(buttons) - 1
			}
			want := w.answers[0]
			w.answers = w.answers[1:]
			i := slices.IndexFunc(buttons, func(b string) bool { return strings.Contains(b, want) })
			if i < 0 {
				t.Errorf("no button %q in %q", want, buttons)
				return len(buttons) - 1
			}
			return i
		},
	}
	return w
}

// boot starts a logged-in launcher.
func (w *world) boot() *world {
	w.l = newLauncher(w.env)
	emit := w.l.watch.Emit
	w.l.watch.Emit = func(e wcs.Event) {
		w.mu.Lock()
		w.events = append(w.events, e)
		w.mu.Unlock()
		emit(e)
	}
	w.l.watch.Watch(true)
	done := make(chan struct{})
	go func() { w.l.watch.Run(); close(done) }()
	w.t.Cleanup(func() {
		w.l.closing()
		w.r2.Break(true, false)
		<-done
		w.logins.Wait()
	})
	return w
}

func (w *world) set(fn func()) { w.mu.Lock(); fn(); w.mu.Unlock() }

// knows writes Steam's own record of who these users are.
func (w *world) knows(users ...string) *world {
	ids := map[string]string{"alice": alice, "bob": bob}
	lu, cf := "\"users\"\n{\n", "\"Accounts\"\n{\n"
	for _, u := range users {
		n, _ := strconv.ParseUint(ids[u], 10, 64)
		lu += fmt.Sprintf("%q\n{\n\"AccountName\"\t\t%q\n}\n", strconv.FormatUint(n+76561197960265728, 10), u)
		cf += fmt.Sprintf("%q\n{\n\"SteamID\"\t\t\"%d\"\n}\n", u, n+76561197960265728)
	}
	if !w.noVdf {
		_ = os.WriteFile(filepath.Join(w.dir, `steam\config\loginusers.vdf`), []byte(lu+"}\n"), 0o644)
	}
	_ = os.WriteFile(filepath.Join(w.dir, `steam\config\config.vdf`), []byte(cf+"}\n"), 0o644)
	return w
}

/* the machine's Steam */

func (w *world) Roots() []string { return []string{filepath.Join(w.dir, "steam")} }
func (w *world) FindExe() string { return "steam.exe" }
func (w *world) Running() bool   { w.mu.Lock(); defer w.mu.Unlock(); return w.running }
func (w *world) ActiveUser() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.active
}
func (w *world) RunningApps() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Collect(maps.Keys(w.apps))
}
func (w *world) Kill() {
	n := len(w.r2.Puts())
	w.set(func() { w.log, w.uploadsAtKill, w.running = append(w.log, "kill"), append(w.uploadsAtKill, n), false })
}
func (w *world) SetAutoLogin(u string) { w.set(func() { w.autoLogin = u }) }
func (w *world) AutoLogin() string     { w.mu.Lock(); defer w.mu.Unlock(); return w.autoLogin }
func (w *world) ClearActiveUser()      { w.set(func() { w.active = "" }) }
func (w *world) Launch(_ string, args []string) error {
	user, game := w.AutoLogin(), ""
	for i, a := range args {
		if a == "-login" {
			user = args[i+1]
		}
		if a == "-applaunch" {
			game = args[i+1]
		}
	}
	w.set(func() {
		w.log = append(w.log, strings.TrimSpace("start "+game))
		w.running = true
		clear(w.apps)
	})
	w.logins.Go(func() {
		time.Sleep(60 * time.Millisecond)
		w.mu.Lock()
		defer w.mu.Unlock()
		if !w.running || w.noLogin {
			return
		}
		w.active = map[string]string{"alice": alice, "bob": bob}[user]
		if !w.noConfig {
			w.knows(user)
		}
		if game != "" {
			w.apps[game] = true
			if w.onGame != nil {
				w.onGame()
			}
		}
	})
	return nil
}

/* saves */

func (w *world) file(account, app, name string) string {
	return filepath.Join(w.dir, "steam", "userdata", account, app, "remote", name)
}
func (w *world) save(account, app string, s saves) {
	for n, body := range s {
		f := w.file(account, app, n)
		_ = os.MkdirAll(filepath.Dir(f), 0o755)
		if err := os.WriteFile(f, []byte(body), 0o644); err != nil {
			w.t.Error(err)
		}
	}
}
func (w *world) read(account, name string) string {
	b, _ := os.ReadFile(w.file(account, app, name))
	return string(b)
}
func (w *world) has(account string, s saves) {
	w.t.Helper()
	for n, body := range s {
		if got := w.read(account, n); got != body {
			w.t.Errorf("%s of account %s: %.20q, want %.20q", n, account, got, body)
		}
	}
}

// wipe resets the rented PC.
func (w *world) wipe() {
	_ = os.RemoveAll(filepath.Join(w.dir, `steam\userdata`))
	_ = os.RemoveAll(filepath.Join(w.dir, "lad"))
	_ = os.MkdirAll(filepath.Join(w.dir, `steam\userdata`), 0o755)
}
func (w *world) cloud(s saves, hoursAgo float64) string {
	files := saves{"wcs.json": `{"ext":[]}`}
	for n, body := range s {
		files["remote/"+n] = body
	}
	return w.r2.Seed(app, files, time.Duration(hoursAgo*float64(time.Hour)))
}
func (w *world) keys(pattern string) (out []string) {
	objs, err := w.r2.List("")
	if err != nil {
		w.t.Error(err)
	}
	for _, o := range objs {
		if regexp.MustCompile(pattern).MatchString(o.Key) {
			out = append(out, o.Key)
		}
	}
	slices.Sort(out)
	return out
}

// main is what a launcher on another machine would restore by itself.
func (w *world) main(app string) saves {
	ks := w.keys(`/steam-` + app + `/versions/\d{8}T\d+Z-[0-9a-f]{8}\.zip$`)
	if len(ks) == 0 {
		return nil
	}
	z, err := zip.OpenReader(filepath.Join(w.r2.Path, ks[len(ks)-1]))
	if err != nil {
		w.t.Fatal(err)
	}
	defer z.Close()
	out := saves{}
	for _, f := range z.File {
		if n, ok := strings.CutPrefix(f.Name, "remote/"); ok {
			r, _ := f.Open()
			b, _ := io.ReadAll(r)
			out[n] = string(b)
		}
	}
	return out
}
func (w *world) mainIs(app string, want saves) {
	w.t.Helper()
	if got := w.main(app); !reflect.DeepEqual(got, want) {
		w.t.Errorf("the latest save in the cloud is %.60q, want %.60q", fmt.Sprint(got), fmt.Sprint(want))
	}
}

/* what happens */

func (w *world) until(what string, fn func() bool) {
	w.t.Helper()
	for range 1500 {
		if fn() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	w.t.Fatalf("timed out waiting for: %s", what)
}
func (w *world) event(from int, app string, types ...string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.ContainsFunc(w.events[min(from, len(w.events)):], func(e wcs.Event) bool {
		return e.AppID == app && slices.Contains(types, e.Type) && (e.Type != wcs.BackedUp || e.Err == nil)
	})
}
func (w *world) count() int { w.mu.Lock(); defer w.mu.Unlock(); return len(w.events) }
func (w *world) questions(n int) {
	w.t.Helper()
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.asked) != n {
		w.t.Errorf("%d questions, want %d: %q", len(w.asked), n, w.asked)
	}
}
func (w *world) tryPlay(user, app string) error {
	w.l.op.Lock()
	defer w.l.op.Unlock()
	_, err := w.l.launchGame(user, "x", app, "")
	return err
}
func (w *world) play(user string) {
	w.t.Helper()
	if err := w.tryPlay(user, app); err != nil {
		w.t.Fatal(err)
	}
}
func (w *world) start(app string) {
	w.t.Helper()
	w.set(func() { w.apps[app] = true })
	w.started(0, app)
}
func (w *world) started(from int, app string) {
	w.t.Helper()
	w.until("the watcher to see "+app+" start", func() bool { return w.event(from, app, wcs.GameStart) })
}
func (w *world) exit(app string) {
	w.t.Helper()
	n := w.count()
	w.set(func() { delete(w.apps, app) })
	w.until("the exit backup of "+app, func() bool { return w.event(n, app, wcs.BackedUp, wcs.GaveUp) })
	w.until("the watcher to be done", func() bool { return len(w.l.watch.Open()) == 0 })
}

// session plays a game that was started, with change made to the save, and ends Steam.
func (w *world) session(user string, change saves) {
	w.t.Helper()
	n := w.count()
	w.play(user)
	w.started(n, app)
	w.save(map[string]string{"alice": alice, "bob": bob}[user], app, change)
	w.exit(app)
	w.set(func() { w.running = false })
}
func (w *world) did(what string) int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Index(w.log, what)
}

/* ---------- bug 1: wrong Steam account ---------- */

func TestAccountOtherUserLoggedIn(t *testing.T) {
	w := machine(t).knows("alice", "bob")
	w.running, w.active = true, alice
	w.cloud(progress, 24)
	w.boot().play("bob")
	w.has(bob, progress)
	w.has(alice, saves{"slot1": ""})
}

func TestAccountWrongRemembered(t *testing.T) { // bob never logged in here
	w := machine(t)
	w.active, w.env.lastAccount = alice, alice
	w.cloud(progress, 24)
	w.boot().play("bob")
	w.has(bob, progress)
	w.has(alice, saves{"slot1": ""})
}

func TestAccountFirstLoginNoVdf(t *testing.T) { // the live login is the proof, the stale ActiveUser is not
	w := machine(t)
	w.active, w.noConfig = alice, true
	w.cloud(progress, 24)
	w.boot().play("bob")
	w.has(bob, progress)
	w.has(alice, saves{"slot1": ""})
}

func TestAccountManualRestore(t *testing.T) {
	w := machine(t)
	w.noVdf = true
	w.knows("alice", "bob")
	w.running, w.active = true, alice
	v := w.cloud(progress, 24)
	w.boot().l.lastUser = "bob"
	if _, err := w.l.restore(app, v); err != nil {
		t.Fatal(err)
	}
	w.has(bob, progress)
	w.has(alice, saves{"slot1": ""})
}

func TestAccountUnknownStops(t *testing.T) { // the login fails: never guess, never launch silently
	w := machine(t)
	w.active, w.noLogin, w.env.lastAccount = alice, true, alice
	w.cloud(progress, 24)
	if err := w.boot().tryPlay("bob", app); err == nil || w.did("start "+app) >= 0 {
		t.Error("it started", err)
	}
	w.has(alice, saves{"slot1": ""})
}

func TestAccountBackupFollowsThePlayer(t *testing.T) {
	w := machine(t).knows("alice", "bob").boot()
	w.play("bob")
	w.started(0, app)
	w.save(bob, app, saves{"slot1": "bob"})
	w.exit(app)
	w.set(func() { w.active = alice })
	w.save(alice, otherApp, saves{"slot1": "alice"})
	w.start(otherApp)
	w.exit(otherApp)
	w.mainIs(otherApp, saves{"slot1": "alice"})
}

/* ---------- bug 2: a fresh save wins over the real one ---------- */

func TestFreshConfigFileAsks(t *testing.T) {
	w := machine(t).knows("alice")
	w.cloud(progress, 24)
	w.save(alice, app, saves{"settings.ini": "new"})
	w.answers = []string{"đám mây"}
	w.boot().play("alice")
	w.questions(1)
	if !regexp.MustCompile(`\d+[.,]\d KB`).MatchString(w.asked[0]) {
		t.Error("no sizes in", w.asked[0])
	}
	w.has(alice, progress)
	if w.keys(`/old-`) == nil {
		t.Error("the replaced local save is not in the cloud")
	}
	w.started(0, app)
	w.exit(app)
	if w.main(app)["slot1"] != progress["slot1"] {
		t.Error("the cloud lost the real progress")
	}
}

func TestFreshSaveCancelChangesNothing(t *testing.T) {
	w := machine(t).knows("alice")
	w.cloud(progress, 24)
	w.save(alice, app, fresh)
	if err := w.boot().tryPlay("alice", app); !errors.Is(err, errCancelled) || w.did("start "+app) >= 0 {
		t.Error(err)
	}
	w.has(alice, fresh)
	w.mainIs(app, progress)
}

func TestNoLocalRestoresThenKeeps(t *testing.T) { // the normal rented PC must not ask anything
	w := machine(t).knows("alice")
	w.cloud(progress, 24)
	w.boot().play("alice")
	w.has(alice, progress)
	w.started(0, app)
	w.save(alice, app, saves{"slot1": more})
	w.exit(app)
	if w.main(app)["slot1"] != more {
		t.Error("the exit backup is not the latest")
	}
	w.set(func() { w.running = false })
	w.save(alice, app, saves{"slot1": "EVEN " + more}) // played offline since
	n := w.count()
	w.play("alice")
	w.has(alice, saves{"slot1": "EVEN " + more})
	w.started(n, app)
	w.exit(app)
	w.set(func() { w.running = false })
	w.wipe()
	w.play("bob") // the next rented PC, another account
	w.has(bob, saves{"slot1": "EVEN " + more})
	w.questions(0)
}

func TestUpgradeIdenticalSaveIsSilent(t *testing.T) {
	w := machine(t).knows("alice")
	w.cloud(progress, 24)
	w.save(alice, app, progress)
	w.boot().session("alice", saves{"slot1": more})
	w.questions(0)
	if w.main(app)["slot1"] != more {
		t.Error("the exit backup is not the latest")
	}
}

func TestUntouchedOlderSaveUpdatesSilently(t *testing.T) { // played elsewhere in between
	w := machine(t).knows("alice")
	w.cloud(fresh, 48)
	w.boot().session("alice", nil)
	w.has(alice, fresh)
	w.cloud(progress, -1)
	w.play("alice")
	w.has(alice, progress)
	w.questions(0)
}

func TestBothChangedKeepLocal(t *testing.T) {
	w := machine(t).knows("alice")
	w.cloud(fresh, 48)
	w.boot().session("alice", nil)
	w.cloud(progress, 0)
	time.Sleep(5 * time.Millisecond)
	w.save(alice, app, saves{"slot1": "OFFLINE PROGRESS"})
	stored, n := len(w.keys("")), w.count()
	w.set(func() { w.answers = []string{"máy này"} })
	w.play("alice")
	w.questions(1)
	w.has(alice, saves{"slot1": "OFFLINE PROGRESS"})
	if len(w.keys("")) != stored {
		t.Error("the other version did not stay as it was")
	}
	w.started(n, app)
	w.exit(app)
	w.mainIs(app, saves{"slot1": "OFFLINE PROGRESS"})
}

func TestReinstalledGameStartedFromSteam(t *testing.T) { // the record says "latest", but the save went with the game
	w := machine(t).knows("alice")
	w.cloud(progress, 24)
	w.boot().session("alice", nil)
	_ = os.RemoveAll(filepath.Join(w.dir, `steam\userdata`, alice, app))
	w.save(alice, app, fresh)
	n := w.count()
	w.set(func() { w.running = true; w.apps[app] = true })
	w.started(n, app)
	w.exit(app)
	if w.main(app)["slot1"] != progress["slot1"] {
		t.Error("the fresh save replaced the real one")
	}
}

func TestDeletedLatestDoesNotRollBack(t *testing.T) {
	w := machine(t).knows("alice")
	w.cloud(fresh, 48)
	v := w.cloud(progress, 24)
	w.boot().play("alice")
	w.has(alice, progress)
	if err := w.l.saves.DeleteVersion(app, v); err != nil {
		t.Fatal(err)
	}
	w.set(func() { w.running = false; clear(w.apps) })
	_ = w.tryPlay("alice", app)
	w.has(alice, progress)
}

func TestManualRestoreOfOldVersionSticks(t *testing.T) {
	w := machine(t).knows("alice")
	v := w.cloud(saves{"slot1": "OLD BUT WANTED"}, 48)
	w.cloud(progress, 24)
	w.boot().l.lastUser = "alice"
	if _, err := w.l.restore(app, v); err != nil {
		t.Fatal(err)
	}
	w.play("alice")
	w.has(alice, saves{"slot1": "OLD BUT WANTED"})
	w.questions(0)
}

func TestOldManualPackIsNotTheLatest(t *testing.T) {
	w := machine(t).knows("alice")
	w.cloud(progress, 24)
	w.release = `{"assets":[{"name":"steam-` + app + `-manual-20250101Z-00000000.zip","updated_at":"2025-01-01T00:00:00Z","size":1}]}`
	w.boot().play("alice")
	w.has(alice, progress)
	w.questions(0)
	if c := w.l.CloudSave(app); len(c.Versions) != 2 || !c.Versions[1].Manual || !c.Versions[0].Main {
		t.Errorf("%+v", c)
	}
}

func TestManualBackupOfFreshSave(t *testing.T) { // the button, on a PC that never had the real save
	w := machine(t).knows("alice")
	w.cloud(progress, 24)
	w.save(alice, app, fresh)
	w.boot().l.lastUser = "alice"
	if _, err := w.l.Backup(app); err != nil {
		t.Fatal(err)
	}
	w.mainIs(app, progress)
	w.set(func() { w.answers = []string{"bản chính"} })
	if _, err := w.l.Backup(app); err != nil {
		t.Fatal(err)
	}
	w.mainIs(app, fresh)
}

/* ---------- bug 3: a failed sync still launches the game ---------- */

func TestSyncFailedCancel(t *testing.T) {
	w := machine(t).knows("alice")
	w.cloud(progress, 24)
	w.r2.Break(true, false)
	if err := w.boot().tryPlay("alice", app); !errors.Is(err, errCancelled) || w.did("start "+app) >= 0 {
		t.Error(err)
	}
	w.questions(1)
}

func TestSyncFailedRetry(t *testing.T) {
	w := machine(t).knows("alice")
	w.cloud(progress, 24)
	w.r2.Break(true, false)
	ask := w.env.ask
	w.env.ask = func(m, d string, b ...string) int { w.r2.Break(false, false); return ask(m, d, b...) }
	w.answers = []string{"Thử lại"}
	w.boot().play("alice")
	w.has(alice, progress)
	if w.did("start "+app) < 0 {
		t.Error("not started")
	}
}

func TestSyncFailedPlayAnyway(t *testing.T) {
	w := machine(t).knows("alice")
	w.cloud(progress, 24)
	w.r2.Break(true, false)
	w.answers = []string{"Vẫn chơi"}
	w.onGame = func() { w.save(alice, app, saves{"slot1": "PLAYED WITHOUT SYNC"}) }
	w.boot().play("alice")
	w.r2.Break(false, false)
	w.started(0, app)
	w.exit(app)
	w.mainIs(app, progress) // other machines still restore the real save
	if w.keys("/side-") == nil {
		t.Fatal("the session is not in the cloud")
	}
	// the next rented PC must not ignore those hours silently either
	w.set(func() { w.running, w.onGame, w.answers = false, nil, []string{"riêng"} })
	w.wipe()
	n := w.count()
	w.play("bob")
	w.has(bob, saves{"slot1": "PLAYED WITHOUT SYNC"})
	w.started(n, app)
	w.exit(app)
	w.mainIs(app, saves{"slot1": "PLAYED WITHOUT SYNC"}) // the user's choice is now the main one
	w.set(func() { w.running = false })
	w.wipe()
	w.play("alice")
	w.questions(2) // settled: not asked again
}

/* ---------- bug 4: started from Steam itself ---------- */

func TestStartedFromSteam(t *testing.T) {
	w := machine(t).knows("alice")
	w.cloud(progress, 24)
	w.save(alice, app, fresh)
	w.running, w.active = true, alice
	w.boot().start(app)
	w.until("the user to be told of the other save", func() bool { return w.event(0, app, wcs.CloudNewer) })
	w.has(alice, fresh)
	w.save(alice, app, saves{"slot1": "fresh, played a bit"})
	w.exit(app)
	w.mainIs(app, progress)
}

func TestStartedFromSteamContinues(t *testing.T) {
	w := machine(t).knows("alice")
	w.cloud(progress, 24)
	w.save(alice, app, progress)
	w.running, w.active = true, alice
	w.boot().start(app)
	w.until("the cloud check", func() bool { return w.event(0, app, wcs.CloudChecked) })
	w.save(alice, app, saves{"slot1": more})
	w.exit(app)
	if w.main(app)["slot1"] != more {
		t.Error("the exit backup is not the latest")
	}
}

func TestHiddenGameIsIgnored(t *testing.T) {
	w := machine(t)
	w.save(alice, app, progress)
	w.running, w.active, w.env.settings.HiddenApps = true, alice, []string{app}
	w.boot()
	w.set(func() { w.apps[app] = true })
	time.Sleep(600 * time.Millisecond)
	w.set(func() { clear(w.apps) })
	time.Sleep(600 * time.Millisecond)
	if w.count() != 0 || w.keys("") != nil {
		t.Error(w.events, w.keys(""))
	}
}

func TestLogOutKeepsTheRunningGame(t *testing.T) {
	w := machine(t).knows("alice")
	w.save(alice, app, progress)
	w.running, w.active = true, alice
	w.boot().start(app)
	w.l.forget()
	w.exit(app)
	w.mainIs(app, progress)
	w.set(func() { w.apps[otherApp] = true })
	time.Sleep(600 * time.Millisecond)
	if w.event(0, otherApp, wcs.GameStart) {
		t.Error("logged out: new games are not watched")
	}
}

/* ---------- bug 5: closing the launcher; X and the tray are in the mock build ---------- */

func TestQuitIdle(t *testing.T) {
	w := machine(t).boot()
	if !w.l.mayQuit() {
		t.Error("refused")
	}
	w.questions(0)
}

func TestQuitWhilePlaying(t *testing.T) {
	w := machine(t).knows("alice")
	w.save(alice, app, progress)
	w.running, w.active = true, alice
	w.boot().start(app)
	if w.l.mayQuit() {
		t.Error("cancel keeps it running")
	}
	w.questions(1)
	w.set(func() { w.answers = []string{"Sao lưu"} })
	if !w.l.mayQuit() {
		t.Error("refused")
	}
	w.mainIs(app, progress)
}

func TestQuitBackupFails(t *testing.T) { // never hangs, never quits behind the user's back
	w := machine(t).knows("alice")
	w.save(alice, app, progress)
	w.running, w.active = true, alice
	w.boot().start(app)
	w.r2.Break(false, true)
	w.set(func() { w.answers = []string{"Sao lưu", "Vẫn thoát"} })
	if !w.l.mayQuit() {
		t.Error("refused")
	}
	w.questions(2)
}

/* ---------- bug 6: starting another game ---------- */

// uploadedBeforeKill checks that Steam was closed twice: for the first game, and
// for the next one only after the first one's save was in the cloud.
func (w *world) uploadedBeforeKill() {
	w.t.Helper()
	w.mu.Lock()
	defer w.mu.Unlock()
	if !slices.Equal(w.uploadsAtKill, []int{0, 1}) {
		w.t.Errorf("uploads done each time Steam was closed: %v, want [0 1]", w.uploadsAtKill)
	}
}

func TestNextGameWaitsForBackup(t *testing.T) {
	w := machine(t).knows("alice").boot()
	w.play("alice")
	w.started(0, app)
	w.save(alice, app, progress)
	w.set(func() { delete(w.apps, app) }) // it exits, and the next game is started right away
	if err := w.tryPlay("alice", otherApp); err != nil {
		t.Fatal(err)
	}
	w.uploadedBeforeKill()
	w.mainIs(app, progress)
	if n := w.l.News(0); !slices.ContainsFunc(n, func(n News) bool { return strings.Contains(n.Text, "vui lòng chờ") }) {
		t.Error("the user is not told:", n)
	}
}

func TestNextGamePreviousStillRunning(t *testing.T) {
	w := machine(t).knows("alice").boot()
	w.play("alice")
	w.started(0, app)
	w.save(alice, app, progress)
	w.set(func() { w.log = nil })
	if err := w.tryPlay("alice", otherApp); !errors.Is(err, errCancelled) || w.did("kill") >= 0 {
		t.Error("the running game was killed", err)
	}
	w.set(func() { w.answers = []string{"Đóng game"} })
	if err := w.tryPlay("alice", otherApp); err != nil {
		t.Fatal(err)
	}
	w.uploadedBeforeKill()
	w.mainIs(app, progress)
}

func TestNextGameBackupFails(t *testing.T) { // a bounded wait, then the user decides
	w := machine(t).knows("alice").boot()
	w.play("alice")
	w.started(0, app)
	w.save(alice, app, progress)
	w.r2.Break(false, true)
	w.set(func() { delete(w.apps, app); w.answers = []string{"Bỏ qua"} })
	if err := w.tryPlay("alice", otherApp); err != nil || w.did("start "+otherApp) < 0 {
		t.Error("not started", err)
	}
	w.questions(1)
	w.r2.Break(false, false)
}

func TestNextGamePreviousHasNoSave(t *testing.T) {
	w := machine(t).knows("alice").boot()
	w.play("alice")
	w.started(0, app)
	w.set(func() { delete(w.apps, app) })
	if err := w.tryPlay("alice", otherApp); err != nil {
		t.Error(err)
	}
	w.questions(0)
}

/* ---------- old cloud formats ---------- */

func TestOldFormatsRestore(t *testing.T) {
	w := machine(t).knows("alice").boot()
	w.l.lastUser = "alice"
	for _, files := range []saves{{"slot1": "FORMAT"}, {"x/remote/slot1": "FORMAT"}, {"remote/slot1": "FORMAT", "wcs.json": `{"ext":[]}`}} {
		w.wipe()
		if _, err := w.l.restore(app, w.r2.Seed(app, files, time.Hour)); err != nil {
			t.Error(err)
		}
		w.has(alice, saves{"slot1": "FORMAT"})
	}
}

/* ---------- the Electron launcher runs too ---------- */

func TestOtherLauncherBlocksClosingSteam(t *testing.T) {
	w := machine(t).knows("alice")
	v := w.cloud(progress, 24)
	w.otherOpen = true
	w.boot().l.lastUser = "alice"
	if err := w.tryPlay("alice", app); !errors.Is(err, errOther) {
		t.Error(err)
	}
	if _, err := w.l.restore(app, v); !errors.Is(err, errOther) {
		t.Error(err)
	}
	if !w.l.Status().Other || w.did("kill") >= 0 {
		t.Error("Steam was closed, or the page does not know")
	}
}

func TestOtherLauncherBacksUp(t *testing.T) {
	w := machine(t).knows("alice")
	w.save(alice, app, progress)
	w.running, w.active, w.otherOpen = true, alice, true
	w.boot().start(app)
	w.set(func() { delete(w.apps, app) })
	w.until("the exit", func() bool { return w.event(0, app, wcs.GameExit) })
	time.Sleep(300 * time.Millisecond)
	w.cloud(progress, -0.001) // the other launcher's upload
	w.until("the watcher to be done", func() bool { return len(w.l.watch.Open()) == 0 })
	if len(w.r2.Puts()) != 0 {
		t.Error("backed up twice")
	}
}

func TestOtherLauncherDoesNotBackUp(t *testing.T) { // 0.4.1 only watches what it started
	w := machine(t).knows("alice")
	w.save(alice, app, progress)
	w.running, w.active, w.otherOpen = true, alice, true
	w.boot().start(app)
	w.exit(app)
	w.mainIs(app, progress)
}

/* ---------- deleting ---------- */

func TestDeletingAsksFirst(t *testing.T) {
	w := machine(t).boot()
	a, b := w.cloud(progress, 24), w.cloud(fresh, 48)
	w.r2.Seed(app+"0", saves{"x": "another game"}, time.Hour)
	if _, err := w.l.DeleteVersion(app, a); !errors.Is(err, errCancelled) || len(w.keys("")) != 3 {
		t.Error(err, w.keys(""))
	}
	if _, err := w.l.DeleteGame(app); !errors.Is(err, errCancelled) || len(w.keys("")) != 3 {
		t.Error(err, w.keys(""))
	}
	w.answers = []string{"Xoá", "Xoá"}
	if _, err := w.l.DeleteVersion(app, a); err != nil || len(w.keys(b)) != 1 || len(w.keys(a)) != 0 {
		t.Error(err, w.keys(""))
	}
	if _, err := w.l.DeleteGame(app); err != nil || len(w.keys("")) != 1 {
		t.Error(err, w.keys(""))
	}
	for _, bad := range []string{"", "1/", "99*"} {
		if _, err := w.l.saves.DeleteApp(bad); err == nil {
			t.Error("deleted", bad)
		}
	}
}
