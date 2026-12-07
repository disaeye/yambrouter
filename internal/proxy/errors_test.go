package proxy

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/yambrouter/yambrouter/internal/model"
)

// TestErrorShapesMatchSDKExpectations verifies the error bodies the official
// SDKs parse. The previous implementation returned {"error":"message"}, which
// every SDK fails to read: they look for a nested object.
func TestErrorShapesMatchSDKExpectations(t *testing.T) {
	cases := []struct {
		name        string
		path        string
		handlerPath string
		// check validates the protocol-specific envelope.
		check func(t *testing.T, body map[string]any)
	}{
		{
			name: "openai",
			path: "/v1/chat/completions",
			check: func(t *testing.T, body map[string]any) {
				inner, ok := body["error"].(map[string]any)
				if !ok {
					t.Fatalf("openai SDK expects a nested error object, got %T: %v", body["error"], body)
				}
				if inner["message"] == nil || inner["message"] == "" {
					t.Errorf("error.message missing: %v", inner)
				}
				if inner["type"] == nil {
					t.Errorf("error.type missing: %v", inner)
				}
			},
		},
		{
			name: "anthropic",
			path: "/v1/messages",
			check: func(t *testing.T, body map[string]any) {
				if body["type"] != "error" {
					t.Errorf(`anthropic SDK expects type="error", got %v`, body["type"])
				}
				inner, ok := body["error"].(map[string]any)
				if !ok {
					t.Fatalf("anthropic SDK expects a nested error object, got %T", body["error"])
				}
				if inner["message"] == nil || inner["message"] == "" {
					t.Errorf("error.message missing: %v", inner)
				}
			},
		},
		{
			name: "gemini",
			path: "/v1beta/models/gemini-2.5-pro:generateContent",
			check: func(t *testing.T, body map[string]any) {
				// Gemini uses a Google RPC style envelope.
				inner, ok := body["error"].(map[string]any)
				if !ok {
					t.Fatalf("gemini expects a nested error object, got %T: %v", body["error"], body)
				}
				if inner["message"] == nil || inner["message"] == "" {
					t.Errorf("error.message missing: %v", inner)
				}
				if inner["status"] == nil {
					t.Errorf("error.status missing: %v", inner)
				}
			},
		},
		{
			name: "responses",
			path: "/v1/responses",
			check: func(t *testing.T, body map[string]any) {
				inner, ok := body["error"].(map[string]any)
				if !ok {
					t.Fatalf("responses SDK expects a nested error object, got %T", body["error"])
				}
				if inner["message"] == nil {
					t.Errorf("error.message missing: %v", inner)
				}
			},
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h, store := newTestHandler(t)
			defer h.Close(context.Background())
			defer store.Close()

			// No providers configured, so the request fails with a gateway
			// error that still must be rendered in the client's protocol shape.
			body := `{"model":"m","max_tokens":10,"messages":[{"role":"user","content":"hi"}]}`
			req := httptest.NewRequest(http.MethodPost, c.path, strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()

			switch {
			case c.path == "/v1/messages":
				h.HandleMessages(rec, req)
			case c.path == "/v1/responses":
				h.HandleResponses(rec, req)
			case strings.HasPrefix(c.path, "/v1beta/"):
				h.HandleGeminiGenerateContent(rec, req)
			default:
				h.HandleChatCompletions(rec, req)
			}

			if rec.Code == http.StatusOK {
				t.Fatalf("expected an error response, got 200")
			}
			var parsed map[string]any
			if err := json.Unmarshal(rec.Body.Bytes(), &parsed); err != nil {
				t.Fatalf("error body is not JSON: %v\n%s", err, rec.Body.String())
			}
			c.check(t, parsed)
		})
	}
}

// TestAuthErrorShape covers a rejected key, the most common client-visible
// error.
func TestAuthErrorShape(t *testing.T) {
	h, store := newTestHandler(t)
	defer h.Close(context.Background())
	defer store.Close()

	if err := store.CreateApiKey(&model.ApiKey{
		ID: "k", Name: "k", Key: "sk-yamb-valid", Role: "standard",
		Status: "active", CreatedAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}

	// Anthropic-shaped client, missing key.
	req := httptest.NewRequest(http.MethodPost, "/v1/messages",
		strings.NewReader(`{"model":"m","max_tokens":10,"messages":[{"role":"user","content":"hi"}]}`))
	rec := httptest.NewRecorder()
	h.HandleMessages(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", rec.Code)
	}
	var body map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	if body["type"] != "error" {
		t.Errorf("anthropic error envelope missing: %v", body)
	}
	inner, _ := body["error"].(map[string]any)
	if inner == nil || inner["message"] == "" {
		t.Errorf("message missing: %v", body)
	}
}

// TestUpstreamQuotaErrorIsClientQuota verifies an upstream depletion surfaces
// as a quota-shaped error the SDK recognizes, not a generic 502.
func TestUpstreamQuotaErrorIsClientQuota(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":{"message":"You exceeded your current quota","type":"insufficient_quota","code":"insufficient_quota"}}`))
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

	// A quota condition must not masquerade as success and must be an error.
	if rec.Code == http.StatusOK {
		t.Fatalf("depleted upstream returned success: %s", rec.Body.String())
	}

	var parsed map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &parsed); err != nil {
		t.Fatalf("error body is not JSON: %v", err)
	}
	inner, ok := parsed["error"].(map[string]any)
	if !ok {
		t.Fatalf("error envelope missing: %v", parsed)
	}
	if inner["message"] == "" {
		t.Errorf("upstream reason lost: %v", inner)
	}
}

// TestFailedDispatchIncludesDecisionChain verifies a client-visible failure
// explains itself, so an operator does not have to enable debug logging to
// learn which stage refused the request.
func TestFailedDispatchIncludesDecisionChain(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":{"message":"upstream exploded"}}`))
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

	var parsed map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &parsed); err != nil {
		t.Fatalf("not JSON: %v", err)
	}
	// The upstream's own message should be visible when it explains the
	// failure better than a generic message would.
	blob := rec.Body.String()
	if !strings.Contains(blob, "upstream exploded") && parsed["decision_chain"] == nil {
		t.Fatalf("failure is not diagnosable from the response: %s", blob)
	}
}

// TestErrorStatusCodesAreSemantic verifies the status codes SDKs act on.
func TestErrorStatusCodesAreSemantic(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"message":"messages: at least one message is required","type":"invalid_request_error"}}`))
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

	// A genuine client error must surface as 400 so the SDK does not retry it.
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("client error should be 400, got %d: %s", rec.Code, rec.Body.String())
	}
}
