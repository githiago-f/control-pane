package main

// Some services have a password of their own and answer with a session cookie. A source or
// action says how to log in, with the password in a file only the panel reads:
//
//	"login": {"url": "${URL}/api/login", "body": {"password": "{password}"}, "passwordFile": "/config/local/robot.pass"}
//
// The panel logs in when the service answers 401 and keeps the cookie in memory. The page
// never sees the password or the cookie.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

type serviceLogin struct {
	URL          string `json:"url"`
	Body         any    `json:"body"`
	PasswordFile string `json:"passwordFile"`
}

func (l *serviceLogin) check(s *source) error {
	a, err1 := url.Parse(expandEnv(l.URL))
	b, err2 := url.Parse(expandEnv(s.URL))
	if err1 != nil || err2 != nil || a.Host == "" || a.Host != b.Host || a.Scheme != b.Scheme {
		return errors.New("login: needs a url on the same service as the source")
	}
	if l.Body == nil || !strings.HasPrefix(l.PasswordFile, "/") {
		return errors.New("login: needs a body and the absolute path of a passwordFile")
	}
	return nil
}

type serviceSession struct {
	mu     sync.Mutex
	cookie *http.Cookie
	failed time.Time
	err    error
}

// sessions of the services, by login URL: sources and actions of one service share it.
var serviceSessions = struct {
	sync.Mutex
	m map[string]*serviceSession
}{m: map[string]*serviceSession{}}

func (l *serviceLogin) session() *serviceSession {
	serviceSessions.Lock()
	defer serviceSessions.Unlock()
	k := expandEnv(l.URL) + "\x00" + l.PasswordFile
	s := serviceSessions.m[k]
	if s == nil {
		s = &serviceSession{}
		serviceSessions.m[k] = s
	}
	return s
}

func (l *serviceLogin) with(ctx context.Context, do func(*http.Cookie) (any, error)) (any, error) {
	s := l.session()
	s.mu.Lock()
	c := s.cookie
	s.mu.Unlock()
	if c != nil {
		if v, err := do(c); !errors.Is(err, errLoggedOut) {
			return v, err
		}
	}
	s.mu.Lock()
	if s.cookie == c { // nobody logged in meanwhile
		if s.err != nil && time.Since(s.failed) < time.Minute { // do not hammer it with a wrong password
			s.mu.Unlock()
			return nil, s.err
		}
		s.cookie, s.err = l.enter(ctx)
		s.failed = time.Now()
	}
	c, err := s.cookie, s.err
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return do(c)
}

func (l *serviceLogin) enter(ctx context.Context) (*http.Cookie, error) {
	pw, err := readLimited(l.PasswordFile, 4<<10)
	if err != nil {
		return nil, fmt.Errorf("login: %w", err)
	}
	b, err := json.Marshal(fillBody(l.Body, map[string]any{"password": strings.TrimRight(string(pw), "\r\n")}))
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", expandEnv(l.URL), bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", req.URL.Scheme+"://"+req.URL.Host) // it is the service's own login
	res, err := httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%s is not answering", req.URL.Host)
	}
	defer res.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 64<<10))
	if res.StatusCode >= 400 || len(res.Cookies()) == 0 {
		return nil, fmt.Errorf("%s did not accept the password of its passwordFile (%s)", req.URL.Host, res.Status)
	}
	c := res.Cookies()[0]
	return &http.Cookie{Name: c.Name, Value: c.Value}, nil
}
