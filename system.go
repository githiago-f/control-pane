package main

import (
	"bufio"
	"bytes"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

type hostInfo struct {
	Hostname string `json:"hostname"`
	OS       string `json:"os"`
	Kernel   string `json:"kernel"`
	CPU      string `json:"cpu"`
	Cores    int    `json:"cores"`
}

type sysSample struct {
	Time   int64      `json:"time"`
	Uptime float64    `json:"uptime"`
	Load   [3]float64 `json:"load"`
	CPU    float64    `json:"cpu"`
	Cores  []float64  `json:"cores"`
	MHz    float64    `json:"mhz"`
	Temp   *float64   `json:"temp"`
	Sensor []sensor   `json:"sensors"`
	GPU    *gpu       `json:"gpu"`
	Mem    memory     `json:"mem"`
	Net    rates      `json:"net"` // physical interfaces only, so bridges are not counted twice
	Ifaces []iface    `json:"ifaces"`
	IO     rates      `json:"io"`
	Disks  []disk     `json:"disks"`
	Mounts []mount    `json:"mounts"`
}

type sensor struct {
	Name string  `json:"name"`
	Temp float64 `json:"temp"`
}

type gpu struct {
	Busy      float64 `json:"busy"`
	VRAMUsed  uint64  `json:"vramUsed"`
	VRAMTotal uint64  `json:"vramTotal"`
}

type memory struct {
	Total     uint64 `json:"total"`
	Used      uint64 `json:"used"`
	Available uint64 `json:"available"`
	Cached    uint64 `json:"cached"`
	Free      uint64 `json:"free"`
	SwapTotal uint64 `json:"swapTotal"`
	SwapUsed  uint64 `json:"swapUsed"`
}

// rates are bytes per second: In = received / read, Out = sent / written.
type rates struct {
	In  float64 `json:"in"`
	Out float64 `json:"out"`
}

type iface struct {
	Name     string   `json:"name"`
	Up       bool     `json:"up"`
	Physical bool     `json:"physical"`
	Addrs    []string `json:"addrs"`
	TotalIn  uint64   `json:"totalIn"`
	TotalOut uint64   `json:"totalOut"`
	rates
}

type disk struct {
	Name string  `json:"name"`
	Size uint64  `json:"size"`
	Busy float64 `json:"busy"` // % of time with I/O in flight
	rates
}

type mount struct {
	Path   string  `json:"path"`
	Device string  `json:"device"`
	FS     string  `json:"fs"`
	Total  uint64  `json:"total"`
	Used   uint64  `json:"used"`
	Free   uint64  `json:"free"`
	Pct    float64 `json:"pct"` // like df: root's reserved blocks count as used
}

func readString(path string) string {
	b, _ := os.ReadFile(path)
	return strings.TrimSpace(string(b))
}

func readUint(path string) (uint64, bool) {
	n, err := strconv.ParseUint(readString(path), 10, 64)
	return n, err == nil
}

func atou(s string) uint64 { n, _ := strconv.ParseUint(s, 10, 64); return n }

// perSecond is the rate between two counter readings; a counter that went back (interface
// re-created) is 0, not a huge number.
func perSecond(now, before uint64, secs float64) float64 {
	if secs <= 0 || now < before {
		return 0
	}
	return float64(now-before) / secs
}

// ---------------------------------------------------------------- parsers

type cpuTimes struct{ busy, total uint64 }

// parseStat reads /proc/stat: the first entry is all cores together. Guest time is already
// part of user time; waiting for I/O is idle.
func parseStat(b []byte) []cpuTimes {
	var out []cpuTimes
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 9 || !strings.HasPrefix(f[0], "cpu") {
			break
		}
		var t cpuTimes
		for i, v := range f[1:9] {
			n := atou(v)
			t.total += n
			if i != 3 && i != 4 {
				t.busy += n
			}
		}
		out = append(out, t)
	}
	return out
}

func cpuPercent(now, before cpuTimes) float64 {
	if now.total <= before.total || now.busy < before.busy {
		return 0
	}
	return min(100, 100*float64(now.busy-before.busy)/float64(now.total-before.total))
}

func parseMeminfo(b []byte) memory {
	v := map[string]uint64{}
	for _, l := range strings.Split(string(b), "\n") {
		if f := strings.Fields(l); len(f) >= 2 {
			v[strings.TrimSuffix(f[0], ":")] = atou(f[1]) * 1024
		}
	}
	return memory{
		Total: v["MemTotal"], Available: v["MemAvailable"], Free: v["MemFree"],
		Used:      v["MemTotal"] - v["MemAvailable"],
		Cached:    v["Cached"] + v["Buffers"] + v["SReclaimable"],
		SwapTotal: v["SwapTotal"], SwapUsed: v["SwapTotal"] - v["SwapFree"],
	}
}

type counters struct{ in, out, busyMS uint64 }

func parseNetDev(b []byte) map[string]counters {
	out := map[string]counters{}
	for _, l := range strings.Split(string(b), "\n") {
		name, rest, ok := strings.Cut(l, ":")
		f := strings.Fields(rest)
		if !ok || len(f) < 16 {
			continue
		}
		out[strings.TrimSpace(name)] = counters{in: atou(f[0]), out: atou(f[8])}
	}
	return out
}

func parseDiskstats(b []byte) map[string]counters {
	out := map[string]counters{}
	for _, l := range strings.Split(string(b), "\n") {
		f := strings.Fields(l)
		if len(f) < 14 {
			continue
		}
		out[f[2]] = counters{in: atou(f[5]) * 512, out: atou(f[9]) * 512, busyMS: atou(f[12])}
	}
	return out
}

var mountEscapes = strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`)

// parseMounts keeps real filesystems (backed by a device or a pool), one entry per device:
// bind mounts of the same device would only repeat its numbers.
func parseMounts(b []byte) []mount {
	var out []mount
	seen := map[string]bool{}
	for _, l := range strings.Split(string(b), "\n") {
		f := strings.Fields(l)
		if len(f) < 3 || seen[f[0]] {
			continue
		}
		if !strings.HasPrefix(f[0], "/dev/") && f[2] != "zfs" {
			continue
		}
		if f[2] == "squashfs" || f[2] == "iso9660" {
			continue
		}
		seen[f[0]] = true
		out = append(out, mount{Device: f[0], Path: mountEscapes.Replace(f[1]), FS: f[2]})
	}
	return out
}

// ---------------------------------------------------------------- collector

// system turns the kernel's counters into rates; it is used by one goroutine only.
type system struct {
	hostRoot string
	prevAt   time.Time
	prevCPU  []cpuTimes
	prevNet  map[string]counters
	prevDisk map[string]counters
}

func (s *system) info() hostInfo {
	h := hostInfo{Hostname: readString("/proc/sys/kernel/hostname"), Kernel: readString("/proc/sys/kernel/osrelease")}
	for _, l := range strings.Split(readString(s.hostRoot+"/etc/os-release"), "\n") {
		if v, ok := strings.CutPrefix(l, "PRETTY_NAME="); ok {
			h.OS = strings.Trim(v, `"`)
		}
	}
	for _, l := range strings.Split(readString("/proc/cpuinfo"), "\n") {
		k, v, _ := strings.Cut(l, ":")
		switch strings.TrimSpace(k) {
		case "model name":
			h.CPU = strings.TrimSpace(v)
		case "processor":
			h.Cores++
		}
	}
	return h
}

func (s *system) sample(now time.Time) sysSample {
	secs := now.Sub(s.prevAt).Seconds()
	if s.prevAt.IsZero() {
		secs = 0
	}
	out := sysSample{Time: now.UnixMilli(), Sensor: []sensor{}, Cores: []float64{},
		Ifaces: []iface{}, Disks: []disk{}, Mounts: []mount{}}

	stat, _ := os.ReadFile("/proc/stat")
	cpu := parseStat(stat)
	for i, c := range cpu {
		pct := 0.0
		if i < len(s.prevCPU) {
			pct = cpuPercent(c, s.prevCPU[i])
		}
		if i == 0 {
			out.CPU = pct
		} else {
			out.Cores = append(out.Cores, pct)
		}
	}
	s.prevCPU = cpu

	if f := strings.Fields(readString("/proc/loadavg")); len(f) >= 3 {
		for i := range out.Load {
			out.Load[i], _ = strconv.ParseFloat(f[i], 64)
		}
	}
	if f := strings.Fields(readString("/proc/uptime")); len(f) > 0 {
		out.Uptime, _ = strconv.ParseFloat(f[0], 64)
	}
	mem, _ := os.ReadFile("/proc/meminfo")
	out.Mem = parseMeminfo(mem)

	s.sensors(&out)
	s.network(&out, secs)
	s.storage(&out, secs)
	s.prevAt = now
	return out
}

func (s *system) sensors(out *sysSample) {
	sys := s.hostRoot + "/sys"
	freqs, _ := filepath.Glob(sys + "/devices/system/cpu/cpu[0-9]*/cpufreq/scaling_cur_freq")
	for _, f := range freqs {
		khz, _ := readUint(f)
		out.MHz += float64(khz) / 1000 / float64(len(freqs))
	}
	inputs, _ := filepath.Glob(sys + "/class/hwmon/hwmon*/temp*_input")
	for _, in := range inputs {
		milli, err := strconv.ParseFloat(readString(in), 64)
		if err != nil {
			continue
		}
		chip := readString(filepath.Join(filepath.Dir(in), "name"))
		t := sensor{Name: strings.TrimSpace(chip + " " + readString(strings.TrimSuffix(in, "_input")+"_label")), Temp: milli / 1000}
		out.Sensor = append(out.Sensor, t)
		switch chip {
		case "k10temp", "coretemp", "zenpower", "cpu_thermal":
			if out.Temp == nil { // the first is the package / Tctl
				out.Temp = &t.Temp
			}
		}
	}
	cards, _ := filepath.Glob(sys + "/class/drm/card[0-9]*/device/gpu_busy_percent")
	for _, c := range cards {
		busy, ok := readUint(c)
		if !ok {
			continue
		}
		g := gpu{Busy: float64(busy)}
		g.VRAMUsed, _ = readUint(filepath.Join(filepath.Dir(c), "mem_info_vram_used"))
		g.VRAMTotal, _ = readUint(filepath.Join(filepath.Dir(c), "mem_info_vram_total"))
		out.GPU = &g
		break
	}
}

func (s *system) network(out *sysSample, secs float64) {
	b, _ := os.ReadFile("/proc/net/dev")
	cur := parseNetDev(b)
	ifs, _ := net.Interfaces()
	for _, i := range ifs {
		c, ok := cur[i.Name]
		if !ok || i.Flags&net.FlagLoopback != 0 {
			continue
		}
		n := iface{Name: i.Name, Up: i.Flags&net.FlagRunning != 0, Addrs: []string{}, TotalIn: c.in, TotalOut: c.out}
		_, err := os.Stat(s.hostRoot + "/sys/class/net/" + i.Name + "/device")
		n.Physical = err == nil
		addrs, _ := i.Addrs()
		for _, a := range addrs {
			if ip, _, err := net.ParseCIDR(a.String()); err == nil && !ip.IsLinkLocalUnicast() {
				n.Addrs = append(n.Addrs, ip.String())
			}
		}
		if p, ok := s.prevNet[i.Name]; ok {
			n.In, n.Out = perSecond(c.in, p.in, secs), perSecond(c.out, p.out, secs)
		}
		if n.Physical {
			out.Net.In += n.In
			out.Net.Out += n.Out
		}
		out.Ifaces = append(out.Ifaces, n)
	}
	sort.SliceStable(out.Ifaces, func(a, b int) bool {
		x, y := out.Ifaces[a], out.Ifaces[b]
		if x.Physical != y.Physical {
			return x.Physical
		}
		return x.Up && !y.Up
	})
	s.prevNet = cur
}

func (s *system) storage(out *sysSample, secs float64) {
	b, _ := os.ReadFile("/proc/diskstats")
	cur := parseDiskstats(b)
	for name, c := range cur {
		// whole disks only: partitions are in /sys/class/block but not in /sys/block,
		// and virtual ones (zram, loop, dm) have no device behind them
		if _, err := os.Stat(s.hostRoot + "/sys/block/" + name + "/device"); err != nil {
			continue
		}
		d := disk{Name: name}
		sectors, _ := readUint(s.hostRoot + "/sys/block/" + name + "/size")
		if d.Size = sectors * 512; d.Size == 0 {
			continue // empty card reader
		}
		if p, ok := s.prevDisk[name]; ok {
			d.In, d.Out = perSecond(c.in, p.in, secs), perSecond(c.out, p.out, secs)
			d.Busy = min(100, perSecond(c.busyMS, p.busyMS, secs)/10)
		}
		out.IO.In += d.In
		out.IO.Out += d.Out
		out.Disks = append(out.Disks, d)
	}
	sort.Slice(out.Disks, func(a, b int) bool { return out.Disks[a].Name < out.Disks[b].Name })
	s.prevDisk = cur

	mounts := "/proc/1/mounts"
	if s.hostRoot == "" {
		mounts = "/proc/self/mounts"
	}
	b, _ = os.ReadFile(mounts)
	for _, m := range parseMounts(b) {
		var st syscall.Statfs_t
		if syscall.Statfs(s.hostRoot+m.Path, &st) != nil || st.Blocks == 0 {
			continue
		}
		bs := uint64(st.Bsize)
		m.Total, m.Free = st.Blocks*bs, st.Bavail*bs
		m.Used = (st.Blocks - st.Bfree) * bs
		if d := m.Used + m.Free; d > 0 {
			m.Pct = 100 * float64(m.Used) / float64(d)
		}
		out.Mounts = append(out.Mounts, m)
	}
}
