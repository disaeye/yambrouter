package api

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"

	"github.com/yambrouter/yambrouter/internal/model"
	"github.com/yambrouter/yambrouter/internal/transport"
)

type proxyNodeView struct {
	model.ProxyNode
	BoundProviderIDs []string `json:"bound_provider_ids"`
	BoundCount       int      `json:"bound_count"`
}

func maskProxyURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.User == nil {
		return raw
	}
	if _, hasPass := u.User.Password(); !hasPass {
		return raw
	}
	user := u.User.Username()
	u.User = url.UserPassword(user, "____MASKED____")
	return strings.Replace(u.String(), ":____MASKED____@", ":****@", 1)
}

func mergeMaskedProxyPassword(incoming, existing string) string {
	iu, ierr := url.Parse(incoming)
	eu, eerr := url.Parse(existing)
	if ierr != nil || eerr != nil || iu.User == nil || eu.User == nil {
		return incoming
	}
	ipass, hasIPass := iu.User.Password()
	epass, hasEPass := eu.User.Password()
	if hasIPass && (ipass == "****" || ipass == "%2A%2A%2A%2A") && hasEPass {
		iu.User = url.UserPassword(iu.User.Username(), epass)
		return iu.String()
	}
	return incoming
}

// ListProxies returns all managed proxy nodes along with which providers use them.
func (a *AdminHandler) ListProxies(w http.ResponseWriter, r *http.Request) {
	proxies, err := a.store.ListProxies()
	if err != nil {
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	providers, err := a.store.ListProviders()
	if err != nil {
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}

	boundByProxy := make(map[string][]string)
	legacyCount := 0
	for _, p := range providers {
		if p.Meta == nil {
			continue
		}
		if p.Meta.ProxyID != "" {
			boundByProxy[p.Meta.ProxyID] = append(boundByProxy[p.Meta.ProxyID], p.ID)
		} else if strings.TrimSpace(p.Meta.ProxyURL) != "" {
			legacyCount++
		}
	}

	items := make([]proxyNodeView, 0, len(proxies))
	for _, node := range proxies {
		node.URL = maskProxyURL(node.URL)
		bound := boundByProxy[node.ID]
		if bound == nil {
			bound = []string{}
		}
		items = append(items, proxyNodeView{
			ProxyNode:        node,
			BoundProviderIDs: bound,
			BoundCount:       len(bound),
		})
	}

	jsonResponse(w, map[string]any{
		"items":                 items,
		"total":                 len(items),
		"legacy_provider_count": legacyCount,
	})
}

// SaveProxy creates or updates a managed proxy node.
func (a *AdminHandler) SaveProxy(w http.ResponseWriter, r *http.Request) {
	var node model.ProxyNode
	if err := json.NewDecoder(r.Body).Decode(&node); err != nil {
		jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}
	node.Name = strings.TrimSpace(node.Name)
	node.URL = strings.TrimSpace(node.URL)
	if node.Name == "" {
		jsonError(w, "name is required", http.StatusBadRequest)
		return
	}
	if node.ID != "" {
		if existing, err := a.store.GetProxy(node.ID); err == nil && existing != nil {
			node.URL = mergeMaskedProxyPassword(node.URL, existing.URL)
			if node.LastCheckAt == nil {
				node.LastCheckAt = existing.LastCheckAt
				node.LastLatencyMs = existing.LastLatencyMs
				node.LastError = existing.LastError
			}
		}
	}
	if _, err := transport.ValidateProxyURL(node.URL); err != nil {
		jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}
	if node.Status != "" && node.Status != "active" && node.Status != "disabled" {
		jsonError(w, "status must be active or disabled", http.StatusBadRequest)
		return
	}

	if err := a.store.UpsertProxy(&node); err != nil {
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if a.transports != nil {
		a.transports.Invalidate()
	}

	resp := node
	resp.URL = maskProxyURL(resp.URL)
	jsonResponse(w, resp)
}

// DeleteProxy removes a managed proxy node and unbinds referencing providers.
func (a *AdminHandler) DeleteProxy(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		jsonError(w, "missing proxy id", http.StatusBadRequest)
		return
	}
	unbound, err := a.store.DeleteProxy(id)
	if err != nil {
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if a.transports != nil {
		a.transports.Invalidate()
	}
	jsonResponse(w, map[string]any{
		"status":        "deleted",
		"unbound_count": unbound,
	})
}

// TestProxy tests connectivity through a stored proxy node and saves the result.
func (a *AdminHandler) TestProxy(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		jsonError(w, "missing proxy id", http.StatusBadRequest)
		return
	}
	node, err := a.store.GetProxy(id)
	if err != nil || node == nil {
		jsonError(w, "proxy not found", http.StatusNotFound)
		return
	}

	var req struct {
		TargetURL string `json:"target_url"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)

	latency, statusCode, probeErr := transport.TestProxy(r.Context(), node.URL, req.TargetURL)
	errMsg := ""
	if probeErr != nil {
		errMsg = probeErr.Error()
	}
	_ = a.store.UpdateProxyCheck(node.ID, latency, errMsg)

	jsonResponse(w, map[string]any{
		"id":          node.ID,
		"ok":          probeErr == nil,
		"latency_ms":  latency,
		"status_code": statusCode,
		"error":       errMsg,
	})
}

// TestProxyURL tests connectivity of an arbitrary (possibly unsaved) proxy URL.
func (a *AdminHandler) TestProxyURL(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID        string `json:"id"`
		URL       string `json:"url"`
		TargetURL string `json:"target_url"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}
	rawURL := strings.TrimSpace(req.URL)
	if req.ID != "" {
		if existing, err := a.store.GetProxy(req.ID); err == nil && existing != nil {
			rawURL = mergeMaskedProxyPassword(rawURL, existing.URL)
		}
	}
	latency, statusCode, probeErr := transport.TestProxy(r.Context(), rawURL, req.TargetURL)
	errMsg := ""
	if probeErr != nil {
		errMsg = probeErr.Error()
	}
	jsonResponse(w, map[string]any{
		"ok":          probeErr == nil,
		"latency_ms":  latency,
		"status_code": statusCode,
		"error":       errMsg,
	})
}

// BindProxyProviders sets the list of providers bound to a proxy node.
func (a *AdminHandler) BindProxyProviders(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		jsonError(w, "missing proxy id", http.StatusBadRequest)
		return
	}
	node, err := a.store.GetProxy(id)
	if err != nil || node == nil {
		jsonError(w, "proxy not found", http.StatusNotFound)
		return
	}
	var req struct {
		ProviderIDs []string `json:"provider_ids"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := a.store.BindProxyProviders(id, req.ProviderIDs); err != nil {
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if a.transports != nil {
		a.transports.Invalidate()
	}
	jsonResponse(w, map[string]any{
		"status":             "updated",
		"proxy_id":           id,
		"bound_provider_ids": req.ProviderIDs,
	})
}
