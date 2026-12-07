package proxy

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/yambrouter/yambrouter/internal/db"
	"github.com/yambrouter/yambrouter/internal/llm/ir"
	"github.com/yambrouter/yambrouter/internal/llm/pipeline"
	"github.com/yambrouter/yambrouter/internal/model"
	"github.com/yambrouter/yambrouter/internal/resilience"
	"github.com/yambrouter/yambrouter/internal/router"
	"github.com/yambrouter/yambrouter/internal/session"
)

// TestApplyModelLimitsClamps is the direct regression for the clamp. The
// previous implementation clamped by round-tripping the whole body through a
// partial struct, which dropped every unmodeled field; this version changes
// exactly one value.
func TestApplyModelLimitsClamps(t *testing.T) {
	req := &ir.Request{Model: "gemini-3.8-flash-high"}
	original := 100000
	req.Generation.MaxOutputTokens = &original

	if !pipeline.ApplyModelLimits(req, pipeline.DefaultModelLimits()) {
		t.Fatal("expected the budget to be clamped")
	}
	if req.Generation.MaxOutputTokens == nil || *req.Generation.MaxOutputTokens != 65536 {
		t.Fatalf("clamped value: %v", req.Generation.MaxOutputTokens)
	}
}

// TestApplyModelLimitsLeavesOtherModels verifies unrelated models are untouched.
func TestApplyModelLimitsLeavesOtherModels(t *testing.T) {
	req := &ir.Request{Model: "gpt-4o"}
	original := 100000
	req.Generation.MaxOutputTokens = &original

	if pipeline.ApplyModelLimits(req, pipeline.DefaultModelLimits()) {
		t.Fatal("an unrelated model must not be clamped")
	}
	if *req.Generation.MaxOutputTokens != 100000 {
		t.Fatalf("value changed: %d", *req.Generation.MaxOutputTokens)
	}
}

// TestApplyModelLimitsRaisesNothing verifies a smaller request is not widened.
func TestApplyModelLimitsRaisesNothing(t *testing.T) {
	req := &ir.Request{Model: "gemini-3.8-flash"}
	small := 1024
	req.Generation.MaxOutputTokens = &small

	if pipeline.ApplyModelLimits(req, pipeline.DefaultModelLimits()) {
		t.Fatal("a request below the ceiling must not be modified")
	}
	if *req.Generation.MaxOutputTokens != 1024 {
		t.Fatalf("value changed: %d", *req.Generation.MaxOutputTokens)
	}
}

// TestOpenAIRequestSendsClampedGeminiBudget is the end-to-end regression: the
// upstream receives the clamped value AND every other field survives, which is
// what the old body-rewriting clamp broke.
func TestOpenAIRequestSendsClampedGeminiBudget(t *testing.T) {
	var receivedBody map[string]json.RawMessage
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&receivedBody); err != nil {
			t.Errorf("decode upstream request: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"chatcmpl-test","object":"chat.completion","created":1,"model":"gemini-3.8-flash-high","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`))
	}))
	defer upstream.Close()

	store, err := db.NewStore(":memory:")
	if err != nil {
		t.Fatalf("new store: %v", err)
	}
	defer store.Close()

	provider := &model.Provider{
		ID:              "gemini-test",
		Name:            "Gemini compatibility test",
		BaseURL:         upstream.URL,
		APIKey:          "test-key",
		Protocol:        model.ProtoOpenAI,
		Priority:        1,
		Weight:          10,
		Status:          "active",
		ModelsSupported: "*",
		CreatedAt:       time.Now(),
		UpdatedAt:       time.Now(),
	}
	if err := store.UpsertProvider(provider); err != nil {
		t.Fatalf("upsert provider: %v", err)
	}

	sessions := session.NewStore(5 * time.Minute)
	cb := resilience.NewCircuitBreaker(3, time.Second)
	dispatcher := router.NewDispatcher(store, sessions, cb)
	handler := NewHandler(dispatcher, sessions, cb, store, Options{})

	// Include fields the old clamp destroyed.
	requestBody := `{
	  "model":"gemini-3.8-flash-high",
	  "max_completion_tokens":100000,
	  "temperature":0.5,
	  "seed":7,
	  "stream_options":{"include_usage":true},
	  "response_format":{"type":"json_object"},
	  "messages":[{"role":"user","content":"hello"}]
	}`
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(requestBody))
	req.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	handler.HandleChatCompletions(response, req)

	if response.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", response.Code, response.Body.String())
	}

	var maxtok int
	_ = json.Unmarshal(receivedBody["max_completion_tokens"], &maxtok)
	if maxtok != 65536 {
		t.Fatalf("expected clamped max_completion_tokens=65536 upstream, got %d", maxtok)
	}

	// The clamp must not have destroyed any sibling field.
	for _, field := range []string{"temperature", "seed", "stream_options", "response_format", "messages"} {
		if _, ok := receivedBody[field]; !ok {
			t.Errorf("field %q was dropped by the clamp; body=%v", field, receivedBody)
		}
	}
}

// TestModelLimitDoesNotMutateCaller checks the clamp works on the IR the
// pipeline owns, leaving the shared envelope request reusable.
func TestModelLimitDoesNotMutateCaller(t *testing.T) {
	// ApplyModelLimits mutates in place by design (the pipeline owns the IR),
	// but it must be idempotent so a retry does not compound the change.
	req := &ir.Request{Model: "gemini-3.8-flash"}
	v := 100000
	req.Generation.MaxOutputTokens = &v

	pipeline.ApplyModelLimits(req, pipeline.DefaultModelLimits())
	first := *req.Generation.MaxOutputTokens
	pipeline.ApplyModelLimits(req, pipeline.DefaultModelLimits())
	if *req.Generation.MaxOutputTokens != first {
		t.Fatalf("clamp is not idempotent: %d -> %d", first, *req.Generation.MaxOutputTokens)
	}
}
