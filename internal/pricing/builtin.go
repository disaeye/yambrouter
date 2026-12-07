package pricing

// builtinAsOf records when the built-in prices below were last reviewed.
//
// Prices change often and vary by channel, so these are a starting point, not
// an authority. The date is surfaced through the API so a stale table is
// visible instead of being silently trusted, and any entry can be overridden
// without rebuilding the binary.
const builtinAsOf = "2025-01"

// loadBuiltin installs the built-in price table.
//
// Rates are USD per million tokens, taken from vendors' published list prices
// as of builtinAsOf. Where a vendor bills cached input at a discount, that
// price is recorded; where output includes reasoning tokens, ReasoningPerM is
// left zero so they are not charged twice.
//
// A model with no entry is treated as UNKNOWN PRICE, never as free: the cost
// report marks it unknown, so a missing entry surfaces as a gap to fix rather
// than silently reporting zero spend.
func (t *Table) loadBuiltin() {
	t.mu.Lock()
	t.asOf = builtinAsOf
	t.mu.Unlock()

	entries := map[string]Rates{
		// ---- Anthropic ----
		"claude-3-7-sonnet":   {InputPerM: 3.00, OutputPerM: 15.00, CacheReadPerM: 0.30, CacheWritePerM: 3.75},
		"claude-3-7-sonnet-*": {InputPerM: 3.00, OutputPerM: 15.00, CacheReadPerM: 0.30, CacheWritePerM: 3.75},
		"claude-sonnet-4*":    {InputPerM: 3.00, OutputPerM: 15.00, CacheReadPerM: 0.30, CacheWritePerM: 3.75},
		"claude-3-5-sonnet":   {InputPerM: 3.00, OutputPerM: 15.00, CacheReadPerM: 0.30, CacheWritePerM: 3.75},
		"claude-3-5-sonnet-*": {InputPerM: 3.00, OutputPerM: 15.00, CacheReadPerM: 0.30, CacheWritePerM: 3.75},
		"claude-3-5-haiku":    {InputPerM: 0.80, OutputPerM: 4.00, CacheReadPerM: 0.08, CacheWritePerM: 1.00},
		"claude-3-5-haiku-*":  {InputPerM: 0.80, OutputPerM: 4.00, CacheReadPerM: 0.08, CacheWritePerM: 1.00},
		"claude-3-opus":       {InputPerM: 15.00, OutputPerM: 75.00, CacheReadPerM: 1.50, CacheWritePerM: 18.75},
		"claude-3-opus-*":     {InputPerM: 15.00, OutputPerM: 75.00, CacheReadPerM: 1.50, CacheWritePerM: 18.75},
		"claude-3-haiku":      {InputPerM: 0.25, OutputPerM: 1.25, CacheReadPerM: 0.03, CacheWritePerM: 0.30},
		"claude-3-haiku-*":    {InputPerM: 0.25, OutputPerM: 1.25, CacheReadPerM: 0.03, CacheWritePerM: 0.30},
		"claude-opus-4*":      {InputPerM: 15.00, OutputPerM: 75.00, CacheReadPerM: 1.50, CacheWritePerM: 18.75},

		// ---- OpenAI ----
		"gpt-4o":                 {InputPerM: 2.50, OutputPerM: 10.00, CacheReadPerM: 1.25},
		"gpt-4o-*":               {InputPerM: 2.50, OutputPerM: 10.00, CacheReadPerM: 1.25},
		"gpt-4o-mini":            {InputPerM: 0.15, OutputPerM: 0.60, CacheReadPerM: 0.075},
		"gpt-4o-mini-*":          {InputPerM: 0.15, OutputPerM: 0.60, CacheReadPerM: 0.075},
		"gpt-4-turbo":            {InputPerM: 10.00, OutputPerM: 30.00},
		"gpt-4-turbo-*":          {InputPerM: 10.00, OutputPerM: 30.00},
		"gpt-4":                  {InputPerM: 30.00, OutputPerM: 60.00},
		"gpt-4-*":                {InputPerM: 30.00, OutputPerM: 60.00},
		"gpt-3.5-turbo":          {InputPerM: 0.50, OutputPerM: 1.50},
		"gpt-3.5-turbo-*":        {InputPerM: 0.50, OutputPerM: 1.50},
		"o1":                     {InputPerM: 15.00, OutputPerM: 60.00, CacheReadPerM: 7.50},
		"o1-*":                   {InputPerM: 15.00, OutputPerM: 60.00, CacheReadPerM: 7.50},
		"o1-mini":                {InputPerM: 1.10, OutputPerM: 4.40, CacheReadPerM: 0.55},
		"o1-mini-*":              {InputPerM: 1.10, OutputPerM: 4.40, CacheReadPerM: 0.55},
		"o3-mini":                {InputPerM: 1.10, OutputPerM: 4.40, CacheReadPerM: 0.55},
		"o3-mini-*":              {InputPerM: 1.10, OutputPerM: 4.40, CacheReadPerM: 0.55},
		"text-embedding-3-small": {InputPerM: 0.02},
		"text-embedding-3-large": {InputPerM: 0.13},

		// ---- DeepSeek ----
		"deepseek-chat":     {InputPerM: 0.27, OutputPerM: 1.10, CacheReadPerM: 0.07},
		"deepseek-reasoner": {InputPerM: 0.55, OutputPerM: 2.19, CacheReadPerM: 0.14},
		"deepseek-*":        {InputPerM: 0.27, OutputPerM: 1.10, CacheReadPerM: 0.07},

		// ---- Google Gemini ----
		"gemini-2.0-flash":   {InputPerM: 0.10, OutputPerM: 0.40},
		"gemini-2.0-flash-*": {InputPerM: 0.10, OutputPerM: 0.40},
		"gemini-1.5-flash":   {InputPerM: 0.075, OutputPerM: 0.30},
		"gemini-1.5-flash-*": {InputPerM: 0.075, OutputPerM: 0.30},
		"gemini-1.5-pro":     {InputPerM: 1.25, OutputPerM: 5.00},
		"gemini-1.5-pro-*":   {InputPerM: 1.25, OutputPerM: 5.00},
		"gemini-*":           {InputPerM: 0.10, OutputPerM: 0.40},

		// ---- Zhipu GLM ----
		"glm-4-plus":  {InputPerM: 0.70, OutputPerM: 0.70},
		"glm-4-air":   {InputPerM: 0.10, OutputPerM: 0.10},
		"glm-4-flash": {InputPerM: 0.01, OutputPerM: 0.01},
		"glm-*":       {InputPerM: 0.70, OutputPerM: 0.70},

		// ---- MiniMax ----
		"minimax-text-01": {InputPerM: 0.20, OutputPerM: 1.10},
		"minimax-*":       {InputPerM: 0.20, OutputPerM: 1.10},
		"abab6.5s-chat":   {InputPerM: 0.14, OutputPerM: 0.14},

		// ---- Grok ----
		"grok-2":    {InputPerM: 2.00, OutputPerM: 10.00},
		"grok-2-*":  {InputPerM: 2.00, OutputPerM: 10.00},
		"grok-beta": {InputPerM: 5.00, OutputPerM: 15.00},
		"grok-*":    {InputPerM: 2.00, OutputPerM: 10.00},
	}

	for name, r := range entries {
		t.Set(name, r)
	}
}
