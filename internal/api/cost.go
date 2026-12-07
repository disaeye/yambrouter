package api

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/yambrouter/yambrouter/internal/db"
	"github.com/yambrouter/yambrouter/internal/pricing"
)

// GetCostReport returns spending aggregated over a window.
//
// Query parameters:
//
//	hours=<n>   window length ending now (default 24; 0 means all time)
//	limit=<n>   cap per breakdown (default 20)
//
// The report always includes its dimension breakdowns, because a total alone
// does not tell an operator what to do next.
func (a *AdminHandler) GetCostReport(w http.ResponseWriter, r *http.Request) {
	q := db.CostQuery{}
	rq := r.URL.Query()

	hours := 24.0
	if v := rq.Get("hours"); v != "" {
		if n, err := strconv.ParseFloat(v, 64); err == nil && n >= 0 {
			hours = n
		}
	}
	if v := rq.Get("since"); v != "" {
		if parsed, err := parseTimeParam(v); err == nil {
			q.Since = parsed
		} else {
			jsonError(w, "since: "+err.Error(), http.StatusBadRequest)
			return
		}
	}
	if v := rq.Get("until"); v != "" {
		if parsed, err := parseTimeParam(v); err == nil {
			q.Until = parsed
		} else {
			jsonError(w, "until: "+err.Error(), http.StatusBadRequest)
			return
		}
	}
	if q.Since.IsZero() && hours > 0 {
		q.Since = time.Now().Add(-time.Duration(hours * float64(time.Hour)))
	}
	if v := rq.Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			q.Limit = n
		}
	}

	rep, err := a.store.CostReport(r.Context(), q)
	if err != nil {
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}

	// Currency comes from the same table that produced the amounts, so the
	// figure and its unit cannot disagree.
	rep.Currency = pricing.DefaultCurrency
	if a.prices != nil {
		rep.Currency = a.prices.Currency()
	}

	jsonResponse(w, map[string]any{
		"report": rep,
		// The table's as-of date and entry count let an operator judge whether
		// the numbers rest on a stale table.
		"price_table": a.priceTableInfo(),
	})
}

// priceTableInfo describes the price table behind the numbers.
func (a *AdminHandler) priceTableInfo() map[string]any {
	if a.prices == nil {
		return map[string]any{"loaded": false}
	}
	return map[string]any{
		"loaded":   a.prices.Len() > 0,
		"entries":  a.prices.Len(),
		"currency": a.prices.Currency(),
		"as_of":    a.prices.AsOf(),
		// Exposed so the console can show and edit the table without shell
		// access, which is the same reasoning as plugin management.
		"models": a.prices.Entries(),
	}
}

// SetPrices attaches the price table for reporting and display.
func (a *AdminHandler) SetPrices(t *pricing.Table) { a.prices = t }

// UpsertPrice adds or replaces one model's prices at runtime.
//
// A price change should not require editing a file and restarting: an operator
// who discovers an unpriced model in the cost report needs to fix it there.
func (a *AdminHandler) UpsertPrice(w http.ResponseWriter, r *http.Request) {
	if a.prices == nil {
		jsonError(w, "price table is not available", http.StatusServiceUnavailable)
		return
	}
	var req struct {
		Model string        `json:"model"`
		Rates pricing.Rates `json:"rates"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(req.Model) == "" {
		jsonError(w, "model is required", http.StatusBadRequest)
		return
	}
	if !req.Rates.Known() {
		jsonError(w, "at least one price must be greater than zero", http.StatusBadRequest)
		return
	}
	if req.Rates.InputPerM < 0 || req.Rates.OutputPerM < 0 ||
		req.Rates.CacheReadPerM < 0 || req.Rates.CacheWritePerM < 0 || req.Rates.ReasoningPerM < 0 {
		jsonError(w, "prices must not be negative", http.StatusBadRequest)
		return
	}
	a.prices.Set(req.Model, req.Rates)
	jsonResponse(w, map[string]any{
		"status":  "success",
		"model":   req.Model,
		"rates":   req.Rates,
		"entries": a.prices.Len(),
		"notice":  "applies to requests from now on; already-recorded costs are not rewritten",
	})
}

// DeletePrice removes a model's entry, returning it to "unpriced".
func (a *AdminHandler) DeletePrice(w http.ResponseWriter, r *http.Request) {
	if a.prices == nil {
		jsonError(w, "price table is not available", http.StatusServiceUnavailable)
		return
	}
	model := strings.TrimPrefix(r.URL.Path, "/api/v1/prices/")
	model = strings.Trim(model, "/")
	if model == "" {
		jsonError(w, "missing model name", http.StatusBadRequest)
		return
	}
	if err := a.prices.Delete(model); err != nil {
		jsonError(w, err.Error(), http.StatusNotFound)
		return
	}
	jsonResponse(w, map[string]any{
		"status": "success",
		"model":  model,
		"notice": "this model will be reported as unpriced from now on",
	})
}

// SetMediaPrices attaches the generation price table.
func (a *AdminHandler) SetMediaPrices(t *pricing.MediaTable) { a.mediaPrices = t }

// GetMediaPrices returns the generation price table.
//
// The generation price table is exposed for the same reason as the token one:
// an operator who sees an unpriced generation needs to fix it there, not by
// editing a file on disk.
func (a *AdminHandler) GetMediaPrices(w http.ResponseWriter, r *http.Request) {
	if a.mediaPrices == nil {
		jsonError(w, "media price table is not available", http.StatusServiceUnavailable)
		return
	}
	jsonResponse(w, map[string]any{
		"loaded":   a.mediaPrices.Len() > 0,
		"entries":  a.mediaPrices.Len(),
		"currency": a.mediaPrices.Currency(),
		"as_of":    a.mediaPrices.AsOf(),
		"models":   a.mediaPrices.Entries(),
	})
}

// UpsertMediaPrice adds or replaces one generation model's prices.
func (a *AdminHandler) UpsertMediaPrice(w http.ResponseWriter, r *http.Request) {
	if a.mediaPrices == nil {
		jsonError(w, "media price table is not available", http.StatusServiceUnavailable)
		return
	}
	var req struct {
		Kind  string             `json:"kind"`
		Model string             `json:"model"`
		Rates pricing.MediaRates `json:"rates"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(req.Kind) == "" || strings.TrimSpace(req.Model) == "" {
		jsonError(w, "kind and model are required", http.StatusBadRequest)
		return
	}
	if !req.Rates.Known() {
		jsonError(w, "at least one price must be greater than zero", http.StatusBadRequest)
		return
	}
	if req.Rates.PerItem < 0 || req.Rates.PerSecond < 0 || req.Rates.PerKiloToken < 0 {
		jsonError(w, "prices must not be negative", http.StatusBadRequest)
		return
	}
	a.mediaPrices.Set(req.Kind, req.Model, req.Rates)
	jsonResponse(w, map[string]any{
		"status":  "success",
		"kind":    req.Kind,
		"model":   req.Model,
		"rates":   req.Rates,
		"entries": a.mediaPrices.Len(),
	})
}

// DeleteMediaPrice removes one generation model's price entry.
func (a *AdminHandler) DeleteMediaPrice(w http.ResponseWriter, r *http.Request) {
	if a.mediaPrices == nil {
		jsonError(w, "media price table is not available", http.StatusServiceUnavailable)
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/api/v1/media-prices/")
	rest = strings.Trim(rest, "/")
	kind, model, ok := strings.Cut(rest, "/")
	if !ok || kind == "" || model == "" {
		jsonError(w, "missing kind or model name", http.StatusBadRequest)
		return
	}
	if err := a.mediaPrices.Delete(kind, model); err != nil {
		jsonError(w, err.Error(), http.StatusNotFound)
		return
	}
	jsonResponse(w, map[string]any{
		"status": "success",
		"kind":   kind,
		"model":  model,
	})
}
