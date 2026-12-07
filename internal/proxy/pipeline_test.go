package proxy

import (
	"context"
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

func TestHandler_PipelineWithRateLimitRPMAndRequestID(t *testing.T) {
	store, err := db.NewStore(":memory:")
	if err != nil {
		t.Fatalf("store: %v", err)
	}
	defer store.Close()

	// Upstream test server that returns 200 OK
	upstreamHits := 0
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamHits++
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"chatcmpl-1","choices":[{"message":{"role":"assistant","content":"hello"}}]}`))
	}))
	defer ts.Close()

	// Provider with RateLimitRPM = 1
	p := model.Provider{
		ID:              "rpm-prov",
		Name:            "RPM Provider",
		Protocol:        model.ProtoOpenAI,
		Driver:          model.DriverGeneric,
		BaseURL:         ts.URL,
		APIKey:          "test-key",
		Status:          "active",
		ModelsSupported: "*",
		Meta: &model.ProviderMeta{
			RateLimitRPM: 1,
		},
	}
	if err := store.UpsertProvider(&p); err != nil {
		t.Fatalf("save provider: %v", err)
	}

	sessions := session.NewStore(time.Minute)
	cb := resilience.NewCircuitBreaker(3, time.Second)
	dispatcher := router.NewDispatcher(store, sessions, cb)
	h := NewHandler(dispatcher, sessions, cb, store, Options{})
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = h.Close(ctx)
	}()
	reqBody := `{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}]}`

	// 1st request: should succeed and have X-Request-ID
	req1 := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(reqBody))
	req1.Header.Set("Content-Type", "application/json")
	w1 := httptest.NewRecorder()
	h.HandleChatCompletions(w1, req1)

	if w1.Code != http.StatusOK {
		t.Fatalf("1st request expected 200, got %d: %s", w1.Code, w1.Body.String())
	}
	if reqID := w1.Header().Get("X-Request-ID"); reqID == "" {
		t.Fatal("expected X-Request-ID header to be populated")
	}

	// 2nd request immediately: RPM exceeded (limit=1/min) -> every candidate is
	// refused by admission control, which is a rate-limit condition from the
	// client's perspective, so the gateway answers 429 rather than a generic
	// 502: SDKs back off on 429 but give up on 502.
	req2 := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(reqBody))
	req2.Header.Set("Content-Type", "application/json")
	w2 := httptest.NewRecorder()
	h.HandleChatCompletions(w2, req2)

	if w2.Code != http.StatusTooManyRequests {
		t.Fatalf("2nd request expected 429 due to RPM limit, got %d: %s", w2.Code, w2.Body.String())
	}
	if !strings.Contains(w2.Body.String(), "rate limit (RPM) exceeded") {
		t.Fatalf("expected decision chain to mention RPM exceeded, got: %s", w2.Body.String())
	}
}
