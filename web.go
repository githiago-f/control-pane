package main

import (
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"mime"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"
)

//go:embed static
var staticFS embed.FS

type server struct {
	env  config
	eng  *engine
	auth *http.Client
	// how often an open stream checks that its session still exists
	recheck time.Duration
}

func newServer(env config, e *engine) *server {
	return &server{env: env, eng: e, recheck: 20 * time.Second, auth: &http.Client{
		Timeout:       5 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

func (s *server) routes() http.Handler {
	static, err := fs.Sub(staticFS, "static")
	if err != nil {
		panic(err)
	}
	files := http.FileServerFS(static)
	mux := http.NewServeMux()
	b := s.env.base
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "ok") })
	if b != "" {
		mux.Handle("GET "+b, http.RedirectHandler(b+"/", http.StatusPermanentRedirect))
	}
	mux.Handle("GET "+b+"/api/config", s.api(s.config))
	mux.Handle("GET "+b+"/api/stream", s.api(s.stream))
	mux.Handle("GET "+b+"/api/source/{name}", s.api(s.source))
	mux.Handle("POST "+b+"/api/action/{name}", s.api(s.action))
	mux.Handle("POST "+b+"/api/ingest", s.eng.ingest) // no login: a write token of its own (ingest.go)
	mux.Handle("GET "+b+"/x/{file...}", s.page(http.HandlerFunc(s.asset)))
	mux.Handle("GET "+b+"/", s.page(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rel := strings.TrimPrefix(r.URL.Path, b)
		if to, ok := s.eng.config().Redirects[rel]; ok {
			http.Redirect(w, r, to, http.StatusSeeOther)
			return
		}
		if rel != "/" {
			if _, err := fs.Stat(static, strings.TrimPrefix(path.Clean(rel), "/")); err != nil {
				http.NotFound(w, r)
				return
			}
		}
		http.StripPrefix(b, files).ServeHTTP(w, r)
	})))
	return securityHeaders(mux)
}

func securityHeaders(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "same-origin")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		h.ServeHTTP(w, r)
	})
}

// ---------------------------------------------------------------- auth

var errAuthDown = errors.New("the login service is not answering, so sessions cannot be checked")

func (s *server) cookieName() string {
	if c := s.eng.config().Cookie; c != "" {
		return c
	}
	return "lab_session"
}

// loggedIn asks the login service about the session each time: logging out or rotating the
// password there takes effect here at once.
func (s *server) loggedIn(r *http.Request) (bool, error) {
	if s.env.authURL == "off" {
		return true, nil
	}
	c, err := r.Cookie(s.cookieName())
	if err != nil {
		return false, nil
	}
	req, err := http.NewRequestWithContext(r.Context(), "GET", s.env.authURL, nil)
	if err != nil {
		return false, err
	}
	req.AddCookie(&http.Cookie{Name: c.Name, Value: c.Value})
	res, err := s.auth.Do(req)
	if err != nil {
		return false, errAuthDown
	}
	res.Body.Close()
	return res.StatusCode == http.StatusOK, nil
}

func (s *server) page(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ok, err := s.loggedIn(r)
		if err != nil {
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
			return
		}
		if !ok {
			login := s.eng.config().Login
			if login == "" {
				http.Error(w, "not logged in", http.StatusUnauthorized)
				return
			}
			http.Redirect(w, r, strings.ReplaceAll(login, "{next}", url.QueryEscape(r.URL.RequestURI())), http.StatusSeeOther)
			return
		}
		h.ServeHTTP(w, r)
	})
}

// sameOrigin stops other sites from posting with the visitor's session: the browser's Origin
// has to be the very host this request was sent to.
func sameOrigin(r *http.Request) bool {
	u, err := url.Parse(r.Header.Get("Origin"))
	return err == nil && u.Host != "" && u.Host == r.Host
}

func (s *server) api(h http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ok, err := s.loggedIn(r)
		switch {
		case err != nil:
			fail(w, http.StatusServiceUnavailable, err)
		case !ok:
			fail(w, http.StatusUnauthorized, errors.New("not logged in"))
		case r.Method == http.MethodPost && !sameOrigin(r):
			fail(w, http.StatusForbidden, errors.New("cross-site request refused"))
		default:
			h(w, r)
		}
	})
}

func (s *server) who(r *http.Request) caller {
	c, _ := r.Cookie(s.cookieName())
	addr := r.Header.Get("X-Forwarded-For")
	if addr == "" {
		addr = r.RemoteAddr
	}
	return caller{cookie: c, origin: r.Header.Get("Origin"), addr: addr}
}

// ---------------------------------------------------------------- replies

func reply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(v); err != nil {
		log.Printf("reply: %v", err)
	}
}

func fail(w http.ResponseWriter, code int, err error) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
}

// what the page learns about sources and actions: never URLs or commands
type sourceInfo struct {
	Stream  string            `json:"stream,omitempty"` // the key of the tick it arrives in
	Every   duration          `json:"every,omitempty"`
	Params  map[string]*param `json:"params,omitempty"`
	Label   string            `json:"label,omitempty"`
	Confirm string            `json:"confirm,omitempty"`
	Typed   string            `json:"typed,omitempty"`
	Danger  bool              `json:"danger,omitempty"`
	Done    string            `json:"done,omitempty"`
	Show    json.RawMessage   `json:"show,omitempty"`
	Refresh []string          `json:"refresh,omitempty"`
}

func describe(m map[string]*source) map[string]sourceInfo {
	out := map[string]sourceInfo{}
	for k, s := range m {
		stream := ""
		if s.Type == "builtin" && streamed[s.Builtin] && !s.action {
			stream = s.Builtin
		}
		out[k] = sourceInfo{Stream: stream, Every: s.Every, Params: s.Params,
			Label: s.Label, Confirm: s.Confirm, Typed: s.Typed, Danger: s.Danger, Done: s.Done, Show: s.Show, Refresh: s.Refresh}
	}
	return out
}

func (s *server) config(w http.ResponseWriter, _ *http.Request) {
	p := s.eng.config()
	type tabInfo struct {
		ID      string                `json:"id"`
		Title   string                `json:"title"`
		Layout  json.RawMessage       `json:"layout,omitempty"`
		Widgets []json.RawMessage     `json:"widgets"`
		Sources map[string]sourceInfo `json:"sources"`
		Actions map[string]sourceInfo `json:"actions"`
	}
	tabs := make([]tabInfo, 0, len(p.Tabs))
	for _, t := range p.Tabs {
		tabs = append(tabs, tabInfo{t.ID, t.Title, t.Layout, t.Widgets, describe(t.Sources), describe(t.Actions)})
	}
	asset := func(dir string, names []string) []string {
		out := []string{}
		for _, n := range names {
			out = append(out, "x/"+dir+"/"+n)
		}
		return out
	}
	errs := append([]string{}, p.Errors...)
	s.eng.mu.RLock()
	if s.eng.routeErr != "" {
		errs = append(errs, s.eng.routeErr)
	}
	s.eng.mu.RUnlock()
	reply(w, map[string]any{
		"title": p.Title, "logout": p.Logout, "links": append(append([]link{}, p.Links...), p.Routes.links()...),
		"buttons": p.Buttons, "tabs": tabs, "sources": describe(p.Sources), "actions": describe(p.Actions),
		"theme": p.Theme, "formats": p.Formats, "extra": p.Extra, "defaults": p.Defaults, "errors": errs,
		"scripts": asset("widgets", p.Scripts), "styles": asset("assets", p.Styles),
		"info": s.eng.info, "interval": s.env.interval.Milliseconds(), "stamp": len(p.stamp),
	})
}

func (s *server) stream(w http.ResponseWriter, r *http.Request) {
	rc := http.NewResponseController(w)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("X-Accel-Buffering", "no")
	ch := s.eng.hub.subscribe()
	defer s.eng.hub.unsubscribe(ch)
	write := func(event string, data []byte) bool {
		_ = rc.SetWriteDeadline(time.Now().Add(15 * time.Second)) // a phone that went away
		_, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, data)
		return err == nil && rc.Flush() == nil
	}
	if !write("hello", []byte("{}")) {
		return
	}
	check := time.NewTicker(s.recheck)
	defer check.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case b := <-ch:
			event := "tick"
			if string(b) == `{"config":true}` {
				event = "config"
			}
			if !write(event, b) {
				return
			}
		case <-check.C:
			if ok, err := s.loggedIn(r); err == nil && !ok {
				write("logout", []byte("{}"))
				return
			}
		}
	}
}

func status(err error) int {
	if errors.Is(err, errNotFound) {
		return http.StatusNotFound
	}
	if errors.As(err, new(badRequest)) {
		return http.StatusBadRequest
	}
	return http.StatusBadGateway
}

func (s *server) source(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	tabID := q.Get("tab")
	params := map[string]any{}
	for k, v := range q {
		if k != "tab" && len(v) > 0 {
			params[k] = v[0]
		}
	}
	v, err := s.eng.fetch(r.Context(), tabID, r.PathValue("name"), params, s.who(r))
	if err != nil {
		fail(w, status(err), err)
		return
	}
	reply(w, map[string]any{"data": v})
}

func (s *server) action(w http.ResponseWriter, r *http.Request) {
	var params map[string]any
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&params); err != nil {
		fail(w, http.StatusBadRequest, errors.New("bad request"))
		return
	}
	v, err := s.eng.act(r.Context(), r.URL.Query().Get("tab"), r.PathValue("name"), params, s.who(r))
	if err != nil {
		code := status(err)
		if code == http.StatusBadGateway { // the action ran and failed
			code = http.StatusConflict
		}
		fail(w, code, err)
		return
	}
	reply(w, map[string]any{"data": v})
}

// asset serves widgets/*.js and assets/* of the config layers.
func (s *server) asset(w http.ResponseWriter, r *http.Request) {
	name := path.Clean(r.PathValue("file"))
	b, err := s.eng.asset(name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	ct := mime.TypeByExtension(path.Ext(name))
	if ct == "" || strings.HasPrefix(ct, "text/html") {
		ct = "application/octet-stream" // never served as a page
	}
	w.Header().Set("Content-Type", ct)
	w.Write(b)
}
