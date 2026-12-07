package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/yambrouter/yambrouter/internal/db"
	"github.com/yambrouter/yambrouter/internal/model"
	"github.com/yambrouter/yambrouter/internal/resilience"
	"github.com/yambrouter/yambrouter/internal/router"
	"github.com/yambrouter/yambrouter/internal/session"
)

func replayFixture(t *testing.T) (*AdminHandler, *db.Store) {
	t.Helper()
	store, err := db.NewStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	ss := session.NewStore(time.Minute)
	cb := resilience.NewCircuitBreaker(3, time.Second)
	d := router.NewDispatcher(store, ss, cb)
	return NewAdminHandler(store, ss, cb, d), store
}

func seedReplayProvider(t *testing.T, store *db.Store, id string, priority int, status string) {
	t.Helper()
	p := &model.Provider{
		ID: id, Name: "name-" + id, BaseURL: "https://" + id + ".example",
		APIKey: "k", Protocol: "openai", Priority: priority, Weight: 10,
		Status: status, ModelsSupported: "*",
		CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}
	if err := store.UpsertProvider(p); err != nil {
		t.Fatal(err)
	}
}

// TestReplayReportsNoChangeWhenConfigurationIsStable is the baseline: if nothing
// changed, the diff must say so rather than inventing a difference.
func TestReplayReportsNoChangeWhenConfigurationIsStable(t *testing.T) {
	h, store := replayFixture(t)
	defer store.Close()
	seedReplayProvider(t, store, "prov-a", 1, "active")

	log := &model.DecisionLog{
		ID: "log1", ModelRequested: "gpt-4o",
		FinalProviderID: "prov-a", FinalProviderName: "name-prov-a",
		DecisionChain: []model.DecisionStep{{ProviderID: "prov-a", ProviderName: "name-prov-a", StatusCode: 200}},
		StatusCode:    200, LatencyMs: 42, CreatedAt: time.Now(),
	}
	if err := store.SaveDecisionLog(log); err != nil {
		t.Fatal(err)
	}

	rec := httptest.NewRecorder()
	h.ReplayDecision(rec, httptest.NewRequest(http.MethodPost, "/api/v1/logs/replay",
		bytes.NewReader([]byte(`{"log_id":"log1"}`))))
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	var diff ReplayDiff
	if err := json.Unmarshal(rec.Body.Bytes(), &diff); err != nil {
		t.Fatal(err)
	}
	if diff.Changed {
		t.Errorf("a stable configuration should produce no change: %+v", diff)
	}
	if !diff.SameProvider {
		t.Error("the first-choice provider should be unchanged")
	}
	if diff.Original.StatusCode != 200 || diff.Original.LatencyMs != 42 {
		t.Errorf("the original chain should carry history: %+v", diff.Original)
	}
	// The current side must not claim to have executed anything.
	if diff.Current.StatusCode != 0 || diff.Current.LatencyMs != 0 {
		t.Errorf("the current side is hypothetical and must not report status/latency: %+v", diff.Current)
	}
}

// TestReplayDetectsRemovedProvider is the practical question after editing
// routing: "would this request still go where it went?"
func TestReplayDetectsRemovedProvider(t *testing.T) {
	h, store := replayFixture(t)
	defer store.Close()
	// Only prov-b exists now; the logged decision used prov-a.
	seedReplayProvider(t, store, "prov-b", 1, "active")

	log := &model.DecisionLog{
		ID: "log2", ModelRequested: "gpt-4o",
		FinalProviderID: "prov-a", FinalProviderName: "name-prov-a",
		DecisionChain: []model.DecisionStep{
			{ProviderID: "prov-a", ProviderName: "name-prov-a", StatusCode: 500},
			{ProviderID: "prov-b", ProviderName: "name-prov-b", StatusCode: 200},
		},
		StatusCode: 200, CreatedAt: time.Now(),
	}
	if err := store.SaveDecisionLog(log); err != nil {
		t.Fatal(err)
	}

	rec := httptest.NewRecorder()
	h.ReplayDecision(rec, httptest.NewRequest(http.MethodPost, "/api/v1/logs/replay",
		bytes.NewReader([]byte(`{"log_id":"log2"}`))))
	var diff ReplayDiff
	_ = json.Unmarshal(rec.Body.Bytes(), &diff)

	if !diff.Changed {
		t.Fatalf("removing a provider must register as a change: %+v", diff)
	}
	if diff.SameProvider {
		t.Error("the serving provider is gone, so this must not read as unchanged")
	}
	if len(diff.Notes) == 0 {
		t.Error("a change needs a human-readable explanation")
	}
}

// TestReplayDetectsNoCandidatesLeft: the most important warning, because the
// request will now fail outright.
func TestReplayDetectsNoCandidatesLeft(t *testing.T) {
	h, store := replayFixture(t)
	defer store.Close()
	// No providers at all.

	log := &model.DecisionLog{
		ID: "log3", ModelRequested: "gpt-4o",
		FinalProviderID: "prov-a", FinalProviderName: "a",
		DecisionChain: []model.DecisionStep{{ProviderID: "prov-a", StatusCode: 200}},
		StatusCode:    200, CreatedAt: time.Now(),
	}
	if err := store.SaveDecisionLog(log); err != nil {
		t.Fatal(err)
	}

	rec := httptest.NewRecorder()
	h.ReplayDecision(rec, httptest.NewRequest(http.MethodPost, "/api/v1/logs/replay",
		bytes.NewReader([]byte(`{"log_id":"log3"}`))))
	var diff ReplayDiff
	_ = json.Unmarshal(rec.Body.Bytes(), &diff)

	if len(diff.Current.ProviderIDs) != 0 {
		t.Errorf("expected no candidates, got %v", diff.Current.ProviderIDs)
	}
	var warned bool
	for _, n := range diff.Notes {
		if bytes.Contains([]byte(n), []byte("失败")) {
			warned = true
		}
	}
	if !warned {
		t.Errorf("losing all candidates must be called out explicitly: %+v", diff.Notes)
	}
}

func TestReplayValidation(t *testing.T) {
	h, store := replayFixture(t)
	defer store.Close()

	// Missing log_id.
	rec := httptest.NewRecorder()
	h.ReplayDecision(rec, httptest.NewRequest(http.MethodPost, "/api/v1/logs/replay",
		bytes.NewReader([]byte(`{}`))))
	if rec.Code != http.StatusBadRequest {
		t.Errorf("missing log_id should be a 400, got %d", rec.Code)
	}

	// Unknown log id.
	rec2 := httptest.NewRecorder()
	h.ReplayDecision(rec2, httptest.NewRequest(http.MethodPost, "/api/v1/logs/replay",
		bytes.NewReader([]byte(`{"log_id":"nope"}`))))
	if rec2.Code != http.StatusNotFound {
		t.Errorf("unknown log should be a 404, got %d", rec2.Code)
	}
}

// TestReplayFallsBackToFinalProvider: logs written before the decision chain was
// recorded still have a final provider, and replay should work rather than
// showing an empty original.
func TestReplayFallsBackToFinalProvider(t *testing.T) {
	h, store := replayFixture(t)
	defer store.Close()
	seedReplayProvider(t, store, "prov-a", 1, "active")

	log := &model.DecisionLog{
		ID: "log4", ModelRequested: "gpt-4o",
		FinalProviderID: "prov-a", FinalProviderName: "name-prov-a",
		DecisionChain: nil, // older row shape
		StatusCode:    200, CreatedAt: time.Now(),
	}
	if err := store.SaveDecisionLog(log); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	h.ReplayDecision(rec, httptest.NewRequest(http.MethodPost, "/api/v1/logs/replay",
		bytes.NewReader([]byte(`{"log_id":"log4"}`))))
	var diff ReplayDiff
	_ = json.Unmarshal(rec.Body.Bytes(), &diff)
	if len(diff.Original.ProviderIDs) != 1 || diff.Original.ProviderIDs[0] != "prov-a" {
		t.Errorf("should fall back to the final provider: %+v", diff.Original)
	}
}

// TestReplayNeverReturnsNullSlices is the regression for a real bug found by
// inspecting the raw response: a request with no candidates produced
// "provider_names": null, and the console calls .map on it, which throws.
//
// The earlier tests unmarshalled into a struct, where null and [] are both the
// zero value — so they passed while the wire format was broken. This asserts on
// the raw JSON, which is what the client actually parses.
func TestReplayNeverReturnsNullSlices(t *testing.T) {
	h, store := replayFixture(t)
	defer store.Close()

	// A log for a request that never reached a provider, with no providers
	// configured — the exact shape that produced the null.
	log := &model.DecisionLog{
		ID: "log-empty", ModelRequested: "gpt-4o",
		FinalProviderID: "", FinalProviderName: "",
		DecisionChain: nil, StatusCode: 503, CreatedAt: time.Now(),
	}
	if err := store.SaveDecisionLog(log); err != nil {
		t.Fatal(err)
	}

	rec := httptest.NewRecorder()
	h.ReplayDecision(rec, httptest.NewRequest(http.MethodPost, "/api/v1/logs/replay",
		bytes.NewReader([]byte(`{"log_id":"log-empty"}`))))
	body := rec.Body.String()

	for _, field := range []string{"provider_ids", "provider_names"} {
		if strings.Contains(body, `"`+field+`":null`) {
			t.Errorf("%s must be an empty array, not null (the console calls .map): %s", field, body)
		}
	}

	var raw struct {
		Original struct {
			ProviderIDs []string `json:"provider_ids"`
		} `json:"original"`
		Current struct {
			ProviderNames []string `json:"provider_names"`
		} `json:"current"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &raw)
	if raw.Original.ProviderIDs == nil {
		t.Error("original.provider_ids should decode to an empty slice")
	}
	if raw.Current.ProviderNames == nil {
		t.Error("current.provider_names should decode to an empty slice")
	}
}

// TestReplayExplainsARequestThatNeverReachedAProvider: reporting "unchanged" for
// a request that failed to route would mislead — there was no decision to
// reproduce, and the fact that candidates now exist is the actionable signal.
func TestReplayExplainsARequestThatNeverReachedAProvider(t *testing.T) {
	h, store := replayFixture(t)
	defer store.Close()

	log := &model.DecisionLog{
		ID: "log-503", ModelRequested: "gpt-4o",
		DecisionChain: nil, StatusCode: 503, CreatedAt: time.Now(),
	}
	if err := store.SaveDecisionLog(log); err != nil {
		t.Fatal(err)
	}

	// Case 1: still nothing available.
	rec := httptest.NewRecorder()
	h.ReplayDecision(rec, httptest.NewRequest(http.MethodPost, "/api/v1/logs/replay",
		bytes.NewReader([]byte(`{"log_id":"log-503"}`))))
	var diff ReplayDiff
	_ = json.Unmarshal(rec.Body.Bytes(), &diff)
	if diff.SameProvider {
		t.Error("a request that never reached a provider is not 'the same' as anything")
	}
	var explained bool
	for _, n := range diff.Notes {
		if strings.Contains(n, "未找到可用渠道") {
			explained = true
		}
	}
	if !explained {
		t.Errorf("the note should explain that no channel was available: %+v", diff.Notes)
	}

	// Case 2: a provider now exists — that is the actionable difference.
	seedReplayProvider(t, store, "prov-new", 1, "active")
	rec2 := httptest.NewRecorder()
	h.ReplayDecision(rec2, httptest.NewRequest(http.MethodPost, "/api/v1/logs/replay",
		bytes.NewReader([]byte(`{"log_id":"log-503"}`))))
	var diff2 ReplayDiff
	_ = json.Unmarshal(rec2.Body.Bytes(), &diff2)
	var recovered bool
	for _, n := range diff2.Notes {
		if strings.Contains(n, "已恢复") || strings.Contains(n, "有可用渠道") {
			recovered = true
		}
	}
	if !recovered {
		t.Errorf("with a channel now available, the note should say so: %+v", diff2.Notes)
	}
}
