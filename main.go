// control-pane: a data-driven dashboard and control panel for one Linux box, a small local
// Grafana. Everything it shows and does is described by JSON files (config.go): data sources
// (the box itself, HTTP services, commands, files), actions, tabs of widgets, the theme, the
// metrics it keeps as history, and the services Caddy serves. It samples /proc, /sys and
// cgroups, streams to the page over SSE and keeps a week of history in one small file.
//
// It has no login of its own: every request is checked against an auth service (labctl's
// /auth/check) with the visitor's session cookie. The one exception is POST /api/ingest, where
// devices hand in measurements with a write token of their own (ingest.go).
//
//	control-pane                     serve
//	control-pane check               validate the config layers
//	control-pane token new NAME      a write token for a device (also: list, revoke NAME)
package main

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	_ "time/tzdata" // the image has no zone files; days on charts follow TZ
)

//go:embed config
var defaultConfig embed.FS

type config struct {
	listen     string        // loopback address; Caddy is the way in
	base       string        // URL prefix ("" = the site's root)
	authURL    string        // the login check; "off" only for local development
	hostRoot   string        // where the host's / is mounted ("" = running on the host itself)
	dataDir    string        // history file
	docker     string        // Docker Engine API socket
	configDirs string        // config layers over the built-in one, separated by ':'
	routesDir  string        // where the Caddy files generated from routes.json go ("" = none)
	interval   time.Duration // sampling and streaming period
}

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func loadConfig() (config, error) {
	c := config{
		listen:     env("LISTEN", "127.0.0.1:8091"),
		base:       strings.TrimRight(env("BASE_PATH", ""), "/"),
		authURL:    env("AUTH_URL", "http://127.0.0.1:8090/auth/check"),
		hostRoot:   strings.TrimRight(env("HOST_ROOT", ""), "/"),
		dataDir:    env("DATA_DIR", "data"),
		docker:     env("DOCKER_SOCK", "/var/run/docker.sock"),
		configDirs: env("CONFIG_DIRS", ""),
		routesDir:  env("ROUTES_DIR", ""),
	}
	var err error
	if c.interval, err = time.ParseDuration(env("INTERVAL", "2s")); err != nil || c.interval < 500*time.Millisecond {
		return c, errors.New("INTERVAL: a duration of at least 500ms")
	}
	if c.base != "" && !strings.HasPrefix(c.base, "/") {
		return c, errors.New("BASE_PATH must start with /")
	}
	if c.authURL == "off" {
		host, _, _ := net.SplitHostPort(c.listen)
		if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
			return c, errors.New("AUTH_URL=off is only allowed on a loopback LISTEN address")
		}
	}
	return c, nil
}

func (c config) loadPanel() (*panelConfig, error) {
	builtin, _ := fs.Sub(defaultConfig, "config")
	layers, names := dirLayers(c.configDirs)
	return loadPanel(append([]fs.FS{builtin}, layers...), append([]string{"built-in"}, names...))
}

func main() {
	cfg, err := loadConfig()
	if err != nil {
		log.Fatal("control-pane: ", err)
	}
	panel, err := cfg.loadPanel()
	for _, e := range panel.Errors {
		fmt.Fprintln(os.Stderr, "config:", e)
	}
	if len(os.Args) > 1 && os.Args[1] == "check" { // validate the config files and stop
		if err != nil || len(panel.Errors) > 0 {
			os.Exit(1)
		}
		fmt.Printf("config ok: %d tab(s), %d history series\n", len(panel.Tabs), len(panel.History.Series))
		return
	}
	if len(os.Args) > 1 {
		if os.Args[1] != "token" {
			log.Fatal("usage: control-pane [check | token new NAME | token list | token revoke NAME]")
		}
		if err := tokenCommand(cfg.dataDir, os.Args[2:], os.Stdout); err != nil {
			log.Fatal("control-pane: ", err)
		}
		return
	}
	if err != nil {
		log.Fatal("control-pane: ", err)
	}
	if err := os.MkdirAll(cfg.dataDir, 0o700); err != nil {
		log.Fatal("control-pane: ", err)
	}
	hist, err := openHistory(filepath.Join(cfg.dataDir, "history.jsonl"))
	if err != nil {
		log.Fatal("control-pane: history: ", err)
	}

	store, err := openSeries(filepath.Join(cfg.dataDir, "series"))
	if err != nil {
		log.Fatal("control-pane: series: ", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	e := newEngine(cfg, hist, panel)
	e.series, e.ingest = store, newIngest(cfg.dataDir, store)
	go store.keepFlushing(ctx.Done())
	go e.keepMQTT(ctx)
	go e.pollModules(ctx)
	go e.run(ctx)
	go e.docker.watch(ctx, e.hub)
	go e.pollHistory(ctx)
	go e.watchConfig(ctx, cfg.loadPanel)
	go e.keepRoutes(ctx)

	srv := &http.Server{
		Addr:              cfg.listen,
		Handler:           newServer(cfg, e).routes(),
		ReadHeaderTimeout: 10 * time.Second,
		BaseContext:       func(net.Listener) context.Context { return ctx }, // ends open streams
	}
	closed := make(chan struct{})
	go func() {
		defer close(closed)
		<-ctx.Done()
		c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(c)
	}()
	log.Printf("control-pane on http://%s%s/ (%d tabs, host root %q, auth %s)", cfg.listen, cfg.base, len(panel.Tabs), cfg.hostRoot, cfg.authURL)
	if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
	<-closed
	if err := store.flush(); err != nil {
		log.Printf("series: %v", err)
	}
}
