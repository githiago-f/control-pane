package main

// POST /api/ingest: how a device or a script on the network hands in measurements. It is the
// only route without the login, and it opens nothing else: a write token of its own, made on
// the page (or with `control-pane token`), says who is writing. The token's name comes before
// every series it writes ("kitchen" sends "temp", the series is "kitchen.temp"), so one
// device cannot touch another's. Only the token's hash is stored.

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	maxTokens       = 50
	ingestBody      = 64 << 10
	ingestPoints    = 500
	ingestPerSecond = 5  // requests of one token, on average
	ingestBurst     = 30 // and at once
	refusedPerMin   = 30 // wrong tokens from one address before it is not listened to
)

var tokenName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)

type writeToken struct {
	Name    string `json:"name"`
	Hash    string `json:"hash"` // SHA-256: the secret is 32 random bytes, there is nothing to guess
	Created int64  `json:"created"`
}

type tokenInfo struct {
	Name     string `json:"name"`
	Created  int64  `json:"created"`
	LastUsed int64  `json:"lastUsed,omitempty"` // since the panel started
	Points   int    `json:"points"`
}

// allowance is a token bucket.
type allowance struct {
	left float64
	at   time.Time
}

func (a *allowance) take(now time.Time, perSecond, burst float64) bool {
	if a.at.IsZero() {
		a.left = burst
	} else {
		a.left = min(burst, a.left+now.Sub(a.at).Seconds()*perSecond)
	}
	a.at = now
	if a.left < 1 {
		return false
	}
	a.left--
	return true
}

type ingest struct {
	store *seriesStore
	path  string
	now   func() time.Time

	mu      sync.Mutex
	stamp   os.FileInfo // of the file: `control-pane token` may change it from outside
	tokens  map[string]writeToken
	used    map[string]*tokenInfo
	rate    map[string]*allowance
	refused map[string]*allowance
}

func newIngest(dir string, store *seriesStore) *ingest {
	return &ingest{store: store, path: filepath.Join(dir, "ingest-tokens.json"), now: time.Now,
		tokens: map[string]writeToken{}, used: map[string]*tokenInfo{}, rate: map[string]*allowance{}, refused: map[string]*allowance{}}
}

// load reads the file again when it changed. Unreadable means no token is accepted.
func (g *ingest) load() error {
	st, err := os.Stat(g.path)
	if os.IsNotExist(err) {
		g.tokens, g.stamp = map[string]writeToken{}, nil
		return nil
	}
	if err == nil && g.stamp != nil && os.SameFile(st, g.stamp) && st.ModTime().Equal(g.stamp.ModTime()) {
		return nil
	}
	var list []writeToken
	b, err := os.ReadFile(g.path)
	if err == nil {
		err = json.Unmarshal(b, &list)
	}
	g.tokens = map[string]writeToken{}
	if err != nil {
		g.stamp = nil
		return fmt.Errorf("ingest tokens: %w", err)
	}
	for _, t := range list {
		g.tokens[t.Name] = t
	}
	g.stamp = st
	return nil
}

func (g *ingest) save() error {
	list := []writeToken{}
	for _, n := range sortedKeys(g.tokens) {
		list = append(list, g.tokens[n])
	}
	b, _ := json.MarshalIndent(list, "", "  ")
	if err := writeAtomic(g.path, append(b, '\n')); err != nil {
		return err
	}
	if st, err := os.Stat(g.path); err == nil {
		g.stamp = st
	}
	return nil
}

// create makes a token and returns it, the only time it can be seen.
func (g *ingest) create(name string) (string, error) {
	if !tokenName.MatchString(name) {
		return "", errors.New("name: a-z, 0-9, _ and - (32 at most)")
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := g.load(); err != nil {
		return "", err
	}
	if _, ok := g.tokens[name]; ok {
		return "", fmt.Errorf("%s already has a token: revoke it first", name)
	}
	if len(g.tokens) >= maxTokens {
		return "", errors.New("too many tokens: revoke one that is not used")
	}
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	secret := hex.EncodeToString(b)
	g.tokens[name] = writeToken{Name: name, Hash: hashToken(secret), Created: g.now().UnixMilli()}
	if err := g.save(); err != nil {
		delete(g.tokens, name)
		return "", err
	}
	return name + "." + secret, nil
}

func (g *ingest) revoke(name string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := g.load(); err != nil {
		return err
	}
	old, ok := g.tokens[name]
	if !ok {
		return errors.New("no token named " + name)
	}
	delete(g.tokens, name)
	if err := g.save(); err != nil {
		g.tokens[name] = old
		return err
	}
	return nil
}

func (g *ingest) list() []tokenInfo {
	g.mu.Lock()
	defer g.mu.Unlock()
	_ = g.load()
	out := []tokenInfo{}
	for _, n := range sortedKeys(g.tokens) {
		x := tokenInfo{Name: n, Created: g.tokens[n].Created}
		if u := g.used[n]; u != nil {
			x.LastUsed, x.Points = u.LastUsed, u.Points
		}
		out = append(out, x)
	}
	return out
}

func hashToken(secret string) string {
	h := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(h[:])
}

// allow finds who is writing from the Authorization header; code 0 is yes.
func (g *ingest) allow(header, addr string) (name string, code int, err error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.now()
	bad := g.refused[addr]
	if bad != nil && bad.left < 1 && now.Sub(bad.at) < time.Minute {
		return "", http.StatusTooManyRequests, errors.New("too many wrong tokens: wait a minute")
	}
	if err := g.load(); err != nil {
		return "", http.StatusServiceUnavailable, errors.New("the tokens cannot be read")
	}
	name, secret, _ := strings.Cut(strings.TrimPrefix(header, "Bearer "), ".")
	t, ok := g.tokens[name]
	if !strings.HasPrefix(header, "Bearer ") || !ok || subtle.ConstantTimeCompare([]byte(hashToken(secret)), []byte(t.Hash)) != 1 {
		if bad == nil {
			if len(g.refused) > 1000 { // an address per request must not fill the memory
				clear(g.refused)
			}
			bad = &allowance{}
			g.refused[addr] = bad
		}
		bad.take(now, refusedPerMin/60.0, refusedPerMin)
		return "", http.StatusUnauthorized, errors.New("a write token is needed: Authorization: Bearer <token>")
	}
	r := g.rate[name]
	if r == nil {
		r = &allowance{}
		g.rate[name] = r
	}
	if !r.take(now, ingestPerSecond, ingestBurst) {
		return "", http.StatusTooManyRequests, errors.New("too many requests: send several points in one")
	}
	return name, 0, nil
}

// inPoint is one point as sent. Value may be a number, true/false or a short text.
type inPoint struct {
	Series string            `json:"series"`
	Value  any               `json:"value"`
	Time   any               `json:"time"` // unix seconds or milliseconds, or RFC 3339; absent = now
	Labels map[string]string `json:"labels"`
	Unit   string            `json:"unit"`
	Label  string            `json:"label"`
}

// readPoints takes {"series": ..., "value": ...}, {"points": [...]}, a bare list, or the
// short {"values": {"temp": 21.5, "humidity": 60}} (with "time" and "labels" for all).
func readPoints(b []byte) ([]inPoint, error) {
	var list []inPoint
	if b = bytes.TrimSpace(b); len(b) > 0 && b[0] == '[' {
		if err := strictJSON(b, &list); err != nil {
			return nil, err
		}
	} else {
		var in struct {
			inPoint
			Points []inPoint      `json:"points"`
			Values map[string]any `json:"values"`
		}
		if err := strictJSON(b, &in); err != nil {
			return nil, err
		}
		list = in.Points
		for _, k := range sortedKeys(in.Values) {
			list = append(list, inPoint{Series: k, Value: in.Values[k], Time: in.Time, Labels: in.Labels})
		}
		if in.Series != "" {
			list = append(list, in.inPoint)
		}
	}
	if len(list) == 0 {
		return nil, errors.New("no points: send series and value, points or values")
	}
	if len(list) > ingestPoints {
		return nil, fmt.Errorf("at most %d points in one request", ingestPoints)
	}
	return list, nil
}

func pointTime(v any) (time.Time, error) {
	switch x := v.(type) {
	case nil:
		return time.Time{}, nil
	case float64:
		if x > 0 && x < 1e11 {
			return time.UnixMilli(int64(x * 1000)), nil
		} else if x >= 1e11 && x < 1e14 {
			return time.UnixMilli(int64(x)), nil
		}
	case string:
		if t, err := time.Parse(time.RFC3339, x); err == nil {
			return t, nil
		}
	}
	return time.Time{}, errors.New("time: unix seconds, milliseconds or RFC 3339")
}

func (g *ingest) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	name, code, err := g.allow(r.Header.Get("Authorization"), clientAddr(r))
	if err != nil {
		fail(w, code, err)
		return
	}
	http.NewResponseController(w).SetReadDeadline(time.Now().Add(15 * time.Second))
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, ingestBody))
	if err != nil {
		if errors.As(err, new(*http.MaxBytesError)) {
			fail(w, http.StatusRequestEntityTooLarge, fmt.Errorf("at most %d KB in one request", ingestBody>>10))
		} else {
			fail(w, http.StatusBadRequest, errors.New("the request did not arrive whole"))
		}
		return
	}
	list, err := readPoints(b)
	if err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	stored, errs := 0, []string{}
	for i, p := range list {
		at, err := pointTime(p.Time)
		if err == nil && strings.Count(p.Series, ".") > 2 {
			err = errors.New("series: up to three parts joined by dots")
		}
		if err == nil {
			err = g.store.add("token:"+name, sample{Name: name + "." + p.Series, Labels: p.Labels, Label: p.Label, Unit: p.Unit, Value: p.Value, At: at})
		}
		if err == nil {
			stored++
		} else if len(errs) < 5 {
			errs = append(errs, fmt.Sprintf("point %d: %v", i+1, err))
		}
	}
	g.mu.Lock()
	u := g.used[name]
	if u == nil {
		u = &tokenInfo{}
		g.used[name] = u
	}
	u.LastUsed = g.now().UnixMilli()
	u.Points += stored
	g.mu.Unlock()
	if stored == 0 {
		fail(w, http.StatusUnprocessableEntity, errors.New(strings.Join(errs, "; ")))
		return
	}
	reply(w, map[string]any{"stored": stored, "ignored": len(list) - stored, "errors": errs})
}

// clientAddr: the panel listens on loopback, behind a proxy that adds the real address last.
func clientAddr(r *http.Request) string {
	f := r.Header.Get("X-Forwarded-For")
	if i := strings.LastIndex(f, ","); i >= 0 {
		f = f[i+1:]
	}
	if f = strings.TrimSpace(f); f != "" {
		return clip(f, 64)
	}
	return hostOnly(r.RemoteAddr)
}

func hostOnly(a string) string {
	if i := strings.LastIndex(a, ":"); i > 0 {
		return a[:i]
	}
	return a
}

// tokenCommand is `control-pane token …`, for the terminal. A running panel notices the change.
func tokenCommand(dir string, args []string, out io.Writer) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	g := newIngest(dir, nil)
	switch {
	case len(args) == 2 && args[0] == "new":
		t, err := g.create(args[1])
		if err == nil {
			fmt.Fprintln(out, t)
		}
		return err
	case len(args) == 2 && args[0] == "revoke":
		return g.revoke(args[1])
	case len(args) == 1 && args[0] == "list":
		for _, t := range g.list() {
			fmt.Fprintf(out, "%s\tsince %s\n", t.Name, time.UnixMilli(t.Created).Format(time.DateOnly))
		}
		return nil
	}
	return errors.New("usage: control-pane token new NAME | list | revoke NAME")
}
