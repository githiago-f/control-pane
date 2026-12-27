package main

// A module is one device or service of the house, in one file of a layer:
// modules/<id>.json. It says where its measurements come from (MQTT topics, polled
// sources), what can be done with it (actions) and which cards it offers to a board. A
// module is off until a layer says "enabled": true. Unlike a tab, its files are merged key by
// key across layers, so yours only needs {"enabled": true, "vars": {"URL": "…"}}.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

type seriesDecl struct {
	Label string            `json:"label,omitempty"`
	Unit  string            `json:"unit,omitempty"`
	Names map[string]string `json:"names,omitempty"` // value -> what the page calls it
}

// receive maps the messages of an MQTT topic to series.
type receive struct {
	Broker string      `json:"broker"`
	Topic  string      `json:"topic"` // home/{room}/temp
	Series []*pointMap `json:"series"`

	pattern *topicPattern
}

// poll reads a source now and then and keeps values of it as series.
type poll struct {
	Source string      `json:"source"`
	Every  duration    `json:"every"`
	Series []*pointMap `json:"series"`
}

type module struct {
	ID      string                 `json:"-"`
	Title   string                 `json:"title"`
	Text    string                 `json:"text,omitempty"` // one line about it
	Enabled bool                   `json:"enabled"`
	Vars    map[string]string      `json:"vars,omitempty"` // ${NAME} in the module, before the environment
	Series  map[string]*seriesDecl `json:"series,omitempty"`
	Receive []*receive             `json:"receive,omitempty"`
	Poll    []*poll                `json:"poll,omitempty"`
	Sources map[string]*source     `json:"sources,omitempty"`
	Actions map[string]*source     `json:"actions,omitempty"`
	Cards   []*card                `json:"cards,omitempty"`
}

var varName = regexp.MustCompile(`^[A-Z][A-Z0-9_]*$`)

// useVars replaces ${NAME} in every text of the module; what is left is the environment's.
func useVars(v any, vars map[string]any) any {
	switch x := v.(type) {
	case string:
		return envRef.ReplaceAllStringFunc(x, func(m string) string {
			if s, ok := vars[m[2:len(m)-1]].(string); ok {
				return s
			}
			return m
		})
	case map[string]any:
		out := map[string]any{}
		for k, y := range x {
			out[k] = useVars(y, vars)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, y := range x {
			out[i] = useVars(y, vars)
		}
		return out
	}
	return v
}

func readModule(id string, raw map[string]any) (*module, error) {
	vars, _ := raw["vars"].(map[string]any)
	on, _ := raw["enabled"].(bool)
	for _, k := range sortedKeys(vars) {
		if !varName.MatchString(k) {
			return nil, fmt.Errorf("var %q: A-Z, 0-9 and _", k)
		}
		if on && vars[k] == "" {
			return nil, fmt.Errorf("is on, but its var %s has no value", k)
		}
	}
	b, err := json.Marshal(useVars(raw, vars))
	if err != nil {
		return nil, err
	}
	m := &module{}
	if err := strictJSON(b, m); err != nil {
		return nil, err
	}
	m.ID = id
	m.Title = cmpOr(m.Title, id)
	return m, nil
}

// addModules turns the files into modules and adds what those that are on declare. A module
// with a mistake stays out and says why; the rest goes on.
func (p *panelConfig) addModules(files map[string]map[string]any) {
	for _, id := range sortedKeys(files) {
		m, err := readModule(id, files[id])
		if err == nil {
			err = m.check(p)
		}
		if err != nil {
			p.Errors = append(p.Errors, fmt.Sprintf("module %s: %v", id, err))
			continue
		}
		p.Modules = append(p.Modules, m)
		if !m.Enabled {
			continue
		}
		for k, s := range m.Sources {
			p.Sources[k] = s
		}
		for k, a := range m.Actions {
			p.Actions[k] = a
		}
		for k, d := range m.Series {
			p.Declared[k] = d
		}
		p.Receive = append(p.Receive, m.Receive...)
		p.Poll = append(p.Poll, m.Poll...)
	}
}

func (m *module) check(p *panelConfig) error {
	// their names share one space with the panel's: the prefix keeps modules apart
	own := func(what string, m2 map[string]*source, action bool) error {
		for _, k := range sortedKeys(m2) {
			if k != m.ID && !strings.HasPrefix(k, m.ID+"-") {
				return fmt.Errorf("%s %q: its name must start with %q", what, k, m.ID+"-")
			}
			if m.Enabled { // one that is off may use what is not set yet
				if err := m2[k].prepare(k, action); err != nil {
					return fmt.Errorf("%s %q: %w", what, k, err)
				}
			}
		}
		return nil
	}
	if err := errors.Join(own("source", m.Sources, false), own("action", m.Actions, true)); err != nil {
		return err
	}
	for id := range m.Series {
		if !seriesID.MatchString(id) {
			return fmt.Errorf("series %q: a name like room.temp", id)
		}
	}
	maps := func(where string, list []*pointMap) error {
		if len(list) == 0 {
			return fmt.Errorf("%s: needs series", where)
		}
		for _, s := range list {
			if s.Name == "" {
				return fmt.Errorf("%s: a series needs a name", where)
			}
		}
		return nil
	}
	for _, r := range m.Receive {
		var err error
		if r.pattern, err = parseTopic(expandEnv(r.Topic)); err != nil {
			return err
		}
		if m.Enabled && p.MQTT[r.Broker] == nil {
			return fmt.Errorf("no MQTT broker named %q: declare it in panel.json \"mqtt\"", r.Broker)
		}
		if err := maps("receive "+r.Topic, r.Series); err != nil {
			return err
		}
	}
	for _, q := range m.Poll {
		s := m.Sources[q.Source]
		if s == nil {
			return fmt.Errorf("poll: no source named %q in this module", q.Source)
		}
		if s.Session {
			return fmt.Errorf("poll %s: a source that needs a visitor's session cannot be polled", q.Source)
		}
		if time.Duration(q.Every) < 2*time.Second {
			return fmt.Errorf("poll %s: every must be 2s or more", q.Source)
		}
		if err := maps("poll "+q.Source, q.Series); err != nil {
			return err
		}
	}
	seen := map[string]bool{}
	for _, c := range m.Cards {
		if err := c.check(true); err != nil {
			return fmt.Errorf("card %q: %w", c.ID, err)
		}
		if seen[c.ID] {
			return fmt.Errorf("two cards named %q", c.ID)
		}
		seen[c.ID] = true
	}
	return nil
}

// pollModules reads the sources that modules keep as series.
func (e *engine) pollModules(ctx context.Context) {
	next := map[string]time.Time{}
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		p := e.config()
		for _, q := range p.Poll {
			src := p.Sources[q.Source]
			if src == nil || time.Now().Before(next[q.Source]) {
				continue
			}
			next[q.Source] = time.Now().Add(time.Duration(q.Every))
			go e.pollOnce(ctx, q, src)
		}
	}
}

func (e *engine) pollOnce(ctx context.Context, q *poll, src *source) {
	ctx, cancel := context.WithTimeout(ctx, min(time.Duration(src.Timeout), time.Duration(q.Every)))
	defer cancel()
	vals, err := src.values(map[string]any{})
	var v any
	if err == nil {
		v, err = e.call(ctx, src, vals, caller{})
	}
	e.complain("poll "+q.Source, err)
	if err != nil {
		return
	}
	for _, pm := range q.Series {
		if s, ok := pm.sample(v, nil); ok {
			e.complain("poll "+q.Source+" "+s.Name, e.series.add("poll:"+q.Source, s))
		}
	}
}
