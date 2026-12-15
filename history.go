package main

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"encoding/json"
	"log"
	"math"
	"os"
	"sort"
	"sync"
	"time"
)

const (
	recentFor  = time.Hour
	minutesFor = 7 * 24 * time.Hour
)

type point struct {
	T int64              // unix milliseconds
	V map[string]float64 // by series name
}

// history keeps every sample of the last hour in memory and one-minute averages for a week,
// the latter appended to a JSON-lines file so they survive restarts. Series are whatever the
// config names; renaming one starts a new series.
type history struct {
	mu      sync.Mutex
	recent  []point
	minutes []point
	open    []point // samples of the minute being filled
	path    string
}

type minuteLine struct {
	T int64              `json:"t"`
	V map[string]float64 `json:"v"`
}

// openHistory reads the file (and the older fixed-format one, once).
func openHistory(path string) (*history, error) {
	h := &history{path: path}
	now := time.Now()
	keep := func(p point) {
		if t := time.UnixMilli(p.T); now.Sub(t) < minutesFor && !t.After(now) {
			h.minutes = append(h.minutes, p)
		}
	}
	for _, p := range readHistoryV1(path) {
		keep(p)
	}
	if f, err := os.Open(path); err == nil {
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			var l minuteLine
			if json.Unmarshal(sc.Bytes(), &l) == nil && l.V != nil {
				keep(point{l.T, l.V})
			}
		}
		f.Close()
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	sort.SliceStable(h.minutes, func(i, j int) bool { return h.minutes[i].T < h.minutes[j].T })
	// rewrite: drops what is too old (and a torn last line), so the file stays small
	var buf bytes.Buffer
	for _, p := range h.minutes {
		b, _ := json.Marshal(minuteLine{p.T, p.V})
		buf.Write(append(b, '\n'))
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, buf.Bytes(), 0o600); err != nil {
		return nil, err
	}
	return h, os.Rename(tmp, path)
}

// readHistoryV1 converts the first file format (fixed series, binary) and removes it.
func readHistoryV1(path string) []point {
	old := path[:len(path)-len("history.jsonl")] + "history-v1.bin"
	names := []string{"cpu", "temp", "gpu", "load", "mem", "swap", "rx", "tx", "read", "write"}
	data, err := os.ReadFile(old)
	if err != nil {
		return nil
	}
	type v1 struct {
		T int64
		V [10]float32
	}
	size := binary.Size(v1{})
	recs := make([]v1, len(data)/size)
	_ = binary.Read(bytes.NewReader(data[:len(recs)*size]), binary.LittleEndian, recs)
	var out []point
	for _, r := range recs {
		p := point{T: r.T, V: map[string]float64{}}
		for i, n := range names {
			if !math.IsNaN(float64(r.V[i])) {
				p.V[n] = float64(r.V[i])
			}
		}
		out = append(out, p)
	}
	_ = os.Remove(old)
	return out
}

func trim(pts []point, before int64) []point {
	i := 0
	for i < len(pts) && pts[i].T < before {
		i++
	}
	return pts[i:]
}

func (h *history) add(t int64, v map[string]float64) {
	p := point{t, v}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.recent = append(trim(h.recent, t-recentFor.Milliseconds()), p)
	if len(h.open) > 0 && h.open[0].T/60000 != t/60000 {
		m := average(h.open)
		m.T = h.open[0].T / 60000 * 60000
		h.open = h.open[:0]
		h.minutes = append(trim(h.minutes, t-minutesFor.Milliseconds()), m)
		if err := h.persist(m); err != nil {
			log.Printf("history: %v", err)
		}
	}
	h.open = append(h.open, p)
}

func (h *history) persist(p point) error {
	f, err := os.OpenFile(h.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	b, err := json.Marshal(minuteLine{p.T, p.V})
	if err != nil {
		return err
	}
	_, err = f.Write(append(b, '\n'))
	return err
}

// average of each series over the samples that have it.
func average(pts []point) point {
	sum, n := map[string]float64{}, map[string]int{}
	for _, p := range pts {
		for k, v := range p.V {
			if !math.IsNaN(v) && !math.IsInf(v, 0) {
				sum[k] += v
				n[k]++
			}
		}
	}
	out := point{V: map[string]float64{}}
	for k, s := range sum {
		out.V[k] = s / float64(n[k])
	}
	return out
}

type historyReply struct {
	Start  int64                 `json:"start"`
	Step   int64                 `json:"step"`
	Series map[string][]*float64 `json:"series"`
}

// query returns evenly spaced buckets; a bucket without samples is null, so time the box
// was off shows as a gap instead of a line drawn across it.
func (h *history) query(now time.Time, span, interval time.Duration, only []string) historyReply {
	const maxPoints = 600
	if span == 0 {
		span = time.Hour
	}
	h.mu.Lock()
	src, res := h.recent, interval
	if span > recentFor {
		src, res = h.minutes, time.Minute
	}
	pts := append([]point(nil), src...)
	h.mu.Unlock()

	step := max(span/maxPoints, res).Milliseconds()
	if r := res.Milliseconds(); step%r != 0 {
		step += r - step%r
	}
	end := now.UnixMilli()/step + 1
	n := span.Milliseconds() / step
	start := end - n
	buckets := make([][]point, n)
	names := map[string]bool{}
	for _, p := range pts {
		if i := p.T/step - start; i >= 0 && i < n {
			buckets[i] = append(buckets[i], p)
			for k := range p.V {
				names[k] = true
			}
		}
	}
	if only != nil {
		names = map[string]bool{}
		for _, k := range only {
			names[k] = true
		}
	}
	out := historyReply{Start: start * step, Step: step, Series: map[string][]*float64{}}
	for name := range names {
		out.Series[name] = make([]*float64, n)
	}
	for i, b := range buckets {
		if len(b) == 0 {
			continue
		}
		avg := average(b)
		for name := range names {
			if v, ok := avg.V[name]; ok {
				out.Series[name][i] = &v
			}
		}
	}
	return out
}
