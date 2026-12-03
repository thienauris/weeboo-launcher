package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"strings"
	"time"
)

const callTimeout = 15 * time.Second

// endpoints are the servers of renderer/app.js. The mock build and the tests
// point them at a local server.
type endpoints struct {
	api, jwt, bot, botPlain string
}

var liveEndpoints = endpoints{
	api:      "https://game.weeboo.vn/wp-json/account-shop/v1",
	jwt:      "https://game.weeboo.vn/wp-json/jwt-auth/v1/token",
	bot:      "https://bot.weeboo.vn/api/get-steam-session",
	botPlain: "http://bot.weeboo.vn/api/get-steam-session",
}

// doer is what the launcher needs of HTTP.
type doer interface {
	Do(*http.Request) (*http.Response, error)
}

// newHTTP behaves like src/main/api.js: HTTP/1.1, no proxy, redirects returned
// as they are.
func newHTTP() doer {
	p := new(http.Protocols)
	p.SetHTTP1(true)
	return &http.Client{
		Transport:     &http.Transport{Protocols: p, TLSHandshakeTimeout: callTimeout},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// reply is a server's answer. Status 0 means there was none.
type reply struct {
	status int
	json   any
}

func (r reply) field(key string) any { return field(r.json, key) }

// data is unwrap() of renderer/app.js: the "data" of {success, data}.
func (r reply) data() any {
	if m, ok := r.json.(map[string]any); ok {
		_, s := m["success"]
		if d, has := m["data"]; s && has {
			return d
		}
	}
	return r.json
}

func request(h doer, method, url, token string, body any, timeout time.Duration) reply {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return reply{}
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, url, rd)
	if err != nil {
		return reply{}
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	req = req.WithContext(ctx)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "") // the Electron app sends none
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	name := url[strings.LastIndex(url, "/")+1:]
	res, err := h.Do(req)
	if err != nil {
		log.Printf("%s %s: %v", method, name, err)
		return reply{}
	}
	defer res.Body.Close()
	out := reply{status: res.StatusCode}
	dec := json.NewDecoder(res.Body)
	dec.UseNumber() // ids go back to the server as they came
	if err := dec.Decode(&out.json); err != nil {
		out.json = nil
	}
	log.Printf("%s %s: %d", method, name, res.StatusCode) // never the body: it has passwords
	return out
}

/* ---------- JavaScript's rules for loosely typed answers ---------- */

func field(v any, key string) any {
	m, _ := v.(map[string]any)
	return m[key]
}

func truthy(v any) bool {
	switch v := v.(type) {
	case nil:
		return false
	case bool:
		return v
	case string:
		return v != ""
	case json.Number:
		f, _ := v.Float64()
		return f != 0
	}
	return true
}

// text is String(v), or "" for falsy values, objects and arrays.
func text(v any) string {
	if !truthy(v) {
		return ""
	}
	switch v := v.(type) {
	case string:
		return v
	case json.Number:
		return v.String()
	}
	return ""
}
