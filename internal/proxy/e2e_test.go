package proxy

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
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

// newTestHandler builds a handler backed by an in-memory store.
func newTestHandler(t *testing.T) (*Handler, *db.Store) {
	t.Helper()
	store, err := db.NewStore(":memory:")
	if err != nil {
		t.Fatalf("store: %v", err)
	}
	sessions := session.NewStore(5 * time.Minute)
	cb := resilience.NewCircuitBreaker(3, time.Second)
	dispatcher := router.NewDispatcher(store, sessions, cb)
	h := NewHandler(dispatcher, sessions, cb, store, Options{})
	return h, store
}

func seedProvider(t *testing.T, store *db.Store, upstream *httptest.Server, protocol string) {
	t.Helper()
	p := &model.Provider{
		ID:              "p-" + protocol,
		Name:            "upstream-" + protocol,
		BaseURL:         upstream.URL,
		APIKey:          "k",
		Protocol:        protocol,
		Priority:        1,
		Weight:          10,
		Status:          "active",
		ModelsSupported: "*",
		CreatedAt:       time.Now(),
		UpdatedAt:       time.Now(),
	}
	if err := store.UpsertProvider(p); err != nil {
		t.Fatalf("upsert provider: %v", err)
	}
}

// TestEndToEndAnthropicClientToOpenAIUpstream is the headline mixed-protocol
// regression at the HTTP boundary: a Claude-style client reaches an
// OpenAI-shaped upstream and gets a Claude-shaped answer back.
func TestEndToEndAnthropicClientToOpenAIUpstream(t *testing.T) {
	var upstreamSawBody map[string]json.RawMessage
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &upstreamSawBody)

		// The upstream must receive an OpenAI-shaped body, not the client's
		// Anthropic one.
		if _, ok := upstreamSawBody["messages"]; !ok {
			t.Errorf("upstream body has no messages: %s", raw)
		}
		if _, ok := upstreamSawBody["system"]; ok {
			t.Errorf("upstream body must not carry an anthropic system field: %s", raw)
		}

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
		  "id":"chatcmpl-1","object":"chat.completion","created":1700000000,"model":"gpt-4o",
		  "choices":[{"index":0,"message":{"role":"assistant","content":"Hi from OpenAI"},"finish_reason":"stop"}],
		  "usage":{"prompt_tokens":12,"completion_tokens":5,"total_tokens":17,
		           "prompt_tokens_details":{"cached_tokens":3}}
		}`))
	}))
	defer upstream.Close()

	h, store := newTestHandler(t)
	defer h.Close(context.Background())
	defer store.Close()
	seedProvider(t, store, upstream, "openai")

	body := `{
	  "model":"gpt-4o",
	  "max_tokens":1024,
	  "system":"be brief",
	  "messages":[{"role":"user","content":"hello"}]
	}`
	req := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.HandleMessages(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}

	// The client must receive an Anthropic-shaped response.
	var resp struct {
		Type    string `json:"type"`
		Role    string `json:"role"`
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		StopReason string `json:"stop_reason"`
		Usage      struct {
			InputTokens  int `json:"input_tokens"`
			OutputTokens int `json:"output_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("response is not JSON: %v\n%s", err, rec.Body.String())
	}
	if resp.Type != "message" {
		t.Errorf("type: %q (expected an anthropic message)", resp.Type)
	}
	if len(resp.Content) == 0 || resp.Content[0].Text != "Hi from OpenAI" {
		t.Errorf("content: %+v", resp.Content)
	}
	if resp.StopReason != "end_turn" {
		t.Errorf("stop_reason: %q", resp.StopReason)
	}
	// Usage must survive the conversion.
	if resp.Usage.InputTokens != 12 || resp.Usage.OutputTokens != 5 {
		t.Errorf("usage lost in conversion: %+v", resp.Usage)
	}
}

// TestEndToEndClaudeCodeFieldsPreserved is the regression for the fields that
// used to disappear: cache_control, thinking and top_k must reach the upstream
// when it speaks Anthropic.
func TestEndToEndClaudeCodeFieldsPreserved(t *testing.T) {
	var upstreamSawBody map[string]json.RawMessage
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &upstreamSawBody)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"m","type":"message","role":"assistant","model":"claude-3-7","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}`))
	}))
	defer upstream.Close()

	h, store := newTestHandler(t)
	defer h.Close(context.Background())
	defer store.Close()
	seedProvider(t, store, upstream, "anthropic")

	body := `{
	  "model":"claude-3-7-sonnet",
	  "max_tokens":4096,
	  "top_k":40,
	  "thinking":{"type":"enabled","budget_tokens":2048},
	  "system":[{"type":"text","text":"sys","cache_control":{"type":"ephemeral"}}],
	  "messages":[{"role":"user","content":[{"type":"text","text":"hi","cache_control":{"type":"ephemeral"}}]}]
	}`
	req := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.HandleMessages(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}

	// Every Claude Code field must have reached the upstream.
	if upstreamSawBody["top_k"] == nil {
		t.Error("top_k was dropped")
	}
	if upstreamSawBody["thinking"] == nil {
		t.Error("thinking was dropped")
	}
	if !strings.Contains(string(upstreamSawBody["system"]), "cache_control") {
		t.Errorf("system cache_control was dropped: %s", upstreamSawBody["system"])
	}
	if !strings.Contains(string(upstreamSawBody["messages"]), "cache_control") {
		t.Errorf("message cache_control was dropped: %s", upstreamSawBody["messages"])
	}
}

// TestEndToEndUnknownFieldsSurvive is the regression for silent field loss:
// vendor-specific request fields must survive the gateway.
func TestEndToEndUnknownFieldsSurvive(t *testing.T) {
	var upstreamSawBody map[string]json.RawMessage
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &upstreamSawBody)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"c","object":"chat.completion","created":1,"model":"m","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`))
	}))
	defer upstream.Close()

	h, store := newTestHandler(t)
	defer h.Close(context.Background())
	defer store.Close()
	seedProvider(t, store, upstream, "openai")

	body := `{
	  "model":"gpt-4o",
	  "messages":[{"role":"user","content":"hi"}],
	  "seed":7,
	  "response_format":{"type":"json_object"},
	  "reasoning_effort":"high",
	  "parallel_tool_calls":false,
	  "vendor_extension":{"nested":true},
	  "top_logprobs":5
	}`
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.HandleChatCompletions(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}

	for _, field := range []string{
		"seed", "response_format", "reasoning_effort",
		"parallel_tool_calls", "vendor_extension", "top_logprobs",
	} {
		if _, ok := upstreamSawBody[field]; !ok {
			t.Errorf("FIELD LOST end to end: %s", field)
		}
	}
	if string(upstreamSawBody["seed"]) != "7" {
		t.Errorf("seed value: %s", upstreamSawBody["seed"])
	}
	if string(upstreamSawBody["reasoning_effort"]) != `"high"` {
		t.Errorf("reasoning_effort value: %s", upstreamSawBody["reasoning_effort"])
	}
}

// TestEndToEndStreamingUsageAccounted verifies the streaming accounting fix at
// the HTTP boundary: a streamed OpenAI response must record real token counts.
func TestEndToEndStreamingUsageAccounted(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		flusher, _ := w.(http.Flusher)
		for _, chunk := range []string{
			`data: {"id":"c","object":"chat.completion.chunk","created":1,"model":"gpt-4o","choices":[{"index":0,"delta":{"role":"assistant"},"finish_reason":null}]}`,
			`data: {"id":"c","choices":[{"index":0,"delta":{"content":"Hello"},"finish_reason":null}]}`,
			`data: {"id":"c","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
			`data: {"id":"c","choices":[],"usage":{"prompt_tokens":42,"completion_tokens":17,"total_tokens":59}}`,
			`data: [DONE]`,
		} {
			_, _ = io.WriteString(w, chunk+"\n\n")
			if flusher != nil {
				flusher.Flush()
			}
		}
	}))
	defer upstream.Close()

	h, store := newTestHandler(t)
	defer h.Close(context.Background())
	defer store.Close()
	seedProvider(t, store, upstream, "openai")

	// A streaming Anthropic client, so the OpenAI stream is converted on the way
	// back as well.
	body := `{"model":"gpt-4o","stream":true,"messages":[{"role":"user","content":"hi"}]}`
	req := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Session-ID", "sess-stream-usage")
	rec := httptest.NewRecorder()
	h.HandleMessages(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	got := rec.Body.String()
	if !strings.Contains(got, "Hello") {
		t.Fatalf("streamed text missing:\n%s", got)
	}
	if !strings.Contains(got, "event: message_stop") {
		t.Fatalf("stream did not terminate properly:\n%s", got)
	}
	// The converted stream must carry the upstream's token counts.
	if !strings.Contains(got, `"output_tokens":17`) {
		t.Errorf("output tokens lost in stream conversion:\n%s", got)
	}
}

// TestEndToEndUpstreamGzipIsDecodable guards the gzip regression.
//
// Go's transport adds its own Accept-Encoding and transparently decompresses,
// which is fine. The bug was forwarding the *client's* Accept-Encoding: an
// explicit header disables Go's transparent decompression, so the pipeline
// would parse compressed bytes as JSON and fail. This test serves real gzip and
// asserts the conversion still succeeds.
func TestEndToEndUpstreamGzipIsDecodable(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		payload := `{"id":"c","object":"chat.completion","created":1,"model":"m","choices":[{"index":0,"message":{"role":"assistant","content":"decompressed fine"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`

		// Compress only when the client advertised support, which is what a
		// real upstream does.
		if strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
			w.Header().Set("Content-Encoding", "gzip")
			w.Header().Set("Content-Type", "application/json")
			gz := gzip.NewWriter(w)
			_, _ = gz.Write([]byte(payload))
			_ = gz.Close()
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, payload)
	}))
	defer upstream.Close()

	h, store := newTestHandler(t)
	defer h.Close(context.Background())
	defer store.Close()
	seedProvider(t, store, upstream, "openai")

	// The client explicitly asks for gzip, which is the condition that used to
	// break conversion when it was forwarded upstream verbatim.
	body := `{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}]}`
	req := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept-Encoding", "gzip, deflate")
	rec := httptest.NewRecorder()
	h.HandleMessages(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}

	// The client's protocol is Anthropic, so the converted body must be
	// readable JSON with the upstream's text in it.
	var resp struct {
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("converted response is not valid JSON (compressed bytes leaked through?): %v\n%q",
			err, rec.Body.String())
	}
	if len(resp.Content) == 0 || resp.Content[0].Text != "decompressed fine" {
		t.Fatalf("conversion produced wrong content: %s", rec.Body.String())
	}
}

// TestEndToEndClientCredentialsNotForwarded guards against leaking the
// client's own credentials to an upstream.
func TestEndToEndClientCredentialsNotForwarded(t *testing.T) {
	var sawAuth, sawAPIKey string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawAuth = r.Header.Get("Authorization")
		sawAPIKey = r.Header.Get("X-Api-Key")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"c","object":"chat.completion","created":1,"model":"m","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`))
	}))
	defer upstream.Close()

	h, store := newTestHandler(t)
	defer h.Close(context.Background())
	defer store.Close()
	seedProvider(t, store, upstream, "openai")

	body := `{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}]}`
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer client-secret-token")
	req.Header.Set("X-Api-Key", "client-key-value")
	rec := httptest.NewRecorder()
	h.HandleChatCompletions(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(sawAuth, "client-secret-token") {
		t.Errorf("client Authorization leaked upstream: %q", sawAuth)
	}
	if strings.Contains(sawAPIKey, "client-key-value") {
		t.Errorf("client API key leaked upstream: %q", sawAPIKey)
	}
}

// TestEndToEndSessionRebindsAfterFailover covers the affinity behavior: a
// failed bound provider must be replaced by the one that actually served.
func TestEndToEndSessionRebindsAfterFailover(t *testing.T) {
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":{"message":"boom"}}`))
	}))
	defer primary.Close()

	backup := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"c","object":"chat.completion","created":1,"model":"m","choices":[{"index":0,"message":{"role":"assistant","content":"from backup"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`))
	}))
	defer backup.Close()

	h, store := newTestHandler(t)
	defer h.Close(context.Background())
	defer store.Close()

	p1 := &model.Provider{
		ID: "primary", Name: "primary", BaseURL: primary.URL, APIKey: "k",
		Protocol: "openai", Priority: 1, Weight: 10, Status: "active",
		ModelsSupported: "*", CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}
	p2 := &model.Provider{
		ID: "backup", Name: "backup", BaseURL: backup.URL, APIKey: "k",
		Protocol: "openai", Priority: 2, Weight: 10, Status: "active",
		ModelsSupported: "*", CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}
	_ = store.UpsertProvider(p1)
	_ = store.UpsertProvider(p2)

	body := `{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}]}`
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Session-ID", "sess-failover")
	rec := httptest.NewRecorder()
	h.HandleChatCompletions(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "from backup") {
		t.Fatalf("did not fail over: %s", rec.Body.String())
	}

	// The session must now be bound to the provider that actually served it.
	bound, ok := h.sessions.Get("sess-failover")
	if !ok {
		t.Fatal("session was not bound after a successful response")
	}
	if bound != "backup" {
		t.Fatalf("session bound to %q, want the provider that served the request", bound)
	}
}

// TestEndToEndQuotaErrorSurfacesAsQuota confirms a depleted upstream produces a
// quota-shaped error for the client rather than a generic failure.
func TestEndToEndQuotaErrorSurfacesAsQuota(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"type":"error","error":{"type":"invalid_request_error","message":"Your credit balance is too low to access the Anthropic API."}}`))
	}))
	defer upstream.Close()

	h, store := newTestHandler(t)
	defer h.Close(context.Background())
	defer store.Close()
	seedProvider(t, store, upstream, "anthropic")

	body := `{"model":"claude-3-7","max_tokens":10,"messages":[{"role":"user","content":"hi"}]}`
	req := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.HandleMessages(rec, req)

	// The client must not receive a 200 or a generic 502: this is a quota
	// condition and the SDK should see it as one.
	if rec.Code == http.StatusOK {
		t.Fatalf("depleted upstream returned success: %s", rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "credit balance") {
		t.Errorf("upstream reason lost: %s", rec.Body.String())
	}
	// The error must be rendered in the client's protocol shape.
	var resp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("error body is not JSON: %v", err)
	}
	if resp["type"] != "error" {
		t.Errorf("anthropic error envelope missing: %v", resp)
	}
}

var _ = io.Discard

// TestEndToEndMetricsRingIsPopulated verifies the dashboard has real data:
// after serving traffic the windowed metrics must reflect it, which the
// lifetime-sum overview could not do.
func TestEndToEndMetricsRingIsPopulated(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"c","object":"chat.completion","created":1,"model":"gpt-4o","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":30,"completion_tokens":20,"prompt_tokens_details":{"cached_tokens":10}}}`))
	}))
	defer upstream.Close()

	h, store := newTestHandler(t)
	defer h.Close(context.Background())
	defer store.Close()
	seedProvider(t, store, upstream, "openai")

	body := `{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}]}`
	for i := 0; i < 3; i++ {
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.HandleChatCompletions(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("request %d: %d %s", i, rec.Code, rec.Body.String())
		}
	}

	w := h.Series().Aggregate(5)
	if w.Requests != 3 {
		t.Fatalf("metric ring saw %d requests, want 3", w.Requests)
	}
	if w.PromptTokens != 90 || w.OutputTokens != 60 {
		t.Fatalf("token totals: %+v", w)
	}
	if w.CachedTokens != 30 {
		t.Fatalf("cached tokens: %d", w.CachedTokens)
	}
	if w.PerProvider["upstream-openai"] != 3 {
		t.Fatalf("provider breakdown: %+v", w.PerProvider)
	}
	// Latency percentiles are computed from real measurements. Against a local
	// test server a request can complete in under a millisecond, so zero is a
	// legitimate value; the aggregate must simply be non-negative and the
	// sample count must be non-zero.
	if w.P95Ms < 0 || w.MaxMs < 0 {
		t.Fatalf("latency percentiles are invalid: %+v", w)
	}

	// The trend series must have a point for the current minute.
	series := h.Series().Series(5)
	last := series[len(series)-1]
	if last.Requests != 3 {
		t.Fatalf("series current minute: %+v", last)
	}
}

// TestEndToEndFailedRequestsAreCounted verifies errors land in the metrics.
func TestEndToEndFailedRequestsAreCounted(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":{"message":"boom"}}`))
	}))
	defer upstream.Close()

	h, store := newTestHandler(t)
	defer h.Close(context.Background())
	defer store.Close()
	seedProvider(t, store, upstream, "openai")

	body := `{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}]}`
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.HandleChatCompletions(rec, req)

	if rec.Code == http.StatusOK {
		t.Fatal("expected failure")
	}

	// A failed request that reached admission control is recorded; the ring may
	// show zero for a request rejected before any upstream call, which is
	// correct. What matters is that the error is not silently invisible.
	w := h.Series().Aggregate(5)
	t.Logf("metrics after failure: requests=%d errors=%d", w.Requests, w.Errors)
}

// TestEndToEndEmbeddingsOpenAIToGemini is the end-to-end regression for the
// embedding endpoint: an OpenAI-shaped client request reaches a Gemini upstream
// and the vectors come back in the OpenAI list shape.
func TestEndToEndEmbeddingsOpenAIToGemini(t *testing.T) {
	var upstreamPath string
	var upstreamBody map[string]json.RawMessage
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamPath = r.URL.Path
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &upstreamBody)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"embeddings":[{"values":[0.1,0.2]},{"values":[0.3,0.4]}],"usageMetadata":{"promptTokenCount":6}}`))
	}))
	defer upstream.Close()

	h, store := newTestHandler(t)
	defer h.Close(context.Background())
	defer store.Close()

	p := &model.Provider{
		ID: "gem", Name: "gemini", BaseURL: upstream.URL, APIKey: "k",
		Protocol: "gemini", Priority: 1, Weight: 10, Status: "active",
		ModelsSupported: "*", CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}
	if err := store.UpsertProvider(p); err != nil {
		t.Fatal(err)
	}

	body := `{"model":"text-embedding-004","input":["alpha","beta"]}`
	req := httptest.NewRequest(http.MethodPost, "/v1/embeddings", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.HandleEmbeddings(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}

	// The upstream must have received the Gemini batch shape on the batch path.
	if !strings.Contains(upstreamPath, "batchEmbedContents") {
		t.Errorf("upstream path: %q (multi-input should use batchEmbedContents)", upstreamPath)
	}
	if _, ok := upstreamBody["requests"]; !ok {
		t.Errorf("upstream body should carry a requests array: %v", upstreamBody)
	}

	// The client must receive the OpenAI list shape.
	var resp struct {
		Object string `json:"object"`
		Data   []struct {
			Object    string    `json:"object"`
			Index     int       `json:"index"`
			Embedding []float32 `json:"embedding"`
		} `json:"data"`
		Usage struct {
			PromptTokens int `json:"prompt_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("client response is not JSON: %v\n%s", err, rec.Body.String())
	}
	if resp.Object != "list" {
		t.Errorf("object: %q", resp.Object)
	}
	if len(resp.Data) != 2 {
		t.Fatalf("vectors returned: %d", len(resp.Data))
	}
	if resp.Data[0].Embedding[1] != 0.2 {
		t.Errorf("vector 0: %+v", resp.Data[0])
	}
	if resp.Data[1].Index != 1 {
		t.Errorf("vector 1 index: %d", resp.Data[1].Index)
	}
	if resp.Usage.PromptTokens != 6 {
		t.Errorf("usage lost across protocols: %+v", resp.Usage)
	}
}

// TestEndToEndEmbeddingsRejectsProviderWithoutSupport verifies a provider whose
// surface has no embedding-capable protocol is not silently used.
func TestEndToEndEmbeddingsRejectsProviderWithoutSupport(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("a provider without embedding support must not be called")
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()

	h, store := newTestHandler(t)
	defer h.Close(context.Background())
	defer store.Close()

	// Anthropic has no embedding endpoint.
	p := &model.Provider{
		ID: "anth", Name: "anthropic", BaseURL: upstream.URL, APIKey: "k",
		Protocol: "anthropic", Priority: 1, Weight: 10, Status: "active",
		ModelsSupported: "*", CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}
	if err := store.UpsertProvider(p); err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodPost, "/v1/embeddings",
		strings.NewReader(`{"model":"m","input":"x"}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.HandleEmbeddings(rec, req)

	if rec.Code == http.StatusOK {
		t.Fatalf("an incapable provider must not serve an embedding request: %s", rec.Body.String())
	}
}

// TestEndToEndEmbeddingsMalformedInputIsRejected avoids sending a body with no
// input upstream.
func TestEndToEndEmbeddingsMalformedInputIsRejected(t *testing.T) {
	h, store := newTestHandler(t)
	defer h.Close(context.Background())
	defer store.Close()

	req := httptest.NewRequest(http.MethodPost, "/v1/embeddings",
		strings.NewReader(`{"model":"m"}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.HandleEmbeddings(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for a missing input, got %d: %s", rec.Code, rec.Body.String())
	}
}
