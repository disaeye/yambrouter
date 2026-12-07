package proxy

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/yambrouter/yambrouter/internal/trace"
)

// TestRequestProducesCorrelatedSpans is the integration contract of tracing: a
// single client request must yield a root span plus one span per upstream
// attempt, all sharing one trace id so a waterfall can be reconstructed.
func TestRequestProducesCorrelatedSpans(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"c","object":"chat.completion","created":1,"model":"m",
			"choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],
			"usage":{"prompt_tokens":7,"completion_tokens":3}}`)
	}))
	defer upstream.Close()

	h, store := newTestHandler(t)
	defer h.Close(context.Background())
	defer store.Close()
	seedProvider(t, store, upstream, "openai")

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions",
		strings.NewReader(`{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}]}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Request-ID", "trace-me-1")
	h.HandleChatCompletions(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}

	tr := h.Traces()
	spans := tr.ByTrace("trace-me-1")
	if len(spans) < 2 {
		t.Fatalf("expected a request span and at least one attempt span, got %d", len(spans))
	}
	if spans[0].Kind != trace.KindRequest {
		t.Errorf("the root span should come first, got %s", spans[0].Kind)
	}
	if spans[0].Model != "gpt-4o" {
		t.Errorf("the root span should record the requested model, got %q", spans[0].Model)
	}

	var sawAttempt bool
	for _, s := range spans {
		if s.Kind == trace.KindAttempt {
			sawAttempt = true
			if s.Provider == "" {
				t.Error("an attempt span must name its provider")
			}
			if s.Attempt < 1 {
				t.Errorf("an attempt span must carry a 1-based number, got %d", s.Attempt)
			}
			if s.StatusCode != 200 {
				t.Errorf("attempt status should be 200, got %d", s.StatusCode)
			}
		}
		if s.TraceID != "trace-me-1" {
			t.Errorf("every span must share the trace id, got %q", s.TraceID)
		}
	}
	if !sawAttempt {
		t.Error("no attempt span was recorded")
	}
}

// TestTraceIDMatchesRequestID lets an operator correlate a span to its audit
// row from either side, which is the practical reason to reuse the id.
func TestTraceIDMatchesRequestID(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"c","object":"chat.completion","created":1,"model":"m",
			"choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],
			"usage":{"prompt_tokens":1,"completion_tokens":1}}`)
	}))
	defer upstream.Close()

	h, store := newTestHandler(t)
	defer h.Close(context.Background())
	defer store.Close()
	seedProvider(t, store, upstream, "openai")

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions",
		strings.NewReader(`{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}]}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Request-ID", "corr-42")
	h.HandleChatCompletions(rec, req)

	if got := h.Traces().ByTrace("corr-42"); len(got) == 0 {
		t.Fatal("traces must be findable by the client-supplied request id")
	}
}

// TestTracingDisabledRecordsNothing confirms the runtime switch, so an operator
// can turn tracing off without a restart.
func TestTracingDisabledRecordsNothing(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"c","object":"chat.completion","created":1,"model":"m",
			"choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],
			"usage":{"prompt_tokens":1,"completion_tokens":1}}`)
	}))
	defer upstream.Close()

	h, store := newTestHandler(t)
	defer h.Close(context.Background())
	defer store.Close()
	seedProvider(t, store, upstream, "openai")

	h.Traces().SetEnabled(false)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions",
		strings.NewReader(`{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}]}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Request-ID", "off-1")
	h.HandleChatCompletions(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("tracing must not affect request handling, got %d", rec.Code)
	}
	if got := h.Traces().ByTrace("off-1"); len(got) != 0 {
		t.Errorf("a disabled recorder must record nothing, got %d spans", len(got))
	}
	// And the span recorder reports itself as empty rather than stale.
	var st struct {
		Retained int `json:"retained"`
	}
	b, _ := json.Marshal(h.Traces().Stats())
	_ = json.Unmarshal(b, &st)
	if st.Retained != 0 {
		t.Errorf("retained should be 0, got %d", st.Retained)
	}
}
