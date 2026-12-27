package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"
)

// ---------------------------------------------------------------- series

// clock is a store whose time the test moves.
func clock(t *testing.T, dir string, at *time.Time) *seriesStore {
	t.Helper()
	s, err := openSeries(dir)
	if err != nil {
		t.Fatal(err)
	}
	s.now = func() time.Time { return *at }
	return s
}

func num(name string, v float64, at time.Time) sample { return sample{Name: name, Value: v, At: at} }

func TestSeriesRestartKeepsEverything(t *testing.T) {
	dir := t.TempDir()
	now := time.Now().Truncate(time.Hour).Add(-20 * time.Minute)
	from := now.Add(-3 * time.Hour)
	s := clock(t, dir, &now)
	for at := from; !at.After(now); at = at.Add(10 * time.Second) {
		if err := s.add("t", num("a.temp", float64(at.Unix()%7), at)); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.add("t", sample{Name: "a.door", Value: "open", At: now}); err != nil {
		t.Fatal(err)
	}
	if err := s.flush(); err != nil {
		t.Fatal(err)
	}
	f, _ := os.OpenFile(filepath.Join(dir, "raw.jsonl"), os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(`{"s":"a.temp","t":99`) // the power went half way through a line
	f.Close()

	r := clock(t, dir, &now)
	for _, rng := range []string{"1h", "6h", "7d", "1y"} {
		for _, step := range []string{"", "all"} {
			a, _ := json.Marshal(s.query([]string{"a.temp", "a.door"}, rng, step, "sum"))
			b, _ := json.Marshal(r.query([]string{"a.temp", "a.door"}, rng, step, "sum"))
			if string(a) != string(b) {
				t.Errorf("%s %q differs after a restart", rng, step)
			}
		}
	}
	if l := r.list(nil); len(l) != 2 || l[0].Last.V != "open" || l[1].Last.T != now.UnixMilli() {
		t.Fatalf("%+v", l)
	}
	for i := range r.all["a.temp"].tiers {
		if a, b := s.all["a.temp"].tiers[i], r.all["a.temp"].tiers[i]; a.open != b.open || len(a.closed) != len(b.closed) {
			t.Errorf("tier %d: %+v, after a restart %+v", i, a.open, b.open)
		}
	}
}

func TestSeriesRetentionAndBounds(t *testing.T) {
	dir := t.TempDir()
	now := time.Now().Truncate(time.Hour)
	s := clock(t, dir, &now)
	for i := 0; i < 60*24*5; i++ { // five days, a point a minute
		now = now.Add(time.Minute)
		if err := s.add("t", num("a.x", 1, now)); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.flush(); err != nil {
		t.Fatal(err)
	}
	o := s.all["a.x"]
	if len(o.raw) > 121 {
		t.Error("raw keeps two hours:", len(o.raw))
	}
	s.expire()
	if n := len(o.tiers[0].closed); n < 2879 || n > 2881 {
		t.Error("minutes keep 48 h:", n)
	}
	now = now.Add(401 * 24 * time.Hour)
	s.expire()
	if len(s.all) != 0 {
		t.Error("a series nobody writes for longer than the longest tier is dropped")
	}
	// a source has its share, and the store a limit
	full := 0
	for i := 0; i < maxSeries+50; i++ {
		if s.add(fmt.Sprintf("src%d", i/45), num(fmt.Sprintf("b.n%d", i), 1, now)) != nil {
			full++
		}
	}
	mine := map[string]int{}
	for _, o := range s.all {
		mine[o.Source]++
	}
	if len(s.all) > maxSeries || mine["src0"] != maxSourceSeries || full == 0 {
		t.Error(len(s.all), mine, full)
	}
}

func TestSeriesFilesAreCompacted(t *testing.T) {
	dir := t.TempDir()
	now := time.Now().Add(-time.Hour)
	s := clock(t, dir, &now)
	for i := 0; i < 20000; i++ {
		now = now.Add(5 * time.Second)
		_ = s.add("t", num("a.x", 1, now))
		if i%100 == 0 {
			if err := s.flush(); err != nil {
				t.Fatal(err)
			}
		}
	}
	b, _ := os.ReadFile(filepath.Join(dir, "raw.jsonl"))
	if n := strings.Count(string(b), "\n"); n > 2*1441+5100 {
		t.Fatal("raw.jsonl grows without end:", n)
	}
}

func TestSeriesRefuses(t *testing.T) {
	now := time.Now()
	s := clock(t, t.TempDir(), &now)
	ok := num("a.x", 1, now)
	if err := s.add("t", ok); err != nil {
		t.Fatal(err)
	}
	for name, p := range map[string]sample{
		"same second":  num("a.x", 1, now.Add(200*time.Millisecond)),
		"older":        num("a.x", 1, now.Add(-time.Minute)),
		"future":       num("a.y", 1, now.Add(time.Hour)),
		"too old":      num("a.y", 1, now.Add(-31*24*time.Hour)),
		"NaN":          num("a.y", math.NaN(), now),
		"huge":         num("a.y", 1e300, now),
		"text":         {Name: "a.x", Value: "open", At: now.Add(time.Minute)},
		"list":         {Name: "a.y", Value: []any{1.0}},
		"null":         {Name: "a.y"},
		"long text":    {Name: "a.y", Value: strings.Repeat("x", 33)},
		"control char": {Name: "a.y", Value: "a\x1b[2J"},
		"path":         num("../etc", 1, now),
		"upper case":   num("A.x", 1, now),
		"five parts":   num("a.b.c.d.e", 1, now),
		"label":        {Name: "a.y", Value: 1.0, Labels: map[string]string{"room": "a,b=c"}},
		"unit":         {Name: "a.y", Value: 1.0, Unit: "a\nb"},
	} {
		if s.add("t", p) == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if len(s.all) != 1 {
		t.Error("a refused point must not create a series:", sortedKeys(s.all))
	}
	for i := 0; i < maxStates+3; i++ {
		now = now.Add(time.Second)
		err := s.add("t", sample{Name: "a.s", Value: fmt.Sprintf("s%d", i)})
		if (err != nil) != (i >= maxStates) {
			t.Fatal(i, err)
		}
	}
}

func TestSeriesQuery(t *testing.T) {
	loc := time.FixedZone("x", -3*3600)
	now := time.Date(2026, 3, 10, 15, 30, 0, 0, loc)
	s := clock(t, t.TempDir(), &now)
	// a counter that grows 1 an hour and is reset once
	total := 0.0
	for at := now.Add(-72 * time.Hour); !at.After(now); at = at.Add(time.Hour) {
		total++
		if at.Equal(now.Add(-10 * time.Hour)) {
			total = 1
		}
		if err := s.add("t", num("e.kwh", total, at)); err != nil {
			t.Fatal(err)
		}
	}
	r := s.query([]string{"e.kwh", "e.none"}, "7d", "1d", "delta")
	if len(r.T) != 7 || time.UnixMilli(r.T[6]).In(loc).Hour() != 0 || r.End <= now.UnixMilli() {
		t.Fatal("days start at the local midnight:", r.T, r.End)
	}
	v := r.Series["e.kwh"]
	// the 10th: hours 0:30 to 15:30, 16 points, the reset at 5:30 starts from 1
	if v[5] != 24.0 || v[6] != 16.0 || v[0] != nil || r.Series["e.none"][6] != nil {
		t.Fatal(v)
	}
	if one := s.query([]string{"e.kwh"}, "24h", "all", "max"); len(one.T) != 1 || one.Series["e.kwh"][0] != 62.0 {
		t.Fatal(one.Series, total)
	}
	// a range asked in steps finer than what is kept, or too many, gets a sane one
	if r := s.query([]string{"e.kwh"}, "1y", "1m", "avg"); len(r.T) > queryMax || r.Step < 3600_000 {
		t.Fatal(len(r.T), r.Step)
	}
	// states: the last one holds, and what was before the range is told
	_ = s.add("t", sample{Name: "e.door", Value: "open", At: now.Add(-5 * time.Hour)})
	_ = s.add("t", sample{Name: "e.door", Value: "closed", At: now.Add(-10 * time.Minute)})
	d := s.query([]string{"e.door"}, "1h", "", "avg")
	if d.Before["e.door"] != "open" && d.Before["e.door"] != nil {
		t.Fatal(d.Before)
	}
	d = s.query([]string{"e.door"}, "6h", "", "avg")
	var got []any
	for _, v := range d.Series["e.door"] {
		if v != nil {
			got = append(got, v)
		}
	}
	if len(got) != 2 || got[0] != "open" || got[1] != "closed" {
		t.Fatal(got)
	}
}

// ---------------------------------------------------------------- ingest

const labOrigin = "https://admin.lab"

// house is a whole panel with a login that takes only the cookie "good".
func house(t *testing.T, dir string, files ...fstest.MapFS) (*engine, func(method, path, body string, head ...string) *httptest.ResponseRecorder) {
	t.Helper()
	login := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if c, err := r.Cookie("lab_session"); err != nil || c.Value != "good" {
			w.WriteHeader(http.StatusFound)
		}
	}))
	t.Cleanup(login.Close)
	cfg := config{authURL: login.URL, dataDir: dir, docker: "/nonexistent", interval: time.Second}
	e := newEngine(cfg, &history{path: filepath.Join(dir, "h")}, layers(t, files...))
	var err error
	if e.series, err = openSeries(filepath.Join(dir, "series")); err != nil {
		t.Fatal(err)
	}
	e.ingest = newIngest(dir, e.series)
	h := newServer(cfg, e).routes()
	return e, func(method, path, body string, head ...string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, labOrigin+path, strings.NewReader(body))
		for i := 0; i < len(head); i += 2 {
			r.Header.Set(head[i], head[i+1])
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
}

func TestIngest(t *testing.T) {
	dir := t.TempDir()
	e, do := house(t, dir)
	tok, err := e.ingest.create("kitchen")
	if err != nil {
		t.Fatal(err)
	}
	send := func(body string, head ...string) *httptest.ResponseRecorder {
		// each from its own second and with a fresh allowance
		e.ingest.rate = map[string]*allowance{}
		return do("POST", "/api/ingest", body, append([]string{"Authorization", "Bearer " + tok}, head...)...)
	}
	now := time.Now().Unix()
	for _, c := range []struct {
		name, body string
		want       int
	}{
		{"one", `{"series":"temp","value":21.5,"unit":"°C","label":"temperature"}`, 200},
		{"values", `{"values":{"hum":60,"door":true,"mode":"auto"}}`, 200},
		{"list", fmt.Sprintf(`[{"series":"a","value":1,"time":%d},{"series":"a","value":2,"time":%d}]`, now-20, now-10), 200},
		{"points and labels", `{"points":[{"series":"w","value":1,"labels":{"room":"a"}},{"series":"w","value":2,"labels":{"room":"b"}}]}`, 200},
		{"RFC 3339", `{"series":"r","value":1,"time":"` + time.Now().UTC().Format(time.RFC3339) + `"}`, 200},
		{"some wrong", `{"values":{"ok":1,"BAD":2}}`, 200},
		{"empty", ``, 400},
		{"no points", `{}`, 400},
		{"not JSON", `temp=1`, 400},
		{"unknown key", `{"series":"x","value":1,"url":"http://x"}`, 400},
		{"wrong type", `{"series":1,"value":1}`, 400},
		{"traversal", `{"series":"../../x","value":1}`, 422},
		{"object value", `{"series":"x","value":{"a":1}}`, 422},
		{"bad time", `{"series":"x","value":1,"time":"yesterday"}`, 422},
		{"too many", `[` + strings.Repeat(`{"series":"x","value":1},`, ingestPoints) + `{"series":"x","value":1}]`, 400},
		{"too large", `{"series":"x","value":"` + strings.Repeat("a", ingestBody) + `"}`, 413},
	} {
		if w := send(c.body); w.Code != c.want {
			t.Errorf("%s: %d, want %d: %s", c.name, w.Code, c.want, w.Body)
		}
	}
	want := "kitchen.a kitchen.door kitchen.hum kitchen.mode kitchen.ok kitchen.r kitchen.temp kitchen.w{room=a} kitchen.w{room=b}"
	if got := strings.Join(sortedKeys(e.series.all), " "); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}

	// who may write
	const body = `{"series":"evil","value":1}`
	for name, head := range map[string][]string{
		"nothing":       {},
		"admin session": {"Cookie", "lab_session=good", "Origin", labOrigin},
		"wrong secret":  {"Authorization", "Bearer kitchen." + strings.Repeat("0", 64)},
		"no secret":     {"Authorization", "Bearer kitchen"},
		"unknown name":  {"Authorization", "Bearer other." + strings.Split(tok, ".")[1]},
		"no scheme":     {"Authorization", tok},
	} {
		if w := do("POST", "/api/ingest", body, head...); w.Code != 401 {
			t.Errorf("%s: %d", name, w.Code)
		}
	}
	if w := do("GET", "/api/ingest", "", "Authorization", "Bearer "+tok); w.Code == 200 {
		t.Error("nothing can be read there")
	}
	// and the write token opens nothing else
	for _, p := range []string{"/api/config", "/api/source/series", "/api/source/ingest-tokens"} {
		if w := do("GET", p, "", "Authorization", "Bearer "+tok); w.Code != 401 {
			t.Error(p, w.Code)
		}
	}
	// the file has no secret, only root reads it
	b, _ := os.ReadFile(filepath.Join(dir, "ingest-tokens.json"))
	st, _ := os.Stat(filepath.Join(dir, "ingest-tokens.json"))
	if strings.Contains(string(b), strings.Split(tok, ".")[1]) || st.Mode().Perm() != 0o600 {
		t.Error("the token itself is stored, or others can read the file", st.Mode())
	}
	if l := e.ingest.list(); len(l) != 1 || l[0].Points == 0 || l[0].LastUsed == 0 {
		t.Errorf("%+v", l)
	}
	// a second panel on the same files knows it; revoked, it is refused at once everywhere
	other := newIngest(dir, e.series)
	if _, code, _ := other.allow("Bearer "+tok, "x"); code != 0 {
		t.Error("a token must survive a restart:", code)
	}
	if err := tokenCommand(dir, []string{"revoke", "kitchen"}, io.Discard); err != nil {
		t.Fatal(err)
	}
	if w := send(body); w.Code != 401 {
		t.Error("revoked:", w.Code)
	}
}

func TestIngestLimits(t *testing.T) {
	e, do := house(t, t.TempDir())
	tok, _ := e.ingest.create("k")
	now := time.Now()
	e.ingest.now = func() time.Time { return now }
	post := func(tok, addr string) int {
		return do("POST", "/api/ingest", `{"series":"x","value":1}`, "Authorization", "Bearer "+tok, "X-Forwarded-For", "6.6.6.6, "+addr).Code
	}
	last := 0
	for i := 0; i <= ingestBurst; i++ {
		last = post(tok, "10.0.0.2")
	}
	if last != 429 {
		t.Error("no limit on requests:", last)
	}
	now = now.Add(5 * time.Second)
	if c := post(tok, "10.0.0.2"); c == 429 {
		t.Error("still limited after waiting")
	}
	for i := 0; i <= refusedPerMin+1; i++ {
		last = post("k.wrong", "10.0.0.3")
	}
	if last != 429 {
		t.Error("no limit on wrong tokens:", last)
	}
	if c := post(tok, "10.0.0.2"); c == 429 {
		t.Error("another address pays for it")
	}
	now = now.Add(61 * time.Second)
	if c := post("k.wrong", "10.0.0.3"); c != 401 {
		t.Error("the address is listened to again after a minute:", c)
	}
}

// ---------------------------------------------------------------- boards

func TestBoards(t *testing.T) {
	dir := t.TempDir()
	mod := fstest.MapFS{"modules/lamp.json": file(`{"title":"Lamp","enabled":true,
		"cards":[{"id":"main","type":"widgets","title":"Lamp","widgets":[{"type":"text","text":"hi"}]}]}`)}
	_, do := house(t, dir, mod)
	in := []string{"Cookie", "lab_session=good", "Origin", labOrigin}
	get := func() (r struct {
		Data struct {
			Rev     int
			Cards   []card
			Errors  []string
			Modules []struct{ ID string }
		}
	}) {
		w := do("GET", "/api/source/board?board=casa", "", in...)
		if err := json.Unmarshal(w.Body.Bytes(), &r); w.Code != 200 || err != nil {
			t.Fatal(w.Code, w.Body)
		}
		return
	}
	if b := get().Data; b.Rev != 0 || len(b.Cards) != 1 || b.Cards[0].Module != "lamp" {
		t.Fatalf("an unsaved board shows what the modules offer: %+v", b)
	}
	const chart = `{"id":"c1","type":"line","title":"t","series":[{"id":"k.temp{room=a}","color":"blue"}],"range":"24h"}`
	save := func(rev, cards string, head ...string) *httptest.ResponseRecorder {
		if head == nil {
			head = in
		}
		return do("POST", "/api/action/board-save", `{"board":"casa","rev":"`+rev+`","cards":`+cards+`}`, head...)
	}
	for name, c := range map[string]struct {
		head []string
		want int
	}{
		"no login":   {[]string{"Origin", labOrigin}, 401},
		"no origin":  {[]string{"Cookie", "lab_session=good"}, 403},
		"other site": {[]string{"Cookie", "lab_session=good", "Origin", "https://evil.example"}, 403},
	} {
		if w := save("0", "["+chart+"]", c.head...); w.Code != c.want {
			t.Errorf("%s: %d", name, w.Code)
		}
	}
	for name, cards := range map[string]string{
		"not a list":     `{"a":1}`,
		"unknown key":    `[{"id":"a","type":"line","url":"http://x","series":[{"id":"x"}]}]`,
		"unknown type":   `[{"id":"a","type":"exec","series":[{"id":"x"}]}]`,
		"widgets":        `[{"id":"a","type":"widgets","widgets":[{"type":"button"}]}]`,
		"no series":      `[{"id":"a","type":"line"}]`,
		"too many":       `[{"id":"a","type":"gauge","series":[{"id":"x"},{"id":"y"}]}]`,
		"bad colour":     `[{"id":"a","type":"line","series":[{"id":"x","color":"url(x)"}]}]`,
		"bad range":      `[{"id":"a","type":"line","range":"9y","series":[{"id":"x"}]}]`,
		"same id":        `[` + chart + `,` + chart + `]`,
		"more than most": `[` + strings.Repeat(`{},`, maxCards) + `{}]`,
	} {
		if w := save("0", cards); w.Code != 400 {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
	if w := do("POST", "/api/action/board-save", `{"board":"../x","rev":"0","cards":[]}`, in...); w.Code != 400 {
		t.Error("board name:", w.Code)
	}
	if w := save("0", "["+chart+"]"); w.Code != 200 || !strings.Contains(w.Body.String(), `"rev":1`) {
		t.Fatal(w.Code, w.Body)
	}
	if w := save("0", "[]"); w.Code != 409 {
		t.Error("an old page must not undo a newer change:", w.Code)
	}
	if b := get().Data; b.Rev != 1 || len(b.Cards) != 1 || b.Cards[0].Series[0].ID != "k.temp{room=a}" || b.Cards[0].Series[0].Color != "blue" {
		t.Fatalf("%+v", b)
	}
	// a card edited by hand and wrong is named; the others stay
	path := filepath.Join(dir, "boards", "casa.json")
	os.WriteFile(path, []byte(`{"rev":4,"cards":[`+chart+`,{"id":"b","type":"pie"}]}`), 0o600)
	if b := get().Data; len(b.Cards) != 1 || len(b.Errors) != 1 || !strings.Contains(b.Errors[0], `"pie"`) {
		t.Fatalf("%+v", b)
	}
	// and a file that is not JSON is neither shown as empty nor overwritten
	os.WriteFile(path, []byte(`{"rev":4,`), 0o600)
	if w := do("GET", "/api/source/board?board=casa", "", in...); w.Code == 200 {
		t.Error("broken file:", w.Body)
	}
	if w := save("4", "[]"); w.Code == 200 {
		t.Error("overwrote a file it could not read")
	}
}

// ---------------------------------------------------------------- modules

func TestModules(t *testing.T) {
	t.Setenv("MOD_HOST", "127.0.0.1:9")
	const lamp = `{"title":"Lamp","enabled":false,"vars":{"URL":""},
		"series":{"lamp.power":{"label":"power","unit":"W"}},
		"sources":{"lamp":{"type":"http","url":"${URL}/status"}},
		"actions":{"lamp-on":{"type":"http","url":"${URL}/on","headers":{"Origin":"${URL}"}}},
		"poll":[{"source":"lamp","every":"30s","series":[{"name":"lamp.power","path":"w"}]}],
		"cards":[{"id":"main","type":"widgets","source":"lamp","widgets":[{"type":"button","action":"lamp-on"}]}]}`
	off := layers(t, fstest.MapFS{"modules/lamp.json": file(lamp)})
	if len(off.Errors) > 0 || off.Sources["lamp"] != nil || len(off.Poll) != 0 || len(off.Modules) != 1 {
		t.Fatal("a module that is off adds nothing and is no error:", off.Errors)
	}
	on := layers(t, fstest.MapFS{"modules/lamp.json": file(lamp)}, fstest.MapFS{"modules/lamp.json": file(`{"enabled":true,"vars":{"URL":"http://${MOD_HOST}"}}`)})
	if len(on.Errors) > 0 || on.Sources["lamp"].URL != "http://${MOD_HOST}/status" || on.Actions["lamp-on"].Headers["Origin"] != "http://${MOD_HOST}" || on.Modules[0].Title != "Lamp" || len(on.Poll) != 1 {
		t.Fatal(on.Errors, on.Sources["lamp"])
	}
	for want, m := range map[string]string{
		`var URL has no value`:         strings.Replace(lamp, "false", "true", 1),
		`unknown field "crads"`:        `{"crads":[]}`,
		`must start with "x-"`:         `{"enabled":true,"sources":{"system":{"type":"http","url":"http://x"}}}`,
		`no MQTT broker named "home"`:  `{"enabled":true,"receive":[{"broker":"home","topic":"a/b","series":[{"name":"a.b"}]}]}`,
		`topic level "b+"`:             `{"receive":[{"broker":"home","topic":"a/b+","series":[{"name":"a.b"}]}]}`,
		`no source named "x-s"`:        `{"poll":[{"source":"x-s","every":"5s","series":[{"name":"a.b"}]}]}`,
		`every must be 2s or more`:     `{"sources":{"x-s":{"type":"http","url":"http://x"}},"poll":[{"source":"x-s","series":[{"name":"a.b"}]}]}`,
		`cannot be polled`:             `{"sources":{"x-s":{"type":"http","url":"http://x","session":true}},"poll":[{"source":"x-s","every":"5s","series":[{"name":"a.b"}]}]}`,
		`no action named "nope"`:       `{"enabled":true,"cards":[{"id":"a","type":"widgets","widgets":[{"type":"button","action":"nope"}]}]}`,
		`card "a": type "pie"`:         `{"cards":[{"id":"a","type":"pie"}]}`,
		`a number needs min and max`:   `{"enabled":true,"actions":{"x-a":{"type":"http","url":"http://x","params":{"v":{"type":"number"}}}}}`,
		`topic of an action has no`:    `{"enabled":true,"actions":{"x-a":{"type":"mqtt","broker":"b","topic":"a/#","payload":"1"}}}`,
		`mqtt needs a broker, a topic`: `{"enabled":true,"actions":{"x-a":{"type":"mqtt","topic":"a","payload":"1"}}}`,
	} {
		p := layers(t, fstest.MapFS{"modules/x.json": file(m), "modules/fine.json": file(`{"enabled":true,"cards":[{"id":"a","type":"number","series":[{"id":"s"}]}]}`)})
		if errs := strings.Join(p.Errors, "\n"); !strings.Contains(errs, want) || len(p.Tabs) != 4 || p.Modules[0].ID != "fine" {
			t.Errorf("want %q, got %q; the rest must keep working", want, errs)
		}
	}
	if p := layers(t, fstest.MapFS{"panel.json": file(`{"mqtt":{"home":{"url":"mqtt://u:p@host"}}}`)}); len(p.Errors) != 1 || strings.Contains(p.Errors[0], "u:p") {
		t.Error(p.Errors)
	}
}

func TestNumberParam(t *testing.T) {
	lo, hi := 0.0, 100.0
	s := &source{Type: "http", URL: "http://x/{pos}", Params: map[string]*param{"pos": {Type: "number", Min: &lo, Max: &hi}}}
	if err := s.prepare("t", true); err != nil {
		t.Fatal(err)
	}
	for _, good := range []any{40.0, "40"} {
		v, err := s.values(map[string]any{"pos": good})
		if err != nil || v["pos"] != 40.0 || fill(s.URL, v, same) != "http://x/40" {
			t.Error(good, v, err)
		}
	}
	for _, bad := range []any{-1.0, 101.0, "x", "NaN", "", true, nil, []any{1.0}} {
		if v, err := s.values(map[string]any{"pos": bad}); err == nil {
			t.Error("accepted", bad, v)
		}
	}
}

// ---------------------------------------------------------------- MQTT

// fakeBroker speaks just enough MQTT: it checks the login, remembers what is subscribed and
// published, and sends what the test gives it.
type fakeBroker struct {
	net.Listener
	mu        sync.Mutex
	conn      net.Conn
	hello     []byte
	topics    []string
	published chan mqttMessage
	conns     int
	refuse    byte
}

func newBroker(t *testing.T) *fakeBroker {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	b := &fakeBroker{Listener: l, published: make(chan mqttMessage, 10)}
	t.Cleanup(func() { l.Close(); b.drop() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go b.serve(c)
		}
	}()
	return b
}

func (b *fakeBroker) drop() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.conn != nil {
		b.conn.Close()
	}
}

func (b *fakeBroker) serve(c net.Conn) {
	defer c.Close()
	r := bufio.NewReader(c)
	for {
		head, body, err := readFrame(r)
		if err != nil {
			return
		}
		b.mu.Lock()
		switch head >> 4 {
		case 1:
			b.hello, b.conn = body, c
			b.conns++
			c.Write([]byte{0x20, 2, 0, b.refuse})
		case 8:
			b.topics = nil
			for p := body[2:]; len(p) > 2; {
				n := int(p[0])<<8 | int(p[1])
				b.topics = append(b.topics, string(p[2:2+n]))
				p = p[3+n:]
			}
			c.Write([]byte{0x90, 3, 0, 1, 0})
		case 12:
			c.Write([]byte{0xD0, 0})
		case 3:
			m, _ := parsePublish(head, body)
			b.published <- m
		}
		b.mu.Unlock()
	}
}

func (b *fakeBroker) send(topic, payload string, retained bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	head := byte(0x30)
	if retained {
		head = 0x31
	}
	b.conn.Write(mqttFrame(head, append(mqttString(nil, topic), payload...)))
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(8 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatal("never: " + what)
}

func TestMQTT(t *testing.T) {
	b := newBroker(t)
	dir := t.TempDir()
	pw := filepath.Join(dir, "pw")
	os.WriteFile(pw, []byte("s3cret\n"), 0o600)
	e, do := house(t, dir, fstest.MapFS{
		"panel.json": file(fmt.Sprintf(`{"mqtt":{"home":{"url":"mqtt://%s","user":"panel","passwordFile":%q}}}`, b.Addr(), pw)),
		"modules/rooms.json": file(`{"enabled":true,
			"receive":[
				{"broker":"home","topic":"home/{room}/state","series":[
					{"name":"{room}.temp","path":"env.t","unit":"°C"},
					{"name":"{room}.batt","path":"b","scale":100},
					{"name":"rooms.hum","labels":{"room":"{room}"},"path":"env.h"}]},
				{"broker":"home","topic":"plain/#","series":[{"name":"rooms.mode"}]}],
			"actions":{"rooms-blind":{"type":"mqtt","broker":"home","topic":"home/{room}/set","payload":{"pos":"{pos}"},
				"params":{"room":{"pattern":"^[a-z/+#]+$"},"pos":{"type":"number","min":0,"max":100}}}}}`),
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	e.syncMQTT(ctx)
	subscribed := func() bool { b.mu.Lock(); defer b.mu.Unlock(); return len(b.topics) == 2 }
	eventually(t, "subscribed", subscribed)
	if b.topics[0] != "home/+/state" || b.topics[1] != "plain/#" || !strings.Contains(string(b.hello), "panel") || !strings.HasSuffix(string(b.hello), "s3cret") {
		t.Fatalf("%q %q", b.topics, b.hello)
	}
	has := func(id string, v any) func() bool {
		return func() bool {
			for _, s := range e.series.list(nil) {
				if s.ID == id && s.Last.V == v {
					return true
				}
			}
			return false
		}
	}
	b.send("home/Kitchen/state", `{"env":{"t":"21.5","h":60},"b":0.5}`, false)
	eventually(t, "mapped", has("rooms.hum{room=kitchen}", 60.0))
	if !has("kitchen.temp", 21.5)() || !has("kitchen.batt", 50.0)() {
		t.Error(e.series.list(nil))
	}
	b.send("home/a b/state", `{"env":{"t":1}}`, false) // a level that is not a name, garbage, an empty message
	b.send("home/x/state", `{`, false)
	b.send("plain/a/b", ``, false)
	b.send("plain/a/b", `auto`, true)
	eventually(t, "text payload", has("rooms.mode", "auto"))
	if n := len(e.series.list(nil)); n != 4 {
		t.Error(n, e.series.list(nil))
	}

	// the last of several messages in one second is what counts
	for _, v := range []string{"m1", "m2", "m3"} {
		b.send("plain/a", v, false)
	}
	eventually(t, "the last one", func() bool { e.retryHeld(); return has("rooms.mode", "m3")() })

	in := []string{"Cookie", "lab_session=good", "Origin", labOrigin}
	act := func(body string, head ...string) int {
		return do("POST", "/api/action/rooms-blind", body, head...).Code
	}
	if c := act(`{"room":"sala","pos":40}`, in...); c != 200 {
		t.Fatal(c)
	}
	if m := <-b.published; m.topic != "home/sala/set" || string(m.payload) != `{"pos":40}` {
		t.Errorf("%s %s", m.topic, m.payload)
	}
	for body, want := range map[string]int{
		`{"room":"a/b","pos":40}`: 400, `{"room":"+","pos":40}`: 400, `{"room":"a","pos":400}`: 400,
		`{"room":"a","pos":4,"topic":"x"}`: 400, `{"room":"a"}`: 400} {
		if c := act(body, in...); c != want {
			t.Errorf("%s: %d", body, c)
		}
	}
	if act(`{"room":"a","pos":1}`, "Cookie", "lab_session=good") != 403 || act(`{"room":"a","pos":1}`, "Origin", labOrigin) != 401 {
		t.Error("a publish needs the login and the Origin like any action")
	}
	select {
	case m := <-b.published:
		t.Error("published", m)
	default:
	}
	// the page learns neither the address, the topic nor the user
	if w := do("GET", "/api/config", "", in...); strings.Contains(w.Body.String(), "home/{room}") || strings.Contains(w.Body.String(), "s3cret") || strings.Contains(w.Body.String(), b.Addr().String()) {
		t.Error("the config reveals the broker")
	}

	b.mu.Lock()
	b.topics = nil
	b.mu.Unlock()
	b.drop()
	eventually(t, "reconnected", subscribed)
	// the module goes away with the config: so does the connection
	e.mu.Lock()
	e.panel = layers(t)
	e.mu.Unlock()
	e.syncMQTT(ctx)
	if len(e.brokers()) != 0 {
		t.Error(e.brokers())
	}
}

func TestMQTTRefusedLogin(t *testing.T) {
	b := newBroker(t)
	b.refuse = 5
	c := &mqttClient{name: "x", b: &broker{URL: "mqtt://" + b.Addr().String()}, on: func(mqttMessage) {}}
	if err := c.session(context.Background()); err == nil || !strings.Contains(err.Error(), "not authorized") {
		t.Fatal(err)
	}
}

func TestPoll(t *testing.T) {
	svc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Cookie") != "" {
			t.Error("a poll has no visitor")
		}
		w.Write([]byte(`{"phase":"cleaning","robot":{"battery":0.8,"docked":false},"done":30,"floor":60}`))
	}))
	defer svc.Close()
	e, _ := house(t, t.TempDir(), fstest.MapFS{"modules/robot.json": file(`{"enabled":true,"vars":{"URL":"` + svc.URL + `"},
		"sources":{"robot":{"type":"http","url":"${URL}/api/status"}},
		"poll":[{"source":"robot","every":"10s","series":[{"name":"robot.battery","path":"robot.battery","scale":100},
			{"name":"robot.phase","path":"phase"},{"name":"robot.docked","path":"robot.docked"},{"name":"robot.gone","path":"nope"},{"name":"robot.share","path":"done","of":"floor","scale":100}]}]}`)})
	p := e.config()
	if len(p.Errors) > 0 {
		t.Fatal(p.Errors)
	}
	e.pollOnce(context.Background(), p.Poll[0], p.Sources["robot"])
	l := e.series.list(p.Declared)
	if len(l) != 4 || l[3].Last.V != 50.0 || l[0].Last.V != 80.0 || l[1].Last.V != 0.0 || l[2].Last.V != "cleaning" {
		t.Fatalf("%+v", l)
	}
}

func TestServiceLogin(t *testing.T) {
	logins, good := 0, ""
	svc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/login" {
			var in struct{ Password string }
			json.NewDecoder(r.Body).Decode(&in)
			logins++
			if in.Password != "pass word" || r.Header.Get("Origin") != "http://"+r.Host {
				w.WriteHeader(401)
				return
			}
			good = fmt.Sprint("s", logins)
			http.SetCookie(w, &http.Cookie{Name: "robo", Value: good})
			return
		}
		if c, err := r.Cookie("robo"); err != nil || c.Value != good {
			w.WriteHeader(401)
			return
		}
		w.Write([]byte(`{"ok":true}`))
	}))
	defer svc.Close()
	pw := filepath.Join(t.TempDir(), "pw")
	os.WriteFile(pw, []byte("pass word\n"), 0o600)
	call := func(file string) error {
		s := &source{Type: "http", URL: svc.URL + "/x", Login: &serviceLogin{URL: svc.URL + "/login", Body: map[string]any{"password": "{password}"}, PasswordFile: file}}
		if err := s.prepare("x", false); err != nil {
			t.Fatal(err)
		}
		_, err := (&engine{}).call(context.Background(), s, map[string]any{}, caller{})
		return err
	}
	if call(pw) != nil || call(pw) != nil || logins != 1 {
		t.Fatal("one login serves both", logins)
	}
	good = "restarted"
	if err := call(pw); err != nil || logins != 2 {
		t.Fatal("logs in again when the service forgot:", err, logins)
	}
	bad := pw + "2"
	os.WriteFile(bad, []byte("nope"), 0o600)
	if err := call(bad); err == nil || strings.Contains(err.Error(), "nope") || call(bad) == nil || logins != 3 {
		t.Fatal("a wrong password is tried once a minute:", err, logins)
	}
	if err := (&source{Type: "http", URL: svc.URL, Login: &serviceLogin{URL: "http://evil.example/login", Body: "x", PasswordFile: pw}}).prepare("x", false); err == nil {
		t.Fatal("the password only goes to the service itself")
	}
}
