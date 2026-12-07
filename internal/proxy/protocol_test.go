package proxy

import (
	"fmt"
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

func newTestStack(t *testing.T) (*Handler, *db.Store) {
	t.Helper()
	store, err := db.NewStore(":memory:")
	if err != nil {
		t.Fatalf("store: %v", err)
	}
	sessions := session.NewStore(5 * time.Minute)
	cb := resilience.NewCircuitBreaker(3, 10*time.Second)
	dispatcher := router.NewDispatcher(store, sessions, cb)
	return NewHandler(dispatcher, sessions, cb, store, Options{}), store
}

func TestChatCompletionsToAnthropicProvider(t *testing.T) {
	// OpenAI-protocol client -> Anthropic-protocol upstream (non-streaming)
	var gotModel, gotPath string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		body, _ := io.ReadAll(r.Body)
		// extract model from anthropic request
		if i := strings.Index(string(body), `"model":"`); i >= 0 {
			rest := string(body[i+len(`"model":"`):])
			gotModel = rest[:strings.Index(rest, `"`)]
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"id":"msg_1","type":"message","role":"assistant","model":"claude-3-7","content":[{"type":"text","text":"Hi from anthropic"}],"stop_reason":"end_turn","usage":{"input_tokens":5,"output_tokens":4}}`)
	}))
	defer upstream.Close()

	handler, store := newTestStack(t)
	defer store.Close()
	p := model.Provider{ID: "prov-a", Name: "A", BaseURL: upstream.URL, APIKey: "k", Protocol: "anthropic", Priority: 1, Weight: 10, Status: "active", ModelsSupported: "*"}
	_ = store.UpsertProvider(&p)

	reqBody := `{"model":"gpt-4o","messages":[{"role":"user","content":"Hello"}],"max_tokens":50}`
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(reqBody))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.HandleChatCompletions(rec, req)

	resp := rec.Result()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		t.Fatalf("status %d: %s", resp.StatusCode, body)
	}
	if gotPath != "/v1/messages" {
		t.Fatalf("upstream path: %s", gotPath)
	}
	if gotModel != "gpt-4o" {
		t.Fatalf("model not forwarded: %s", gotModel)
	}
	// response must be OpenAI-shaped
	if !strings.Contains(string(body), `"object":"chat.completion"`) {
		t.Fatalf("not openai response: %s", body)
	}
	if !strings.Contains(string(body), "Hi from anthropic") {
		t.Fatalf("content missing: %s", body)
	}
	if !strings.Contains(string(body), `"total_tokens":9`) {
		t.Fatalf("usage missing: %s", body)
	}
}

func TestMessagesToOpenAIProviderStreaming(t *testing.T) {
	// Anthropic-protocol client -> OpenAI-protocol upstream (streaming SSE converted back to Anthropic SSE)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			t.Errorf("upstream path: %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"id\":\"chatcmpl-1\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"\"},\"finish_reason\":null}]}\n\n")
		fmt.Fprint(w, "data: {\"id\":\"chatcmpl-1\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"Hey\"},\"finish_reason\":null}]}\n\n")
		fmt.Fprint(w, "data: {\"id\":\"chatcmpl-1\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":3,\"completion_tokens\":1}}\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer upstream.Close()

	handler, store := newTestStack(t)
	defer store.Close()
	p := model.Provider{ID: "prov-o", Name: "O", BaseURL: upstream.URL, APIKey: "k", Protocol: "openai", Priority: 1, Weight: 10, Status: "active", ModelsSupported: "*"}
	_ = store.UpsertProvider(&p)

	reqBody := `{"model":"claude-3-7-sonnet-20250219","stream":true,"messages":[{"role":"user","content":"Hello"}]}`
	req := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(reqBody))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.HandleMessages(rec, req)

	resp := rec.Result()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		t.Fatalf("status %d: %s", resp.StatusCode, body)
	}
	s := string(body)
	if !strings.Contains(s, "event: message_start") || !strings.Contains(s, "event: message_stop") {
		t.Fatalf("missing anthropic events: %s", s)
	}
	if !strings.Contains(s, `"text":"Hey"`) {
		t.Fatalf("missing delta: %s", s)
	}
	if !strings.Contains(s, `"stop_reason":"end_turn"`) {
		t.Fatalf("missing stop: %s", s)
	}
}

func TestCountTokensPassthrough(t *testing.T) {
	var gotPath string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"input_tokens":42}`)
	}))
	defer upstream.Close()

	handler, store := newTestStack(t)
	defer store.Close()
	p := model.Provider{ID: "prov-c", Name: "C", BaseURL: upstream.URL, APIKey: "k", Protocol: "anthropic", Priority: 1, Weight: 10, Status: "active", ModelsSupported: "*"}
	_ = store.UpsertProvider(&p)

	req := httptest.NewRequest(http.MethodPost, "/v1/messages/count_tokens", strings.NewReader(`{"model":"claude-3-7","messages":[{"role":"user","content":"hi"}]}`))
	rec := httptest.NewRecorder()
	handler.HandleCountTokens(rec, req)

	if gotPath != "/v1/messages/count_tokens" {
		t.Fatalf("path: %s", gotPath)
	}
	body, _ := io.ReadAll(rec.Result().Body)
	if !strings.Contains(string(body), "42") {
		t.Fatalf("body: %s", body)
	}
}

func TestCountTokensEstimateFallback(t *testing.T) {
	handler, store := newTestStack(t)
	defer store.Close()
	// openai-protocol provider: no count_tokens upstream, expect local estimate
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("upstream should not be called for openai provider")
	}))
	defer upstream.Close()
	p := model.Provider{ID: "prov-o2", Name: "O2", BaseURL: upstream.URL, APIKey: "k", Protocol: "openai", Priority: 1, Weight: 10, Status: "active", ModelsSupported: "*"}
	_ = store.UpsertProvider(&p)

	req := httptest.NewRequest(http.MethodPost, "/v1/messages/count_tokens", strings.NewReader(`{"model":"m","messages":[{"role":"user","content":"hello world this is a test"}]}`))
	rec := httptest.NewRecorder()
	handler.HandleCountTokens(rec, req)

	body, _ := io.ReadAll(rec.Result().Body)
	if !strings.Contains(string(body), "input_tokens") {
		t.Fatalf("body: %s", body)
	}
}

func TestCrossProtocolFallback(t *testing.T) {
	// Primary anthropic provider fails; openai backup succeeds with non-streaming
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(429)
		fmt.Fprint(w, `{"error":"rate limited"}`)
	}))
	defer primary.Close()
	backup := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"id":"chatcmpl-x","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"From OpenAI"},"finish_reason":"stop"}],"usage":{"prompt_tokens":2,"completion_tokens":3}}`)
	}))
	defer backup.Close()

	handler, store := newTestStack(t)
	defer store.Close()
	p1 := model.Provider{ID: "p1", Name: "P1", BaseURL: primary.URL, APIKey: "k", Protocol: "anthropic", Priority: 1, Weight: 10, Status: "active", ModelsSupported: "*"}
	p2 := model.Provider{ID: "p2", Name: "P2", BaseURL: backup.URL, APIKey: "k", Protocol: "openai", Priority: 2, Weight: 10, Status: "active", ModelsSupported: "*"}
	_ = store.UpsertProvider(&p1)
	_ = store.UpsertProvider(&p2)

	reqBody := `{"model":"claude-3-7-sonnet-20250219","messages":[{"role":"user","content":"Hi"}]}`
	req := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(reqBody))
	rec := httptest.NewRecorder()
	handler.HandleMessages(rec, req)

	resp := rec.Result()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		t.Fatalf("status %d: %s", resp.StatusCode, body)
	}
	// anthropic-shaped response from openai upstream
	if !strings.Contains(string(body), `"type":"message"`) {
		t.Fatalf("not anthropic response: %s", body)
	}
	if !strings.Contains(string(body), "From OpenAI") {
		t.Fatalf("content missing: %s", body)
	}
}

func TestOpenAIPassthroughSSEUsage(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"Hello\"}}]}\n\n")
		flusher.Flush()
		fmt.Fprint(w, "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":12,\"completion_tokens\":8}}\n\n")
		flusher.Flush()
		fmt.Fprint(w, "data: [DONE]\n\n")
		flusher.Flush()
	}))
	defer upstream.Close()

	handler, store := newTestStack(t)
	defer store.Close()
	p := model.Provider{ID: "p-openai", Name: "OpenAI", BaseURL: upstream.URL, APIKey: "k", Protocol: "openai", Priority: 1, Weight: 10, Status: "active", ModelsSupported: "*"}
	_ = store.UpsertProvider(&p)

	reqBody := `{"model":"gpt-4o","stream":true,"messages":[{"role":"user","content":"Hi"}]}`
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(reqBody))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.HandleChatCompletions(rec, req)

	resp := rec.Result()
	if resp.StatusCode != 200 {
		t.Fatalf("status %d", resp.StatusCode)
	}
	if resp.Header.Get("X-Accel-Buffering") != "no" {
		t.Fatalf("expected X-Accel-Buffering: no, got %q", resp.Header.Get("X-Accel-Buffering"))
	}
}
