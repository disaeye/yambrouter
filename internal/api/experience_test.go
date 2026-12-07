package api_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yambrouter/yambrouter/internal/api"
	"github.com/yambrouter/yambrouter/internal/db"
	"github.com/yambrouter/yambrouter/internal/driver"
	"github.com/yambrouter/yambrouter/internal/model"
	"github.com/yambrouter/yambrouter/internal/resilience"
	"github.com/yambrouter/yambrouter/internal/responsecache"
	"github.com/yambrouter/yambrouter/internal/router"
	"github.com/yambrouter/yambrouter/internal/session"
)

func newExperienceHandler(t *testing.T) (*api.AdminHandler, *db.Store) {
	t.Helper()
	store, err := db.NewStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })

	sessions := session.NewStore(time.Minute)
	cb := resilience.NewCircuitBreaker(3, time.Second)
	dispatcher := router.NewDispatcher(store, sessions, cb)
	handler := api.NewAdminHandler(store, sessions, cb, dispatcher)

	cache := responsecache.New(responsecache.Config{Enabled: false, MaxEntries: 16})
	handler.SetCache(cache)

	// A manifest gives the test a real media-capable plugin without touching
	// the builtin registry that other tests observe.
	dir := t.TempDir()
	manifest := map[string]any{
		"driver":           "experience_test",
		"display_name":     "Experience Test",
		"category":         "selfhosted",
		"default_protocol": "openai.chat",
		"auth":             map[string]any{"scheme": "none"},
		"resources": []map[string]any{
			{
				"id":    "accounts",
				"title": "账号池",
				"type":  "accounts",
				"fetch": map[string]any{"path": "/v0/accounts", "items_path": "data"},
			},
		},
		"media": map[string]any{
			"kinds": []string{"image"},
			"image": map[string]any{"mode": "sync", "path": "/v1/images/generations"},
		},
	}
	raw, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "experience_test.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, errs := driver.LoadManifests(dir); len(errs) > 0 {
		t.Fatalf("manifest load: %v", errs)
	}

	provider := &model.Provider{
		ID:              "exp-provider",
		Name:            "Experience Channel",
		BaseURL:         "http://127.0.0.1:1",
		Driver:          "experience_test",
		Protocol:        model.ProtoOpenAI,
		Status:          "active",
		ModelsSupported: "gpt-4o,seedream-4.0",
		Priority:        1,
		Weight:          10,
	}
	if err := store.UpsertProvider(provider); err != nil {
		t.Fatal(err)
	}
	return handler, store
}

func serve(handler http.HandlerFunc, method, path string, body any) *httptest.ResponseRecorder {
	var reader *bytes.Reader
	if body == nil {
		reader = bytes.NewReader(nil)
	} else {
		raw, _ := json.Marshal(body)
		reader = bytes.NewReader(raw)
	}
	req := httptest.NewRequest(method, path, reader)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler(rec, req)
	return rec
}

func TestChannelDetailAggregatesResources(t *testing.T) {
	handler, _ := newExperienceHandler(t)

	rec := serve(handler.GetChannelDetail, http.MethodGet, "/api/v1/providers/exp-provider/detail", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var body struct {
		Provider  model.Provider `json:"provider"`
		Resources []struct {
			ID    string `json:"id"`
			Title string `json:"title"`
		} `json:"resources"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Provider.ID != "exp-provider" {
		t.Fatalf("provider=%+v", body.Provider)
	}
	if len(body.Resources) != 1 || body.Resources[0].ID != "accounts" {
		t.Fatalf("resources=%+v", body.Resources)
	}
	if body.Provider.APIKey != "" && body.Provider.APIKey[0] != '*' {
		t.Fatalf("api key should be masked: %q", body.Provider.APIKey)
	}
}

func TestMediaModelsListsCapabilities(t *testing.T) {
	handler, _ := newExperienceHandler(t)

	rec := serve(handler.GetMediaModels, http.MethodGet, "/api/v1/media/models", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var body struct {
		Items []struct {
			Model string `json:"model"`
			Kind  string `json:"kind"`
		} `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, item := range body.Items {
		if item.Model == "seedream-4.0" && item.Kind == "image" {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected image capability, got %+v", body.Items)
	}
}

func TestDraftSimulationExplainsSelection(t *testing.T) {
	handler, _ := newExperienceHandler(t)

	rec := serve(handler.SimulateRoute, http.MethodPost, "/api/v1/routes/simulate", map[string]any{
		"model": "gpt-4o",
		"kind":  "chat",
		"draft": true,
		"rules": []map[string]any{
			{
				"id":                  "draft-rule",
				"name":                "Draft Rule",
				"pattern":             "gpt-4o",
				"target_provider_ids": []string{"exp-provider"},
				"session_sticky":      false,
			},
		},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var body struct {
		MatchedRule  *struct{ Name string } `json:"matched_rule"`
		SelectedID   string                 `json:"selected_provider_id"`
		Candidates   []map[string]any       `json:"candidates"`
		Exclusions   []map[string]any       `json:"exclusions"`
		ModelResolved string                `json:"model_resolved"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.MatchedRule == nil || body.MatchedRule.Name != "Draft Rule" {
		t.Fatalf("matched=%+v", body.MatchedRule)
	}
	if body.SelectedID != "exp-provider" || len(body.Candidates) != 1 {
		t.Fatalf("selected=%q candidates=%+v", body.SelectedID, body.Candidates)
	}
	if len(body.Exclusions) != 0 {
		t.Fatalf("unexpected exclusions: %+v", body.Exclusions)
	}
}

func TestProviderSaveRejectsStaleVersion(t *testing.T) {
	handler, _ := newExperienceHandler(t)

	rec := serve(handler.SaveProvider, http.MethodPost, "/api/v1/providers", map[string]any{
		"id":       "exp-provider",
		"name":     "Experience Channel",
		"base_url": "http://127.0.0.1:1",
		"driver":   "experience_test",
		"protocol": "openai",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("initial save status=%d body=%s", rec.Code, rec.Body.String())
	}

	stale := time.Now().Add(-time.Hour).Format(time.RFC3339Nano)
	rec = serve(handler.SaveProvider, http.MethodPost, "/api/v1/providers", map[string]any{
		"id":                  "exp-provider",
		"name":                "Experience Channel",
		"base_url":            "http://127.0.0.1:1",
		"driver":              "experience_test",
		"protocol":            "openai",
		"expected_updated_at": stale,
	})
	if rec.Code != http.StatusConflict {
		t.Fatalf("stale save status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestRouteSaveRejectsStaleVersion(t *testing.T) {
	handler, _ := newExperienceHandler(t)

	rec := serve(handler.SaveRouteRule, http.MethodPost, "/api/v1/routes", map[string]any{
		"name":                "Route",
		"pattern":             "gpt-4o",
		"target_provider_ids": []string{"exp-provider"},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("create status=%d body=%s", rec.Code, rec.Body.String())
	}
	var created model.RouteRule
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.UpdatedAt.IsZero() {
		t.Fatal("updated_at was not returned")
	}

	rec = serve(handler.SaveRouteRule, http.MethodPost, "/api/v1/routes", map[string]any{
		"id":                  created.ID,
		"name":                "Route",
		"pattern":             "gpt-4o",
		"target_provider_ids": []string{"exp-provider"},
		"expected_updated_at": time.Now().Add(-time.Hour).Format(time.RFC3339Nano),
	})
	if rec.Code != http.StatusConflict {
		t.Fatalf("stale save status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestCacheCanBeToggled(t *testing.T) {
	handler, _ := newExperienceHandler(t)

	on := serve(handler.SetCacheEnabled, http.MethodPost, "/api/v1/response-cache/enabled?enabled=true", nil)
	if on.Code != http.StatusOK {
		t.Fatalf("enable status=%d body=%s", on.Code, on.Body.String())
	}
	stats := serve(handler.GetCacheStats, http.MethodGet, "/api/v1/response-cache", nil)
	var body struct {
		Enabled bool `json:"enabled"`
	}
	if err := json.Unmarshal(stats.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if !body.Enabled {
		t.Fatal("cache should report enabled")
	}

	off := serve(handler.SetCacheEnabled, http.MethodPost, "/api/v1/response-cache/enabled?enabled=false", nil)
	if off.Code != http.StatusOK {
		t.Fatalf("disable status=%d", off.Code)
	}
}

func TestExportCSVIncludesModelAndCost(t *testing.T) {
	handler, store := newExperienceHandler(t)
	if err := store.SaveDecisionLog(&model.DecisionLog{
		ID:              "export-exp",
		RequestID:       "req-exp",
		ModelRequested:  "gpt-4o",
		ModelResolved:   "gpt-4o",
		FinalProviderID: "exp-provider",
		StatusCode:      200,
		LatencyMs:       42,
		CostUSD:         0.0012,
		CostKnown:       true,
		CreatedAt:       time.Now(),
	}); err != nil {
		t.Fatal(err)
	}

	rec := serve(handler.ExportDecisionLogs, http.MethodGet, "/api/v1/logs/export?format=csv&q=gpt-4o", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d", rec.Code)
	}
	csv := rec.Body.String()
	for _, expected := range []string{"Model_Requested", "gpt-4o", "Cost_USD", "0.001200"} {
		if !bytes.Contains([]byte(csv), []byte(expected)) {
			t.Fatalf("csv missing %q:\n%s", expected, csv)
		}
	}
	if lines := bytes.Count([]byte(csv), []byte("\n")); lines < 2 {
		t.Fatalf("expected header and one row, got %d lines", lines)
	}
}
