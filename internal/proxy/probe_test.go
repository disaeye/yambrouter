package proxy

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yambrouter/yambrouter/internal/model"
	"github.com/yambrouter/yambrouter/internal/resilience"
)

// TestProbeProviderReconcilesCircuit is the regression for the missing
// self-healing loop: a provider excluded by an open breaker must return to the
// candidate pool once probing shows it works again, with no manual reset.
func TestProbeProviderReconcilesCircuit(t *testing.T) {
	var healthy atomic.Bool
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !healthy.Load() {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		// The generic driver's ping hits /v1/models.
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[]}`))
	}))
	defer upstream.Close()

	h, store := newTestHandler(t)
	defer h.Close(context.Background())
	defer store.Close()

	p := &model.Provider{
		ID: "probe-me", Name: "probe-me", BaseURL: upstream.URL, APIKey: "k",
		Protocol: "openai", Priority: 1, Weight: 10, Status: "active",
		ModelsSupported: "*", CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}
	if err := store.UpsertProvider(p); err != nil {
		t.Fatal(err)
	}
	h.registerCandidates([]model.Provider{*p})

	// Trip the breaker as repeated failures would.
	h.cb.RecordFailure(p.ID)
	h.cb.RecordFailure(p.ID)
	h.cb.RecordFailure(p.ID)
	if !h.cb.IsOpen(p.ID) {
		t.Fatal("breaker should be open")
	}

	// Probing while broken keeps it open and records the failure.
	if _, err := h.probeProvider(p.ID); err == nil {
		t.Fatal("probe should have failed")
	}
	if h.health.State(p.ID) == resilience.HealthHealthy {
		t.Error("a failing provider must not be reported healthy")
	}

	// The upstream recovers; a probe must succeed and close the breaker.
	healthy.Store(true)
	if _, err := h.probeProvider(p.ID); err != nil {
		t.Fatalf("probe should have succeeded: %v", err)
	}
	if h.cb.IsOpen(p.ID) {
		t.Fatal("a successful probe must return the provider to service")
	}
}

// TestProbeTargetsSkipsInactive avoids probing disabled providers.
func TestProbeTargetsSkipsInactive(t *testing.T) {
	h, store := newTestHandler(t)
	defer h.Close(context.Background())
	defer store.Close()

	for _, p := range []*model.Provider{
		{ID: "a", Name: "a", BaseURL: "https://a", APIKey: "k", Protocol: "openai",
			Status: "active", CreatedAt: time.Now(), UpdatedAt: time.Now()},
		{ID: "b", Name: "b", BaseURL: "https://b", APIKey: "k", Protocol: "openai",
			Status: "disabled", CreatedAt: time.Now(), UpdatedAt: time.Now()},
	} {
		if err := store.UpsertProvider(p); err != nil {
			t.Fatal(err)
		}
	}

	targets := h.probeTargets()
	if len(targets) != 1 || targets[0].ID != "a" {
		t.Fatalf("only active providers should be probed: %+v", targets)
	}
}

// TestStartProbingRecordsHealth verifies the background loop actually probes.
func TestStartProbingRecordsHealth(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[]}`))
	}))
	defer upstream.Close()

	h, store := newTestHandler(t)
	defer h.Close(context.Background())
	defer store.Close()

	p := &model.Provider{
		ID: "bg", Name: "bg", BaseURL: upstream.URL, APIKey: "k",
		Protocol: "openai", Priority: 1, Weight: 10, Status: "active",
		ModelsSupported: "*", CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}
	if err := store.UpsertProvider(p); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h.StartProbing(ctx, 20*time.Millisecond, time.Second)

	deadline := time.After(3 * time.Second)
	for {
		if _, ok := h.Health().Get("bg"); ok {
			break
		}
		select {
		case <-deadline:
			t.Fatal("background probing never recorded a result")
		case <-time.After(10 * time.Millisecond):
		}
	}

	// StopProbing must be safe to call and idempotent.
	h.StopProbing()
	h.StopProbing()
}

// TestDepletedProviderIsMarkedAndSkipped is the regression for depleted
// channels being retried forever: once an upstream reports an exhausted
// balance, routing must stop contacting it.
func TestDepletedProviderIsMarkedAndSkipped(t *testing.T) {
	var hits atomic.Int64
	depleted := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"type":"error","error":{"type":"invalid_request_error","message":"Your credit balance is too low to access the Anthropic API."}}`))
	}))
	defer depleted.Close()

	healthy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"m","type":"message","role":"assistant","model":"m","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}`))
	}))
	defer healthy.Close()

	h, store := newTestHandler(t)
	defer h.Close(context.Background())
	defer store.Close()

	for _, p := range []*model.Provider{
		{ID: "dead", Name: "dead", BaseURL: depleted.URL, APIKey: "k",
			Protocol: "anthropic", Priority: 1, Weight: 10, Status: "active",
			ModelsSupported: "*", CreatedAt: time.Now(), UpdatedAt: time.Now()},
		{ID: "live", Name: "live", BaseURL: healthy.URL, APIKey: "k",
			Protocol: "anthropic", Priority: 2, Weight: 10, Status: "active",
			ModelsSupported: "*", CreatedAt: time.Now(), UpdatedAt: time.Now()},
	} {
		if err := store.UpsertProvider(p); err != nil {
			t.Fatal(err)
		}
	}

	body := `{"model":"claude-3-7","max_tokens":10,"messages":[{"role":"user","content":"hi"}]}`
	call := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.HandleMessages(rec, req)
		return rec
	}

	// First request: the depleted provider fails, the request fails over.
	if rec := call(); rec.Code != http.StatusOK {
		t.Fatalf("first request should have failed over: %d %s", rec.Code, rec.Body.String())
	}

	// The provider must now be marked depleted in storage.
	dead, err := store.GetProvider("dead")
	if err != nil {
		t.Fatal(err)
	}
	if dead.Quota == nil || !dead.Quota.IsDepleted {
		t.Fatal("a depleted balance must be recorded on the provider")
	}

	// Second request must not contact the depleted provider at all.
	before := hits.Load()
	if rec := call(); rec.Code != http.StatusOK {
		t.Fatalf("second request failed: %d %s", rec.Code, rec.Body.String())
	}
	// Only the healthy provider should have been hit.
	if got := hits.Load() - before; got != 1 {
		t.Fatalf("expected exactly one upstream call (the healthy one), got %d", got)
	}
}
