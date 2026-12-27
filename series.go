package main

// Measurements that come from outside the box: what devices send (ingest.go), what an MQTT
// broker delivers (mqtt.go) and what modules poll (modules.go) all become series here.
//
// A series is a name with optional labels, "temp{room=kitchen}", whose points are numbers or
// short texts ("open", "cleaning"), never both. Storage is bounded: each tier keeps coarser
// buckets for longer, in memory, with one JSON-lines file per tier so everything survives a
// restart. At most a few seconds of points are lost when the power goes.
//
//	raw   every point (one a second at most), the last 2 h of the series
//	1m    48 h    15m   30 days    1h   400 days

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
)

const (
	maxSeries       = 100 // full of data after a year, about 60 MB of memory
	maxSourceSeries = 40  // what one token, broker or poll may create
	maxStates       = 32  // different texts one series may have
	rawFor          = 2 * time.Hour
	pointEvery      = time.Second
	oldestPoint     = 30 * 24 * time.Hour // a device that was offline may send what it kept
	flushEvery      = 5 * time.Second
	queryPoints     = 400
	queryMax        = 800
)

var tierSpecs = []struct {
	name string
	step time.Duration
	keep time.Duration
}{{"1m", time.Minute, 48 * time.Hour}, {"15m", 15 * time.Minute, 30 * 24 * time.Hour}, {"1h", time.Hour, 400 * 24 * time.Hour}}

var (
	seriesName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}(\.[a-z0-9][a-z0-9_-]{0,31}){0,3}$`)
	labelKey   = regexp.MustCompile(`^[a-z][a-z0-9_]{0,15}$`)
	labelValue = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,32}$`)
	seriesID   = regexp.MustCompile(`^[a-z0-9_.-]{1,140}(\{[A-Za-z0-9_.,=-]{1,220}\})?$`)
)

// makeID is the series' name with its labels in order: temp{floor=1,room=kitchen}.
func makeID(name string, labels map[string]string) (string, error) {
	if !seriesName.MatchString(name) {
		return "", errors.New("name: a-z, 0-9, _ and -, up to four parts joined by dots")
	}
	if len(labels) == 0 {
		return name, nil
	}
	if len(labels) > 4 {
		return "", errors.New("at most 4 labels")
	}
	parts := make([]string, 0, len(labels))
	for _, k := range sortedKeys(labels) {
		if !labelKey.MatchString(k) || !labelValue.MatchString(labels[k]) {
			return "", fmt.Errorf("label %q: names a-z, 0-9, _; values letters, digits, _ . -", clip(k, 20))
		}
		parts = append(parts, k+"="+labels[k])
	}
	return name + "{" + strings.Join(parts, ",") + "}", nil
}

// shortText: what may be shown as a label, a unit or a state.
func shortText(s string, n int) bool {
	if len([]rune(s)) > n {
		return false
	}
	for _, r := range s {
		if !unicode.IsPrint(r) {
			return false
		}
	}
	return true
}

type rawPoint struct {
	T int64 // unix milliseconds
	V float64
}

type bucket struct {
	T            int64 // start, unix milliseconds
	N            uint32
	Sum          float64
	Lo, Hi, Last float64
}

func (b *bucket) add(v float64) {
	if b.N == 0 || v < b.Lo {
		b.Lo = v
	}
	if b.N == 0 || v > b.Hi {
		b.Hi = v
	}
	b.N++
	b.Sum += v
	b.Last = v
}

func (b *bucket) merge(o bucket) {
	if o.N == 0 {
		return
	}
	if b.N == 0 || o.Lo < b.Lo {
		b.Lo = o.Lo
	}
	if b.N == 0 || o.Hi > b.Hi {
		b.Hi = o.Hi
	}
	b.N += o.N
	b.Sum += o.Sum
	b.Last = o.Last
}

type tier struct {
	closed []bucket
	open   bucket // the one being filled; N == 0: none
}

type seriesMeta struct {
	ID      string            `json:"id"`
	Name    string            `json:"name"`
	Labels  map[string]string `json:"labels,omitempty"`
	Label   string            `json:"label,omitempty"`
	Unit    string            `json:"unit,omitempty"`
	Kind    string            `json:"kind"`             // number or state
	States  []string          `json:"states,omitempty"` // of a state series; a point is an index
	Source  string            `json:"source"`           // who writes it: token:x, mqtt:x, poll:x
	Created int64             `json:"created"`
}

type oneSeries struct {
	seriesMeta
	raw   []rawPoint
	tiers [3]tier
}

func (s *oneSeries) last() (rawPoint, bool) {
	if len(s.raw) == 0 {
		return rawPoint{}, false
	}
	return s.raw[len(s.raw)-1], true
}

type seriesStore struct {
	mu    sync.Mutex
	dir   string
	all   map[string]*oneSeries
	dirty bool             // series.json is out of date
	buf   [4]bytes.Buffer  // lines not written yet: raw, then each tier
	lines [4]int           // in the files
	now   func() time.Time // for tests
}

type rawLine struct {
	S string  `json:"s"`
	T int64   `json:"t"`
	V float64 `json:"v"`
}

type bucketLine struct {
	S  string  `json:"s"`
	T  int64   `json:"t"`
	N  uint32  `json:"n"`
	A  float64 `json:"a"` // sum
	Lo float64 `json:"lo"`
	Hi float64 `json:"hi"`
	L  float64 `json:"l"`
}

func (s *seriesStore) file(i int) string {
	if i == 0 {
		return filepath.Join(s.dir, "raw.jsonl")
	}
	return filepath.Join(s.dir, tierSpecs[i-1].name+".jsonl")
}

// writeAtomic replaces a file whole, so a crash leaves the old one.
func writeAtomic(path string, b []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// scanLines gives each line of a file; a missing file has none, a torn line is up to fn.
func scanLines(path string, fn func([]byte)) error {
	f, err := os.Open(path)
	if os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fn(sc.Bytes())
	}
	return sc.Err()
}

func openSeries(dir string) (*seriesStore, error) {
	s := &seriesStore{dir: dir, all: map[string]*oneSeries{}, now: time.Now}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	b, err := os.ReadFile(filepath.Join(dir, "series.json"))
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	var metas []seriesMeta
	if err == nil {
		if err := json.Unmarshal(b, &metas); err != nil {
			return nil, fmt.Errorf("series.json: %w", err)
		}
	}
	for _, m := range metas {
		s.all[m.ID] = &oneSeries{seriesMeta: m}
	}
	if err := scanLines(s.file(0), func(b []byte) {
		var l rawLine
		if json.Unmarshal(b, &l) != nil || s.all[l.S] == nil {
			return
		}
		o := s.all[l.S]
		if p, ok := o.last(); !ok || l.T > p.T {
			o.raw = append(o.raw, rawPoint{l.T, l.V})
		}
	}); err != nil {
		return nil, err
	}
	for i := range tierSpecs {
		if err := scanLines(s.file(i+1), func(b []byte) {
			var l bucketLine
			if json.Unmarshal(b, &l) != nil || s.all[l.S] == nil || l.N == 0 {
				return
			}
			t := &s.all[l.S].tiers[i]
			if n := len(t.closed); n == 0 || l.T > t.closed[n-1].T {
				t.closed = append(t.closed, bucket{l.T, l.N, l.A, l.Lo, l.Hi, l.L})
			}
		}); err != nil {
			return nil, err
		}
	}
	// the buckets that were open: everything in them is still in raw (kept for longer than
	// the largest bucket, counted from the series' last point)
	for _, o := range s.all {
		last, ok := o.last()
		if !ok {
			continue
		}
		for i := range tierSpecs {
			t, step := &o.tiers[i], tierSpecs[i].step.Milliseconds()
			start := last.T / step * step
			if n := len(t.closed); n > 0 && t.closed[n-1].T >= start {
				continue
			}
			t.open = bucket{T: start}
			for _, p := range o.raw {
				if p.T >= start {
					t.open.add(p.V)
				}
			}
		}
	}
	s.expire()
	for i := range s.lines {
		if err := s.rewrite(i); err != nil {
			return nil, err
		}
	}
	return s, nil
}

// sample is one measurement on its way in. Value is a float64, a bool or a string.
type sample struct {
	Name   string
	Labels map[string]string
	Label  string
	Unit   string
	Value  any
	At     time.Time // zero: now
	// Retained: the broker's stored copy of an old message; only news if it differs
	Retained bool
}

var (
	errTooSoon = errors.New("points of a series must be at least 1 s apart, oldest first")
	errFull    = errors.New("too many series: delete some on the page")
)

// add checks and stores one sample written by source.
func (s *seriesStore) add(source string, p sample) error {
	id, err := makeID(p.Name, p.Labels)
	if err != nil {
		return err
	}
	kind, text, v := "number", "", 0.0
	switch x := p.Value.(type) {
	case float64:
		v = x
	case bool:
		if x {
			v = 1
		}
	case string:
		kind, text = "state", strings.TrimSpace(x)
		if text == "" || !shortText(text, 32) {
			return errors.New("a text value has 1 to 32 printable characters")
		}
	default:
		return errors.New("value: a number, true/false or a short text")
	}
	if math.IsNaN(v) || math.Abs(v) > 1e15 {
		return errors.New("value: out of range")
	}
	if !shortText(p.Unit, 12) || !shortText(p.Label, 60) {
		return errors.New("unit (12) or label (60 characters): too long or not printable")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	if p.At.IsZero() {
		p.At = now
	}
	if p.At.After(now.Add(time.Minute)) || p.At.Before(now.Add(-oldestPoint)) {
		return errors.New("time: in the future or more than 30 days ago")
	}
	o := s.all[id]
	if o == nil {
		mine := 0
		for _, x := range s.all {
			if x.Source == source {
				mine++
			}
		}
		if len(s.all) >= maxSeries || mine >= maxSourceSeries {
			return errFull
		}
		o = &oneSeries{seriesMeta: seriesMeta{ID: id, Name: p.Name, Labels: p.Labels, Kind: kind, Created: now.UnixMilli()}}
	} else if o.Kind != kind {
		return fmt.Errorf("%s already holds %ss", id, map[string]string{"number": "number", "state": "text"}[o.Kind])
	}
	t := p.At.UnixMilli()
	last, had := o.last()
	if had && t-last.T < pointEvery.Milliseconds() {
		return errTooSoon
	}
	if kind == "state" {
		i := 0
		for i < len(o.States) && o.States[i] != text {
			i++
		}
		if i == len(o.States) {
			if i >= maxStates {
				return fmt.Errorf("%s already has %d different texts", id, maxStates)
			}
			o.States = append(o.States, text)
			s.dirty = true
		}
		v = float64(i)
	}
	if p.Retained && had && last.V == v {
		return nil
	}
	if s.all[id] == nil {
		s.all[id] = o
		s.dirty = true
	}
	set := func(dst *string, v string) {
		if v != "" && *dst != v {
			*dst = v
			s.dirty = true
		}
	}
	set(&o.Label, p.Label)
	set(&o.Unit, p.Unit)
	set(&o.Source, source)

	o.raw = append(o.raw, rawPoint{t, v})
	if i := sort.Search(len(o.raw), func(i int) bool { return o.raw[i].T >= t-rawFor.Milliseconds() }); i > 0 {
		o.raw = o.raw[i:]
	}
	s.line(0, rawLine{id, t, v})
	for i := range tierSpecs {
		tr, step := &o.tiers[i], tierSpecs[i].step.Milliseconds()
		start := t / step * step
		if tr.open.N > 0 && tr.open.T != start {
			b := tr.open
			tr.closed = append(tr.closed, b)
			s.line(i+1, bucketLine{id, b.T, b.N, b.Sum, b.Lo, b.Hi, b.Last})
			tr.open = bucket{}
		}
		tr.open.T = start
		tr.open.add(v)
	}
	return nil
}

func (s *seriesStore) line(i int, v any) {
	b, _ := json.Marshal(v)
	s.buf[i].Write(append(b, '\n'))
	s.lines[i]++
}

// expire drops what is older than each tier keeps, and series with nothing left.
func (s *seriesStore) expire() {
	now := s.now().UnixMilli()
	for id, o := range s.all {
		for i := range tierSpecs {
			c, from := o.tiers[i].closed, now-tierSpecs[i].keep.Milliseconds()
			if k := sort.Search(len(c), func(j int) bool { return c[j].T >= from }); k > 0 {
				o.tiers[i].closed = append([]bucket(nil), c[k:]...)
			}
		}
		if l, ok := o.last(); !ok || now-l.T > tierSpecs[len(tierSpecs)-1].keep.Milliseconds() {
			delete(s.all, id)
			s.dirty = true
		}
	}
}

// kept counts what file i should hold.
func (s *seriesStore) kept(i int) int {
	n := 0
	for _, o := range s.all {
		if i == 0 {
			n += len(o.raw)
		} else {
			n += len(o.tiers[i-1].closed)
		}
	}
	return n
}

func (s *seriesStore) rewrite(i int) error {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	n := 0
	for _, id := range sortedKeys(s.all) {
		o := s.all[id]
		if i == 0 {
			for _, p := range o.raw {
				_ = enc.Encode(rawLine{id, p.T, p.V})
				n++
			}
			continue
		}
		for _, k := range o.tiers[i-1].closed {
			_ = enc.Encode(bucketLine{id, k.T, k.N, k.Sum, k.Lo, k.Hi, k.Last})
			n++
		}
	}
	if err := writeAtomic(s.file(i), b.Bytes()); err != nil {
		return err
	}
	s.buf[i].Reset()
	s.lines[i] = n
	return nil
}

// flush writes what arrived since the last one. Files that are mostly expired lines are
// written again.
func (s *seriesStore) flush() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var errs []error
	if s.dirty { // first: points of a series that is not listed are dropped on load
		metas := make([]seriesMeta, 0, len(s.all))
		for _, id := range sortedKeys(s.all) {
			metas = append(metas, s.all[id].seriesMeta)
		}
		b, _ := json.Marshal(metas)
		if err := writeAtomic(filepath.Join(s.dir, "series.json"), b); err != nil {
			return err // keep the lines for the next try
		}
		s.dirty = false
	}
	for i := range s.buf {
		if s.lines[i] > 2*s.kept(i)+5000 {
			s.expire()
			errs = append(errs, s.rewrite(i))
			continue
		}
		if s.buf[i].Len() == 0 {
			continue
		}
		f, err := os.OpenFile(s.file(i), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			errs = append(errs, err)
			if s.buf[i].Len() > 4<<20 { // the disk has been failing for long: memory is bounded too
				s.buf[i].Reset()
			}
			continue
		}
		_, err = f.Write(s.buf[i].Bytes())
		errs = append(errs, err, f.Close())
		s.buf[i].Reset()
	}
	return errors.Join(errs...)
}

func (s *seriesStore) keepFlushing(done <-chan struct{}) {
	t := time.NewTicker(flushEvery)
	defer t.Stop()
	for {
		select {
		case <-done:
			return
		case <-t.C:
		}
		if err := s.flush(); err != nil {
			log.Printf("series: %v", err)
		}
	}
}

func (s *seriesStore) remove(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.all[id] == nil {
		return errors.New("no series " + id)
	}
	delete(s.all, id)
	s.dirty = true
	var errs []error
	for i := range s.buf {
		errs = append(errs, s.rewrite(i))
	}
	return errors.Join(errs...)
}

// ---------------------------------------------------------------- reading

// value is what the page gets: the text of a state, else the number.
func (o *oneSeries) value(v float64) any {
	if o.Kind == "state" {
		if i := int(v); i >= 0 && i < len(o.States) {
			return o.States[i]
		}
		return nil
	}
	return v
}

type lastValue struct {
	T int64 `json:"t"`
	V any   `json:"v"`
}

type seriesInfo struct {
	ID     string            `json:"id"`
	Label  string            `json:"label"`
	Unit   string            `json:"unit,omitempty"`
	Kind   string            `json:"kind,omitempty"`
	States []string          `json:"states,omitempty"`
	Names  map[string]string `json:"names,omitempty"` // how the module calls each value
	Source string            `json:"source,omitempty"`
	Last   *lastValue        `json:"last"` // null: declared by a module, nothing received yet
}

// list is every series with its last value; decl adds what modules say about them.
func (s *seriesStore) list(decl map[string]*seriesDecl) []seriesInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []seriesInfo{}
	for _, id := range sortedKeys(s.all) {
		o := s.all[id]
		x := seriesInfo{ID: id, Label: o.Label, Unit: o.Unit, Kind: o.Kind, States: o.States, Source: o.Source}
		if p, ok := o.last(); ok {
			x.Last = &lastValue{p.T, o.value(p.V)}
		}
		out = append(out, x)
	}
	for _, id := range sortedKeys(decl) {
		if s.all[id] == nil {
			out = append(out, seriesInfo{ID: id})
		}
	}
	for i := range out {
		if d := decl[out[i].ID]; d != nil {
			out[i].Label, out[i].Unit, out[i].Names = cmpOr(d.Label, out[i].Label), cmpOr(d.Unit, out[i].Unit), d.Names
		}
		out[i].Label = cmpOr(out[i].Label, out[i].ID)
	}
	return out
}

var seriesRanges = map[string]time.Duration{"1h": time.Hour, "6h": 6 * time.Hour, "24h": 24 * time.Hour,
	"7d": 7 * 24 * time.Hour, "30d": 30 * 24 * time.Hour, "1y": 365 * 24 * time.Hour}
var seriesBuckets = map[string]time.Duration{"1m": time.Minute, "5m": 5 * time.Minute, "15m": 15 * time.Minute, "1h": time.Hour,
	"6h": 6 * time.Hour, "1d": 24 * time.Hour, "7d": 7 * 24 * time.Hour}
var seriesAggs = []string{"avg", "min", "max", "last", "sum", "delta"}

// bounds are the starts of the buckets that cover the span up to now, and the end of the
// last. Buckets of a day or a week follow the local calendar, the others the local clock.
func bounds(now time.Time, span, step time.Duration) []int64 {
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	var out []int64
	if step >= 24*time.Hour {
		days := int(step / (24 * time.Hour))
		if days == 7 { // weeks start on Monday
			day = day.AddDate(0, 0, -(int(day.Weekday())+6)%7)
		}
		n := max(1, int(math.Ceil(float64(span)/float64(step))))
		for i := n - 1; i >= -1; i-- {
			out = append(out, day.AddDate(0, 0, -i*days).UnixMilli())
		}
		return out
	}
	end := day.Add(now.Sub(day).Truncate(step) + step)
	for t := end.Add(-(span + step - 1).Truncate(step)); !t.After(end); t = t.Add(step) {
		out = append(out, t.UnixMilli())
	}
	return out
}

type seriesReply struct {
	T      []int64          `json:"t"`    // start of each bucket
	End    int64            `json:"end"`  // of the last one
	Step   int64            `json:"step"` // milliseconds
	Series map[string][]any `json:"series"`
	// Before is the last value before the first bucket: a state holds until it changes
	Before map[string]any `json:"before"`
}

// query returns the series in even buckets. step 0 chooses one; "all" is the whole range as
// one bucket. A bucket without points is null.
func (s *seriesStore) query(ids []string, rng, step, agg string) seriesReply {
	span, now := seriesRanges[rng], s.now()
	least := time.Duration(0) // the finest bucket the range still has data for
	for covered, i := rawFor, 0; i < len(tierSpecs) && span > covered; i++ {
		least, covered = tierSpecs[i].step, tierSpecs[i].keep
	}
	d := seriesBuckets[step]
	var b []int64
	if step == "all" {
		b, d = []int64{now.Add(-span).UnixMilli(), now.UnixMilli() + 1}, max(least, time.Second)
	} else {
		if d < least || d == 0 || span/d > queryMax || d > span {
			for _, d = range []time.Duration{10 * time.Second, time.Minute, 5 * time.Minute, 30 * time.Minute, 2 * time.Hour, 24 * time.Hour} {
				if d >= least && span/d <= queryPoints {
					break
				}
			}
		}
		b = bounds(now, span, d)
	}
	n := len(b) - 1
	out := seriesReply{T: b[:n], End: b[n], Step: d.Milliseconds(), Series: map[string][]any{}, Before: map[string]any{}}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, id := range ids {
		vals := make([]any, n)
		out.Series[id] = vals
		o := s.all[id]
		if o == nil {
			continue
		}
		got := make([]bucket, n)
		grown := make([]float64, n) // a counter's growth, for "delta"; one that went back was reset
		var before, prev bucket
		o.each(d, b[0], func(k bucket) {
			if k.T < b[0] {
				before = k
			} else if i := sort.Search(len(b), func(i int) bool { return b[i] > k.T }) - 1; i < n {
				got[i].merge(k)
				switch {
				case prev.N == 0:
					grown[i] += k.Last - k.Lo
				case k.Last >= prev.Last:
					grown[i] += k.Last - prev.Last
				default:
					grown[i] += k.Last
				}
			}
			prev = k
		})
		if before.N > 0 {
			out.Before[id] = o.value(before.Last)
		}
		for i, k := range got {
			if k.N == 0 {
				continue
			}
			how := agg
			if o.Kind == "state" {
				how = "last"
			}
			switch how {
			case "min":
				vals[i] = k.Lo
			case "max":
				vals[i] = k.Hi
			case "last":
				vals[i] = o.value(k.Last)
			case "sum":
				vals[i] = k.Sum
			case "delta":
				vals[i] = grown[i]
			default:
				vals[i] = k.Sum / float64(k.N)
			}
		}
	}
	return out
}

// each gives the buckets from the coarsest tier that is still at least as fine as step, from
// the last one before `from` on.
func (o *oneSeries) each(step time.Duration, from int64, fn func(bucket)) {
	for i := len(tierSpecs) - 1; i >= 0; i-- {
		if tierSpecs[i].step > step {
			continue
		}
		t := &o.tiers[i]
		k := sort.Search(len(t.closed), func(j int) bool { return t.closed[j].T >= from })
		for _, b := range t.closed[max(0, k-1):] {
			fn(b)
		}
		if t.open.N > 0 {
			fn(t.open)
		}
		return
	}
	k := sort.Search(len(o.raw), func(j int) bool { return o.raw[j].T >= from })
	for _, p := range o.raw[max(0, k-1):] {
		fn(bucket{p.T, 1, p.V, p.V, p.V, p.V})
	}
}

// ---------------------------------------------------------------- mapping

// pointMap turns a value of a message or of a polled source into a point:
// {"name": "robot.battery", "path": "robot.battery", "scale": 100}
type pointMap struct {
	Name   string            `json:"name"` // {x} is what the topic's {x} matched
	Labels map[string]string `json:"labels,omitempty"`
	Path   string            `json:"path,omitempty"` // dotted, in the JSON; "" = the value itself
	Of     string            `json:"of,omitempty"`   // divide by the value at this path: {"path": "done", "of": "total", "scale": 100}
	Scale  float64           `json:"scale,omitempty"`
	Offset float64           `json:"offset,omitempty"`
	Label  string            `json:"label,omitempty"`
	Unit   string            `json:"unit,omitempty"`
	Text   bool              `json:"text,omitempty"` // keep it as text even when it looks like a number
}

func (m *pointMap) sample(v any, caught map[string]any) (sample, bool) {
	all := v
	v = pick(v, m.Path)
	if s, ok := v.(string); ok && !m.Text {
		if f, isNum := toFloat(s); isNum {
			v = f
		}
	} else if f, ok := v.(float64); ok && m.Text {
		v = fmt.Sprint(f)
	}
	if f, ok := v.(float64); ok {
		if m.Of != "" {
			whole, ok := toFloat(pick(all, m.Of))
			if !ok || whole == 0 {
				return sample{}, false
			}
			f /= whole
		}
		if m.Scale != 0 {
			f *= m.Scale
		}
		v = f + m.Offset
	}
	if v == nil || v == "" {
		return sample{}, false
	}
	labels := map[string]string{}
	for k, x := range m.Labels {
		labels[k] = fill(x, caught, same)
	}
	return sample{Name: fill(m.Name, caught, same), Labels: labels, Label: fill(m.Label, caught, same), Unit: m.Unit, Value: v}, true
}
