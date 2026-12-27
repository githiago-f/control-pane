package main

// A source is where data comes from; an action is the same thing with side effects. Both are
// declared in the config and called by name: the browser never sends a URL or a command, only
// parameter values, and each value must match its declared pattern or list.
//
//	{"type": "http", "url": "${ADGUARD_URL}/control/stats", "every": "30s", "select": "top_clients"}
//	{"type": "exec", "command": ["systemctl", "is-system-running"], "parse": "text"}
//	{"type": "file", "path": "/etc/os-release", "parse": "text"}
//	{"type": "builtin", "builtin": "units"}
//
// {name} in a URL, query, header, body or command is replaced by the parameter of that name;
// ${NAME} by the environment variable.

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

type param struct {
	Label    string   `json:"label,omitempty"`
	Pattern  string   `json:"pattern,omitempty"`
	Enum     []string `json:"enum,omitempty"`
	Default  string   `json:"default,omitempty"`
	Optional bool     `json:"optional,omitempty"`
	Secret   bool     `json:"secret,omitempty"` // the page asks for it with a password field
	// "number": a number from Min to Max, passed on as one; "json": any JSON value, for
	// builtins that check it themselves;
	// "map": an object of string values (keys must match KeyPattern, values Pattern);
	// "list": strings that must each match Pattern
	Type       string   `json:"type,omitempty"`
	KeyPattern string   `json:"keyPattern,omitempty"`
	Min        *float64 `json:"min,omitempty"`
	Max        *float64 `json:"max,omitempty"`

	re, keyRe *regexp.Regexp
}

type source struct {
	Type    string            `json:"type"`
	Builtin string            `json:"builtin,omitempty"`
	URL     string            `json:"url,omitempty"`
	Method  string            `json:"method,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
	Query   map[string]string `json:"query,omitempty"`
	Body    any               `json:"body,omitempty"`
	Session bool              `json:"session,omitempty"` // forward the visitor's session cookie and Origin
	Login   *serviceLogin     `json:"login,omitempty"`   // the service has a password of its own (login.go)
	Command []string          `json:"command,omitempty"`
	Path    string            `json:"path,omitempty"`
	Broker  string            `json:"broker,omitempty"` // for type mqtt: publish Payload to Topic
	Topic   string            `json:"topic,omitempty"`
	Payload any               `json:"payload,omitempty"` // text, or JSON filled like body
	Retain  bool              `json:"retain,omitempty"`
	Parse   string            `json:"parse,omitempty"` // json (default for http), text, lines, jsonl
	Select  string            `json:"select,omitempty"`
	Every   duration          `json:"every,omitempty"` // how often the page refreshes it
	Timeout duration          `json:"timeout,omitempty"`
	Cache   duration          `json:"cache,omitempty"`
	Params  map[string]*param `json:"params,omitempty"`

	// for actions, read by the page
	Label   string          `json:"label,omitempty"`
	Confirm string          `json:"confirm,omitempty"` // text of the confirmation question
	Typed   string          `json:"typed,omitempty"`   // text to type to confirm, e.g. "{hostname}"
	Danger  bool            `json:"danger,omitempty"`
	Done    string          `json:"done,omitempty"` // message after success
	Show    json.RawMessage `json:"show,omitempty"` // widgets showing the result
	Refresh []string        `json:"refresh,omitempty"`

	name   string
	action bool
}

var builtinParams = map[string]map[string]*param{
	"series-data": {"series": {Pattern: `^[A-Za-z0-9_.,=;{}-]+$`}, "range": {Enum: sortedKeys(seriesRanges), Default: "24h"},
		"bucket": {Enum: append(sortedKeys(seriesBuckets), "all"), Optional: true}, "agg": {Enum: seriesAggs, Default: "avg"}},
	"board":               {"board": {Pattern: idPattern.String()}},
	"board-save":          {"board": {Pattern: idPattern.String()}, "rev": {Pattern: `^[0-9]{1,9}$`}, "cards": {Type: "json"}},
	"series-delete":       {"series": {Pattern: seriesID.String()}},
	"ingest-token-new":    {"name": {Pattern: tokenName.String(), Label: "name (a-z, 0-9, _ and -)"}},
	"ingest-token-revoke": {"name": {Pattern: tokenName.String()}},

	"process":        {"pid": {Pattern: `^[0-9]{1,10}$`}, "start": {Pattern: `^[0-9]{1,20}$`}},
	"history":        {"range": {Enum: []string{"15m", "1h", "6h", "24h", "7d"}, Default: "1h"}, "series": {Pattern: `^[a-z0-9_,.-]*$`, Optional: true}},
	"journal":        {"unit": {Pattern: unitName.String(), Optional: true}},
	"container-logs": {"id": {Pattern: `^[0-9a-f]{64}$`}},
	"signal":         {"pid": {Pattern: `^[0-9]{1,10}$`}, "start": {Pattern: `^[0-9]{1,20}$`}, "signal": {Enum: sortedKeys(signals)}},
	"renice":         {"pid": {Pattern: `^[0-9]{1,10}$`}, "start": {Pattern: `^[0-9]{1,20}$`}, "nice": {Pattern: `^-?[0-9]{1,2}$`, Label: "nice, -20 (first) to 19 (last)"}},
	"container":      {"id": {Pattern: `^[0-9a-f]{64}$`}, "action": {Enum: []string{"start", "stop", "restart"}}},
	"unit":           {"unit": {Pattern: unitName.String()}, "action": {Enum: []string{"start", "stop", "restart"}}},
	"power":          {"action": {Enum: []string{"reboot", "poweroff"}}, "confirm": {Pattern: `^[A-Za-z0-9.-]{1,64}$`}},
}

var builtinSources = map[string]bool{"series": true, "series-data": true, "board": true, "ingest-tokens": true, "brokers": true,
	"system": true, "procs": true, "docker": true, "info": true, "units": true,
	"process": true, "history": true, "journal": true, "container-logs": true}
var builtinActions = map[string]bool{"board-save": true, "series-delete": true, "ingest-token-new": true, "ingest-token-revoke": true,
	"signal": true, "renice": true, "container": true, "unit": true, "power": true}

// streamed sources arrive with every tick instead of being fetched
var streamed = map[string]bool{"system": true, "procs": true, "docker": true}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

var envRef = regexp.MustCompile(`\$\{([A-Z][A-Z0-9_]*)\}`)

func (s *source) prepare(name string, action bool) error {
	s.name, s.action = name, action
	if s.Type == "builtin" {
		known := builtinSources
		if action {
			known = builtinActions
		}
		if !known[s.Builtin] {
			return fmt.Errorf("unknown builtin %q (have %s)", s.Builtin, strings.Join(sortedKeys(known), ", "))
		}
		if s.Params == nil {
			s.Params = map[string]*param{}
		}
		for k, v := range builtinParams[s.Builtin] { // declared ones may narrow them
			if _, ok := s.Params[k]; !ok {
				c := *v
				s.Params[k] = &c
			}
		}
	}
	switch s.Type {
	case "builtin":
	case "http":
		if s.URL == "" {
			return errors.New("http needs a url")
		}
		if s.Login != nil {
			if err := s.Login.check(s); err != nil {
				return err
			}
		}
		if s.Method == "" {
			s.Method = map[bool]string{true: "POST", false: "GET"}[action]
		}
	case "exec":
		if len(s.Command) == 0 {
			return errors.New("exec needs a command")
		}
	case "mqtt":
		if !action {
			return errors.New("mqtt is for actions; a module's \"receive\" reads topics")
		}
		if s.Broker == "" || s.Topic == "" || s.Payload == nil {
			return errors.New("mqtt needs a broker, a topic and a payload")
		}
		if strings.ContainsAny(s.Topic, "+#") {
			return errors.New("the topic of an action has no wildcards")
		}
	case "file":
		if !strings.HasPrefix(s.Path, "/") {
			return errors.New("file needs an absolute path")
		}
	default:
		return fmt.Errorf("type %q: builtin, http, exec, file or mqtt", s.Type)
	}
	for _, text := range append(append([]string{s.URL, s.Path, s.Topic}, s.Command...), mapValues(s.Headers)...) {
		for _, m := range envRef.FindAllStringSubmatch(text, -1) {
			if _, ok := os.LookupEnv(m[1]); !ok {
				return fmt.Errorf("uses ${%s}, which is not set", m[1])
			}
		}
	}
	for k, p := range s.Params {
		if !idPattern.MatchString(k) {
			return fmt.Errorf("param %q: a-z, 0-9, - and _", k)
		}
		if p.Type == "json" && s.Type != "builtin" {
			return fmt.Errorf("param %q: json is only for builtins", k)
		}
		if p.Type == "number" && (p.Min == nil || p.Max == nil) {
			return fmt.Errorf("param %q: a number needs min and max", k)
		}
		if p.Pattern == "" && p.Enum == nil && p.Type != "number" && p.Type != "json" {
			return fmt.Errorf("param %q needs a pattern or an enum", k)
		}
		var err error
		if p.Pattern != "" {
			if p.re, err = regexp.Compile(p.Pattern); err != nil {
				return fmt.Errorf("param %q: %w", k, err)
			}
		}
		if p.Type == "map" {
			if p.KeyPattern == "" {
				return fmt.Errorf("param %q: a map needs a keyPattern", k)
			}
			if p.keyRe, err = regexp.Compile(p.KeyPattern); err != nil {
				return fmt.Errorf("param %q: %w", k, err)
			}
		}
	}
	if s.Timeout == 0 {
		s.Timeout = duration(15 * time.Second)
	}
	return nil
}

func mapValues(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for _, v := range m {
		out = append(out, v)
	}
	return out
}

func (p *param) ok(v string) bool {
	if p.Enum != nil {
		for _, e := range p.Enum {
			if v == e {
				return true
			}
		}
		return false
	}
	return p.re.MatchString(v) && !strings.ContainsAny(v, "\r\n\x00")
}

// values checks what the browser sent: every declared parameter, nothing else.
func (s *source) values(in map[string]any) (map[string]any, error) {
	out := map[string]any{}
	for k := range in {
		if s.Params[k] == nil {
			return nil, fmt.Errorf("unknown parameter %q", k)
		}
	}
	for k, p := range s.Params {
		v, given := in[k]
		if !given || v == "" {
			if p.Default != "" {
				v = p.Default
			} else if p.Optional {
				out[k] = ""
				continue
			} else if p.Type == "" {
				return nil, fmt.Errorf("%s is missing", label(k, p))
			}
		}
		switch p.Type {
		case "":
			str, isStr := v.(string)
			if !isStr {
				if f, isNum := v.(float64); isNum {
					str = strconv.FormatFloat(f, 'f', -1, 64)
				} else {
					return nil, fmt.Errorf("%s: a text value", label(k, p))
				}
			}
			if !p.ok(str) {
				return nil, fmt.Errorf("%s: %q is not allowed", label(k, p), clip(str, 40))
			}
			out[k] = str
		case "number":
			f, ok := toFloat(v)
			if _, isBool := v.(bool); !ok || isBool || math.IsNaN(f) || f < *p.Min || f > *p.Max {
				return nil, fmt.Errorf("%s: a number from %g to %g", label(k, p), *p.Min, *p.Max)
			}
			out[k] = f
		case "json":
			out[k] = v
		case "map":
			m, _ := v.(map[string]any)
			clean := map[string]any{}
			for mk, mv := range m {
				str, isStr := mv.(string)
				if !isStr || !p.keyRe.MatchString(mk) || !p.ok(str) {
					return nil, fmt.Errorf("%s: %q is not allowed", label(k, p), clip(mk, 40))
				}
				clean[mk] = str
			}
			out[k] = clean
		case "list":
			l, _ := v.([]any)
			clean := []any{}
			for _, x := range l {
				str, isStr := x.(string)
				if !isStr || !p.ok(str) {
					return nil, fmt.Errorf("%s: a value is not allowed", label(k, p))
				}
				clean = append(clean, str)
			}
			out[k] = clean
		default:
			return nil, fmt.Errorf("param %q: type %q", k, p.Type)
		}
	}
	return out, nil
}

func label(k string, p *param) string {
	if p.Label != "" {
		return p.Label
	}
	return k
}

var paramRef = regexp.MustCompile(`\{([a-z0-9][a-z0-9_-]*)\}`)

// fill replaces ${ENV} and {param}; esc escapes parameter values for where they go.
func fill(text string, vals map[string]any, esc func(string) string) string {
	text = envRef.ReplaceAllStringFunc(text, func(m string) string { return os.Getenv(m[2 : len(m)-1]) })
	return paramRef.ReplaceAllStringFunc(text, func(m string) string {
		switch v := vals[m[1:len(m)-1]].(type) {
		case string:
			return esc(v)
		case float64:
			return strconv.FormatFloat(v, 'f', -1, 64)
		}
		return m
	})
}

func same(s string) string { return s }

// fillBody: a string that is exactly "{name}" becomes the value itself (so maps and lists
// stay JSON); other strings are filled as text.
func fillBody(v any, vals map[string]any) any {
	switch v := v.(type) {
	case string:
		if m := paramRef.FindStringSubmatch(v); m != nil && m[0] == v {
			if x, ok := vals[m[1]]; ok {
				return x
			}
		}
		return fill(v, vals, same)
	case map[string]any:
		out := map[string]any{}
		for k, x := range v {
			out[k] = fillBody(x, vals)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, x := range v {
			out[i] = fillBody(x, vals)
		}
		return out
	}
	return v
}

// caller carries what a source may pass on from the visitor's request.
type caller struct {
	cookie *http.Cookie
	origin string
	addr   string
}

var httpClient = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func (s *source) fetchHTTP(ctx context.Context, vals map[string]any, who caller) (any, error) {
	if s.Login != nil {
		return s.Login.with(ctx, func(c *http.Cookie) (any, error) { return s.request(ctx, vals, who, c) })
	}
	return s.request(ctx, vals, who, nil)
}

// errLoggedOut: the service answered 401.
var errLoggedOut = errors.New("the service asks for its password")

func (s *source) request(ctx context.Context, vals map[string]any, who caller, own *http.Cookie) (any, error) {
	u, err := url.Parse(fill(s.URL, vals, url.PathEscape))
	if err != nil {
		return nil, err
	}
	if len(s.Query) > 0 {
		q := u.Query()
		for k, v := range s.Query {
			if f := fill(v, vals, same); f != "" {
				q.Set(k, f)
			}
		}
		u.RawQuery = q.Encode()
	}
	var body io.Reader
	if s.Body != nil {
		b, err := json.Marshal(fillBody(s.Body, vals))
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, s.Method, u.String(), body)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	for k, v := range s.Headers {
		req.Header.Set(k, fill(v, vals, same))
	}
	if own != nil {
		req.AddCookie(own)
	}
	if s.Session {
		if who.cookie != nil {
			req.AddCookie(&http.Cookie{Name: who.cookie.Name, Value: who.cookie.Value})
		}
		if who.origin != "" {
			req.Header.Set("Origin", who.origin)
		}
		req.Header.Set("X-Forwarded-For", who.addr)
	}
	res, err := httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%s is not answering", u.Host)
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, 16<<20))
	if err != nil {
		return nil, err
	}
	if s.Login != nil && res.StatusCode == http.StatusUnauthorized {
		return nil, errLoggedOut
	}
	if res.StatusCode >= 300 {
		var e struct{ Error, Message string }
		if json.Unmarshal(b, &e) == nil && (e.Error != "" || e.Message != "") {
			return nil, errors.New(e.Error + e.Message)
		}
		return nil, fmt.Errorf("%s answered %s: %s", u.Host, res.Status, clip(strings.TrimSpace(string(b)), 200))
	}
	return parse(b, s.Parse, "json")
}

func parse(b []byte, how, def string) (any, error) {
	if how == "" {
		how = def
	}
	switch how {
	case "json":
		if len(bytes.TrimSpace(b)) == 0 {
			return nil, nil
		}
		var v any
		err := json.Unmarshal(b, &v)
		return v, err
	case "text":
		return string(b), nil
	case "lines":
		lines := []any{}
		for _, l := range strings.Split(strings.TrimRight(string(b), "\n"), "\n") {
			if l != "" {
				lines = append(lines, l)
			}
		}
		return lines, nil
	case "jsonl":
		out := []any{}
		sc := bufio.NewScanner(bytes.NewReader(b))
		sc.Buffer(nil, 4<<20)
		for sc.Scan() {
			var v any
			if json.Unmarshal(sc.Bytes(), &v) == nil {
				out = append(out, v)
			}
		}
		return out, nil
	}
	return nil, fmt.Errorf("parse %q: json, text, lines or jsonl", how)
}

// pick follows a dotted path: "mem.total", "disks.0.name".
func pick(v any, path string) any {
	if path == "" || path == "." {
		return v
	}
	for _, k := range strings.Split(path, ".") {
		switch x := v.(type) {
		case map[string]any:
			v = x[k]
		case []any:
			i, err := strconv.Atoi(k)
			if err != nil || i < 0 || i >= len(x) {
				return nil
			}
			v = x[i]
		default:
			return nil
		}
	}
	return v
}

func toFloat(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case bool:
		if x {
			return 1, true
		}
		return 0, true
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(x), 64)
		return f, err == nil
	}
	return 0, false
}
