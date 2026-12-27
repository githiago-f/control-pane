package main

// A board is a page of cards the visitor arranges: charts of series, single values, and the
// cards that modules offer (their controls). It is saved as data, one JSON file per board in
// DATA_DIR/boards; until the first save it shows every card of the modules that are on.

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sync"
)

const maxCards = 60

type cardSeries struct {
	ID    string `json:"id"`
	Label string `json:"label,omitempty"`
	Color string `json:"color,omitempty"` // a colour name of the theme
}

// card is one tile. On a board it is a chart or {"type": "module"}, which shows a card of a
// module; in a module it is a chart or {"type": "widgets"}, any widgets of the panel.
type card struct {
	ID       string            `json:"id"`
	Type     string            `json:"type"`
	Title    string            `json:"title,omitempty"`
	W        int               `json:"w,omitempty"` // 1 to 4 columns
	H        int               `json:"h,omitempty"` // 1 to 3
	Color    string            `json:"color,omitempty"`
	Series   []cardSeries      `json:"series,omitempty"`
	Range    string            `json:"range,omitempty"`
	Agg      string            `json:"agg,omitempty"`
	Bucket   string            `json:"bucket,omitempty"` // "" = chosen from the range
	Unit     string            `json:"unit,omitempty"`
	Decimals *int              `json:"decimals,omitempty"`
	Min      *float64          `json:"min,omitempty"`
	Max      *float64          `json:"max,omitempty"`
	Module   string            `json:"module,omitempty"`
	Card     string            `json:"card,omitempty"`
	Source   string            `json:"source,omitempty"` // for all the widgets
	Widgets  []json.RawMessage `json:"widgets,omitempty"`
}

var chartTypes = map[string]int{"line": 6, "area": 6, "bars": 4, "timeline": 6, "number": 1, "gauge": 1} // -> most series
var colorName = regexp.MustCompile(`^[a-z][a-z0-9-]{0,20}$`)
var cardID = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,80}$`)

func (c *card) check(inModule bool) error {
	if !cardID.MatchString(c.ID) {
		return errors.New("id: a-z, 0-9, _ and -")
	}
	if !shortText(c.Title, 80) || !shortText(c.Unit, 12) {
		return errors.New("title (80) or unit (12 characters): too long or not printable")
	}
	if c.W < 0 || c.W > 4 || c.H < 0 || c.H > 3 {
		return errors.New("w goes from 1 to 4, h from 1 to 3")
	}
	if c.Color != "" && !colorName.MatchString(c.Color) {
		return errors.New("color: a name of the theme")
	}
	switch c.Type {
	case "module":
		if inModule || !idPattern.MatchString(c.Module) || !cardID.MatchString(c.Card) {
			return errors.New("needs a module and one of its cards")
		}
		return nil
	case "widgets":
		if !inModule {
			return errors.New("widgets are declared in a module, not on a board")
		}
		if len(c.Widgets) == 0 {
			return errors.New("needs widgets")
		}
		return nil
	}
	most, ok := chartTypes[c.Type]
	if !ok {
		return fmt.Errorf("type %q: line, area, bars, timeline, number, gauge%s", clip(c.Type, 20), map[bool]string{true: " or widgets", false: " or module"}[inModule])
	}
	if c.Module != "" || c.Card != "" || c.Widgets != nil || c.Source != "" {
		return errors.New("a chart takes series, not widgets, a source or a module's card")
	}
	if len(c.Series) == 0 || len(c.Series) > most {
		return fmt.Errorf("a %s card needs series, %d at most", c.Type, most)
	}
	for _, s := range c.Series {
		if !seriesID.MatchString(s.ID) || !shortText(s.Label, 60) || s.Color != "" && !colorName.MatchString(s.Color) {
			return fmt.Errorf("series %q: a series id, a label (60 characters) and a colour name of the theme", clip(s.ID, 60))
		}
	}
	if c.Range != "" && seriesRanges[c.Range] == 0 {
		return errors.New("range: 1h, 6h, 24h, 7d, 30d or 1y")
	}
	if c.Bucket != "" && seriesBuckets[c.Bucket] == 0 {
		return errors.New("bucket: 1m, 5m, 15m, 1h, 6h, 1d or 7d")
	}
	if c.Agg != "" && !(&param{Enum: seriesAggs}).ok(c.Agg) {
		return errors.New("agg: avg, min, max, last, sum or delta")
	}
	if c.Decimals != nil && (*c.Decimals < 0 || *c.Decimals > 6) {
		return errors.New("decimals: 0 to 6")
	}
	if c.Min != nil && c.Max != nil && *c.Min >= *c.Max {
		return errors.New("min must be below max")
	}
	return nil
}

type board struct {
	Rev   int     `json:"rev"` // a page that saves names the one it started from
	Cards []*card `json:"cards"`
}

type boardStore struct {
	mu  sync.Mutex
	dir string
}

func (s *boardStore) file(id string) string { return filepath.Join(s.dir, id+".json") }

// read gives the saved board, with the cards that are wrong taken out and named in errs.
// nil: nothing saved.
func (s *boardStore) read(id string) (b *board, errs []string, err error) {
	raw, err := os.ReadFile(s.file(id))
	if os.IsNotExist(err) {
		return nil, nil, nil
	} else if err != nil {
		return nil, nil, err
	}
	var loose struct {
		Rev   int               `json:"rev"`
		Cards []json.RawMessage `json:"cards"`
	}
	if err := json.Unmarshal(raw, &loose); err != nil {
		return nil, nil, fmt.Errorf("the saved board cannot be read (%s): %w", s.file(id), err)
	}
	b = &board{Rev: loose.Rev, Cards: []*card{}}
	seen := map[string]bool{}
	for i, r := range loose.Cards {
		c := &card{}
		err := strictJSON(r, c)
		if err == nil {
			err = c.check(false)
		}
		if err == nil && seen[c.ID] {
			err = errors.New("another card has the same id")
		}
		if err != nil {
			errs = append(errs, fmt.Sprintf("card %d (%s): %v", i+1, clip(cmpOr(c.Title, c.ID), 40), err))
			continue
		}
		seen[c.ID] = true
		b.Cards = append(b.Cards, c)
	}
	return b, errs, nil
}

var errStale = errors.New("this board was changed in another window: reload the page")

// save replaces the board if rev is still the current one. The previous file stays as .bak.
func (s *boardStore) save(id string, rev int, raw any) (int, error) {
	list, ok := raw.([]any)
	if !ok || len(list) > maxCards {
		return 0, badRequest{fmt.Errorf("cards: a list of at most %d", maxCards)}
	}
	next := board{Cards: make([]*card, len(list))}
	seen := map[string]bool{}
	for i, x := range list {
		b, _ := json.Marshal(x)
		c := &card{}
		err := strictJSON(b, c)
		if err == nil {
			err = c.check(false)
		}
		if err == nil && seen[c.ID] {
			err = errors.New("another card has the same id")
		}
		if err != nil {
			return 0, badRequest{fmt.Errorf("card %d: %w", i+1, err)}
		}
		seen[c.ID] = true
		next.Cards[i] = c
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	cur, _, err := s.read(id)
	if err != nil {
		return 0, err // fix or remove the file by hand; saving over it would lose it
	}
	if cur != nil && cur.Rev != rev || cur == nil && rev != 0 {
		return 0, errStale
	}
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return 0, err
	}
	next.Rev = rev + 1
	b, err := json.MarshalIndent(next, "", "  ")
	if err != nil {
		return 0, err
	}
	if old, err := os.ReadFile(s.file(id)); err == nil {
		if err := writeAtomic(s.file(id)+".bak", old); err != nil {
			return 0, err
		}
	}
	return next.Rev, writeAtomic(s.file(id), append(b, '\n'))
}

// boardReply is everything a board needs to draw itself, except the points.
func (e *engine) board(id string) (any, error) {
	p := e.config()
	e.boards.mu.Lock()
	b, errs, err := e.boards.read(id)
	e.boards.mu.Unlock()
	if err != nil {
		return nil, err
	}
	type moduleInfo struct {
		ID      string  `json:"id"`
		Title   string  `json:"title"`
		Text    string  `json:"text"`
		Enabled bool    `json:"enabled"`
		Cards   []*card `json:"cards,omitempty"`
	}
	mods, first := []moduleInfo{}, []*card{}
	for _, m := range p.Modules {
		x := moduleInfo{ID: m.ID, Title: m.Title, Text: m.Text, Enabled: m.Enabled}
		if m.Enabled {
			x.Cards = m.Cards
			for _, c := range m.Cards {
				first = append(first, &card{ID: m.ID + "-" + c.ID, Type: "module", Module: m.ID, Card: c.ID})
			}
		}
		mods = append(mods, x)
	}
	if b == nil {
		b = &board{Cards: first[:min(len(first), maxCards)]}
	}
	return asJSON(map[string]any{"rev": b.Rev, "cards": b.Cards, "errors": append([]string{}, errs...), "modules": mods})
}
