package main

// The panel is described by JSON files, read from layers: the defaults built into the binary
// (config/), then each directory of CONFIG_DIRS in order. A later layer's file replaces the
// earlier one with the same path, except panel.json, theme.json, routes.json and modules, whose
// keys are merged, so a layer can add one source or one route without repeating the rest.
//
//	panel.json       title, links, header buttons, sources, actions, history series
//	theme.json       CSS variables, gradients, chart palette
//	routes.json      other services Caddy serves (see routes.go)
//	tabs/<id>.json   one tab each: layout, widgets, and its own sources and actions
//	modules/<id>.json  one device each: what it measures and what it can do (see modules.go)
//	widgets/*.js     extra widget types; assets/*  styles, images

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"regexp"
	"sort"
	"strings"
	"time"
)

type link struct {
	Label string `json:"label"`
	Href  string `json:"href"`
}

type panelConfig struct {
	Title     string                 `json:"title"`
	Login     string                 `json:"login"`  // where to send a visitor without a session; {next} is the page
	Logout    string                 `json:"logout"` // POSTed by the log out button ("" = no button)
	Cookie    string                 `json:"cookie"` // the session cookie the auth service reads
	Links     []link                 `json:"links"`
	Buttons   []json.RawMessage      `json:"buttons"` // header buttons, as widgets of type "button"
	Redirects map[string]string      `json:"redirects"`
	Scripts   []string               `json:"scripts"` // extra widget code, from widgets/
	Styles    []string               `json:"styles"`  // extra CSS, from assets/
	Sources   map[string]*source     `json:"sources"`
	Actions   map[string]*source     `json:"actions"`
	History   historyConfig          `json:"history"`
	Formats   map[string]string      `json:"formats"` // named templates the page can reuse
	Extra     map[string]any         `json:"extra"`   // anything custom widgets want
	Defaults  map[string]any         `json:"defaults"`
	MQTT      map[string]*broker     `json:"mqtt"` // brokers, by the name modules and actions use
	Theme     map[string]any         `json:"-"`
	Tabs      []*tab                 `json:"-"`
	Routes    *routesConfig          `json:"-"`
	Assets    map[string]fs.FS       `json:"-"` // served file -> layer it comes from
	Errors    []string               `json:"-"`
	Modules   []*module              `json:"-"`
	Declared  map[string]*seriesDecl `json:"-"`
	Receive   []*receive             `json:"-"`
	Poll      []*poll                `json:"-"`
	stamp     string
}

type historyConfig struct {
	Series []*seriesDef `json:"series"`
}

type seriesDef struct {
	Name   string   `json:"name"`
	Source string   `json:"source"`
	Path   string   `json:"path"`
	Rate   bool     `json:"rate"`  // a counter: store its change per second
	Scale  float64  `json:"scale"` // multiply by (0 = 1)
	Every  duration `json:"every"` // how often to poll a source that is not streamed (default 1m)
}

type tab struct {
	ID      string             `json:"id"`
	Title   string             `json:"title"`
	Order   int                `json:"order"`
	Enabled *bool              `json:"enabled,omitempty"`
	Layout  json.RawMessage    `json:"layout,omitempty"`
	Widgets []json.RawMessage  `json:"widgets"`
	Sources map[string]*source `json:"sources,omitempty"`
	Actions map[string]*source `json:"actions,omitempty"`
}

// duration reads "2s", "5m" from JSON.
type duration time.Duration

func (d *duration) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return fmt.Errorf("a duration like \"30s\": %w", err)
	}
	v, err := time.ParseDuration(s)
	*d = duration(v)
	return err
}

func (d duration) MarshalJSON() ([]byte, error) { return json.Marshal(time.Duration(d).Milliseconds()) }

var idPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,40}$`)

// strictJSON refuses unknown fields: a typo in a config file is an error, not a silent no-op.
func strictJSON(b []byte, v any) error {
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	return d.Decode(v)
}

// loadPanel reads every layer. It returns an error only when nothing usable is left; smaller
// problems (one bad tab) are listed in Errors and shown on the page.
func loadPanel(layers []fs.FS, names []string) (*panelConfig, error) {
	p := &panelConfig{Sources: map[string]*source{}, Actions: map[string]*source{}, Theme: map[string]any{},
		Redirects: map[string]string{}, Formats: map[string]string{}, Extra: map[string]any{}, Defaults: map[string]any{},
		Assets: map[string]fs.FS{}, MQTT: map[string]*broker{}, Declared: map[string]*seriesDecl{}}
	modules := map[string]map[string]any{}
	tabs := map[string]*tab{}
	var stamp strings.Builder
	series := map[string]int{}
	for li, layer := range layers {
		where := names[li]
		errf := func(file string, err error) { p.Errors = append(p.Errors, fmt.Sprintf("%s/%s: %v", where, file, err)) }
		_ = fs.WalkDir(layer, ".", func(name string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			if info, err := d.Info(); err == nil {
				fmt.Fprintf(&stamp, "%d:%s:%d:%d;", li, name, info.Size(), info.ModTime().UnixNano())
			}
			b, err := fs.ReadFile(layer, name)
			if err != nil {
				errf(name, err)
				return nil
			}
			switch dir := path.Dir(name); {
			case name == "panel.json":
				var l panelConfig
				if err := strictJSON(b, &l); err != nil {
					errf(name, err)
					return nil
				}
				p.merge(&l, series)
			case name == "theme.json":
				var t map[string]any
				if err := json.Unmarshal(b, &t); err != nil {
					errf(name, err)
					return nil
				}
				mergeMaps(p.Theme, t)
			case name == "routes.json":
				var r routesConfig
				if err := strictJSON(b, &r); err != nil {
					errf(name, err)
					return nil
				}
				p.Routes = p.Routes.merge(&r)
			case dir == "tabs" && strings.HasSuffix(name, ".json"):
				var t tab
				if err := strictJSON(b, &t); err != nil {
					errf(name, err)
					return nil
				}
				if t.ID == "" {
					t.ID = strings.TrimSuffix(path.Base(name), ".json")
				}
				if !idPattern.MatchString(t.ID) {
					errf(name, fmt.Errorf("id %q: a-z, 0-9, - and _", t.ID))
					return nil
				}
				tabs[t.ID] = &t
			case dir == "modules" && strings.HasSuffix(name, ".json"):
				var m map[string]any
				if err := json.Unmarshal(b, &m); err != nil {
					errf(name, err)
					return nil
				}
				id := strings.TrimSuffix(path.Base(name), ".json")
				if !idPattern.MatchString(id) {
					errf(name, fmt.Errorf("file name %q: a-z, 0-9, - and _", id))
					return nil
				}
				if modules[id] == nil {
					modules[id] = map[string]any{}
				}
				mergeMaps(modules[id], m)
			case dir == "widgets" || dir == "assets":
				p.Assets[name] = layer
			}
			return nil
		})
	}
	for _, t := range tabs {
		if t.Enabled == nil || *t.Enabled {
			p.Tabs = append(p.Tabs, t)
		}
	}
	sort.SliceStable(p.Tabs, func(i, j int) bool {
		if p.Tabs[i].Order != p.Tabs[j].Order {
			return p.Tabs[i].Order < p.Tabs[j].Order
		}
		return p.Tabs[i].ID < p.Tabs[j].ID
	})
	p.stamp = stamp.String()
	for _, name := range sortedKeys(p.MQTT) {
		if _, err := p.MQTT[name].address(); err != nil {
			p.Errors = append(p.Errors, fmt.Sprintf("mqtt %q: %v", name, err))
			delete(p.MQTT, name)
		}
	}
	p.addModules(modules)
	p.check()
	if len(p.Tabs) == 0 {
		return p, errors.New("no tabs: " + strings.Join(p.Errors, "; "))
	}
	return p, nil
}

func (p *panelConfig) merge(l *panelConfig, series map[string]int) {
	set := func(dst *string, v string) {
		if v != "" {
			*dst = v
		}
	}
	set(&p.Title, l.Title)
	set(&p.Login, l.Login)
	set(&p.Cookie, l.Cookie)
	if l.Logout != "" {
		p.Logout = l.Logout
		if l.Logout == "none" {
			p.Logout = ""
		}
	}
	if l.Links != nil {
		p.Links = l.Links
	}
	if l.Buttons != nil {
		p.Buttons = l.Buttons
	}
	p.Scripts = append(p.Scripts, l.Scripts...)
	p.Styles = append(p.Styles, l.Styles...)
	for k, v := range l.Redirects {
		p.Redirects[k] = v
	}
	for k, v := range l.Sources {
		p.Sources[k] = v
	}
	for k, v := range l.Actions {
		p.Actions[k] = v
	}
	for k, v := range l.MQTT {
		if v != nil {
			p.MQTT[k] = v
		}
	}
	for k, v := range l.Formats {
		p.Formats[k] = v
	}
	mergeMaps(p.Extra, l.Extra)
	mergeMaps(p.Defaults, l.Defaults)
	for _, s := range l.History.Series { // same name: replaced
		if i, ok := series[s.Name]; ok {
			p.History.Series[i] = s
		} else {
			series[s.Name] = len(p.History.Series)
			p.History.Series = append(p.History.Series, s)
		}
	}
}

func mergeMaps(dst, src map[string]any) {
	for k, v := range src {
		if sv, ok := v.(map[string]any); ok {
			if dv, ok := dst[k].(map[string]any); ok {
				mergeMaps(dv, sv)
				continue
			}
		}
		dst[k] = v
	}
}

// source finds a source (or action) by name: the tab's own first, then the panel's.
func (p *panelConfig) lookup(tabID, name string, actions bool) *source {
	for _, t := range p.Tabs {
		if t.ID == tabID {
			m := t.Sources
			if actions {
				m = t.Actions
			}
			if s := m[name]; s != nil {
				return s
			}
		}
	}
	if actions {
		return p.Actions[name]
	}
	return p.Sources[name]
}

// check prepares every source and action and verifies that widgets only name ones that exist.
func (p *panelConfig) check() {
	prep := func(where string, m map[string]*source, action bool) {
		for _, name := range sortedKeys(m) {
			s := m[name]
			err := s.prepare(name, action)
			if err == nil && s.Type == "mqtt" && p.MQTT[s.Broker] == nil {
				err = fmt.Errorf("no MQTT broker named %q", s.Broker)
			}
			if err != nil {
				p.Errors = append(p.Errors, fmt.Sprintf("%s %q: %v", where, name, err))
				delete(m, name)
			}
		}
	}
	prep("source", p.Sources, false)
	prep("action", p.Actions, true)
	for _, t := range p.Tabs {
		prep("tab "+t.ID+": source", t.Sources, false)
		prep("tab "+t.ID+": action", t.Actions, true)
		for _, w := range t.Widgets {
			p.checkRefs("tab "+t.ID, t.ID, w)
		}
	}
	for _, m := range p.Modules {
		for _, c := range m.Cards {
			if !m.Enabled {
				break
			}
			if c.Source != "" && p.lookup("", c.Source, false) == nil {
				p.Errors = append(p.Errors, fmt.Sprintf("module %s: card %q: no source named %q", m.ID, c.ID, c.Source))
			}
			for _, w := range c.Widgets {
				p.checkRefs("module "+m.ID, "", w)
			}
		}
	}
	for _, b := range p.Buttons {
		p.checkRefs("header button", "", b)
	}
	kept := p.History.Series[:0]
	for _, s := range p.History.Series {
		if s.Name == "" || s.Source == "" || p.lookup("", s.Source, false) == nil {
			p.Errors = append(p.Errors, fmt.Sprintf("history series %q: needs a name and a panel source (%q)", s.Name, s.Source))
			continue
		}
		kept = append(kept, s)
	}
	p.History.Series = kept
	if p.Routes != nil {
		p.Errors = append(p.Errors, p.Routes.check()...)
	}
}

// checkRefs walks a widget's JSON for "source" and "action" keys.
func (p *panelConfig) checkRefs(where, tabID string, raw json.RawMessage) {
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		p.Errors = append(p.Errors, where+": "+err.Error())
		return
	}
	var walk func(any)
	walk = func(v any) {
		switch v := v.(type) {
		case map[string]any:
			for k, x := range v {
				if s, ok := x.(string); ok && (k == "source" || k == "action") && p.lookup(tabID, s, k == "action") == nil {
					p.Errors = append(p.Errors, fmt.Sprintf("%s: no %s named %q", where, k, s))
				}
				if k != "params" { // parameter values, not references
					walk(x)
				}
			}
		case []any:
			for _, x := range v {
				walk(x)
			}
		}
	}
	walk(v)
}

// dirLayers are the CONFIG_DIRS that exist; a missing one is not an error (optional layers).
func dirLayers(dirs string) ([]fs.FS, []string) {
	var layers []fs.FS
	var names []string
	for _, d := range strings.Split(dirs, ":") {
		if d == "" {
			continue
		}
		if st, err := os.Stat(d); err == nil && st.IsDir() {
			layers = append(layers, os.DirFS(d))
			names = append(names, d)
		}
	}
	return layers, names
}
