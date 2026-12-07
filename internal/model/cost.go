package model

import "time"

// CostReport is spending aggregated over a window, broken down by dimension.
//
// A single total is not enough to act on: an operator needs to know *what* got
// expensive (a model, a channel, a key) before they can do anything about it, so
// the totals are always returned with their breakdowns.
type CostReport struct {
	// Window describes the period the report covers.
	Window CostWindow `json:"window"`
	// Currency is the unit of every amount, taken from the price table.
	Currency string `json:"currency"`
	// Total is the summed cost of all requests in the window.
	Total float64 `json:"total"`
	// ByModel, ByProvider, ByKey and ByKind are the breakdowns, largest first.
	ByModel    []CostBucket `json:"by_model"`
	ByProvider []CostBucket `json:"by_provider"`
	ByKey      []CostBucket `json:"by_key"`
	ByProject  []CostBucket `json:"by_project"`
	// Series is the cost and request count over time, so a spike can be located
	// before the breakdown is read.
	Series        []CostSeriesPoint `json:"series"`
	BucketMinutes int               `json:"bucket_minutes"`
	// ByKind splits the spend by request kind. Generation and inference are
	// billed by different units, so a single total hides where the money went.
	ByKind []CostBucket `json:"by_kind"`
	// Unpriced counts requests whose model had no price entry. They contribute
	// zero to Total, so a non-zero value means the total understates real spend
	// — reporting it is what keeps the number honest rather than presenting an
	// undercount as the truth.
	Unpriced int64 `json:"unpriced_requests"`
	// UnpricedModels names the models that could not be priced, so the operator
	// knows exactly which table entries to add.
	UnpricedModels []string `json:"unpriced_models"`
	// Requests and Tokens give the volume the cost is attached to, so a cost
	// change can be read as "more traffic" or "more expensive traffic".
	Requests         int64 `json:"requests"`
	PromptTokens     int64 `json:"prompt_tokens"`
	CompletionTokens int64 `json:"completion_tokens"`
	// TotalSavedTokens is upstream work avoided by the response cache, and
	// SavedUSD its estimated value. Reported separately from Total because it is
	// money not spent rather than money spent.
	TotalSavedTokens int64   `json:"total_saved_tokens"`
	SavedUSD         float64 `json:"saved_usd"`
}

// CostBucket is one row of a breakdown.
type CostBucket struct {
	// Name is the model, provider or key the bucket describes.
	Name string `json:"name"`
	// Cost is the summed amount.
	Cost float64 `json:"cost"`
	// Requests and Tokens give the volume behind the cost.
	Requests int64 `json:"requests"`
	Tokens   int64 `json:"tokens"`
	// Unpriced counts requests in this bucket with no known price, so a bucket
	// showing a small cost for many requests reads as a gap rather than a
	// bargain.
	Unpriced int64 `json:"unpriced,omitempty"`
}

// CostSeriesPoint is one time bucket of the cost trend.
type CostSeriesPoint struct {
	Bucket   time.Time `json:"bucket"`
	Cost     float64   `json:"cost"`
	Requests int64     `json:"requests"`
}

// CostWindow describes the reporting period.
type CostWindow struct {
	// Since and Until bound the window.
	Since time.Time `json:"since"`
	Until time.Time `json:"until"`
	// Hours is the window length, for display.
	Hours float64 `json:"hours"`
}
