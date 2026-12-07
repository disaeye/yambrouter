// Package pricing turns token usage into money.
//
// The gateway previously counted tokens only, which answers "how much was
// used" but not "what did it cost". Tokens are not comparable across models —
// a million cached input tokens on a small model can cost less than a hundred
// thousand outputs on a large one — so any spend report, budget or cost-based
// routing decision needs a price table.
//
// The table is deliberately data, not code: prices change constantly and vary
// per channel, so an operator must be able to correct them without a rebuild.
// Built-in entries are a starting point with a clear as-of date, and any entry
// can be overridden from configuration.
package pricing

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
)

// Rates is the price of one model in USD per million tokens.
//
// Per-million is the unit every vendor publishes in, so keeping it avoids a
// conversion step at the edge of the table where mistakes are easy to make.
type Rates struct {
	// InputPerM is the price of uncached input tokens.
	InputPerM float64 `json:"input_per_m"`
	// OutputPerM is the price of generated tokens.
	OutputPerM float64 `json:"output_per_m"`
	// CacheReadPerM is the price of tokens served from the provider's prompt
	// cache. It is typically a fraction of InputPerM; zero means "bill as
	// input" because the discount is unknown rather than free.
	CacheReadPerM float64 `json:"cache_read_per_m,omitempty"`
	// CacheWritePerM is the price of writing tokens into the prompt cache,
	// which some vendors charge a premium for.
	CacheWritePerM float64 `json:"cache_write_per_m,omitempty"`
	// ReasoningPerM is the price of reasoning/thinking tokens when a vendor
	// bills them separately from output. Zero means they are already counted
	// in OutputPerM, which is the common case.
	ReasoningPerM float64 `json:"reasoning_per_m,omitempty"`
	// Currency names the unit these amounts are in when it differs from the
	// table default. It is informational for display; computation uses the
	// table currency so mixed entries cannot silently add different units.
	Currency string `json:"currency,omitempty"`
	// EffectiveFrom records when the operator considers this price valid.
	// Historical costs are never rewritten, so this is a note for readers.
	EffectiveFrom string `json:"effective_from,omitempty"`
}

// Known reports whether the rate carries any price at all.
func (r Rates) Known() bool {
	return r.InputPerM > 0 || r.OutputPerM > 0
}

// Table resolves model names to rates with pattern support, so a whole family
// can be priced with one entry ("gpt-4o-*") and a specific model can still
// override it.
type Table struct {
	mu sync.RWMutex
	// exact holds entries whose pattern contains no wildcard, for O(1) lookup
	// on the hot path.
	exact map[string]Rates
	// patterns holds wildcard entries, matched longest-pattern-first so a more
	// specific rule wins regardless of declaration order.
	patterns []patternEntry
	// currency is the unit of the configured rates.
	currency string
	// asOf records when the built-in table was last reviewed, so a stale table
	// is visible rather than silently trusted.
	asOf string
}

type patternEntry struct {
	pattern string
	rates   Rates
}

// DefaultCurrency is the unit of the built-in table and of OTLP-free cost
// reporting. Vendors publish USD; operators may override.
const DefaultCurrency = "USD"

// NewTable builds an empty table.
func NewTable() *Table {
	return &Table{exact: map[string]Rates{}, currency: DefaultCurrency}
}

// Currency returns the unit costs are expressed in.
func (t *Table) Currency() string {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.currency
}

// SetCurrency overrides the unit costs are expressed in.
func (t *Table) SetCurrency(c string) {
	if strings.TrimSpace(c) == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.currency = c
}

// AsOf reports when the table was last reviewed.
func (t *Table) AsOf() string {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.asOf
}

// Set stores rates for a model name or pattern. A later Set for the same
// pattern replaces it, which is how a config file overrides a built-in.
func (t *Table) Set(pattern string, r Rates) {
	pattern = strings.TrimSpace(pattern)
	if pattern == "" || !r.Known() {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if !strings.Contains(pattern, "*") {
		t.exact[pattern] = r
		// A previously registered pattern with the same text must not shadow
		// the now-exact entry.
		t.removePatternLocked(pattern)
		return
	}
	for i := range t.patterns {
		if t.patterns[i].pattern == pattern {
			t.patterns[i].rates = r
			return
		}
	}
	t.patterns = append(t.patterns, patternEntry{pattern: pattern, rates: r})
	// Longest pattern first: "claude-3-7-*" beats "claude-*" regardless of the
	// order an operator happened to write them in.
	sort.SliceStable(t.patterns, func(i, j int) bool {
		return len(t.patterns[i].pattern) > len(t.patterns[j].pattern)
	})
}

func (t *Table) removePatternLocked(pattern string) {
	for i := range t.patterns {
		if t.patterns[i].pattern == pattern {
			t.patterns = append(t.patterns[:i], t.patterns[i+1:]...)
			return
		}
	}
}

// Rates resolves the price for a model, and reports whether one was found.
//
// Resolution order is exact match, then the most specific wildcard, then
// nothing. Returning found=false rather than a zero rate matters: a missing
// price must be reported as unknown, never silently billed as free.
func (t *Table) Rates(model string) (Rates, bool) {
	model = strings.TrimSpace(model)
	if model == "" {
		return Rates{}, false
	}
	t.mu.RLock()
	defer t.mu.RUnlock()

	if r, ok := t.exact[model]; ok {
		return r, true
	}
	for _, p := range t.patterns {
		if matchWildcard(p.pattern, model) {
			return p.rates, true
		}
	}
	return Rates{}, false
}

// Len reports how many entries the table holds.
func (t *Table) Len() int {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return len(t.exact) + len(t.patterns)
}

// Entries returns every configured entry, sorted, for display or export.
func (t *Table) Entries() map[string]Rates {
	t.mu.RLock()
	defer t.mu.RUnlock()
	out := make(map[string]Rates, len(t.exact)+len(t.patterns))
	for k, v := range t.exact {
		out[k] = v
	}
	for _, p := range t.patterns {
		out[p.pattern] = p.rates
	}
	return out
}

// matchWildcard supports a trailing or interior "*", which is the only pattern
// language a price table needs. Deliberately not regex: a price table is
// operator-edited config, and a regex engine there invites both accidents and
// pathological patterns on the hot path.
func matchWildcard(pattern, s string) bool {
	if pattern == "*" {
		return true
	}
	parts := strings.Split(pattern, "*")
	if len(parts) == 1 {
		return pattern == s
	}
	// Leading literal must prefix, trailing literal must suffix, and the
	// middle segments must appear in order.
	if parts[0] != "" && !strings.HasPrefix(s, parts[0]) {
		return false
	}
	last := parts[len(parts)-1]
	if last != "" && !strings.HasSuffix(s, last) {
		return false
	}
	i := len(parts[0])
	for _, part := range parts[1 : len(parts)-1] {
		if part == "" {
			continue
		}
		idx := strings.Index(s[i:], part)
		if idx < 0 {
			return false
		}
		i += idx + len(part)
	}
	return true
}

// Usage is the token breakdown a request consumed.
type Usage struct {
	InputTokens      int
	OutputTokens     int
	CacheReadTokens  int
	CacheWriteTokens int
	ReasoningTokens  int
}

// Cost is a computed charge with its component breakdown, so a report can show
// where the money went rather than only the total.
type Cost struct {
	// Known is false when the model has no price entry. The amount fields are
	// then zero and must NOT be presented as "free".
	Known bool `json:"known"`
	// Currency is the unit of all amounts.
	Currency string `json:"currency"`
	// Total is the sum of the components, in currency units (not millions).
	Total float64 `json:"total"`
	// Input/Output/CacheRead/CacheWrite/Reasoning are per-component amounts.
	Input     float64 `json:"input"`
	Output    float64 `json:"output"`
	CacheRead float64 `json:"cache_read"`
	// CacheWrite is the cost of writing new tokens into the prompt cache.
	CacheWrite float64 `json:"cache_write"`
	Reasoning  float64 `json:"reasoning"`
	// Model is the model the price was resolved for.
	Model string `json:"model"`
	// PricedAs is the table entry that matched, which may be a pattern. It is
	// reported so an unexpected bill can be traced to the rule that caused it.
	PricedAs string `json:"priced_as,omitempty"`
}

// Compute prices a usage against a model.
//
// Cache reads are billed at CacheReadPerM when set, and otherwise at the full
// input rate — an unknown discount is not a free one. Reasoning tokens are
// billed separately only when ReasoningPerM is set, because most vendors
// already include them in OutputPerM and charging twice would inflate every
// bill.
func (t *Table) Compute(model string, u Usage) Cost {
	rates, pricedAs, found := t.ratesWithSource(model)
	c := Cost{Currency: t.Currency(), Model: model, PricedAs: pricedAs}
	if !found {
		return c
	}
	c.Known = true

	c.Input = perM(u.InputTokens, rates.InputPerM)
	// Cached input is a subset of input on some wires and separate on others.
	// Billing it at the cache rate when given, else the input rate.
	cacheRate := rates.CacheReadPerM
	if cacheRate <= 0 {
		cacheRate = rates.InputPerM
	}
	c.CacheRead = perM(u.CacheReadTokens, cacheRate)
	c.CacheWrite = perM(u.CacheWriteTokens, rates.CacheWritePerM)
	c.Output = perM(u.OutputTokens, rates.OutputPerM)
	c.Reasoning = perM(u.ReasoningTokens, rates.ReasoningPerM)

	c.Total = c.Input + c.CacheRead + c.CacheWrite + c.Output + c.Reasoning
	return c
}

// ratesWithSource resolves rates and reports which entry matched.
func (t *Table) ratesWithSource(model string) (Rates, string, bool) {
	model = strings.TrimSpace(model)
	if model == "" {
		return Rates{}, "", false
	}
	t.mu.RLock()
	defer t.mu.RUnlock()
	if r, ok := t.exact[model]; ok {
		return r, model, true
	}
	for _, p := range t.patterns {
		if matchWildcard(p.pattern, model) {
			return p.rates, p.pattern, true
		}
	}
	return Rates{}, "", false
}

// perM converts a token count and a per-million rate into an amount.
func perM(tokens int, ratePerM float64) float64 {
	if tokens <= 0 || ratePerM <= 0 {
		return 0
	}
	return float64(tokens) / 1_000_000 * ratePerM
}

// --- Loading -----------------------------------------------------------------

// fileFormat is the on-disk shape of a price table.
//
// It accepts a bare map for convenience and a wrapped object when the operator
// wants to state the currency, because getting the currency wrong by a factor
// of seven is a mistake worth being able to declare explicitly.
type fileFormat struct {
	Currency string           `json:"currency,omitempty"`
	AsOf     string           `json:"as_of,omitempty"`
	Models   map[string]Rates `json:"models,omitempty"`
}

// LoadFile reads a price table from a JSON file.
//
// The file may be either {"models":{...}} with optional currency/as_of, or a
// bare {"model":{...}} map. Entries are merged into t, so a file can override
// only the models whose price changed.
func (t *Table) LoadFile(path string) error {
	if strings.TrimSpace(path) == "" {
		return nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read price table %s: %w", path, err)
	}
	return t.LoadJSON(raw)
}

// LoadJSON merges a price table from raw JSON.
func (t *Table) LoadJSON(raw []byte) error {
	var wrapped fileFormat
	if err := json.Unmarshal(raw, &wrapped); err == nil && len(wrapped.Models) > 0 {
		if wrapped.Currency != "" {
			t.SetCurrency(wrapped.Currency)
		}
		if wrapped.AsOf != "" {
			t.mu.Lock()
			t.asOf = wrapped.AsOf
			t.mu.Unlock()
		}
		for name, r := range wrapped.Models {
			t.Set(name, r)
		}
		return nil
	}

	// Fall back to a bare map of model -> rates.
	var bare map[string]Rates
	if err := json.Unmarshal(raw, &bare); err != nil {
		return fmt.Errorf("price table must be a model->rates map or {\"models\":{...}}: %w", err)
	}
	if len(bare) == 0 {
		return fmt.Errorf("price table is empty")
	}
	for name, r := range bare {
		t.Set(name, r)
	}
	return nil
}

// DefaultTable returns the built-in table with every override applied.
func DefaultTable() *Table {
	t := NewTable()
	t.loadBuiltin()
	return t
}

// NewTableWithOverrides returns the built-in table with a file applied on top.
func NewTableWithOverrides(path string) (*Table, error) {
	t := DefaultTable()
	if err := t.LoadFile(path); err != nil {
		return nil, err
	}
	return t, nil
}

// Delete removes a model's entry.
//
// Deleting is how an operator retracts a wrong price: the model goes back to
// being reported as unpriced rather than silently keeping a number that was
// never right. A pattern with no entry is reported as not found, so a typo in
// the model name is visible instead of looking like a successful deletion.
func (t *Table) Delete(pattern string) error {
	pattern = strings.TrimSpace(pattern)
	if pattern == "" {
		return fmt.Errorf("model name is required")
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if _, ok := t.exact[pattern]; ok {
		delete(t.exact, pattern)
		return nil
	}
	for i := range t.patterns {
		if t.patterns[i].pattern == pattern {
			t.patterns = append(t.patterns[:i], t.patterns[i+1:]...)
			return nil
		}
	}
	return fmt.Errorf("no price entry for %q", pattern)
}
