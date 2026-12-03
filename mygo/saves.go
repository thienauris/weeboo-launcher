package main

import (
	"cmp"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"

	"weeboo-launcher/mygo/wcs"
)

// This is the save part of main.js and renderer/app.js 0.4.2: when Steam may be
// closed, and what the user is asked.

var (
	errCancelled = errors.New("Đã huỷ.")
	errOther     = errors.New("Weeboo Launcher (bản chính) đang mở. Thoát nó ở khay hệ thống rồi thử lại, để hai launcher không cùng tắt Steam và sao lưu save.")
)

const (
	btnCancel = "Huỷ"
	btnRetry  = "Thử lại"
)

// backupWait is how long to wait for a backup before asking the user. Tests change it.
var backupWait = 3 * time.Minute

// News is a message about the saves, for the page's toasts and log.
type News struct {
	ID   int    `json:"id"`
	Time string `json:"time"`
	Text string `json:"text"`
	Kind string `json:"kind"` // "", "ok" or "error"
}

// News returns the messages after the one with this ID.
func (l *Launcher) News(after int) []News {
	l.mu.Lock()
	defer l.mu.Unlock()
	i := slices.IndexFunc(l.news, func(n News) bool { return n.ID > after })
	if i < 0 {
		return nil
	}
	return slices.Clone(l.news[i:])
}

// tell adds a message. The window is usually in the tray or behind a game, so what
// the user has to act on also goes out as a notification.
func (l *Launcher) tell(kind, text string, notify bool) {
	log.Print(text)
	l.mu.Lock()
	l.newsID++
	l.news = append(l.news, News{l.newsID, time.Now().Format("15:04:05"), text, kind})
	l.news = l.news[max(0, len(l.news)-20):]
	l.mu.Unlock()
	if notify {
		l.notify(text)
	}
}

func (l *Launcher) onSave(ev wcs.Event) {
	name := l.gameName(ev.AppID)
	switch ev.Type {
	case wcs.GameExit:
		l.tell("", name+" đã thoát. Đang sao lưu save (đừng tắt máy)...", false)
	case wcs.CloudNewer:
		l.tell("error", name+": trên đám mây có save khác mới hơn máy này. Muốn dùng save đó: thoát game rồi bấm Chơi trong launcher. Lần chơi này sẽ được sao lưu thành bản riêng.", true)
	case wcs.CloudChecked:
		if ev.Err != nil {
			l.tell("error", fmt.Sprintf("Không so được save của %s với đám mây: %v", name, ev.Err), false)
		}
	case wcs.BackedUp:
		switch {
		case ev.Err != nil:
			l.tell("error", fmt.Sprintf("Sao lưu %s thất bại: %v", name, ev.Err), false)
		case ev.Backup.Side:
			l.tell("ok", "Đã sao lưu "+name+" thành bản riêng (không thay bản chính). Lần sau bấm Chơi, launcher sẽ hỏi bạn dùng bản nào.", true)
		default:
			l.tell("ok", "Đã tự sao lưu save của "+name+" lên đám mây.", false)
		}
	case wcs.GaveUp:
		l.tell("error", "KHÔNG sao lưu được save của "+name+`. Save chỉ còn trên máy này: hãy kiểm tra mạng và bấm "Sao lưu lên đám mây" trước khi tắt máy.`, true)
	}
}

func (l *Launcher) gameName(appID string) string {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, g := range l.games {
		if text(g["app_id"]) == appID {
			return cmp.Or(text(g["game_name"]), appID)
		}
	}
	return cmp.Or(l.cloudNames[appID], appID)
}

// who says whose save the cloud screen means: the account last played with here,
// or else the last one seen.
func (l *Launcher) who() wcs.Who {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.lastUser != "" {
		return wcs.Who{Username: l.lastUser}
	}
	return wcs.Who{Remembered: l.lastAccount}
}

func (l *Launcher) rememberAccount() {
	if a := l.steam.ActiveUser(); a != "" && l.steam.Running() {
		l.mu.Lock()
		l.lastAccount = a
		l.mu.Unlock()
		l.keepAccount(a)
	}
}

// refreshHidden reads which games the user hid in the Electron launcher.
func (l *Launcher) refreshHidden() {
	h, err := l.saves.Hidden()
	if err != nil {
		log.Printf("hidden.json: %v", err)
		return
	}
	if h != nil {
		l.mu.Lock()
		l.hidden = h
		l.mu.Unlock()
	}
}

func (l *Launcher) hiddenApps() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.hidden)
}

// watchSaves turns the watcher on for a logged-in user.
func (l *Launcher) watchSaves() {
	l.refreshHidden()
	l.watch.Watch(l.saved().Token != "")
}

/* ---------- closing Steam ---------- */

// settle sees to it that closing Steam, which kills the running game, or starting
// the next game loses no save. It waits for backups, 3 minutes at most, then the
// user decides. false = the user cancelled. l.op must be held.
func (l *Launcher) settle(closing bool) bool {
	for !l.quitting.Load() {
		var running, todo []string
		for id, state := range l.watch.Open() {
			if l.agreed["skip "+id] {
				continue
			}
			if state == wcs.Running && !l.agreed["close "+id] {
				running = append(running, id)
			}
			if closing || state != wcs.Running {
				todo = append(todo, id)
			}
		}
		if len(running) > 0 {
			switch l.ask("Đang có game chạy", `Mở game khác sẽ tắt Steam và đóng luôn game đang chạy. Hãy lưu và thoát game đó trước, rồi bấm "Đã thoát game".`,
				"Đã thoát game", "Đóng game và sao lưu", btnCancel) {
			case 1:
				for _, id := range running {
					l.agreed["close "+id] = true
				}
			case 2:
				return false
			}
			continue
		}
		if len(todo) == 0 {
			return true
		}
		l.tell("", "Đang sao lưu save của "+l.gameName(todo[0])+" trước khi tiếp tục, vui lòng chờ...", false)
		if l.watch.Finish(todo, backupWait) {
			return true
		}
		switch l.ask("Chưa sao lưu được save của game trước", "Save vẫn còn trên máy này nhưng CHƯA lên đám mây. Nếu máy thuê bị reset thì sẽ mất.",
			btnRetry, "Bỏ qua, chơi tiếp", btnCancel) {
		case 1:
			for _, id := range todo {
				l.agreed["skip "+id] = true
			}
		case 2:
			return false
		}
	}
	return false
}

func (l *Launcher) killSteam() {
	l.steam.Kill()
	l.saves.Sleep(1500 * time.Millisecond)
	for i := 0; i < 10 && l.steam.Running(); i++ {
		l.saves.Sleep(time.Second)
	}
}

func (l *Launcher) closeSteam() error {
	defer clear(l.agreed)
	if !l.settle(true) {
		return errCancelled
	}
	if l.other() { // it may have been opened meanwhile
		return errOther
	}
	if l.quitting.Load() {
		return errQuitting
	}
	l.killSteam()
	if l.quitting.Load() {
		return errQuitting
	}
	return nil
}

/* ---------- play ---------- */

// launchGame closes Steam, brings the save up to date and starts the game. It
// returns a warning, or "".
func (l *Launcher) launchGame(user, pass, appID, name string) (warning string, err error) {
	exe := l.steam.FindExe()
	if exe == "" {
		return "", errNoSteam
	}
	if err := l.closeSteam(); err != nil {
		return "", err
	}
	l.steam.SetAutoLogin(user)
	var login []string
	if pass != "" {
		login = []string{"-login", user, pass}
	}
	args := slices.Clone(login)
	if appID != "" {
		if warning, err = l.syncBeforePlay(exe, login, user, appID, cmp.Or(name, appID)); err != nil {
			return "", err
		}
		args = append(args, "-applaunch", appID)
	}
	if l.quitting.Load() {
		return "", errQuitting
	}
	if err := l.steam.Launch(exe, args); err != nil {
		log.Printf("start steam: %v", err)
		return "", errors.New("Không mở được Steam.")
	}
	go func() {
		l.saves.Sleep(time.Minute) // Steam is logged in by then
		l.rememberAccount()
	}()
	return warning, nil
}

// syncBeforePlay syncs the save, with Steam closed. An error means that the game
// must not start.
func (l *Launcher) syncBeforePlay(exe string, login []string, user, appID, name string) (string, error) {
	account, choice := "", ""
	for !l.quitting.Load() {
		l.setStage("Đang đồng bộ save...")
		s, err := l.syncOnce(exe, login, user, appID, choice, &account)
		if l.quitting.Load() {
			break
		}
		if err != nil {
			switch l.ask(name+": chưa đồng bộ được save", err.Error()+"\n\nNếu vẫn chơi, save của lần chơi này được sao lưu thành bản riêng, không thay bản chính trên đám mây.",
				btnRetry, "Vẫn chơi", btnCancel) {
			case 0:
				continue
			case 1:
				l.saves.Hold(appID, account)
				return "Đang chơi với save chưa đồng bộ. Lần chơi này sẽ được sao lưu thành bản riêng.", nil
			}
			return "", errCancelled
		}
		if s.Ask == nil {
			if s.Files == 0 {
				return "", nil
			}
			w := fmt.Sprintf("Đã tự khôi phục save mới nhất từ đám mây (%d file). Nếu Steam hỏi Cloud Conflict, chọn LOCAL SAVE.", s.Files)
			if s.Registry {
				w += " " + registryNote
			}
			return w, nil
		}
		var lines, buttons []string
		for _, o := range s.Ask {
			label := "Bản mới nhất trên đám mây"
			if o.ID == wcs.LocalSave {
				label = "Save trên máy này"
			} else if o.Side {
				label = "Bản để riêng trên đám mây"
			}
			buttons = append(buttons, label)
			lines = append(lines, fmt.Sprintf("• %s: %s · %.1f KB", label, o.Time.Local().Format("15:04:05 2/1/2006"), float64(o.Bytes)/1024))
		}
		i := l.ask(name+": chọn save để chơi tiếp", strings.Join(lines, "\n")+"\n\nBản không được chọn vẫn được giữ lại.", append(buttons, btnCancel)...)
		if i == len(s.Ask) {
			return "", errCancelled
		}
		choice = s.Ask[i].ID
	}
	return "", errQuitting
}

const registryNote = "Lưu ý: gói save cũ này còn kèm cài đặt trong registry (registry.reg). Launcher KHÔNG khôi phục phần registry, chỉ khôi phục file."

func (l *Launcher) syncOnce(exe string, login []string, user, appID, choice string, account *string) (wcs.Synced, error) {
	*account = l.saves.AccountByUsername(user)
	if *account == "" {
		vs, err := l.saves.Versions(appID)
		if err != nil || len(vs) == 0 {
			return wcs.Synced{}, err
		}
		if login != nil {
			// Never seen on this machine: log Steam in once just to learn its account.
			l.setStage("Đăng nhập Steam lần đầu để biết tài khoản...")
			*account = l.learnAccount(exe, login, user)
		}
	}
	if *account == "" {
		return wcs.Synced{}, unknownAccount(user)
	}
	return l.saves.Sync(appID, *account, choice)
}

func unknownAccount(user string) error {
	return fmt.Errorf("Không xác định được tài khoản Steam của %q trên máy này (đăng nhập chưa thành công). Không ghi save nào.", user)
}

func (l *Launcher) learnAccount(exe string, login []string, user string) (account string) {
	// cleared first, so a value that appears comes from this login and not from a killed session
	l.steam.ClearActiveUser()
	if err := l.steam.Launch(exe, login); err != nil {
		log.Printf("start steam: %v", err)
		return ""
	}
	for i := 0; i < 45 && account == "" && !l.quitting.Load(); i++ {
		l.saves.Sleep(2 * time.Second)
		account = l.saves.AccountByUsername(user)
		if live := l.steam.ActiveUser(); account == "" && live != "" && strings.EqualFold(l.steam.AutoLogin(), user) {
			account = live
		}
	}
	l.killSteam()
	return account
}

/* ---------- quitting ---------- */

// mayQuit makes sure that quitting loses no save, or that the user wants it anyway.
func (l *Launcher) mayQuit() bool {
	for {
		open := l.watch.Open()
		if len(open) == 0 {
			return true
		}
		var apps []string
		detail := "Việc sao lưu lên đám mây chưa xong."
		for id, state := range open {
			apps = append(apps, id)
			if state == wcs.Running {
				detail = "Đang có game chạy. Thoát launcher bây giờ thì save sẽ KHÔNG tự sao lưu khi bạn thoát game."
			}
		}
		switch l.ask("Save chưa được sao lưu xong", detail, "Sao lưu rồi thoát", "Vẫn thoát", btnCancel) {
		case 0:
			if l.watch.Finish(apps, backupWait) {
				return true
			}
		case 1:
			return true
		default:
			return false
		}
	}
}

/* ---------- the cloud save screen ---------- */

// CloudGame is a game to pick on the cloud save screen.
type CloudGame struct {
	AppID string `json:"appId"`
	Name  string `json:"name"`
}

// CloudGames lists the user's games, others installed here and others with a save
// in the cloud.
func (l *Launcher) CloudGames() ([]CloudGame, error) {
	out, seen := []CloudGame{}, map[string]bool{"": true}
	for _, id := range l.hiddenApps() {
		seen[id] = true
	}
	add := func(id, name string) {
		if !seen[id] {
			seen[id] = true
			out = append(out, CloudGame{id, name})
		}
	}
	l.mu.Lock()
	for _, g := range l.games {
		id := text(g["app_id"])
		add(id, cmp.Or(text(g["game_name"]), id))
	}
	l.mu.Unlock()
	installed := l.saves.Installed(l.who())
	cloud, err := l.saves.CloudApps()
	for _, more := range []struct {
		games map[string]string
		mark  string
	}{{installed, " · Steam"}, {cloud, " · Cloud"}} {
		var ids []string
		for id := range more.games {
			ids = append(ids, id)
		}
		slices.SortFunc(ids, func(a, b string) int { return strings.Compare(more.games[a], more.games[b]) })
		for _, id := range ids {
			add(id, more.games[id]+more.mark)
		}
	}
	l.mu.Lock()
	l.cloudNames = map[string]string{}
	for _, g := range out {
		l.cloudNames[g.AppID] = g.Name
	}
	l.mu.Unlock()
	return out, err
}

// CloudSave is what the cloud save screen shows of a game.
type CloudSave struct {
	Account  string         `json:"account"`
	Dir      string         `json:"dir"`
	Files    int            `json:"files"`
	Newest   int64          `json:"newest"` // ms
	Versions []CloudVersion `json:"versions"`
	Error    string         `json:"error"`
}

// CloudVersion is a save in the cloud.
type CloudVersion struct {
	ID     string `json:"id"`
	Time   int64  `json:"time"` // ms
	Size   int64  `json:"size"`
	Main   bool   `json:"main"` // the one other machines restore
	Tag    string `json:"tag"`
	Manual bool   `json:"manual"` // on GitHub: cannot be deleted here
}

// CloudSave looks at a game's local save and its versions in the cloud: down to the
// fifth normal one.
func (l *Launcher) CloudSave(appID string) CloudSave {
	s := l.saves.Status(appID, l.who())
	out := CloudSave{Account: s.Account, Dir: s.Dir, Files: s.Files, Newest: s.Newest.UnixMilli(), Versions: []CloudVersion{}}
	vs, err := l.saves.Versions(appID)
	if err != nil {
		out.Error = err.Error()
	}
	normal := 0
	for _, v := range vs {
		c := CloudVersion{ID: v.ID, Time: v.Created.UnixMilli(), Size: v.Size, Manual: strings.HasPrefix(v.ID, "manual-")}
		switch {
		case v.Side():
			c.Tag = "bản riêng"
		case v.Old():
			c.Tag = "bản bị thay"
		default:
			normal++
			c.Main = normal == 1
		}
		out.Versions = append(out.Versions, c)
		if normal == 5 {
			break
		}
	}
	return out
}

// Backup puts the local save in the cloud.
func (l *Launcher) Backup(appID string) (string, error) {
	b, err := l.saves.Backup(appID, l.who(), wcs.Auto, false)
	if err != nil {
		return "", err
	}
	// not based on the newest cloud save: it was stored next to it, and only the user may promote it
	if b.Side && l.ask("Đặt save trên máy này làm bản chính?", "Save trên máy này không tiếp nối bản mới nhất trên đám mây nên đã được lưu thành bản riêng. Nếu đặt làm bản chính, các máy khác sẽ tự tải bản này về. Bản cũ vẫn còn trên đám mây.",
		"Đặt làm bản chính", "Để riêng") == 0 {
		if b, err = l.saves.Backup(appID, wcs.Who{Account: b.Account}, wcs.MainSave, false); err != nil {
			return "", err
		}
	}
	return fmt.Sprintf("Đã sao lưu %d file → bản %s", b.Files, b.ID), nil
}

// Restore writes a version over the local save, after asking.
func (l *Launcher) Restore(appID, version string) (string, error) {
	if l.ask("Khôi phục bản này từ đám mây?", "Steam sẽ bị tắt tạm thời. Hãy THOÁT GAME trước. Save hiện tại trên máy được chép sang *.wcsbak-* rồi mới ghi đè.",
		"Khôi phục", btnCancel) != 0 {
		return "", errCancelled
	}
	return l.restore(appID, version)
}

func (l *Launcher) restore(appID, version string) (string, error) {
	l.op.Lock()
	defer l.op.Unlock()
	if l.other() {
		return "", errOther
	}
	who := l.who()
	account := l.saves.Resolve(appID, who) // before Steam is closed: it may be the only one who knows
	if account == "" {
		return "", unknownAccount(cmp.Or(who.Username, "?"))
	}
	clear(l.agreed)
	if err := l.closeSteam(); err != nil {
		return "", err
	}
	r, err := l.saves.Restore(appID, version, wcs.Who{Account: account})
	if err != nil {
		return "", err
	}
	msg := fmt.Sprintf("Đã khôi phục %d file. Save cũ trên máy được giữ trong *.wcsbak-*.\nBấm Chơi. Nếu Steam hỏi \"Cloud Conflict\" thì chọn LOCAL SAVE.", r.Files)
	if r.Registry {
		msg += "\n" + registryNote
	}
	return msg, nil
}

// DeleteVersion deletes a version from the cloud, after asking.
func (l *Launcher) DeleteVersion(appID, version string) (string, error) {
	if l.ask("XOÁ VĨNH VIỄN bản này khỏi đám mây?", version+"\n\nKhông khôi phục lại được.", "Xoá", btnCancel) != 0 {
		return "", errCancelled
	}
	return "Đã xoá bản " + version + ".", l.saves.DeleteVersion(appID, version)
}

// DeleteGame deletes all of a game's saves from the cloud, after asking.
func (l *Launcher) DeleteGame(appID string) (string, error) {
	name := l.gameName(appID)
	if l.ask("XOÁ VĨNH VIỄN mọi bản save của \""+name+"\" khỏi đám mây?", "Không khôi phục lại được. Save trên máy này không bị xoá.", "Xoá hết", btnCancel) != 0 {
		return "", errCancelled
	}
	n, err := l.saves.DeleteApp(appID)
	return fmt.Sprintf("Đã xoá %d file của %q khỏi đám mây.", n, name), err
}
