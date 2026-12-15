package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
)

type container struct {
	ID      string  `json:"id"`
	Name    string  `json:"name"`
	Service string  `json:"service"`
	Image   string  `json:"image"`
	State   string  `json:"state"`
	Status  string  `json:"status"`
	CPU     float64 `json:"cpu"`
	Mem     uint64  `json:"mem"`
	Self    bool    `json:"self,omitempty"`
}

type dockerState struct {
	Containers []container `json:"containers"`
	Error      string      `json:"error,omitempty"`
}

// dockerClient speaks the Engine API over its socket; CPU and memory come from cgroups,
// which is far cheaper than the API's stats call.
type dockerClient struct {
	http     *http.Client
	hostRoot string
	interval time.Duration

	mu    sync.Mutex
	state dockerState

	prev   map[string]uint64 // cpu microseconds
	prevAt time.Time
}

func newDocker(cfg config) *dockerClient {
	return &dockerClient{hostRoot: cfg.hostRoot, interval: cfg.interval, state: dockerState{Containers: []container{}},
		http: &http.Client{Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, "unix", cfg.docker)
			}}}}
}

func (d *dockerClient) do(ctx context.Context, method, path string) (*http.Response, error) {
	return d.send(ctx, method, path, nil)
}

func (d *dockerClient) send(ctx context.Context, method, path string, body []byte) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, "http://docker"+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := d.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("docker is not reachable: %w", err)
	}
	if res.StatusCode >= 400 {
		defer res.Body.Close()
		var e struct{ Message string }
		_ = json.NewDecoder(io.LimitReader(res.Body, 1<<16)).Decode(&e)
		return nil, fmt.Errorf("docker: %s", e.Message)
	}
	return res, nil
}

// watch refreshes the list while somebody is looking. It is apart from the sampling loop so
// a busy Docker daemon cannot hold up the other metrics.
func (d *dockerClient) watch(ctx context.Context, h *hub) {
	t := time.NewTicker(d.interval)
	defer t.Stop()
	for {
		if h.watched() {
			d.refresh(ctx)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (d *dockerClient) refresh(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	st := dockerState{Containers: []container{}}
	list, err := d.list(ctx)
	if err != nil {
		st.Error = err.Error()
	} else {
		st.Containers = list
	}
	d.mu.Lock()
	d.state = st
	d.mu.Unlock()
}

func (d *dockerClient) snapshot() dockerState {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.state
}

func (d *dockerClient) list(ctx context.Context) ([]container, error) {
	res, err := d.do(ctx, "GET", "/containers/json?all=1")
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	var rows []struct {
		ID                   string `json:"Id"`
		Names                []string
		Image, State, Status string
		Labels               map[string]string
	}
	if err := json.NewDecoder(res.Body).Decode(&rows); err != nil {
		return nil, err
	}
	now := time.Now()
	secs := now.Sub(d.prevAt).Seconds()
	cur := map[string]uint64{}
	self := selfContainer()
	out := make([]container, 0, len(rows))
	for _, r := range rows {
		c := container{ID: r.ID, Image: r.Image, State: r.State, Status: r.Status,
			Service: r.Labels["com.docker.compose.service"], Self: r.ID == self}
		if len(r.Names) > 0 {
			c.Name = strings.TrimPrefix(r.Names[0], "/")
		}
		if usec, mem, ok := d.usage(r.ID); ok {
			c.Mem = mem
			cur[r.ID] = usec
			if p, ok := d.prev[r.ID]; ok {
				c.CPU = perSecond(usec, p, secs) / 1e4 // microseconds per second -> % of a core
			}
		}
		out = append(out, c)
	}
	d.prev, d.prevAt = cur, now
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// selfContainer is the id of the container this runs in ("" on the host). The cgroup
// namespace hides it, but Docker mounts /etc/resolv.conf from the container's own directory.
func selfContainer() string { return parseSelf(readString("/proc/self/mountinfo")) }

func parseSelf(mountinfo string) string {
	for _, l := range strings.Split(mountinfo, "\n") {
		f := strings.Fields(l)
		if len(f) < 5 || f[4] != "/etc/resolv.conf" {
			continue
		}
		if _, rest, ok := strings.Cut(f[3], "/containers/"); ok && len(rest) >= 64 {
			return rest[:64]
		}
	}
	return ""
}

func (d *dockerClient) usage(id string) (cpuUsec, mem uint64, ok bool) {
	root := d.hostRoot + "/sys/fs/cgroup"
	for _, dir := range []string{root + "/system.slice/docker-" + id + ".scope", root + "/docker/" + id} {
		if _, err := os.Stat(dir); err == nil {
			cpuUsec, mem = cgroupUsage(dir)
			return cpuUsec, mem, true
		}
	}
	return 0, 0, false
}

// cgroupUsage: memory leaves out file cache the kernel can drop at once, as docker stats does.
func cgroupUsage(dir string) (cpuUsec, mem uint64) {
	stat := func(file, key string) uint64 {
		for _, l := range strings.Split(readString(dir+"/"+file), "\n") {
			if v, ok := strings.CutPrefix(l, key+" "); ok {
				return atou(v)
			}
		}
		return 0
	}
	mem, _ = readUint(dir + "/memory.current")
	if c := stat("memory.stat", "inactive_file"); c < mem {
		mem -= c
	}
	return stat("cpu.stat", "usage_usec"), mem
}

// find resolves an id sent by the browser against the real list.
func (d *dockerClient) find(ctx context.Context, id string) (container, error) {
	list, err := d.do(ctx, "GET", "/containers/json?all=1")
	if err != nil {
		return container{}, err
	}
	defer list.Body.Close()
	var rows []struct {
		ID    string `json:"Id"`
		Names []string
	}
	if err := json.NewDecoder(list.Body).Decode(&rows); err != nil {
		return container{}, err
	}
	for _, r := range rows {
		if r.ID == id && len(r.Names) > 0 {
			return container{ID: r.ID, Name: strings.TrimPrefix(r.Names[0], "/")}, nil
		}
	}
	return container{}, fmt.Errorf("no such container")
}

func (d *dockerClient) action(ctx context.Context, id, action string) error {
	switch action {
	case "start", "stop", "restart":
	default:
		return fmt.Errorf("unknown action")
	}
	c, err := d.find(ctx, id)
	if err != nil {
		return err
	}
	if action == "stop" && c.ID == selfContainer() {
		return fmt.Errorf("refused: control-pane cannot stop itself (restart works)")
	}
	res, err := d.do(ctx, "POST", "/containers/"+url.PathEscape(c.ID)+"/"+action)
	if err != nil {
		return err
	}
	return res.Body.Close()
}

func (d *dockerClient) logs(ctx context.Context, id string) (string, error) {
	c, err := d.find(ctx, id)
	if err != nil {
		return "", err
	}
	res, err := d.do(ctx, "GET", "/containers/"+c.ID+"/json")
	if err != nil {
		return "", err
	}
	var info struct{ Config struct{ Tty bool } }
	err = json.NewDecoder(res.Body).Decode(&info)
	res.Body.Close()
	if err != nil {
		return "", err
	}
	res, err = d.do(ctx, "GET", "/containers/"+c.ID+"/logs?stdout=1&stderr=1&timestamps=1&tail=400")
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if err != nil {
		return "", err
	}
	if info.Config.Tty {
		return string(b), nil
	}
	return demux(b), nil
}

// demux strips the 8-byte frame headers Docker puts on the output of containers without a
// terminal: stream, 3 zero bytes, big-endian length.
func demux(b []byte) string {
	var sb strings.Builder
	for len(b) >= 8 {
		n := int(binary.BigEndian.Uint32(b[4:8]))
		b = b[8:]
		n = min(n, len(b))
		sb.Write(b[:n])
		b = b[n:]
	}
	return sb.String()
}
