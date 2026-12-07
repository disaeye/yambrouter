package api

import (
	"net/http"
	"time"

	"github.com/yambrouter/yambrouter/internal/db"
	"github.com/yambrouter/yambrouter/internal/responsecache"
)

// SetCache attaches the response cache for the admin API.
func (a *AdminHandler) SetCache(c *responsecache.Cache) { a.cache = c }

// GetCacheStats returns cache configuration and activity.
func (a *AdminHandler) GetCacheStats(w http.ResponseWriter, r *http.Request) {
	if a.cache == nil {
		jsonResponse(w, map[string]any{"enabled": false})
		return
	}
	st := a.cache.Stats()
	total := st.Hits + st.Misses
	hitRate := 0.0
	if total > 0 {
		hitRate = float64(st.Hits) / float64(total)
	}
	cfg := a.cache.Config()
	savedTokens := st.SavedPromptTokens + st.SavedCompletionTokens
	savedUSD := 0.0
	if a.store != nil && savedTokens > 0 {
		if report, err := a.store.CostReport(r.Context(), db.CostQuery{Since: time.Now().Add(-30 * 24 * time.Hour)}); err == nil {
			tokens := report.PromptTokens + report.CompletionTokens
			if tokens > 0 {
				savedUSD = report.Total / float64(tokens) * float64(savedTokens)
			}
		}
	}
	jsonResponse(w, map[string]any{
		"enabled":     st.Enabled,
		"stats":       st,
		"hit_rate":    hitRate,
		"saved_usd":   savedUSD,
		"ttl":         cfg.TTL.String(),
		"ttl_seconds": int(cfg.TTL.Std().Seconds()),
		// Stated explicitly because it is the property that matters most: the
		// default never reuses an entry the operator did not ask for.
		"mode": "exact",
	})
}

// PurgeCache drops expired entries.
func (a *AdminHandler) PurgeCache(w http.ResponseWriter, r *http.Request) {
	if a.cache == nil {
		jsonError(w, "response cache is not available", http.StatusServiceUnavailable)
		return
	}
	n := a.cache.Purge()
	jsonResponse(w, map[string]any{"status": "success", "purged": n})
}

// ResetCache empties the cache while keeping its counters.
// Emptiness matters after an upstream prompt or model changed: entries computed
// under the old behaviour are stale but not expired, so only an explicit reset
// clears them.
func (a *AdminHandler) ResetCache(w http.ResponseWriter, r *http.Request) {
	if a.cache == nil {
		jsonError(w, "response cache is not available", http.StatusServiceUnavailable)
		return
	}
	a.cache.Reset()
	jsonResponse(w, map[string]any{"status": "success", "stats": a.cache.Stats()})
}

// SetCacheEnabled flips the live cache switch. Existing entries are retained;
// a later enable can reuse them until their TTL expires.
func (a *AdminHandler) SetCacheEnabled(w http.ResponseWriter, r *http.Request) {
	if a.cache == nil {
		jsonError(w, "response cache is not available", http.StatusServiceUnavailable)
		return
	}
	enabled := r.URL.Query().Get("enabled") == "true"
	a.cache.SetEnabled(enabled)
	jsonResponse(w, map[string]any{"enabled": enabled})
}
