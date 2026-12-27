package main

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// hub hands each tick to every open page. A page that cannot keep up misses ticks instead
// of holding up the others.
type hub struct {
	mu   sync.Mutex
	subs map[chan []byte]struct{}
}

func (h *hub) subscribe() chan []byte {
	ch := make(chan []byte, 1)
	h.mu.Lock()
	h.subs[ch] = struct{}{}
	h.mu.Unlock()
	return ch
}

func (h *hub) unsubscribe(ch chan []byte) {
	h.mu.Lock()
	delete(h.subs, ch)
	h.mu.Unlock()
}

func (h *hub) watched() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.subs) > 0
}

func (h *hub) send(b []byte) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for ch := range h.subs {
		select {
		case ch <- b:
		default:
		}
	}
}

type cached struct {
	at  time.Time
	val any
}

type engine struct {
	env    config
	hub    *hub
	hist   *history
	docker *dockerClient
	info   hostInfo
	sys    *system
	procs  *processes

	mu     sync.RWMutex
	panel  *panelConfig
	latest map[string]any    // the streamed sources at the last tick, as JSON values
	polled map[string]cached // sources that history reads, by source name
	cache  map[string]cached
	prev   map[string]float64 // counters, for series with "rate"

	series *seriesStore
	boards *boardStore
	ingest *ingest
	mqtt   mqttHub
	held   map[string]heldSample // MQTT samples that came too soon after another
	told   map[string]string     // problems already in the log

	routeErr string // the last Caddy reload that failed, until one succeeds
}

func newEngine(env config, hist *history, p *panelConfig) *engine {
	e := &engine{env: env, hist: hist, panel: p, docker: newDocker(env), hub: &hub{subs: map[chan []byte]struct{}{}},
		sys: &system{hostRoot: env.hostRoot}, procs: &processes{hostRoot: env.hostRoot},
		latest: map[string]any{}, polled: map[string]cached{}, cache: map[string]cached{}, prev: map[string]float64{}, told: map[string]string{}, held: map[string]heldSample{}, boards: &boardStore{dir: filepath.Join(env.dataDir, "boards")}}
	e.info = e.sys.info()
	return e
}

func (e *engine) config() *panelConfig {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.panel
}

// watchConfig reloads the files when one changes and tells open pages to fetch the new
// config. A broken file keeps the last good config and shows the error.
func (e *engine) watchConfig(ctx context.Context, load func() (*panelConfig, error)) {
	t := time.NewTicker(2 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		next, err := load()
		cur := e.config()
		if next.stamp == cur.stamp {
			continue
		}
		if err != nil {
			log.Printf("config: %v (keeping the previous one)", err)
			cur.stamp = next.stamp
			cur.Errors = append(next.Errors, err.Error())
		} else {
			for _, x := range next.Errors {
				log.Printf("config: %s", x)
			}
			e.mu.Lock()
			e.panel = next
			e.mu.Unlock()
			go e.applyRoutes(ctx)
		}
		e.hub.send([]byte(`{"config":true}`))
		log.Printf("config reloaded")
	}
}

// ---------------------------------------------------------------- the tick

type tick struct {
	Sys    sysSample   `json:"system"`
	Procs  []proc      `json:"procs"`
	Docker dockerState `json:"docker"`
}

// run samples forever. Processes are only read while a page is open: nobody looks at them
// otherwise, and they are most of the work.
func (e *engine) run(ctx context.Context) {
	e.sys.sample(time.Now()) // first reading: rates need two
	t := time.NewTicker(e.env.interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		now := time.Now()
		tk := tick{Sys: e.sys.sample(now), Docker: e.docker.snapshot()}
		if e.hub.watched() {
			tk.Procs = e.procs.sample(now)
			names := map[string]string{}
			for _, c := range tk.Docker.Containers {
				names[c.ID[:min(12, len(c.ID))]] = cmpOr(c.Service, c.Name)
			}
			for i := range tk.Procs {
				if n, ok := names[tk.Procs[i].Container]; ok {
					tk.Procs[i].Container = n
				}
			}
		}
		b, err := json.Marshal(tk)
		if err != nil {
			log.Printf("tick: %v", err)
			continue
		}
		var generic map[string]any
		_ = json.Unmarshal(b, &generic)
		e.mu.Lock()
		for k, v := range generic {
			if v != nil {
				e.latest[k] = v
			}
		}
		e.mu.Unlock()
		e.record(now)
		if e.hub.watched() {
			e.hub.send(b)
		}
	}
}

// record adds one point to history: every configured series, from the tick or from the
// last poll of its source.
func (e *engine) record(now time.Time) {
	p := e.config()
	vals := map[string]float64{}
	e.mu.Lock()
	for _, s := range p.History.Series {
		var v any
		if src := p.Sources[s.Source]; src != nil && src.Type == "builtin" && streamed[src.Builtin] {
			v = pick(e.latest[src.Builtin], s.Path)
		} else if c, ok := e.polled[s.Source]; ok && now.Sub(c.at) < 3*s.every() {
			v = pick(c.val, s.Path)
		}
		f, ok := toFloat(v)
		if !ok {
			continue
		}
		if s.Scale != 0 {
			f *= s.Scale
		}
		if s.Rate {
			prev, had := e.prev[s.Name+"@"]
			e.prev[s.Name+"@"] = f
			last := e.prev[s.Name+"@t"]
			e.prev[s.Name+"@t"] = float64(now.UnixMilli())
			if !had || f < prev || last == 0 {
				continue
			}
			f = (f - prev) / (float64(now.UnixMilli()) - last) * 1000
		}
		vals[s.Name] = f
	}
	e.mu.Unlock()
	e.hist.add(now.UnixMilli(), vals)
}

func (s *seriesDef) every() time.Duration {
	if s.Every > 0 {
		return time.Duration(s.Every)
	}
	return time.Minute
}

// pollHistory fetches the sources that history series read and that are not streamed.
func (e *engine) pollHistory(ctx context.Context) {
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
		for _, s := range p.History.Series {
			src := p.Sources[s.Source]
			if src == nil || (src.Type == "builtin" && streamed[src.Builtin]) || time.Now().Before(next[s.Source]) {
				continue
			}
			next[s.Source] = time.Now().Add(s.every())
			go func(name string, src *source) {
				c, cancel := context.WithTimeout(ctx, time.Duration(src.Timeout))
				defer cancel()
				v, err := e.call(c, src, map[string]any{}, caller{})
				if err != nil {
					log.Printf("history: source %q: %v", name, err)
					return
				}
				e.mu.Lock()
				e.polled[name] = cached{time.Now(), v}
				e.mu.Unlock()
			}(s.Source, src)
		}
	}
}

// ---------------------------------------------------------------- sources and actions

var errNotFound = errors.New("not found")

// badRequest: the page sent parameters the config does not allow.
type badRequest struct{ error }

// fetch runs a source by name for the page; raw are the parameters it sent.
func (e *engine) fetch(ctx context.Context, tabID, name string, raw map[string]any, who caller) (any, error) {
	src := e.config().lookup(tabID, name, false)
	if src == nil {
		return nil, errNotFound
	}
	vals, err := src.values(raw)
	if err != nil {
		return nil, badRequest{err}
	}
	key := ""
	if src.Cache > 0 && !src.Session {
		b, _ := json.Marshal(vals)
		key = tabID + "\x00" + name + "\x00" + string(b)
		e.mu.RLock()
		c, ok := e.cache[key]
		e.mu.RUnlock()
		if ok && time.Since(c.at) < time.Duration(src.Cache) {
			return c.val, nil
		}
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(src.Timeout))
	defer cancel()
	v, err := e.call(ctx, src, vals, who)
	if err == nil && key != "" {
		e.mu.Lock()
		e.cache[key] = cached{time.Now(), v}
		e.mu.Unlock()
	}
	return v, err
}

// act runs an action. Its context is not the request's: restarting Caddy or the network
// drops the connection half way, and the action must still finish.
func (e *engine) act(ctx context.Context, tabID, name string, raw map[string]any, who caller) (any, error) {
	src := e.config().lookup(tabID, name, true)
	if src == nil {
		return nil, errNotFound
	}
	vals, err := src.values(raw)
	if err != nil {
		return nil, badRequest{err}
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), max(time.Duration(src.Timeout), 2*time.Minute))
	defer cancel()
	v, err := e.call(ctx, src, vals, who)
	shown, _ := json.Marshal(src.loggable(vals))
	result := "ok"
	if err != nil {
		result = err.Error()
	}
	log.Printf("action from %q: %s %s: %q", who.addr, name, clip(string(shown), 300), result)
	return v, err
}

func (e *engine) call(ctx context.Context, src *source, vals map[string]any, who caller) (v any, err error) {
	switch src.Type {
	case "builtin":
		if src.action {
			v, err = e.builtinAction(ctx, src.Builtin, vals)
		} else {
			v, err = e.builtinSource(ctx, src.Builtin, vals)
		}
	case "http":
		v, err = src.fetchHTTP(ctx, vals, who)
	case "exec":
		args := make([]string, len(src.Command))
		for i, a := range src.Command {
			args[i] = fill(a, vals, same)
		}
		var out string
		if out, err = e.env.hostCommand(ctx, time.Duration(src.Timeout), args[0], args[1:]...); err == nil {
			v, err = parse([]byte(out), src.Parse, "text")
		}
	case "mqtt":
		err = e.publish(src, vals)
	case "file":
		var b []byte
		p := fill(src.Path, vals, same)
		if b, err = readLimited(e.env.hostRoot+p, 16<<20); err == nil {
			def := "text"
			if strings.HasSuffix(p, ".json") {
				def = "json"
			} else if strings.HasSuffix(p, ".jsonl") {
				def = "jsonl"
			}
			v, err = parse(b, src.Parse, def)
		}
	}
	if err != nil {
		return nil, err
	}
	return pick(v, src.Select), nil
}

func readLimited(path string, n int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b := make([]byte, 0, 4096)
	buf := make([]byte, 32<<10)
	for int64(len(b)) < n {
		k, err := f.Read(buf)
		b = append(b, buf[:k]...)
		if err != nil {
			break
		}
	}
	return b, nil
}

func str(v any) string { s, _ := v.(string); return s }

func (e *engine) builtinSource(ctx context.Context, name string, v map[string]any) (any, error) {
	switch name {
	case "system", "procs", "docker":
		if name == "docker" { // asked for directly: fresh, even with no page streaming
			e.docker.refresh(ctx)
			return asJSON(e.docker.snapshot())
		}
		e.mu.RLock()
		defer e.mu.RUnlock()
		return e.latest[name], nil
	case "info":
		return asJSON(struct {
			hostInfo
			Interval int64 `json:"interval"`
		}{e.info, e.env.interval.Milliseconds()})
	case "units":
		u, err := e.env.units(ctx)
		if err != nil {
			return nil, err
		}
		return asJSON(u)
	case "process":
		pid, _ := strconv.Atoi(str(v["pid"]))
		d, err := procID{pid, atou(str(v["start"]))}.detail()
		if err != nil {
			return nil, err
		}
		return asJSON(d)
	case "history":
		var only []string
		if s := str(v["series"]); s != "" {
			only = strings.Split(s, ",")
		}
		return asJSON(e.hist.query(time.Now(), spans[str(v["range"])], e.env.interval, only))
	case "series":
		return asJSON(e.series.list(e.config().Declared))
	case "series-data":
		ids := strings.Split(str(v["series"]), ";")
		if len(ids) > 6 {
			return nil, badRequest{errors.New("at most 6 series at a time")}
		}
		return e.series.query(ids, str(v["range"]), str(v["bucket"]), str(v["agg"])), nil
	case "board":
		return e.board(str(v["board"]))
	case "ingest-tokens":
		return asJSON(e.ingest.list())
	case "brokers":
		return asJSON(e.brokers())
	case "journal":
		return e.env.journal(ctx, str(v["unit"]))
	case "container-logs":
		return e.docker.logs(ctx, str(v["id"]))
	}
	return nil, errNotFound
}

func (e *engine) builtinAction(ctx context.Context, name string, v map[string]any) (any, error) {
	pid, _ := strconv.Atoi(str(v["pid"]))
	id := procID{pid, atou(str(v["start"]))}
	switch name {
	case "board-save":
		rev, _ := strconv.Atoi(str(v["rev"]))
		n, err := e.boards.save(str(v["board"]), rev, v["cards"])
		return map[string]any{"rev": n}, err
	case "series-delete":
		return nil, e.series.remove(str(v["series"]))
	case "ingest-token-new":
		t, err := e.ingest.create(str(v["name"]))
		return map[string]any{"token": t}, err
	case "ingest-token-revoke":
		return nil, e.ingest.revoke(str(v["name"]))
	case "signal":
		return nil, id.signal(str(v["signal"]))
	case "renice":
		n, _ := strconv.Atoi(str(v["nice"]))
		return nil, id.renice(n)
	case "container":
		return nil, e.docker.action(ctx, str(v["id"]), str(v["action"]))
	case "unit":
		return nil, e.env.unitAction(ctx, str(v["unit"]), str(v["action"]))
	case "power":
		if str(v["confirm"]) != e.info.Hostname {
			return nil, errors.New("type the host name to confirm")
		}
		return nil, e.env.power(ctx, str(v["action"]))
	}
	return nil, errNotFound
}

var spans = map[string]time.Duration{"15m": 15 * time.Minute, "1h": time.Hour, "6h": 6 * time.Hour,
	"24h": 24 * time.Hour, "7d": 7 * 24 * time.Hour}

func asJSON(v any) (any, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var out any
	err = json.Unmarshal(b, &out)
	return out, err
}

// asset finds a file of widgets/ or assets/ in the layer that provides it.
func (e *engine) asset(name string) ([]byte, error) {
	p := e.config()
	layer, ok := p.Assets[name]
	if !ok {
		return nil, errNotFound
	}
	return fs.ReadFile(layer, name)
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// loggable is what the audit log may keep: plain values, but only the names inside maps and
// lists (settings forms carry secrets) and nothing of a secret parameter.
func (s *source) loggable(vals map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range vals {
		p := s.Params[k]
		switch x := v.(type) {
		case map[string]any:
			out[k] = sortedKeys(x)
		case []any:
			out[k] = len(x)
		default:
			if p != nil && p.Secret {
				out[k] = "(secret)"
			} else {
				out[k] = v
			}
		}
	}
	return out
}
