package api

import (
	"encoding/json"
	"net/http"
	"sort"
	"strings"
	"sync"

	"github.com/yambrouter/yambrouter/internal/model"
	"github.com/yambrouter/yambrouter/internal/resilience"
)

// GetModelHealth returns all recorded per-(provider, model) availability results.
func (a *AdminHandler) GetModelHealth(w http.ResponseWriter, r *http.Request) {
	var items []resilience.ModelHealthRecord
	if a.modelHealth != nil {
		items = a.modelHealth.Snapshot()
	} else {
		items = []resilience.ModelHealthRecord{}
	}

	sort.Slice(items, func(i, j int) bool {
		if items[i].Model != items[j].Model {
			return items[i].Model < items[j].Model
		}
		return items[i].ProviderName < items[j].ProviderName
	})

	available := 0
	failed := 0
	for _, item := range items {
		if item.State == resilience.ModelAvailable {
			available++
		} else if item.State != resilience.ModelUnknown {
			failed++
		}
	}

	jsonResponse(w, map[string]any{
		"items": items,
		"summary": map[string]int{
			"total":     len(items),
			"available": available,
			"failed":    failed,
		},
	})
}

type modelProbePair struct {
	ProviderID string `json:"provider_id"`
	Model      string `json:"model"`
}

func providerExplicitModels(p model.Provider) []string {
	seen := make(map[string]bool)
	var out []string
	for _, raw := range strings.FieldsFunc(p.ModelsSupported, func(r rune) bool {
		return r == ',' || r == ' ' || r == '\t' || r == '\n'
	}) {
		m := strings.TrimSpace(raw)
		if m == "" || m == "*" || seen[m] {
			continue
		}
		seen[m] = true
		out = append(out, m)
	}
	if p.Meta != nil {
		for src := range p.Meta.ModelRedirects {
			m := strings.TrimSpace(src)
			if m == "" || m == "*" || seen[m] {
				continue
			}
			seen[m] = true
			out = append(out, m)
		}
	}
	return out
}

func providerMatchesModel(p model.Provider, targetModel string) bool {
	if p.ModelsSupported == "" || p.ModelsSupported == "*" {
		return true
	}
	for _, raw := range strings.FieldsFunc(p.ModelsSupported, func(r rune) bool {
		return r == ',' || r == ' ' || r == '\t' || r == '\n'
	}) {
		m := strings.TrimSpace(raw)
		if m == "*" || strings.EqualFold(m, targetModel) {
			return true
		}
	}
	if p.Meta != nil {
		for src := range p.Meta.ModelRedirects {
			if strings.EqualFold(strings.TrimSpace(src), targetModel) {
				return true
			}
		}
	}
	return false
}

// ProbeModels executes real minimal inference probes across specified or
// discovered (provider, model) pairs and returns the live observations.
func (a *AdminHandler) ProbeModels(w http.ResponseWriter, r *http.Request) {
	if a.modelProber == nil {
		jsonError(w, "model prober is not configured", http.StatusServiceUnavailable)
		return
	}

	var req struct {
		ProviderID string           `json:"provider_id"`
		Model      string           `json:"model"`
		Pairs      []modelProbePair `json:"pairs"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil && err.Error() != "EOF" {
		jsonError(w, "invalid payload: "+err.Error(), http.StatusBadRequest)
		return
	}

	providers, err := a.store.ListProviders()
	if err != nil {
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	byID := make(map[string]model.Provider, len(providers))
	for _, p := range providers {
		byID[p.ID] = p
	}

	type target struct {
		provider model.Provider
		model    string
	}
	var targets []target
	seenKey := make(map[string]bool)
	addTarget := func(p model.Provider, modelName string) {
		m := strings.TrimSpace(modelName)
		if m == "" || m == "*" {
			return
		}
		k := p.ID + "|" + strings.ToLower(m)
		if seenKey[k] {
			return
		}
		seenKey[k] = true
		targets = append(targets, target{provider: p, model: m})
	}

	switch {
	case len(req.Pairs) > 0:
		for _, pair := range req.Pairs {
			if p, ok := byID[pair.ProviderID]; ok {
				addTarget(p, pair.Model)
			}
		}
	case req.ProviderID != "" && req.Model != "":
		if p, ok := byID[req.ProviderID]; ok {
			addTarget(p, req.Model)
		}
	case req.ProviderID != "":
		if p, ok := byID[req.ProviderID]; ok {
			for _, m := range providerExplicitModels(p) {
				addTarget(p, m)
			}
		}
	case req.Model != "":
		for _, p := range providers {
			if p.Status == "active" && providerMatchesModel(p, req.Model) {
				addTarget(p, req.Model)
			}
		}
	default:
		for _, p := range providers {
			if p.Status != "active" {
				continue
			}
			for _, m := range providerExplicitModels(p) {
				addTarget(p, m)
			}
		}
	}

	const maxProbeBatch = 50
	if len(targets) > maxProbeBatch {
		targets = targets[:maxProbeBatch]
	}

	results := make([]resilience.ModelHealthRecord, len(targets))
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for i, tgt := range targets {
		wg.Add(1)
		go func(idx int, t target) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			results[idx] = a.modelProber(r.Context(), t.provider, t.model)
		}(i, tgt)
	}
	wg.Wait()

	available := 0
	failed := 0
	for _, rec := range results {
		if rec.State == resilience.ModelAvailable {
			available++
		} else {
			failed++
		}
	}

	jsonResponse(w, map[string]any{
		"items": results,
		"summary": map[string]int{
			"total":     len(results),
			"available": available,
			"failed":    failed,
		},
	})
}
