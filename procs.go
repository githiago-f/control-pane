package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
)

type proc struct {
	PID       int     `json:"pid"`
	PPID      int     `json:"ppid"`
	Start     uint64  `json:"start"` // clock ticks since boot: with PID, identifies a process
	Name      string  `json:"name"`
	Cmd       string  `json:"cmd"`
	User      string  `json:"user"`
	State     string  `json:"state"`
	Nice      int     `json:"nice"`
	Threads   int     `json:"threads"`
	CPU       float64 `json:"cpu"` // 100 = one full core
	Mem       uint64  `json:"mem"`
	IO        float64 `json:"io"` // bytes per second, read + written
	Container string  `json:"container,omitempty"`
	Kernel    bool    `json:"kernel,omitempty"`
}

type procStat struct {
	ppid, nice, threads int
	name, state         string
	ticks, start, rss   uint64
	kernel              bool
}

const (
	clockTicks = 100        // USER_HZ, fixed on Linux
	pfKthread  = 0x00200000 // task flag: kernel thread
)

// parseProcStat reads /proc/<pid>/stat. The name is in parentheses and may itself contain
// spaces and parentheses, so fields are counted after the last ')'.
func parseProcStat(s string) (procStat, bool) {
	open, end := strings.IndexByte(s, '('), strings.LastIndexByte(s, ')')
	if open < 0 || end < open {
		return procStat{}, false
	}
	f := strings.Fields(s[end+1:])
	if len(f) < 22 {
		return procStat{}, false
	}
	n := func(i int) int { v, _ := strconv.Atoi(f[i]); return v }
	return procStat{
		name: s[open+1 : end], state: f[0], ppid: n(1), kernel: atou(f[6])&pfKthread != 0,
		ticks: atou(f[11]) + atou(f[12]), nice: n(16), threads: n(17),
		start: atou(f[19]), rss: atou(f[21]) * uint64(os.Getpagesize()),
	}, true
}

type procID struct {
	pid   int
	start uint64
}

// procMemo is what is kept between samples: last counters, and text that rarely changes.
type procMemo struct {
	ticks, io      uint64
	hasIO          bool
	name           string
	cmd, container string
}

type processes struct {
	hostRoot string
	prevAt   time.Time
	memo     map[procID]procMemo
	users    map[string]string
	usersMod time.Time
}

var dockerID = regexp.MustCompile(`docker[-/]([0-9a-f]{64})`)

func (p *processes) sample(now time.Time) []proc {
	p.loadUsers()
	secs := now.Sub(p.prevAt).Seconds()
	p.prevAt = now
	dirs, _ := os.ReadDir("/proc")
	next := make(map[procID]procMemo, len(p.memo))
	out := make([]proc, 0, len(dirs))
	for _, d := range dirs {
		pid, err := strconv.Atoi(d.Name())
		if err != nil {
			continue
		}
		dir := "/proc/" + d.Name()
		b, err := os.ReadFile(dir + "/stat")
		if err != nil {
			continue // it ended meanwhile
		}
		st, ok := parseProcStat(string(b))
		if !ok {
			continue
		}
		id := procID{pid, st.start}
		old, known := p.memo[id]
		cur := old
		cur.ticks = st.ticks
		if !known || old.name != st.name { // new, or it called exec
			cur.name = st.name
			cur.cmd = commandLine(dir)
			cur.container = ""
			if m := dockerID.FindStringSubmatch(readString(dir + "/cgroup")); m != nil {
				cur.container = m[1][:12]
			}
		}
		if !st.kernel {
			cur.io, cur.hasIO = procIO(dir)
		}
		next[id] = cur

		pr := proc{PID: pid, PPID: st.ppid, Start: st.start, Name: st.name, Cmd: clip(cur.cmd, 240),
			User: p.owner(dir), State: st.state, Nice: st.nice, Threads: st.threads, Mem: st.rss,
			Container: cur.container, Kernel: st.kernel}
		if known {
			pr.CPU = perSecond(st.ticks, old.ticks, secs) * 100 / clockTicks
			if cur.hasIO && old.hasIO {
				pr.IO = perSecond(cur.io, old.io, secs)
			}
		}
		out = append(out, pr)
	}
	p.memo = next
	return out
}

func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

func commandLine(dir string) string {
	return strings.TrimSpace(strings.ReplaceAll(readString(dir+"/cmdline"), "\x00", " "))
}

func procIO(dir string) (uint64, bool) {
	b, err := os.ReadFile(dir + "/io")
	if err != nil {
		return 0, false
	}
	var sum uint64
	for _, l := range strings.Split(string(b), "\n") {
		if k, v, _ := strings.Cut(l, ": "); k == "read_bytes" || k == "write_bytes" {
			sum += atou(v)
		}
	}
	return sum, true
}

// loadUsers maps ids to names with the host's passwd, not the container's.
func (p *processes) loadUsers() {
	path := p.hostRoot + "/etc/passwd"
	st, err := os.Stat(path)
	if err != nil || st.ModTime().Equal(p.usersMod) {
		return
	}
	p.usersMod = st.ModTime()
	p.users = map[string]string{}
	for _, l := range strings.Split(readString(path), "\n") {
		if f := strings.Split(l, ":"); len(f) > 2 {
			p.users[f[2]] = f[0]
		}
	}
}

func (p *processes) owner(dir string) string {
	st, err := os.Stat(dir)
	if err != nil {
		return "?"
	}
	uid := strconv.FormatUint(uint64(st.Sys().(*syscall.Stat_t).Uid), 10)
	if n := p.users[uid]; n != "" {
		return n
	}
	return uid
}

// ---------------------------------------------------------------- one process

type procDetail struct {
	Cmd     string `json:"cmd"`
	Exe     string `json:"exe"`
	Cwd     string `json:"cwd"`
	Cgroup  string `json:"cgroup"`
	Files   int    `json:"files"`
	Started int64  `json:"started"`
}

var errGone = errors.New("that process has already ended")

func (id procID) check() (procStat, error) {
	st, ok := parseProcStat(readString(fmt.Sprintf("/proc/%d/stat", id.pid)))
	if !ok || st.start != id.start {
		return st, errGone
	}
	return st, nil
}

func (id procID) detail() (procDetail, error) {
	if _, err := id.check(); err != nil {
		return procDetail{}, err
	}
	dir := fmt.Sprintf("/proc/%d", id.pid)
	d := procDetail{Cmd: commandLine(dir), Files: -1}
	d.Exe, _ = os.Readlink(dir + "/exe")
	d.Cwd, _ = os.Readlink(dir + "/cwd")
	// seen from inside a cgroup namespace the path starts with /..; the unit name is what matters
	_, d.Cgroup, _ = strings.Cut(readString(dir+"/cgroup"), "::")
	for strings.HasPrefix(d.Cgroup, "/..") {
		d.Cgroup = strings.TrimPrefix(d.Cgroup, "/..")
	}
	if fds, err := os.ReadDir(dir + "/fd"); err == nil {
		d.Files = len(fds)
	}
	for _, l := range strings.Split(readString("/proc/stat"), "\n") {
		if v, ok := strings.CutPrefix(l, "btime "); ok {
			d.Started = int64(atou(v)+id.start/clockTicks) * 1000
		}
	}
	return d, nil
}

var signals = map[string]syscall.Signal{
	"TERM": syscall.SIGTERM, "KILL": syscall.SIGKILL, "INT": syscall.SIGINT, "HUP": syscall.SIGHUP,
	"QUIT": syscall.SIGQUIT, "STOP": syscall.SIGSTOP, "CONT": syscall.SIGCONT,
	"USR1": syscall.SIGUSR1, "USR2": syscall.SIGUSR2,
}

func (id procID) allowed() error {
	st, err := id.check()
	if err != nil {
		return err
	}
	if id.pid == 1 || id.pid == os.Getpid() || st.kernel {
		return errors.New("refused: init, kernel threads and control-pane itself are protected")
	}
	return nil
}

// signal takes a handle (pidfd) first and checks the identity after, so a pid that was
// reused since the page was drawn can never be hit.
func (id procID) signal(name string) error {
	sig, ok := signals[name]
	if !ok {
		return errors.New("unknown signal")
	}
	if id.pid <= 0 {
		return errGone
	}
	p, err := os.FindProcess(id.pid)
	if err != nil {
		return errGone
	}
	defer p.Release()
	if err := id.allowed(); err != nil {
		return err
	}
	err = p.Signal(sig)
	if errors.Is(err, os.ErrProcessDone) {
		return errGone
	}
	return err
}

// renice changes every thread: on Linux the nice value belongs to the thread.
func (id procID) renice(nice int) error {
	if nice < -20 || nice > 19 {
		return errors.New("nice goes from -20 to 19")
	}
	if err := id.allowed(); err != nil {
		return err
	}
	tasks, _ := filepath.Glob(fmt.Sprintf("/proc/%d/task/[0-9]*", id.pid))
	if len(tasks) == 0 {
		return errGone
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	for _, t := range tasks {
		tid, _ := strconv.Atoi(filepath.Base(t))
		if err := syscall.Setpriority(syscall.PRIO_PROCESS, tid, nice); err != nil && err != syscall.ESRCH {
			return err
		}
	}
	return nil
}
