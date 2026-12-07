package pricing

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
)

// MediaRates is the price of one generation.
//
// Generation is billed per produced item, not per token, so it needs its own
// unit: an image costs one price, a video costs a price per second of
// duration.
type MediaRates struct {
	// PerItem is the price of one image or one video clip.
	PerItem float64 `json:"per_item,omitempty"`
	// PerSecond is the price of one second of video.
	PerSecond float64 `json:"per_second,omitempty"`
	// PerKiloToken is the price of a thousand input tokens, for vendors that
	// charge a prompt fee on top of the item price.
	PerKiloToken float64 `json:"per_kilo_token,omitempty"`
}

// Known reports whether the rate carries any price.
func (r MediaRates) Known() bool {
	return r.PerItem > 0 || r.PerSecond > 0 || r.PerKiloToken > 0
}

// MediaCost is the computed price of one generation.
type MediaCost struct {
	Currency string  `json:"currency"`
	Model    string  `json:"model"`
	Kind     string  `json:"kind"`
	PricedAs string  `json:"priced_as,omitempty"`
	Known    bool    `json:"known"`
	Items    float64 `json:"items"`
	Seconds  float64 `json:"seconds"`
	Total    float64 `json:"total"`
}

// MediaTable resolves generation models to prices.
//
// It is separate from the token price table because the units differ: a
// generation has no token usage to multiply by a per-million rate.
type MediaTable struct {
	mu sync.RWMutex
	// exact holds entries whose key contains no wildcard.
	exact map[string]MediaRates
	// patterns holds wildcard entries, matched most specific first.
	patterns []mediaPatternEntry
	// currency is the unit every amount is expressed in.
	currency string
	// asOf records when the built-in table was last reviewed.
	asOf string
}

type mediaPatternEntry struct {
	pattern string
	kind    string
	rates   MediaRates
}

// NewMediaTable creates an empty media price table.
//
// Use DefaultMediaTable for the built-in entries.
func NewMediaTable() *MediaTable {
	return &MediaTable{exact: map[string]MediaRates{}, currency: "USD"}
}

// DefaultMediaTable returns the built-in media price table.
//
// The built-in entries are a starting point, not an authority: generation
// prices move fast and vary by channel, so any of them can be overridden
// through a media price file without rebuilding the binary.
func DefaultMediaTable() *MediaTable {
	table := NewMediaTable()
	table.loadBuiltin()
	return table
}

// AsOf reports when the built-in table was last reviewed.
func (t *MediaTable) AsOf() string {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.asOf
}

// Currency reports the unit of the table.
func (t *MediaTable) Currency() string {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.currency
}

// Set stores the rate of one kind and model pattern.
//
// The key is "kind:model", so an image model and a video model may carry
// different prices even when they share a name.
func (t *MediaTable) Set(kind, model string, r MediaRates) {
	kind = strings.TrimSpace(kind)
	model = strings.TrimSpace(model)
	if kind == "" || model == "" || !r.Known() {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	key := kind + ":" + model
	if !strings.Contains(model, "*") {
		t.exact[key] = r
		t.removePatternLocked(key, kind)
		return
	}
	t.removeExactLocked(key)
	t.patterns = append(t.patterns, mediaPatternEntry{pattern: model, kind: kind, rates: r})
}

// removePatternLocked drops a wildcard entry shadowed by an exact one.
func (t *MediaTable) removePatternLocked(key, kind string) {
	out := t.patterns[:0]
	for _, p := range t.patterns {
		if p.kind == kind && p.pattern == strings.TrimPrefix(key, kind+":") {
			continue
		}
		out = append(out, p)
	}
	t.patterns = out
}

// removeExactLocked drops an exact entry shadowed by a wildcard one.
func (t *MediaTable) removeExactLocked(key string) {
	delete(t.exact, key)
}

// Len reports how many entries the table holds.
func (t *MediaTable) Len() int {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return len(t.exact) + len(t.patterns)
}

// Rates resolves the price of one generation model.
func (t *MediaTable) Rates(kind, model string) (MediaRates, bool) {
	kind = strings.TrimSpace(kind)
	model = strings.TrimSpace(model)
	if kind == "" || model == "" {
		return MediaRates{}, false
	}
	t.mu.RLock()
	defer t.mu.RUnlock()
	if r, ok := t.exact[kind+":"+model]; ok {
		return r, true
	}
	// The most specific wildcard wins, so a family entry never overrides a
	// model-specific one.
	var best *mediaPatternEntry
	for i := range t.patterns {
		p := &t.patterns[i]
		if p.kind != kind || !matchWildcard(p.pattern, model) {
			continue
		}
		if best == nil || len(p.pattern) > len(best.pattern) {
			best = p
		}
	}
	if best != nil {
		return best.rates, true
	}
	return MediaRates{}, false
}

// Compute prices one generation.
//
// A missing price is reported as unknown rather than as zero, so the console
// never shows an unpriced generation as free.
func (t *MediaTable) Compute(kind, model string, items int, seconds float64, promptTokens int64) MediaCost {
	cost := MediaCost{Currency: t.Currency(), Model: model, Kind: kind}
	rates, pricedAs, found := t.ratesWithSource(kind, model)
	cost.PricedAs = pricedAs
	if !found {
		return cost
	}
	cost.Known = true
	cost.Items = float64(items)
	cost.Seconds = seconds
	cost.Total = rates.PerItem * float64(items)
	cost.Total += rates.PerSecond * seconds
	cost.Total += rates.PerKiloToken * float64(promptTokens) / 1000
	return cost
}

// ratesWithSource resolves rates and reports which entry matched.
func (t *MediaTable) ratesWithSource(kind, model string) (MediaRates, string, bool) {
	kind = strings.TrimSpace(kind)
	model = strings.TrimSpace(model)
	if kind == "" || model == "" {
		return MediaRates{}, "", false
	}
	t.mu.RLock()
	defer t.mu.RUnlock()
	if r, ok := t.exact[kind+":"+model]; ok {
		return r, model, true
	}
	var best *mediaPatternEntry
	for i := range t.patterns {
		p := &t.patterns[i]
		if p.kind != kind || !matchWildcard(p.pattern, model) {
			continue
		}
		if best == nil || len(p.pattern) > len(best.pattern) {
			best = p
		}
	}
	if best != nil {
		return best.rates, best.pattern, true
	}
	return MediaRates{}, "", false
}

// Entries returns every configured entry for display.
func (t *MediaTable) Entries() map[string]MediaRates {
	t.mu.RLock()
	defer t.mu.RUnlock()
	out := make(map[string]MediaRates, len(t.exact)+len(t.patterns))
	for k, v := range t.exact {
		out[k] = v
	}
	for _, p := range t.patterns {
		out[p.kind+":"+p.pattern] = p.rates
	}
	return out
}

// Delete removes one entry.
func (t *MediaTable) Delete(kind, model string) error {
	kind = strings.TrimSpace(kind)
	model = strings.TrimSpace(model)
	if kind == "" || model == "" {
		return fmt.Errorf("kind and model are required")
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	key := kind + ":" + model
	_, had := t.exact[key]
	delete(t.exact, key)
	out := t.patterns[:0]
	for _, p := range t.patterns {
		if p.kind == kind && p.pattern == model {
			had = true
			continue
		}
		out = append(out, p)
	}
	t.patterns = out
	if !had {
		return fmt.Errorf("no price entry for %s", key)
	}
	return nil
}

// LoadFile reads media prices from a JSON file.
//
// The file format mirrors the token price table so an operator edits one
// shape for both kinds of price.
func (t *MediaTable) LoadFile(path string) error {
	if path == "" {
		return nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read media price file: %w", err)
	}
	return t.LoadJSON(raw)
}

// mediaPriceFile is the on-disk shape of the media price table.
type mediaPriceFile struct {
	Currency string `json:"currency"`
	Entries  []struct {
		Kind  string     `json:"kind"`
		Model string     `json:"model"`
		Rates MediaRates `json:"rates"`
	} `json:"entries"`
}

// LoadJSON reads media prices from a JSON document.
func (t *MediaTable) LoadJSON(raw []byte) error {
	var file mediaPriceFile
	if err := json.Unmarshal(raw, &file); err != nil {
		return fmt.Errorf("parse media prices: %w", err)
	}
	if file.Currency != "" {
		t.mu.Lock()
		t.currency = file.Currency
		t.mu.Unlock()
	}
	for _, entry := range file.Entries {
		t.Set(entry.Kind, entry.Model, entry.Rates)
	}
	return nil
}

// SortedKeys returns the table keys in a stable order, for display.
func (t *MediaTable) SortedKeys() []string {
	entries := t.Entries()
	keys := make([]string, 0, len(entries))
	for k := range entries {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
