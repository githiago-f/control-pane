package main

import (
	"context"
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

func TestParseProcStat(t *testing.T) {
	// a name with spaces and parentheses must not shift the fields
	s := "42 (a) b (c) S 7 42 42 0 -1 4194560 1 0 0 0 150 50 0 0 20 -5 3 0 9000 1000 25 18446744073709551615"
	p, ok := parseProcStat(s)
	if !ok || p.name != "a) b (c" || p.state != "S" || p.ppid != 7 || p.ticks != 200 || p.nice != -5 || p.threads != 3 || p.start != 9000 || p.kernel {
		t.Fatalf("%+v %v", p, ok)
	}
	if p.rss != 25*uint64(os.Getpagesize()) {
		t.Fatal(p.rss)
	}
	if _, ok := parseProcStat("garbage"); ok {
		t.Fatal("accepted garbage")
	}
}

func TestCPUPercent(t *testing.T) {
	a := parseStat([]byte("cpu  100 0 100 800 0 0 0 0 50 0\ncpu0 100 0 100 800 0 0 0 0 50 0\nintr 1\n"))
	b := parseStat([]byte("cpu  150 0 150 850 50 0 0 0 99 0\ncpu0 150 0 150 850 50 0 0 0 99 0\nintr 1\n"))
	if len(a) != 2 {
		t.Fatal(len(a))
	}
	if got := cpuPercent(b[0], a[0]); got != 50 { // iowait is idle, guest is not counted twice
		t.Fatal(got)
	}
	if got := cpuPercent(a[0], b[0]); got != 0 {
		t.Fatal("counter went back:", got)
	}
}

func TestParseMounts(t *testing.T) {
	m := parseMounts([]byte("/dev/sda2 / ext4 rw 0 0\n/dev/sda2 /var/x ext4 rw 0 0\ntmpfs /tmp tmpfs rw 0 0\n/dev/sdb1 /mnt/my\\040disk ext4 rw 0 0\n"))
	if len(m) != 2 || m[0].Path != "/" || m[1].Path != "/mnt/my disk" {
		t.Fatalf("%+v", m)
	}
}

func TestPerSecondCounterReset(t *testing.T) {
	if perSecond(5, 100, 2) != 0 || perSecond(100, 0, 0) != 0 || perSecond(100, 0, 2) != 50 {
		t.Fatal("perSecond")
	}
}

func TestDemux(t *testing.T) {
	in := []byte("\x01\x00\x00\x00\x00\x00\x00\x03ab\n\x02\x00\x00\x00\x00\x00\x00\x02c\n\x01\x00\x00\x00\x00\x00\x00\xffcut")
	if got := demux(in); got != "ab\nc\ncut" {
		t.Fatalf("%q", got)
	}
}

func TestParseSelf(t *testing.T) {
	id := strings.Repeat("ab", 32)
	other := strings.Repeat("cd", 32)
	in := "1 2 0:1 /var/lib/docker/containers/" + other + "/mounts/shm /host/x rw - ext4\n" +
		"1 2 8:2 /var/lib/docker/containers/" + id + "/resolv.conf /etc/resolv.conf rw - ext4"
	if got := parseSelf(in); got != id {
		t.Fatal(got)
	}
}

func TestUnitName(t *testing.T) {
	for _, n := range []string{"docker.service", "getty@tty1.service", `systemd-fsck@dev-disk-by\x2duuid.service`, "a.timer"} {
		if !unitName.MatchString(n) {
			t.Error("refused", n)
		}
	}
	for _, n := range []string{"", "--now.service", "a b.service", "../x.service", "x.target", "x.service\n"} {
		if unitName.MatchString(n) {
			t.Errorf("accepted %q", n)
		}
	}
}

func start(t *testing.T) (*exec.Cmd, procID) {
	t.Helper()
	cmd := exec.Command("sleep", "60")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	st, ok := parseProcStat(readString("/proc/" + strconv.Itoa(cmd.Process.Pid) + "/stat"))
	if !ok {
		t.Fatal("no stat")
	}
	return cmd, procID{cmd.Process.Pid, st.start}
}

func TestSignal(t *testing.T) {
	cmd, id := start(t)
	if err := (procID{id.pid, id.start + 1}).signal("KILL"); err != errGone {
		t.Fatal("a reused pid must not be signalled:", err)
	}
	if err := id.signal("NOPE"); err == nil {
		t.Fatal("unknown signal accepted")
	}
	if err := id.renice(5); err != nil {
		t.Fatal(err)
	}
	if st, _ := id.check(); st.nice != 5 {
		t.Fatal("nice", st.nice)
	}
	if err := id.signal("TERM"); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	if err := id.signal("TERM"); err != errGone {
		t.Fatal(err)
	}
	for _, pid := range []int{0, -1} {
		if err := (procID{pid, 0}).signal("TERM"); err == nil {
			t.Fatal("pid", pid, "accepted")
		}
	}
	self, _ := parseProcStat(readString("/proc/self/stat"))
	if err := (procID{os.Getpid(), self.start}).signal("CONT"); err == nil {
		t.Fatal("signalled itself")
	}
}

func TestHistory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.jsonl")
	h, err := openHistory(path)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().Truncate(time.Minute)
	for at := now.Add(-3 * time.Minute); !at.After(now); at = at.Add(2 * time.Second) {
		h.add(at.UnixMilli(), map[string]float64{"cpu": 10})
	}
	r := h.query(now, 15*time.Minute, 2*time.Second, []string{"cpu", "temp"})
	cpu := r.Series["cpu"]
	if cpu[0] != nil || cpu[len(cpu)-1] == nil || *cpu[len(cpu)-1] != 10 || r.Series["temp"][len(cpu)-1] != nil {
		t.Fatal("gaps and missing series must be null, samples must not")
	}
	// three closed minutes survive a restart, even with a torn line at the end
	f, _ := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	_, _ = f.Write([]byte(`{"t":12`))
	f.Close()
	h, err = openHistory(path)
	if err != nil || len(h.minutes) != 3 || h.minutes[0].V["cpu"] != 10 {
		t.Fatal(err, len(h.minutes))
	}
}

// ---------------------------------------------------------------- config

func layers(t *testing.T, files ...fstest.MapFS) *panelConfig {
	t.Helper()
	builtin, _ := fs.Sub(defaultConfig, "config")
	all := []fs.FS{builtin}
	names := []string{"built-in"}
	for i, f := range files {
		all = append(all, f)
		names = append(names, "layer"+strconv.Itoa(i))
	}
	p, err := loadPanel(all, names)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func file(s string) *fstest.MapFile { return &fstest.MapFile{Data: []byte(s)} }

func TestBuiltinConfigIsClean(t *testing.T) {
	p := layers(t)
	if len(p.Errors) > 0 {
		t.Fatal(p.Errors)
	}
	var ids []string
	for _, tb := range p.Tabs {
		ids = append(ids, tb.ID)
	}
	if strings.Join(ids, ",") != "live,containers,services,history" || len(p.History.Series) != 10 {
		t.Fatal(ids, len(p.History.Series))
	}
}

func TestConfigLayers(t *testing.T) {
	t.Setenv("SVC_URL", "http://127.0.0.1:9")
	p := layers(t, fstest.MapFS{
		"panel.json":        file(`{"title":"lab","sources":{"svc":{"type":"http","url":"${SVC_URL}/x"}},"history":{"series":[{"name":"cpu","source":"system","path":"load.0"}]}}`),
		"theme.json":        file(`{"vars":{"--accent":"#ff0000"}}`),
		"tabs/history.json": file(`{"enabled":false}`),
		"tabs/mine.json":    file(`{"title":"mine","order":5,"widgets":[{"type":"text","source":"svc"},{"type":"button","action":"nope"}]}`),
		"tabs/bad.json":     file(`{"title":"bad","widgts":[]}`),
		"widgets/x.js":      file(`panel.widget("x",()=>({}))`),
	})
	if p.Title != "lab" || p.Tabs[0].ID != "mine" || p.Sources["svc"] == nil || p.Sources["system"] == nil {
		t.Fatalf("layers not merged: %q %q", p.Title, p.Tabs[0].ID)
	}
	for _, tb := range p.Tabs {
		if tb.ID == "history" || tb.ID == "bad" {
			t.Fatal("disabled or broken tab still shown:", tb.ID)
		}
	}
	if p.History.Series[0].Path != "load.0" || len(p.History.Series) != 10 {
		t.Fatal("a series of the same name replaces the earlier one")
	}
	if p.Theme["vars"].(map[string]any)["--accent"] != "#ff0000" || p.Theme["vars"].(map[string]any)["--base"] == nil {
		t.Fatal("theme keys merge")
	}
	errs := strings.Join(p.Errors, "\n")
	if !strings.Contains(errs, `unknown field "widgts"`) || !strings.Contains(errs, `no action named "nope"`) {
		t.Fatal(errs)
	}
	if _, ok := p.Assets["widgets/x.js"]; !ok {
		t.Fatal("widget script not served")
	}
}

func TestParams(t *testing.T) {
	s := &source{Type: "http", URL: "http://x/{name}", Params: map[string]*param{
		"name":   {Pattern: `^[a-z]{1,8}$`},
		"mode":   {Enum: []string{"a", "b"}, Default: "a"},
		"opt":    {Pattern: `^[0-9]+$`, Optional: true},
		"values": {Type: "map", KeyPattern: `^[A-Z]+$`, Pattern: `^[^\r\n]*$`},
	}}
	if err := s.prepare("t", true); err != nil {
		t.Fatal(err)
	}
	good, err := s.values(map[string]any{"name": "abc", "values": map[string]any{"TZ": "UTC"}})
	if err != nil || good["mode"] != "a" || good["opt"] != "" {
		t.Fatal(good, err)
	}
	for _, bad := range []map[string]any{
		{},                            // name missing
		{"name": "ABC"},               // pattern
		{"name": "abc", "mode": "c"},  // enum
		{"name": "abc", "other": "x"}, // not declared
		{"name": "abc\n"},             // newline
		{"name": "abc", "values": map[string]any{"lower": "x"}},
		{"name": "abc", "values": map[string]any{"TZ": "a\nB=1"}},
	} {
		if _, err := s.values(bad); err == nil {
			t.Errorf("accepted %v", bad)
		}
	}
	// a value is escaped for where it goes
	if got := fill("http://x/{name}?q", map[string]any{"name": "a/../b c"}, url.PathEscape); got != "http://x/a%2F..%2Fb%20c?q" {
		t.Fatal(got)
	}
	if err := (&source{Type: "http", URL: "x", Params: map[string]*param{"p": {}}}).prepare("t", false); err == nil {
		t.Fatal("a parameter without a pattern or enum must be refused")
	}
	if err := (&source{Type: "http", URL: "${NOT_SET_ANYWHERE}/x"}).prepare("t", false); err == nil {
		t.Fatal("unset environment variables must be reported")
	}
}

func TestHTTPSource(t *testing.T) {
	var seen *http.Request
	var body string
	svc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = r
		b := make([]byte, 512)
		n, _ := r.Body.Read(b)
		body = string(b[:n])
		if r.URL.Path == "/fail" {
			w.WriteHeader(409)
			w.Write([]byte(`{"error":"nope"}`))
			return
		}
		w.Write([]byte(`{"data":{"items":[{"n":1},{"n":2}]}}`))
	}))
	defer svc.Close()
	t.Setenv("SVC", svc.URL)
	s := &source{Type: "http", URL: "${SVC}/items/{id}", Query: map[string]string{"q": "{id}"}, Session: true, Select: "data.items.1.n",
		Body:   map[string]any{"name": "{id}", "all": "{list}"},
		Params: map[string]*param{"id": {Pattern: `^[a-z ]+$`}, "list": {Type: "list", Pattern: `^[a-z]+$`}}}
	if err := s.prepare("x", true); err != nil {
		t.Fatal(err)
	}
	vals, err := s.values(map[string]any{"id": "a b", "list": []any{"x", "y"}})
	if err != nil {
		t.Fatal(err)
	}
	who := caller{cookie: &http.Cookie{Name: "lab_session", Value: "s1"}, origin: "https://admin.lab", addr: "10.0.0.2"}
	v, err := (&engine{}).call(context.Background(), s, vals, who)
	if err != nil || v != 2.0 {
		t.Fatal(v, err)
	}
	if seen.Method != "POST" || seen.URL.Path != "/items/a b" || seen.URL.Query().Get("q") != "a b" || seen.Header.Get("Origin") != "https://admin.lab" {
		t.Fatal(seen.Method, seen.URL, seen.Header)
	}
	if c, _ := seen.Cookie("lab_session"); c == nil || c.Value != "s1" {
		t.Fatal("session not forwarded")
	}
	var b map[string]any
	if json.Unmarshal([]byte(body), &b) != nil || b["name"] != "a b" || len(b["all"].([]any)) != 2 {
		t.Fatal("body:", body)
	}
	s2 := &source{Type: "http", URL: "${SVC}/fail"}
	_ = s2.prepare("y", false)
	if _, err := (&engine{}).call(context.Background(), s2, map[string]any{}, caller{}); err == nil || err.Error() != "nope" {
		t.Fatal("service errors are passed on:", err)
	}
}

func TestRoutes(t *testing.T) {
	t.Setenv("GRAF_URL", "http://127.0.0.1:3001")
	r := (&routesConfig{}).merge(&routesConfig{Domain: "lab.test", Routes: []*route{
		{Name: "adguard", Host: "adguard", Upstream: "127.0.0.1:3000", Login: true, Nav: true},
		{Name: "graf", Path: "/grafana", Upstream: "${GRAF_URL}/", Login: true},
		{Name: "evil", Host: "x {\n}", Upstream: "127.0.0.1:1"},
		{Name: "evil2", Host: "ok", Upstream: "127.0.0.1:1 {\nrespond hi\n}"},
		{Name: "admin", Host: "admin", Upstream: "127.0.0.1:1"},
	}})
	if errs := r.check(); len(errs) != 3 {
		t.Fatal(errs)
	}
	sites, paths := r.caddyfile()
	if !strings.Contains(sites, "adguard.{$LAB_DOMAIN} {\n\timport lab_tls\n\timport private_only\n\timport lab_login\n\treverse_proxy 127.0.0.1:3000\n}") {
		t.Fatal(sites)
	}
	if !strings.Contains(paths, "forward_auth /grafana* 127.0.0.1:{$LABCTL_PORT}") || !strings.Contains(paths, "reverse_proxy /grafana* http://127.0.0.1:3001") {
		t.Fatal(paths)
	}
	if l := r.links(); len(l) != 1 || l[0].Href != "https://adguard.lab.test/" {
		t.Fatal(l)
	}
}

func TestAuth(t *testing.T) {
	labctl := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if c, err := r.Cookie("lab_session"); err == nil && c.Value == "good" {
			return
		}
		http.Redirect(w, r, "/login", http.StatusFound)
	}))
	defer labctl.Close()
	cfg := config{authURL: labctl.URL, dataDir: t.TempDir(), docker: "/nonexistent", interval: time.Second}
	p := layers(t)
	e := newEngine(cfg, &history{path: filepath.Join(cfg.dataDir, "h")}, p)
	e.info.Hostname = "box"
	h := newServer(cfg, e).routes()

	do := func(method, path, cookie, origin, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "https://admin.lab"+path, strings.NewReader(body))
		if cookie != "" {
			r.AddCookie(&http.Cookie{Name: "lab_session", Value: cookie})
		}
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	const same = "https://admin.lab"
	for _, c := range []struct {
		name, method, path, cookie, origin, body string
		want                                     int
	}{
		{"page, no login", "GET", "/", "", "", "", 303},
		{"script, no login", "GET", "/core.js", "", "", "", 303},
		{"page", "GET", "/", "good", "", "", 200},
		{"legacy path", "GET", "/monitor/", "good", "", "", 303},
		{"config, no login", "GET", "/api/config", "", "", "", 401},
		{"stream, bad session", "GET", "/api/stream", "bad", "", "", 401},
		{"config", "GET", "/api/config", "good", "", "", 200},
		{"unknown source", "GET", "/api/source/nope", "good", "", "", 404},
		{"bad parameter", "GET", "/api/source/history?range=1y", "good", "", "", 400},
		{"action, no login", "POST", "/api/action/signal", "", same, "{}", 401},
		{"action, no origin", "POST", "/api/action/signal", "good", "", "{}", 403},
		{"action, other site", "POST", "/api/action/power", "good", "https://evil.example", "{}", 403},
		{"action, gone pid", "POST", "/api/action/signal", "good", same, `{"pid":"999999999","start":"1","signal":"TERM"}`, 409},
		{"power, not confirmed", "POST", "/api/action/power", "good", same, `{"action":"reboot","confirm":"nope"}`, 409},
		{"unit option injection", "POST", "/api/action/unit", "good", same, `{"unit":"--force","action":"stop"}`, 400},
		{"undeclared parameter", "POST", "/api/action/unit", "good", same, `{"unit":"a.service","action":"stop","x":"1"}`, 400},
	} {
		if w := do(c.method, c.path, c.cookie, c.origin, c.body); w.Code != c.want {
			t.Errorf("%s: %d, want %d: %s", c.name, w.Code, c.want, w.Body)
		}
	}
	if w := do("GET", "/api/config", "good", "", ""); strings.Contains(w.Body.String(), "url") && strings.Contains(w.Body.String(), "${") {
		t.Error("config must not reveal source URLs")
	}
	labctl.Close()
	if w := do("GET", "/api/config", "good", "", ""); w.Code != 503 {
		t.Error("login service down must not let anyone in:", w.Code)
	}
}

func TestStreamEndsOnLogout(t *testing.T) {
	valid := make(chan bool, 1)
	valid <- true
	labctl := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		select {
		case <-valid:
		default:
			w.WriteHeader(http.StatusFound)
		}
	}))
	defer labctl.Close()
	cfg := config{authURL: labctl.URL, docker: "/nonexistent", interval: time.Second}
	s := newServer(cfg, newEngine(cfg, &history{}, layers(t)))
	s.recheck = 10 * time.Millisecond
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	r := httptest.NewRequest("GET", "/api/stream", nil).WithContext(ctx)
	r.AddCookie(&http.Cookie{Name: "lab_session", Value: "x"})
	w := httptest.NewRecorder()
	s.routes().ServeHTTP(w, r)
	if !strings.Contains(w.Body.String(), "event: logout") || ctx.Err() != nil {
		t.Fatal(w.Body.String())
	}
}
