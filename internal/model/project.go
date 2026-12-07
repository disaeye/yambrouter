package model

import "time"

// Project groups API keys under a shared budget.
//
// Keys alone could not express "this team may spend N tokens this month": a
// budget attached to one key is bypassed by minting a second key. A project
// makes the budget a property of the group, so shared consumption is what gets
// limited, while per-key limits remain available for finer control.
//
// The zero value is a valid "unlimited, no expiry" project so imported or
// pre-existing data keeps working unchanged.
type Project struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`

	// TokenQuota caps the total tokens all member keys may consume. Zero means
	// unlimited. This is the shared budget that makes the feature useful: it is
	// checked against the sum of member usage, not any single key's.
	TokenQuota int64 `json:"token_quota"`
	// TokensUsed is the settled consumption of all member keys.
	TokensUsed int64 `json:"tokens_used"`

	// CostQuotaUSD caps spend in currency units when a price table is
	// configured. Zero means unlimited. A token cap and a cost cap measure
	// different things (a million cheap tokens vs a thousand expensive ones),
	// so both are offered.
	CostQuotaUSD float64 `json:"cost_quota_usd,omitempty"`
	// CostUsedUSD is the settled spend of all member keys.
	CostUsedUSD float64 `json:"cost_used_usd,omitempty"`

	// RateLimitRPM caps requests per minute across the whole project, so a team
	// cannot exceed its allowance by spreading load over many keys.
	RateLimitRPM int `json:"rate_limit_rpm,omitempty"`
	// ConcurrencyLimit caps simultaneous in-flight requests across the project.
	ConcurrencyLimit int `json:"concurrency_limit,omitempty"`

	// Status is "active" or "disabled". A disabled project rejects every member
	// key, which suspends a team without touching its keys.
	Status string `json:"status"`
	// ExpiresAt disables the project automatically once passed.
	ExpiresAt *time.Time `json:"expires_at,omitempty"`

	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// IsActive reports whether the project admits requests right now.
func (p Project) IsActive() bool {
	if p.Status != "" && p.Status != "active" {
		return false
	}
	if p.ExpiresAt != nil && time.Now().After(*p.ExpiresAt) {
		return false
	}
	return true
}

// RemainingTokens returns the unused token budget, and whether a budget exists.
func (p Project) RemainingTokens() (int64, bool) {
	if p.TokenQuota <= 0 {
		return 0, false
	}
	remaining := p.TokenQuota - p.TokensUsed
	if remaining < 0 {
		remaining = 0
	}
	return remaining, true
}

// ProjectUsage reports a project's consumption against its limits.
type ProjectUsage struct {
	ProjectID   string  `json:"project_id"`
	ProjectName string  `json:"project_name"`
	KeyCount    int     `json:"key_count"`
	TokensUsed  int64   `json:"tokens_used"`
	TokenQuota  int64   `json:"token_quota"`
	CostUsedUSD float64 `json:"cost_used_usd"`
	CostQuota   float64 `json:"cost_quota_usd"`
	// Status and ExpiresAt explain why a project rejects requests even when a
	// budget still has room.
	Status           string     `json:"status,omitempty"`
	ExpiresAt        *time.Time `json:"expires_at,omitempty"`
	RateLimitRPM     int        `json:"rate_limit_rpm"`
	ConcurrencyLimit int        `json:"concurrency_limit"`
	// Remaining budgets are derived; zero with a positive quota means exhausted
	// rather than unlimited, so the UI must read IsUnlimited too.
	TokenRemaining int64   `json:"token_remaining"`
	CostRemaining  float64 `json:"cost_remaining"`
	IsUnlimited    bool    `json:"is_unlimited"`
	// UsagePercent is the token budget consumed, 0-100. Zero when unlimited.
	UsagePercent float64 `json:"usage_percent"`
	// IsDepleted is true when a configured budget is exhausted.
	IsDepleted bool `json:"is_depleted"`
}
