package proxy

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/yambrouter/yambrouter/internal/llm/ir"
	"github.com/yambrouter/yambrouter/internal/model"
)

// TestEndpointsDerivedFromLegacyProtocol verifies providers saved before
// capability surfaces existed keep working: an empty surface falls back to the
// single Protocol field.
func TestEndpointsDerivedFromLegacyProtocol(t *testing.T) {
	p := model.Provider{ID: "p", Protocol: "openai"}
	eps := endpointsForProvider(p)
	if len(eps) != 1 || eps[0].Format != "openai.chat" {
		t.Fatalf("legacy derivation: %+v", eps)
	}

	// An empty protocol defaults to anthropic, matching the store default.
	p2 := model.Provider{ID: "p2"}
	eps2 := endpointsForProvider(p2)
	if len(eps2) != 1 || eps2[0].Format != "anthropic.messages" {
		t.Fatalf("default derivation: %+v", eps2)
	}
}

// TestEndpointsHonorsConfiguredSurface verifies an explicit multi-protocol
// surface is used as-is.
func TestEndpointsHonorsConfiguredSurface(t *testing.T) {
	p := model.Provider{
		ID:       "p",
		Protocol: "openai", // superseded by the explicit surface
		Endpoints: []model.Endpoint{
			{APIFormat: "anthropic.messages"},
			{APIFormat: "openai.chat", Path: "/custom/chat"},
		},
	}
	eps := endpointsForProvider(p)
	if len(eps) != 2 {
		t.Fatalf("expected both endpoints, got %+v", eps)
	}
	if eps[0].Format != "anthropic.messages" || eps[1].Format != "openai.chat" {
		t.Fatalf("order must be preserved: %+v", eps)
	}
	if eps[1].Path != "/custom/chat" {
		t.Errorf("path override lost: %+v", eps[1])
	}
}

// TestEndpointsIgnoreUnknownFormat verifies a malformed entry cannot silently
// remove the provider from routing.
func TestEndpointsIgnoreUnknownFormat(t *testing.T) {
	p := model.Provider{
		ID: "p",
		Endpoints: []model.Endpoint{
			{APIFormat: "not-a-protocol"},
			{APIFormat: "openai.chat"},
		},
	}
	eps := endpointsForProvider(p)
	if len(eps) != 1 || eps[0].Format != "openai.chat" {
		t.Fatalf("unknown formats must be skipped: %+v", eps)
	}
}

// TestPreferredFormatsForModel covers the per-model protocol override.
func TestPreferredFormatsForModel(t *testing.T) {
	p := model.Provider{
		ID: "p",
		ModelProtocols: []model.ModelProtocol{
			{Model: "claude-sonnet-4", APIFormats: []string{"anthropic.messages", "openai.chat"}},
		},
	}
	got := preferredFormatsFor(p, "claude-sonnet-4")
	if len(got) != 2 || got[0] != "anthropic.messages" {
		t.Fatalf("preference order: %+v", got)
	}
	if preferredFormatsFor(p, "other-model") != nil {
		t.Error("an unrelated model must have no override")
	}
}

// TestPreferredFormatsSkipsDisabled verifies an inactive override is ignored.
func TestPreferredFormatsSkipsDisabled(t *testing.T) {
	disabled := false
	p := model.Provider{
		ID: "p",
		ModelProtocols: []model.ModelProtocol{
			{Model: "m", APIFormats: []string{"openai.chat"}, Enabled: &disabled},
		},
	}
	if preferredFormatsFor(p, "m") != nil {
		t.Error("a disabled override must be ignored")
	}
}

// TestPreferredFormatsMatchesPatterns covers pattern support in model
// overrides. The console offers wildcards ("claude-*"), and route rules and
// the model allow-list already accept glob/regex, so an override that only
// matched exact names would silently do nothing for every wildcard entry an
// operator wrote.
func TestPreferredFormatsMatchesPatterns(t *testing.T) {
	p := model.Provider{
		ID: "p",
		ModelProtocols: []model.ModelProtocol{
			{Model: "claude-*", APIFormats: []string{"anthropic.messages"}},
		},
	}
	for _, name := range []string{"claude-3-7-sonnet", "claude-opus-4"} {
		if got := preferredFormatsFor(p, name); len(got) != 1 || got[0] != "anthropic.messages" {
			t.Errorf("claude-* should match %q, got %+v", name, got)
		}
	}
	if preferredFormatsFor(p, "gpt-4o") != nil {
		t.Error("claude-* must not match an unrelated model")
	}

	// Exact names keep working, and take precedence by declaration order.
	q := model.Provider{
		ID: "q",
		ModelProtocols: []model.ModelProtocol{
			{Model: "claude-3-7", APIFormats: []string{"openai.chat"}},
			{Model: "claude-*", APIFormats: []string{"anthropic.messages"}},
		},
	}
	if got := preferredFormatsFor(q, "claude-3-7"); len(got) != 1 || got[0] != "openai.chat" {
		t.Errorf("the first matching entry should win, got %+v", got)
	}

	// An empty pattern must match nothing: a half-filled form row should not
	// silently capture every model on the provider.
	r := model.Provider{
		ID:             "r",
		ModelProtocols: []model.ModelProtocol{{Model: "", APIFormats: []string{"openai.chat"}}},
	}
	if preferredFormatsFor(r, "anything") != nil {
		t.Error("an empty pattern must not match every model")
	}
}

// TestDualProtocolProviderPicksLossless is the capability-surface payoff: a
// provider offering both protocols receives the one that can express the
// request, even though the other is listed first.
func TestDualProtocolProviderPicksLossless(t *testing.T) {
	var hitPath string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hitPath = r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(r.URL.Path, "messages") {
			_, _ = io.WriteString(w, `{"id":"m","type":"message","role":"assistant","model":"m","content":[{"type":"text","text":"via anthropic"}],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}`)
			return
		}
		_, _ = io.WriteString(w, `{"id":"c","object":"chat.completion","created":1,"model":"m","choices":[{"index":0,"message":{"role":"assistant","content":"via openai"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`)
	}))
	defer upstream.Close()

	h, store := newTestHandler(t)
	defer h.Close(context.Background())
	defer store.Close()

	// openai.chat is listed first, but the request carries top_k and a cache
	// breakpoint, which only anthropic can express.
	p := &model.Provider{
		ID: "dual", Name: "dual", BaseURL: upstream.URL, APIKey: "k",
		Protocol: "openai", Priority: 1, Weight: 10, Status: "active",
		ModelsSupported: "*",
		Endpoints: []model.Endpoint{
			{APIFormat: "openai.chat"},
			{APIFormat: "anthropic.messages"},
		},
		CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}
	if err := store.UpsertProvider(p); err != nil {
		t.Fatal(err)
	}

	body := `{
	  "model":"claude-3-7",
	  "max_tokens":100,
	  "top_k":40,
	  "messages":[{"role":"user","content":[{"type":"text","text":"hi","cache_control":{"type":"ephemeral"}}]}]
	}`
	req := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.HandleMessages(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(hitPath, "messages") {
		t.Fatalf("loss-minimizing selection should have chosen anthropic, hit %q", hitPath)
	}
	if !strings.Contains(rec.Body.String(), "via anthropic") {
		t.Fatalf("wrong response: %s", rec.Body.String())
	}
}

// TestPerModelProtocolOverrideIsHonored verifies a configured override beats
// the loss-minimizing heuristic.
func TestPerModelProtocolOverrideIsHonored(t *testing.T) {
	var hitPath string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hitPath = r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(r.URL.Path, "messages") {
			_, _ = io.WriteString(w, `{"id":"m","type":"message","role":"assistant","model":"m","content":[{"type":"text","text":"anthropic"}],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}`)
			return
		}
		_, _ = io.WriteString(w, `{"id":"c","object":"chat.completion","created":1,"model":"m","choices":[{"index":0,"message":{"role":"assistant","content":"openai"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`)
	}))
	defer upstream.Close()

	h, store := newTestHandler(t)
	defer h.Close(context.Background())
	defer store.Close()

	p := &model.Provider{
		ID: "dual", Name: "dual", BaseURL: upstream.URL, APIKey: "k",
		Protocol: "anthropic", Priority: 1, Weight: 10, Status: "active",
		ModelsSupported: "*",
		Endpoints: []model.Endpoint{
			{APIFormat: "anthropic.messages"},
			{APIFormat: "openai.chat"},
		},
		// Force this model out as openai even though anthropic is preferred by
		// the loss heuristic.
		ModelProtocols: []model.ModelProtocol{
			{Model: "claude-3-7", APIFormats: []string{"openai.chat"}},
		},
		CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}
	if err := store.UpsertProvider(p); err != nil {
		t.Fatal(err)
	}

	body := `{"model":"claude-3-7","max_tokens":100,"top_k":40,"messages":[{"role":"user","content":"hi"}]}`
	req := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.HandleMessages(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(hitPath, "chat/completions") {
		t.Fatalf("per-model override was not honored, hit %q", hitPath)
	}
}

// TestEndpointPathOverrideIsUsed verifies a custom path reaches the upstream.
func TestEndpointPathOverrideIsUsed(t *testing.T) {
	var hitPath string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hitPath = r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"c","object":"chat.completion","created":1,"model":"m","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`)
	}))
	defer upstream.Close()

	h, store := newTestHandler(t)
	defer h.Close(context.Background())
	defer store.Close()

	p := &model.Provider{
		ID: "custom", Name: "custom", BaseURL: upstream.URL, APIKey: "k",
		Priority: 1, Weight: 10, Status: "active", ModelsSupported: "*",
		Endpoints: []model.Endpoint{
			{APIFormat: "openai.chat", Path: "/gateway/v2/chat"},
		},
		CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}
	if err := store.UpsertProvider(p); err != nil {
		t.Fatal(err)
	}

	body := `{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}]}`
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.HandleChatCompletions(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	if hitPath != "/gateway/v2/chat" {
		t.Fatalf("path override ignored, upstream saw %q", hitPath)
	}
}

// TestEndpointsRoundTripThroughStore verifies the new columns persist.
func TestEndpointsRoundTripThroughStore(t *testing.T) {
	h, store := newTestHandler(t)
	defer h.Close(context.Background())
	defer store.Close()

	p := &model.Provider{
		ID: "persist", Name: "persist", BaseURL: "https://x", APIKey: "k",
		Protocol: "openai", Priority: 1, Weight: 1, Status: "active",
		Endpoints: []model.Endpoint{
			{APIFormat: "anthropic.messages", Path: "/a"},
			{APIFormat: "openai.chat"},
		},
		ModelProtocols: []model.ModelProtocol{
			{Model: "m", APIFormats: []string{"anthropic.messages"}},
		},
		CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}
	if err := store.UpsertProvider(p); err != nil {
		t.Fatal(err)
	}

	got, err := store.GetProvider("persist")
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Endpoints) != 2 {
		t.Fatalf("endpoints not persisted: %+v", got.Endpoints)
	}
	if got.Endpoints[0].Path != "/a" {
		t.Errorf("path not persisted: %+v", got.Endpoints[0])
	}
	if len(got.ModelProtocols) != 1 || got.ModelProtocols[0].Model != "m" {
		t.Fatalf("model protocols not persisted: %+v", got.ModelProtocols)
	}

	// The JSON round trip must survive the admin API shape too.
	blob, _ := json.Marshal(got)
	if !strings.Contains(string(blob), "anthropic.messages") {
		t.Errorf("endpoints missing from JSON: %s", blob)
	}
}

// TestPreserveClientIPForwarded verifies the opt-in client address forwarding
// works, which the ProviderMeta field promised but nothing implemented.
func TestPreserveClientIPForwarded(t *testing.T) {
	var sawXFF, sawRealIP string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawXFF = r.Header.Get("X-Forwarded-For")
		sawRealIP = r.Header.Get("X-Real-IP")
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"c","object":"chat.completion","created":1,"model":"m","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`)
	}))
	defer upstream.Close()

	h, store := newTestHandler(t)
	defer h.Close(context.Background())
	defer store.Close()

	p := &model.Provider{
		ID: "xff", Name: "xff", BaseURL: upstream.URL, APIKey: "k",
		Protocol: "openai", Priority: 1, Weight: 10, Status: "active",
		ModelsSupported: "*",
		Meta:            &model.ProviderMeta{PreserveClientIP: true},
		CreatedAt:       time.Now(), UpdatedAt: time.Now(),
	}
	if err := store.UpsertProvider(p); err != nil {
		t.Fatal(err)
	}

	body := `{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}]}`
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = "203.0.113.7:54321"
	rec := httptest.NewRecorder()
	h.HandleChatCompletions(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	if sawXFF != "203.0.113.7" {
		t.Errorf("X-Forwarded-For = %q, want the client address", sawXFF)
	}
	if sawRealIP != "203.0.113.7" {
		t.Errorf("X-Real-IP = %q", sawRealIP)
	}
}

// TestClientIPNotForwardedByDefault keeps the client's topology private unless
// the operator opts in.
func TestClientIPNotForwardedByDefault(t *testing.T) {
	var sawXFF string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawXFF = r.Header.Get("X-Forwarded-For")
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"c","object":"chat.completion","created":1,"model":"m","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`)
	}))
	defer upstream.Close()

	h, store := newTestHandler(t)
	defer h.Close(context.Background())
	defer store.Close()
	seedProvider(t, store, upstream, "openai")

	body := `{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}]}`
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = "203.0.113.7:54321"
	rec := httptest.NewRecorder()
	h.HandleChatCompletions(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	if sawXFF != "" {
		t.Errorf("the client address must not be forwarded by default, got %q", sawXFF)
	}
}

// TestSessionAffinityRespectsModelSupport is the regression for a session
// pinned to a provider that cannot serve the newly requested model: the
// request used to be sent there first and fail, wasting an upstream call.
func TestSessionAffinityRespectsModelSupport(t *testing.T) {
	h, store := newTestHandler(t)
	defer h.Close(context.Background())
	defer store.Close()

	// Provider A serves only gpt-4o; provider B serves claude.
	a := &model.Provider{
		ID: "a", Name: "a", BaseURL: "https://a", APIKey: "k",
		Protocol: "openai", Priority: 1, Weight: 10, Status: "active",
		ModelsSupported: "gpt-4o", CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}
	b := &model.Provider{
		ID: "b", Name: "b", BaseURL: "https://b", APIKey: "k",
		Protocol: "anthropic", Priority: 2, Weight: 10, Status: "active",
		ModelsSupported: "claude-3-7", CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}
	if err := store.UpsertProvider(a); err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertProvider(b); err != nil {
		t.Fatal(err)
	}

	// The session is bound to A from an earlier gpt-4o turn.
	h.sessions.Bind("sess-1", "a", "gpt-4o")

	// The conversation now asks for a model A cannot serve.
	res, err := h.dispatcher.Resolve("sess-1", "claude-3-7")
	if err != nil {
		t.Fatal(err)
	}
	if res.FromSessionAffinity {
		t.Fatal("affinity must not pin a request to a provider that cannot serve the model")
	}
	if len(res.Candidates) == 0 || res.Candidates[0].ID != "b" {
		ids := make([]string, 0, len(res.Candidates))
		for _, c := range res.Candidates {
			ids = append(ids, c.ID)
		}
		t.Fatalf("expected provider b first, got %v", ids)
	}
}

// TestCostMultiplierScalesBilling verifies the multiplier actually affects what
// is charged, which the field promised but nothing implemented.
func TestCostMultiplierScalesBilling(t *testing.T) {
	h, _ := newTestHandler(t)
	defer h.Close(context.Background())

	env := ir.NewEnvelope(ir.FormatOpenAIChat, &ir.Request{})

	// No multiplier: tokens are charged one for one.
	if got := h.billableTokens(ir.Usage{InputTokens: 100, OutputTokens: 100}, env); got != 200 {
		t.Fatalf("baseline billing: %d", got)
	}

	// A 2x channel doubles the charge.
	env.MetaSet("routing.cost_multiplier", 2.0)
	if got := h.billableTokens(ir.Usage{InputTokens: 100, OutputTokens: 100}, env); got != 400 {
		t.Fatalf("2x multiplier: %d, want 400", got)
	}

	// A discount halves it.
	env.MetaSet("routing.cost_multiplier", 0.5)
	if got := h.billableTokens(ir.Usage{InputTokens: 100, OutputTokens: 100}, env); got != 100 {
		t.Fatalf("0.5x multiplier: %d, want 100", got)
	}

	// A tiny charge still rounds up to at least one token so usage is visible.
	env.MetaSet("routing.cost_multiplier", 0.001)
	if got := h.billableTokens(ir.Usage{InputTokens: 1}, env); got < 1 {
		t.Fatalf("a non-zero request must charge at least one token, got %d", got)
	}

	// Zero usage charges nothing.
	if got := h.billableTokens(ir.Usage{}, env); got != 0 {
		t.Fatalf("zero usage should charge zero, got %d", got)
	}
}
