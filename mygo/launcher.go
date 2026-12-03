package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// secrets is what the launcher needs of mygo.Secrets (Windows Credential Manager).
type secrets interface {
	Get(key string) ([]byte, error)
	Set(key string, value []byte) error
	Delete(key string) error
}

// Launcher is what the page calls.
type Launcher struct {
	http     doer
	urls     endpoints
	steam    steam
	secrets  secrets
	settings electronSettings
	hwid     string
	wait     time.Duration // between closing Steam and starting it again
	beat     time.Duration // between heartbeats

	op       sync.Mutex // held while a game starts or stops
	quitting atomic.Bool

	mu      sync.Mutex // guards what follows
	login   savedLogin
	games   []map[string]any
	stage   string
	session *session
}

// savedLogin is the part of a login that survives a restart.
type savedLogin struct {
	Token    string `json:"token"`
	Username string `json:"username"` // what the user typed
	Name     string `json:"name"`     // what the server calls them
}

// session is a rental whose account the server has locked for us.
type session struct {
	orderID    any
	game       string
	user, pass string
	started    time.Time // zero until Steam was started
	done       chan struct{}
}

const secretKey = "login"

/* ---------- login ---------- */

// User is who is logged in. Name is "" when nobody is.
type User struct {
	Name  string `json:"name"`
	Error string `json:"error"` // why the automatic login failed
}

// Boot restores the saved login, or logs in with the settings' autoLogin.
func (l *Launcher) Boot() User {
	l.mu.Lock()
	if l.login.Token == "" {
		if b, err := l.secrets.Get(secretKey); err == nil {
			_ = json.Unmarshal(b, &l.login)
		}
	}
	token := l.login.Token
	l.mu.Unlock()
	if token != "" {
		// Tokens live 7 days; without an answer the saved one is kept.
		r := l.call(token, "GET", "/profile-stats", nil, callTimeout)
		if r.status != 401 && r.status != 403 {
			return User{Name: l.saved().Name}
		}
		l.forget()
	}
	if a := l.settings.AutoLogin; a.Username != "" && a.Password != "" {
		u, err := l.Login(a.Username, a.Password)
		if err != nil {
			return User{Error: "Tự đăng nhập không được: " + err.Error()}
		}
		return u
	}
	return User{}
}

// Login asks the server for a token and keeps it.
func (l *Launcher) Login(username, password string) (User, error) {
	r := request(l.http, "POST", l.urls.jwt, "", map[string]string{"username": username, "password": password}, callTimeout)
	token := text(r.field("token"))
	switch {
	case r.status == 0:
		return User{}, errors.New("Không kết nối được máy chủ.")
	case r.status >= 500 || r.status == 429:
		return User{}, fmt.Errorf("Máy chủ đang lỗi (%d). Thử lại sau.", r.status)
	case r.status != 200 || token == "":
		return User{}, errors.New("Sai tài khoản hoặc mật khẩu.")
	}
	name := text(r.field("user_display_name"))
	if name == "" {
		name = username
	}
	s := savedLogin{Token: token, Username: username, Name: name}
	l.mu.Lock()
	l.login = s
	l.mu.Unlock()
	b, _ := json.Marshal(s)
	if err := l.secrets.Set(secretKey, b); err != nil {
		log.Printf("the login is not remembered: %v", err)
	}
	return User{Name: name}, nil
}

// Logout ends the running session, which needs the token, then drops it.
func (l *Launcher) Logout() string {
	l.op.Lock()
	defer l.op.Unlock()
	msg := l.end(callTimeout)
	l.forget()
	return msg
}

func (l *Launcher) saved() savedLogin {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.login
}

func (l *Launcher) forget() {
	l.mu.Lock()
	l.login = savedLogin{}
	l.games = nil
	l.mu.Unlock()
	if err := l.secrets.Delete(secretKey); err != nil {
		log.Printf("forget the login: %v", err)
	}
}

func (l *Launcher) call(token, method, path string, body any, timeout time.Duration) reply {
	return request(l.http, method, l.urls.api+path, token, body, timeout)
}

func expired(r reply) bool {
	return r.status == 401 || r.status == 403 && strings.HasPrefix(text(r.field("code")), "jwt_auth")
}

// authed calls the API as the user. When the token has expired it logs in
// again with autoLogin, if that is the same user, and calls once more.
func (l *Launcher) authed(method, path string, body any, timeout time.Duration) reply {
	s := l.saved()
	r := l.call(s.Token, method, path, body, timeout)
	if !expired(r) {
		return r
	}
	a := l.settings.AutoLogin
	if a.Password != "" && a.Username == s.Username {
		if _, err := l.Login(a.Username, a.Password); err == nil {
			return l.call(l.saved().Token, method, path, body, timeout)
		}
	}
	return r
}

/* ---------- my games ---------- */

// Game is a game the user owns or rents.
type Game struct {
	PostID  string `json:"postId"`
	Name    string `json:"name"`
	Image   string `json:"image"`
	Owned   bool   `json:"owned"`
	Minutes int64  `json:"minutes"`
	Expires string `json:"expires"`
}

const loginExpired = "Phiên đăng nhập đã hết hạn. Đăng nhập lại."

// Games lists the user's games.
func (l *Launcher) Games() ([]Game, error) {
	r := l.authed("GET", "/my-games", nil, callTimeout)
	if r.status == 401 || r.status == 403 {
		return nil, errors.New(loginExpired)
	}
	if r.status != 200 {
		return nil, fmt.Errorf("Không tải được danh sách game (%d).", r.status)
	}
	list, _ := r.data().([]any)
	var raw []map[string]any
	out := []Game{}
	for _, v := range list {
		g, ok := v.(map[string]any)
		if !ok {
			continue
		}
		raw = append(raw, g)
		n, _ := g["play_time_minutes"].(json.Number)
		minutes, _ := n.Int64()
		exp := text(g["expire_at"])
		out = append(out, Game{
			PostID: text(g["post_id"]), Name: text(g["game_name"]), Image: text(g["image_url"]),
			Owned: text(g["access_status"]) == "owned", Minutes: minutes, Expires: exp[:min(10, len(exp))],
		})
	}
	l.mu.Lock()
	l.games = raw
	l.mu.Unlock()
	return out, nil
}

/* ---------- play ---------- */

// Status is what the Play screen shows.
type Status struct {
	Stage   string `json:"stage"` // what a starting game waits for
	Playing bool   `json:"playing"`
	Game    string `json:"game"`
	Minutes int    `json:"minutes"`
	User    string `json:"user"`
	Pass    string `json:"pass"`
}

func (l *Launcher) Status() Status {
	l.mu.Lock()
	defer l.mu.Unlock()
	st := Status{Stage: l.stage}
	if s := l.session; s != nil && !s.started.IsZero() {
		st.Playing, st.Game, st.User, st.Pass = true, s.game, s.user, s.pass
		st.Minutes = int(time.Since(s.started).Minutes())
	}
	return st
}

func (l *Launcher) setStage(s string) {
	l.mu.Lock()
	l.stage = s
	l.mu.Unlock()
}

var errQuitting = errors.New("Launcher đang đóng.")

// Play is playGame() of renderer/app.js and steam:launchLogin of main.js,
// without cloud saves: agreed says that the user accepted that.
func (l *Launcher) Play(postID string, agreed bool) (msg string, err error) {
	if !agreed {
		return "", errors.New("Cần đồng ý chơi không có lưu save trước.")
	}
	l.op.Lock()
	defer l.op.Unlock()
	defer l.setStage("")

	var g map[string]any
	l.mu.Lock()
	for _, v := range l.games {
		if text(v["post_id"]) == postID {
			g = v
		}
	}
	l.mu.Unlock()
	if g == nil || postID == "" {
		return "", errors.New("Không tìm thấy game trong danh sách.")
	}
	exe := l.steam.FindExe()
	if exe == "" { // before the server counts a play
		return "", errors.New("Không tìm thấy Steam trên máy! Hãy cài Steam hoặc kiểm tra lại.")
	}
	l.end(callTimeout) // starting another game ends the previous session first
	if l.quitting.Load() {
		return "", errQuitting
	}

	l.setStage("Lấy thông tin tài khoản...")
	r := l.authed("POST", "/play-request", map[string]any{"post_id": g["post_id"], "hwid": l.hwid}, callTimeout)
	d := r.data()
	orderID := field(d, "order_id")
	if !truthy(orderID) {
		orderID = field(field(d, "data"), "order_id")
	}
	if r.status != 200 || field(d, "success") == false || !truthy(orderID) {
		return "", serverError(r, "play-request")
	}
	if l.quitting.Load() {
		return "", errQuitting
	}

	l.setStage("Kiểm tra trạng thái online...")
	lock := l.authed("POST", "/account-status", map[string]string{"order_id": text(orderID), "action": "lock_online"}, callTimeout)
	if !truthy(lock.field("success")) {
		return "", serverError(lock, "lock_online")
	}
	// From here on the account is locked, so every way out unlocks it.
	s := &session{orderID: orderID, game: text(g["game_name"]), done: make(chan struct{})}
	l.mu.Lock()
	l.session = s
	l.mu.Unlock()
	defer func() {
		if err != nil {
			if m := l.end(callTimeout); m != "" {
				err = errors.New(err.Error() + " " + m)
			}
		}
	}()
	user := text(lock.field("username"))
	if user == "" {
		return "", serverError(lock, "lock_online")
	}

	acc := l.authed("POST", "/user/get-account", map[string]string{"order_id": text(orderID)}, callTimeout)
	var cred any
	if acc.status == 200 && truthy(acc.field("success")) && truthy(field(acc.field("data"), "password")) {
		cred = acc.field("data")
	} else {
		l.setStage("Đang lấy thông tin đăng nhập Steam...")
		cred = l.botSession(text(orderID))
	}
	pass := text(field(cred, "password"))
	if u := text(field(cred, "username")); u != "" {
		user = u
	}
	if l.quitting.Load() {
		return "", errQuitting
	}

	l.setStage("Đang mở Steam và đăng nhập...")
	l.steam.Kill()
	time.Sleep(l.wait)
	if l.quitting.Load() {
		return "", errQuitting
	}
	l.steam.SetAutoLogin(user)
	var args []string
	if pass != "" {
		args = append(args, "-login", user, pass)
	}
	if id := text(g["app_id"]); id != "" {
		args = append(args, "-applaunch", id)
	}
	if err := l.steam.Launch(exe, args); err != nil {
		log.Printf("start steam: %v", err)
		return "", errors.New("Không mở được Steam.")
	}

	l.mu.Lock()
	s.user, s.pass, s.started = user, pass, time.Now()
	l.mu.Unlock()
	go l.heartbeat(s)
	if pass == "" {
		return "Máy chủ không trả mật khẩu. Steam đã mở với tên tài khoản, hãy đăng nhập tay nếu được hỏi.", nil
	}
	return "Đã mở Steam và gửi lệnh vào game.", nil
}

// botSession is the fallback for when get-account gives no password.
func (l *Launcher) botSession(orderID string) any {
	body := map[string]string{"order_id": orderID}
	r := request(l.http, "POST", l.urls.bot, l.saved().Token, body, callTimeout)
	if r.status == 301 || r.status == 302 { // the server redirects https to http
		r = request(l.http, "POST", l.urls.botPlain, l.saved().Token, body, callTimeout)
	}
	if r.status != 200 || !truthy(r.field("success")) {
		return nil
	}
	if d := r.field("data"); truthy(d) {
		return d
	}
	return r.json
}

func (l *Launcher) heartbeat(s *session) {
	t := time.NewTicker(l.beat)
	defer t.Stop()
	for {
		select {
		case <-s.done:
			return
		case <-t.C:
			l.authed("POST", "/heartbeat", map[string]any{"order_id": s.orderID, "ping_minutes": 1}, callTimeout)
		}
	}
}

// Stop ends the session. It returns a warning, or "".
func (l *Launcher) Stop() string {
	l.op.Lock()
	defer l.op.Unlock()
	return l.end(callTimeout)
}

// Quit ends the session as the app closes, and keeps a starting game from
// starting. It gives the play time less time, for the unlock to get through.
func (l *Launcher) Quit() {
	l.quitting.Store(true)
	l.op.Lock()
	defer l.op.Unlock()
	l.end(3 * time.Second)
}

// end is stopPlay() of renderer/app.js. l.op must be held.
func (l *Launcher) end(playtimeTimeout time.Duration) string {
	l.mu.Lock()
	s := l.session
	l.session = nil
	l.mu.Unlock()
	if s == nil {
		return ""
	}
	close(s.done)
	if !s.started.IsZero() {
		mins := max(1, int(time.Since(s.started).Minutes()))
		l.authed("POST", "/update-playtime", map[string]any{"order_id": s.orderID, "played_minutes": mins}, playtimeTimeout)
	}
	for range 2 {
		r := l.authed("POST", "/account-status", map[string]string{"order_id": text(s.orderID), "action": "unlock_online"}, callTimeout)
		if r.status == 200 && r.field("success") != false {
			return ""
		}
	}
	return "Chưa mở khoá được tài khoản thuê trên máy chủ."
}

// serverError is the server's own message, or the name of what failed.
func serverError(r reply, what string) error {
	for _, v := range []any{field(r.data(), "message"), r.field("message")} {
		if m := text(v); m != "" {
			return errors.New(m)
		}
	}
	if r.status == 0 {
		return errors.New("Không kết nối được máy chủ.")
	}
	return fmt.Errorf("Lỗi %s (%d)", what, r.status)
}
