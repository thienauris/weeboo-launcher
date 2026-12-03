// Package mockserver stands in for the Weeboo servers, so that tests and mock
// builds never touch a real account or rental slot.
package mockserver

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
)

// Call is a request the server got.
type Call struct {
	Path, Token string
	Body        map[string]any
}

// Server answers as the real servers do. Set overrides an answer by path,
// or by "account-status:<action>".
type Server struct {
	*httptest.Server
	mu      sync.Mutex
	calls   []Call
	replies map[string]Reply
}

// Reply is an answer to send instead of the usual one.
type Reply struct {
	Status int
	Body   string
}

// Token is the only token the server accepts.
const Token = "mock-token"

var usual = map[string]string{
	"token":             `{"token":"` + Token + `","user_display_name":"Người chơi thử","user_email":"mock@example.com"}`,
	"profile-stats":     `{"success":true,"data":{"balance":50000}}`,
	"play-request":      `{"success":true,"data":{"order_id":9001}}`,
	"account-status":    `{"success":true,"username":"mock_steam"}`,
	"get-account":       `{"success":true,"data":{"username":"mock_steam","password":"mock pass \"1\""}}`,
	"get-steam-session": `{"success":true,"data":{"username":"bot_steam","password":"bot-pass"}}`,
	"heartbeat":         `{"success":true}`,
	"update-playtime":   `{"success":true}`,
	"my-games": `{"success":true,"data":[
		{"post_id":101,"app_id":620,"game_name":"Portal 2","access_status":"rented","play_time_minutes":135,"expire_at":"2026-12-31 00:00:00","image_url":""},
		{"post_id":102,"app_id":"413150","game_name":"Stardew Valley","access_status":"owned","play_time_minutes":0,"expire_at":null,"image_url":""},
		{"post_id":103,"app_id":1145360,"game_name":"Hades","access_status":"rented","play_time_minutes":42,"expire_at":"2026-12-20 00:00:00","image_url":""}]}`,
}

// Start starts a server on this machine.
func Start() *Server {
	s := &Server{replies: map[string]Reply{}}
	s.Server = httptest.NewServer(http.HandlerFunc(s.serve))
	return s
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
	c := Call{Path: path, Token: strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")}
	_ = json.NewDecoder(r.Body).Decode(&c.Body)
	key := path
	if a, ok := c.Body["action"].(string); ok {
		key += ":" + a
	}
	s.mu.Lock()
	s.calls = append(s.calls, c)
	rep, ok := s.replies[key]
	s.mu.Unlock()
	switch {
	case ok:
	case path != "token" && path != "google-login" && c.Token != Token:
		rep = Reply{403, `{"code":"jwt_auth_invalid_token","message":"Expired token"}`}
	case usual[path] == "":
		rep = Reply{404, `{"code":"rest_no_route"}`}
	default:
		rep = Reply{200, usual[path]}
	}
	w.WriteHeader(rep.Status)
	_, _ = w.Write([]byte(rep.Body))
}

// Set makes the server answer key with a reply.
func (s *Server) Set(key string, status int, body string) {
	s.mu.Lock()
	s.replies[key] = Reply{status, body}
	s.mu.Unlock()
}

// Calls returns the requests so far.
func (s *Server) Calls() []Call {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Call(nil), s.calls...)
}
