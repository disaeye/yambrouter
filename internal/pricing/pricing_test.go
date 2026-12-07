package pricing

import (
	"math"
	"testing"
)

// TestUnknownModelIsNotFree pins the most consequential rule in this package.
//
// A missing price must surface as UNKNOWN, never as zero: a spend report that
// silently shows $0.00 for an unpriced model looks like "this channel is free"
// and would corrupt every cost comparison and budget decision built on it.
func TestUnknownModelIsNotFree(t *testing.T) {
	tbl := NewTable()
	tbl.Set("known-model", Rates{InputPerM: 1, OutputPerM: 2})

	c := tbl.Compute("something-else", Usage{InputTokens: 1_000_000, OutputTokens: 1_000_000})
	if c.Known {
		t.Fatal("an unpriced model must report Known=false")
	}
	if c.Total != 0 {
		t.Errorf("total must stay zero when unknown, got %v", c.Total)
	}
	if c.Model != "something-else" {
		t.Errorf("model should be echoed for the report, got %q", c.Model)
	}
}

func TestComputeBasicRates(t *testing.T) {
	tbl := NewTable()
	tbl.Set("m", Rates{InputPerM: 3, OutputPerM: 15, CacheReadPerM: 0.30, CacheWritePerM: 3.75})

	c := tbl.Compute("m", Usage{
		InputTokens:      1_000_000,
		OutputTokens:     1_000_000,
		CacheReadTokens:  1_000_000,
		CacheWriteTokens: 1_000_000,
	})
	if !c.Known {
		t.Fatal("known model")
	}
	if c.Input != 3 || c.Output != 15 {
		t.Errorf("input/output: got %v/%v", c.Input, c.Output)
	}
	if c.CacheRead != 0.30 {
		t.Errorf("cache read should use the discounted rate, got %v", c.CacheRead)
	}
	if c.CacheWrite != 3.75 {
		t.Errorf("cache write: got %v", c.CacheWrite)
	}
	want := 3.0 + 15.0 + 0.30 + 3.75
	if diff := c.Total - want; diff > 1e-9 || diff < -1e-9 {
		t.Errorf("total: got %v want %v", c.Total, want)
	}
}

// TestCacheReadWithoutDiscountBillsAsInput: an unknown cache discount is not a
// free one. Billing cached tokens at zero because the table omits a cache rate
// would under-report spend for exactly the workloads that use caching most.
func TestCacheReadWithoutDiscountBillsAsInput(t *testing.T) {
	tbl := NewTable()
	tbl.Set("m", Rates{InputPerM: 10, OutputPerM: 0})

	c := tbl.Compute("m", Usage{CacheReadTokens: 1_000_000})
	if c.CacheRead != 10 {
		t.Errorf("cached tokens with no cache rate must bill as input, got %v", c.CacheRead)
	}
}

// TestReasoningNotDoubleBilled: most vendors already include reasoning tokens
// in the output count, so charging them again would inflate every bill for
// reasoning models.
func TestReasoningNotDoubleBilled(t *testing.T) {
	tbl := NewTable()
	tbl.Set("m", Rates{InputPerM: 0, OutputPerM: 10})

	c := tbl.Compute("m", Usage{OutputTokens: 1000, ReasoningTokens: 1000})
	if c.Reasoning != 0 {
		t.Errorf("reasoning must not be billed when no separate rate is set, got %v", c.Reasoning)
	}
	if c.Total != 0.01 {
		t.Errorf("total should be output only, got %v", c.Total)
	}

	// And when a vendor does bill it separately, it is charged.
	tbl.Set("r", Rates{OutputPerM: 10, ReasoningPerM: 20})
	c2 := tbl.Compute("r", Usage{OutputTokens: 1000, ReasoningTokens: 1000})
	if c2.Reasoning != 0.02 {
		t.Errorf("separate reasoning rate should apply, got %v", c2.Reasoning)
	}
}

// TestPatternPrecedence verifies a more specific pattern beats a broader one
// regardless of the order the entries were declared in.
func TestPatternPrecedence(t *testing.T) {
	tbl := NewTable()
	// Declared broad-first on purpose: specificity, not declaration order, must
	// decide. An operator adding one exception should not have to reorder a file.
	tbl.Set("claude-*", Rates{InputPerM: 1})
	tbl.Set("claude-3-7-*", Rates{InputPerM: 99})

	r, ok := tbl.Rates("claude-3-7-sonnet-20250219")
	if !ok || r.InputPerM != 99 {
		t.Errorf("the more specific pattern must win, got %+v", r)
	}
	r2, ok := tbl.Rates("claude-opus-4")
	if !ok || r2.InputPerM != 1 {
		t.Errorf("a non-matching specific pattern must fall back, got %+v", r2)
	}

	// An exact entry beats every pattern.
	tbl.Set("claude-3-7-sonnet-20250219", Rates{InputPerM: 5})
	r3, _ := tbl.Rates("claude-3-7-sonnet-20250219")
	if r3.InputPerM != 5 {
		t.Errorf("exact match must win, got %+v", r3)
	}
}

func TestPricedAsIsReported(t *testing.T) {
	tbl := NewTable()
	tbl.Set("fam-*", Rates{InputPerM: 1})
	c := tbl.Compute("fam-a", Usage{InputTokens: 1_000_000})
	if c.PricedAs != "fam-*" {
		t.Errorf("PricedAs should name the matched rule, got %q", c.PricedAs)
	}
}

func TestWildcardMatching(t *testing.T) {
	cases := []struct {
		pattern, s string
		want       bool
	}{
		{"*", "anything", true},
		{"gpt-4o", "gpt-4o", true},
		{"gpt-4o", "gpt-4o-mini", false},
		{"gpt-4o-*", "gpt-4o-mini", true},
		{"gpt-4o-*", "gpt-4o", false},
		{"*-mini", "gpt-4o-mini", true},
		{"*-mini", "gpt-4o", false},
		{"claude-*-sonnet", "claude-3-7-sonnet", true},
		{"claude-*-sonnet", "claude-3-7-opus", false},
		{"a*b*c", "aXbYc", true},
		{"a*b*c", "aXcYb", false},
	}
	for _, c := range cases {
		if got := matchWildcard(c.pattern, c.s); got != c.want {
			t.Errorf("matchWildcard(%q,%q)=%v want %v", c.pattern, c.s, got, c.want)
		}
	}
}

func TestZeroRatesIgnored(t *testing.T) {
	tbl := NewTable()
	tbl.Set("free", Rates{}) // no prices at all
	if _, ok := tbl.Rates("free"); ok {
		t.Error("an entry with no prices must not be treated as a known price of zero")
	}
}

func TestLoadJSONWrappedAndBare(t *testing.T) {
	t.Run("wrapped with currency", func(t *testing.T) {
		tbl := NewTable()
		err := tbl.LoadJSON([]byte(`{
		  "currency":"CNY","as_of":"2025-06",
		  "models":{"custom-model":{"input_per_m":7,"output_per_m":21}}
		}`))
		if err != nil {
			t.Fatal(err)
		}
		if tbl.Currency() != "CNY" {
			t.Errorf("currency: %q", tbl.Currency())
		}
		if tbl.AsOf() != "2025-06" {
			t.Errorf("as_of: %q", tbl.AsOf())
		}
		r, ok := tbl.Rates("custom-model")
		if !ok || r.InputPerM != 7 {
			t.Errorf("rates: %+v", r)
		}
	})

	t.Run("bare map", func(t *testing.T) {
		tbl := NewTable()
		if err := tbl.LoadJSON([]byte(`{"m":{"input_per_m":1,"output_per_m":2}}`)); err != nil {
			t.Fatal(err)
		}
		if _, ok := tbl.Rates("m"); !ok {
			t.Error("bare map entry not loaded")
		}
	})

	t.Run("rejects garbage", func(t *testing.T) {
		tbl := NewTable()
		if err := tbl.LoadJSON([]byte(`not json`)); err == nil {
			t.Error("invalid JSON must be rejected")
		}
		if err := tbl.LoadJSON([]byte(`{}`)); err == nil {
			t.Error("an empty table must be rejected, not silently accepted")
		}
	})
}

// TestOverridesMergeOverBuiltin is the documented operator workflow: start from
// the built-in table and correct only the models whose price changed.
func TestOverridesMergeOverBuiltin(t *testing.T) {
	tbl := DefaultTable()
	if tbl.Len() == 0 {
		t.Fatal("built-in table is empty")
	}
	before, ok := tbl.Rates("claude-3-7-sonnet")
	if !ok {
		t.Fatal("builtin should price claude-3-7-sonnet")
	}

	if err := tbl.LoadJSON([]byte(`{"models":{"claude-3-7-sonnet":{"input_per_m":1,"output_per_m":2}}}`)); err != nil {
		t.Fatal(err)
	}
	after, _ := tbl.Rates("claude-3-7-sonnet")
	if after.InputPerM != 1 {
		t.Errorf("override did not apply: %+v", after)
	}
	if before.InputPerM == after.InputPerM {
		t.Error("override should have changed the entry")
	}
	// Other built-ins survive the merge.
	if _, ok := tbl.Rates("gpt-4o"); !ok {
		t.Error("merging overrides must not drop other built-in entries")
	}
}

func TestBuiltinTableIsSane(t *testing.T) {
	tbl := DefaultTable()
	if tbl.AsOf() == "" {
		t.Error("the built-in table must state an as-of date so staleness is visible")
	}
	for name, r := range tbl.Entries() {
		if !r.Known() {
			t.Errorf("entry %q has no prices", name)
		}
		if r.InputPerM < 0 || r.OutputPerM < 0 {
			t.Errorf("entry %q has a negative price", name)
		}
		// Output normally costs at least as much as input; a violation is more
		// likely a transcription error than a real price.
		if r.OutputPerM > 0 && r.InputPerM > 0 && r.OutputPerM < r.InputPerM {
			t.Errorf("entry %q prices output below input (%v < %v), likely a typo",
				name, r.OutputPerM, r.InputPerM)
		}
	}
	// The curated models the docs and defaults reference must be priced.
	for _, m := range []string{
		"claude-3-7-sonnet-20250219", "gpt-4o", "deepseek-chat", "gemini-2.0-flash",
	} {
		if _, ok := tbl.Rates(m); !ok {
			t.Errorf("built-in table is missing a price for %q", m)
		}
	}
}

// TestConcurrentUse guards the hot path: pricing is consulted per request while
// an operator may reload the table.
func TestConcurrentUse(t *testing.T) {
	tbl := DefaultTable()
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 200; i++ {
			tbl.Set("dynamic-*", Rates{InputPerM: float64(i) + 1})
		}
	}()
	for i := 0; i < 200; i++ {
		tbl.Compute("gpt-4o", Usage{InputTokens: 100, OutputTokens: 100})
	}
	<-done
}

// TestTotalSumsComponents ensures the reported total cannot drift from the
// parts a report displays.
func TestTotalSumsComponents(t *testing.T) {
	tbl := NewTable()
	tbl.Set("m", Rates{InputPerM: 1, OutputPerM: 2, CacheReadPerM: 0.5, CacheWritePerM: 3, ReasoningPerM: 4})
	c := tbl.Compute("m", Usage{InputTokens: 1_000_000, OutputTokens: 1_000_000,
		CacheReadTokens: 1_000_000, CacheWriteTokens: 1_000_000, ReasoningTokens: 1_000_000})

	sum := c.Input + c.Output + c.CacheRead + c.CacheWrite + c.Reasoning
	if math.Abs(c.Total-sum) > 1e-9 {
		t.Errorf("total %v != sum of components %v", c.Total, sum)
	}
	if c.Input != 1 || c.Output != 2 || c.CacheRead != 0.5 || c.CacheWrite != 3 || c.Reasoning != 4 {
		t.Errorf("component amounts wrong: %+v", c)
	}
}
