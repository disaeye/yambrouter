package proxy

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/yambrouter/yambrouter/internal/prompt"
)

// TestPromptInjectionReachesUpstream is the integration contract of E-06: text
// configured as gateway policy must actually arrive at the upstream, not just
// be computed. Asserting on the upstream's view is the only proof, since a bug
// here would be invisible to the client.
func TestPromptInjectionReachesUpstream(t *testing.T) {
	var gotBody map[string]json.RawMessage
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &gotBody)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"c","object":"chat.completion","created":1,"model":"m",
			"choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],
			"usage":{"prompt_tokens":1,"completion_tokens":1}}`)
	}))
	defer upstream.Close()

	engine, errs := prompt.New([]prompt.Rule{
		{Name: "policy", Text: "GATEWAY-POLICY", Position: prompt.PositionSystemPrepend},
	})
	if len(errs) > 0 {
		t.Fatal(errs)
	}

	h, store := newTestHandler(t)
	h.SetPrompts(engine)
	defer h.Close(context.Background())
	defer store.Close()
	seedProvider(t, store, upstream, "openai")

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions",
		strings.NewReader(`{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}]}`))
	req.Header.Set("Content-Type", "application/json")
	h.HandleChatCompletions(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}

	blob := string(gotBody["messages"])
	if !strings.Contains(blob, "GATEWAY-POLICY") {
		t.Fatalf("the injected policy never reached the upstream: %s", blob)
	}
}

// TestPassthroughDoesNotDropInjection is the subtle failure this guards: the
// gateway replays the client's original bytes verbatim on the passthrough fast
// path, which would throw away any IR-level change. Injection must disable that
// path.
func TestPassthroughDoesNotDropInjection(t *testing.T) {
	var gotBody string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		gotBody = string(raw)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"c","object":"chat.completion","created":1,"model":"m",
			"choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],
			"usage":{"prompt_tokens":1,"completion_tokens":1}}`)
	}))
	defer upstream.Close()

	engine, _ := prompt.New([]prompt.Rule{{Name: "p", Text: "INJECTED-MARKER"}})

	h, store := newTestHandler(t)
	h.SetPrompts(engine)
	defer h.Close(context.Background())
	defer store.Close()
	// A provider that speaks the same protocol as the client is exactly when
	// passthrough would otherwise be used.
	seedProvider(t, store, upstream, "openai")

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions",
		strings.NewReader(`{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}]}`))
	req.Header.Set("Content-Type", "application/json")
	h.HandleChatCompletions(rec, req)

	if !strings.Contains(gotBody, "INJECTED-MARKER") {
		t.Fatalf("passthrough dropped the injection; upstream saw: %s", gotBody)
	}
}

// TestModelScopedRuleIsSelective: a rule aimed at one model family must not leak
// onto others, which would silently change behaviour for unrelated traffic.
func TestModelScopedRuleIsSelective(t *testing.T) {
	var bodies []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		bodies = append(bodies, string(raw))
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"c","object":"chat.completion","created":1,"model":"m",
			"choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],
			"usage":{"prompt_tokens":1,"completion_tokens":1}}`)
	}))
	defer upstream.Close()

	engine, _ := prompt.New([]prompt.Rule{
		{Name: "claude-only", Text: "CLAUDE-MARKER", Model: "claude-*"},
	})
	h, store := newTestHandler(t)
	h.SetPrompts(engine)
	defer h.Close(context.Background())
	defer store.Close()
	seedProvider(t, store, upstream, "openai")

	for _, model := range []string{"gpt-4o", "claude-3-7-sonnet"} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions",
			strings.NewReader(`{"model":"`+model+`","messages":[{"role":"user","content":"hi"}]}`))
		req.Header.Set("Content-Type", "application/json")
		h.HandleChatCompletions(rec, req)
	}

	if len(bodies) != 2 {
		t.Fatalf("expected 2 upstream calls, got %d", len(bodies))
	}
	if strings.Contains(bodies[0], "CLAUDE-MARKER") {
		t.Errorf("the claude rule leaked onto gpt-4o: %s", bodies[0])
	}
	if !strings.Contains(bodies[1], "CLAUDE-MARKER") {
		t.Errorf("the claude rule did not apply to claude: %s", bodies[1])
	}
}
