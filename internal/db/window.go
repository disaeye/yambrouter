package db

import (
	"fmt"
	"math"
	"sync"
	"time"

	"github.com/yambrouter/yambrouter/internal/model"
)

var providerWindowMu sync.Mutex

// NextWindowReset computes the reset timestamp for a quota window starting at from.
func NextWindowReset(cfg *model.QuotaWindowConfig, from time.Time) time.Time {
	if cfg == nil {
		return from.Add(24 * time.Hour)
	}
	switch cfg.Kind {
	case "rolling_5h":
		return from.Add(5 * time.Hour)
	case "daily":
		return time.Date(from.Year(), from.Month(), from.Day()+1, 0, 0, 0, 0, from.Location())
	case "weekly":
		daysUntilMonday := (8 - int(from.Weekday())) % 7
		if daysUntilMonday == 0 {
			daysUntilMonday = 7
		}
		return time.Date(from.Year(), from.Month(), from.Day()+daysUntilMonday, 0, 0, 0, 0, from.Location())
	case "monthly":
		return time.Date(from.Year(), from.Month()+1, 1, 0, 0, 0, 0, from.Location())
	case "custom":
		secs := cfg.PeriodSeconds
		if secs < 60 {
			secs = 60
		}
		return from.Add(time.Duration(secs) * time.Second)
	default:
		return from.Add(24 * time.Hour)
	}
}

func quotaTypeForMetric(metric string) model.QuotaType {
	switch metric {
	case "cost_usd":
		return model.QuotaTypeCurrency
	case "tokens":
		return model.QuotaTypeTokens
	default:
		return model.QuotaTypePoints
	}
}

// SyncWindowConfig ensures p.Quota reflects the configured QuotaWindowConfig and
// rolls over the window if ResetAt has elapsed. Returns true if p.Quota changed.
func SyncWindowConfig(p *model.Provider, now time.Time) bool {
	if p == nil || p.Meta == nil || p.Meta.QuotaWindow == nil || !p.Meta.QuotaWindow.Enabled {
		return false
	}
	cfg := p.Meta.QuotaWindow
	metric := cfg.Metric
	if metric == "" {
		metric = "requests"
	}
	kind := cfg.Kind
	if kind == "" {
		kind = "daily"
	}

	if p.Quota == nil {
		p.Quota = &model.ProviderQuota{
			Type:          quotaTypeForMetric(metric),
			Currency:      cfg.Currency,
			LastCheckedAt: now,
		}
	}
	q := p.Quota

	// Roll over when uninitialized or past ResetAt.
	if q.ResetAt == nil || !q.ResetAt.After(now) || q.WindowStartedAt == nil {
		resetAt := NextWindowReset(cfg, now)
		started := now
		q.Type = quotaTypeForMetric(metric)
		if cfg.Currency != "" {
			q.Currency = cfg.Currency
		}
		q.WindowUsed = 0
		q.WindowLimit = cfg.Limit
		q.WindowMetric = metric
		q.WindowKind = kind
		q.WindowStartedAt = &started
		q.ResetAt = &resetAt
		q.Used = 0
		q.Total = cfg.Limit
		q.Remaining = cfg.Limit
		q.UsagePercent = 0
		q.IsDepleted = false
		q.LastCheckedAt = now
		q.CalibratedSource = "local"
		return true
	}

	changed := false
	if q.WindowKind != kind {
		q.WindowKind = kind
		changed = true
	}
	if q.WindowMetric != metric {
		q.WindowMetric = metric
		q.Type = quotaTypeForMetric(metric)
		changed = true
	}
	if q.WindowLimit != cfg.Limit || q.Total != cfg.Limit {
		q.WindowLimit = cfg.Limit
		q.Total = cfg.Limit
		if cfg.Limit > 0 {
			q.Remaining = math.Max(0, cfg.Limit-q.WindowUsed)
			q.UsagePercent = math.Min(100, (q.WindowUsed/cfg.Limit)*100)
			q.IsDepleted = q.WindowUsed >= cfg.Limit
		} else {
			q.Remaining = 0
			q.UsagePercent = 0
			q.IsDepleted = false
		}
		changed = true
	}
	return changed
}

// RecordProviderWindowUsage increments the active local quota window for a provider
// after a completed request. Returns the updated quota if the provider tracks a window.
func (s *Store) RecordProviderWindowUsage(providerID string, requests int64, tokens int64, costUSD float64) (*model.ProviderQuota, error) {
	if providerID == "" {
		return nil, nil
	}
	providerWindowMu.Lock()
	defer providerWindowMu.Unlock()

	p, err := s.GetProvider(providerID)
	if err != nil || p == nil || p.Meta == nil || p.Meta.QuotaWindow == nil || !p.Meta.QuotaWindow.Enabled {
		return nil, err
	}

	now := time.Now()
	SyncWindowConfig(p, now)
	cfg := p.Meta.QuotaWindow
	q := p.Quota

	var delta float64
	switch cfg.Metric {
	case "tokens":
		delta = float64(tokens)
	case "cost_usd":
		delta = costUSD
	case "points":
		if costUSD > 0 {
			delta = costUSD * 500000
		} else {
			delta = float64(tokens)
		}
	default: // "requests"
		delta = float64(requests)
	}

	q.WindowUsed += delta
	q.Used = q.WindowUsed
	q.Total = cfg.Limit
	q.WindowLimit = cfg.Limit
	q.LastCheckedAt = now

	if cfg.Limit > 0 {
		q.Remaining = math.Max(0, cfg.Limit-q.WindowUsed)
		q.UsagePercent = math.Min(100, (q.WindowUsed/cfg.Limit)*100)
		q.IsDepleted = q.WindowUsed >= cfg.Limit
	} else {
		q.Remaining = 0
		q.UsagePercent = 0
		q.IsDepleted = false
	}

	if err := s.UpdateProviderQuota(providerID, q); err != nil {
		return nil, err
	}
	return q, nil
}

// CalibrateQuotaInput describes a manual quota / window calibration request.
type CalibrateQuotaInput struct {
	Remaining   *float64   `json:"remaining,omitempty"`
	Used        *float64   `json:"used,omitempty"`
	Total       *float64   `json:"total,omitempty"`
	ResetAt     *time.Time `json:"reset_at,omitempty"`
	ResetWindow bool       `json:"reset_window,omitempty"`
	IsDepleted  *bool      `json:"is_depleted,omitempty"`
}

// CalibrateProviderQuota manually calibrates a provider's quota/window state and persists it.
func (s *Store) CalibrateProviderQuota(providerID string, in CalibrateQuotaInput) (*model.ProviderQuota, error) {
	providerWindowMu.Lock()
	defer providerWindowMu.Unlock()

	p, err := s.GetProvider(providerID)
	if err != nil {
		return nil, err
	}
	if p == nil {
		return nil, fmt.Errorf("provider not found")
	}

	now := time.Now()
	if p.Quota == nil {
		metric := ""
		currency := "USD"
		if p.Meta != nil && p.Meta.QuotaWindow != nil {
			metric = p.Meta.QuotaWindow.Metric
			if p.Meta.QuotaWindow.Currency != "" {
				currency = p.Meta.QuotaWindow.Currency
			}
		}
		p.Quota = &model.ProviderQuota{
			Type:          quotaTypeForMetric(metric),
			Currency:      currency,
			LastCheckedAt: now,
		}
	}

	q := *p.Quota
	if in.ResetWindow {
		q.WindowUsed = 0
		q.Used = 0
		q.IsDepleted = false
		q.WindowStartedAt = &now
		if p.Meta != nil && p.Meta.QuotaWindow != nil {
			q.Total = p.Meta.QuotaWindow.Limit
			q.WindowLimit = p.Meta.QuotaWindow.Limit
			q.Remaining = p.Meta.QuotaWindow.Limit
			next := NextWindowReset(p.Meta.QuotaWindow, now)
			q.ResetAt = &next
		} else if q.Total > 0 {
			q.Remaining = q.Total
		}
		q.UsagePercent = 0
	}

	if in.Total != nil && *in.Total >= 0 {
		q.Total = *in.Total
		q.WindowLimit = *in.Total
	}
	if in.Used != nil && *in.Used >= 0 {
		q.Used = *in.Used
		q.WindowUsed = *in.Used
		if q.Total > 0 && in.Remaining == nil {
			q.Remaining = math.Max(0, q.Total-q.Used)
		}
	}
	if in.Remaining != nil && *in.Remaining >= 0 {
		q.Remaining = *in.Remaining
		if q.Total > 0 && in.Used == nil {
			q.Used = math.Max(0, q.Total-q.Remaining)
			q.WindowUsed = q.Used
		} else if q.Total == 0 && q.Used > 0 {
			q.Total = q.Used + q.Remaining
			q.WindowLimit = q.Total
		}
	}
	if in.ResetAt != nil {
		t := *in.ResetAt
		q.ResetAt = &t
	}
	if q.Total > 0 {
		q.UsagePercent = math.Min(100, math.Max(0, (q.Used/q.Total)*100))
	}
	if in.IsDepleted != nil {
		q.IsDepleted = *in.IsDepleted
	} else if q.Total > 0 {
		q.IsDepleted = q.Remaining <= 0
	}
	q.LastCheckedAt = now
	q.CalibratedAt = &now
	q.CalibratedSource = "manual"
	q.ErrorMessage = ""

	if err := s.UpdateProviderQuota(providerID, &q); err != nil {
		return nil, err
	}
	return &q, nil
}
