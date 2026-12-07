package proxy

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yambrouter/yambrouter/internal/db"
	"github.com/yambrouter/yambrouter/internal/model"
)

// sseOpenAIStream is a well-formed OpenAI-shaped SSE response with usage, used
// by the streaming lifecycle tests.
const sseOpenAIStream = `data: {"id":"c","object":"chat.completion.chunk","created":1,"model":"gpt-4o","choices":[{"index":0,"delta":{"role":"assistant"},"finish_reason":null}]}
data: {"id":"c","choices":[{"index":0,"delta":{"content":"Hello"},"finish_reason":null}]}
data: {"id":"c","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}
data: {"id":"c","choices":[],"usage":{"prompt_tokens":42,"completion_tokens":17,"total_tokens":59}}
data: [DONE]

`

// seedProviderWithConcurrency registers a provider capped at the given number
// of simultaneous in-flight requests.
func seedProviderWithConcurrency(t *testing.T, store *db.Store, upstream *httptest.Server, protocol string, limit int) {
	t.Helper()
	p := &model.Provider{
		ID:               "p-concurrency",
		Name:             "upstream-concurrency",
		BaseURL:          upstream.URL,
		APIKey:           "k",
		Protocol:         protocol,
		Priority:         1,
		Weight:           10,
		Status:           "active",
		ModelsSupported:  "*",
		ConcurrencyLimit: limit,
		CreatedAt:        time.Now(),
		UpdatedAt:        time.Now(),
	}
	if err := store.UpsertProvider(p); err != nil {
		t.Fatalf("upsert provider: %v", err)
	}
}

// streamOnce drives one streaming request through the handler and returns the
// recorded response.
func streamOnce(t *testing.T, h *Handler, sessionID string) *httptest.ResponseRecorder {
	t.Helper()
	body := `{"model":"gpt-4o","stream":true,"messages":[{"role":"user","content":"hi"}]}`
	req := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Session-ID", sessionID)
	rec := httptest.NewRecorder()
	h.HandleMessages(rec, req)
	return rec
}

// TestStreamingRequestReleasesConcurrencySlot guards the resource-lifetime
// regression at the HTTP boundary.
//
// A streaming exchange holds its provider concurrency slot for as long as the
// client keeps reading, and the slot is given back by closing the upstream
// response body. Decoders read that body lazily and never close it, so unless
// the stream owns the close, the slot is never returned. With a limit of one,
// the second request would be refused forever: the gateway stops serving the
// provider after a single successful stream, with no error anywhere.
func TestStreamingRequestReleasesConcurrencySlot(t *testing.T) {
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
	seedProviderWithConcurrency(t, store, upstream, "openai", 1)

	for attempt := 1; attempt <= 3; attempt++ {
		rec := streamOnce(t, h, "sess-slot-"+string(rune('0'+attempt)))
		if rec.Code != http.StatusOK {
			t.Fatalf("stream %d: status %d: %s", attempt, rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "Hello") {
			t.Fatalf("stream %d: body missing content:\n%s", attempt, rec.Body.String())
		}
	}
}

// TestStreamingClientDisconnectReleasesConcurrencySlot covers the other ending
// of a stream: the client hangs up part-way through instead of reading to the
// end. The upstream body is abandoned mid-transfer, so nothing short of an
// explicit close can return the slot or the pooled connection.
func TestStreamingClientDisconnectReleasesConcurrencySlot(t *testing.T) {
	upstreamStarted := make(chan struct{})
	upstreamStartedOnce := sync.Once{}
	upstreamRelease := make(chan struct{})
	var upstreamCalls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		flusher, _ := w.(http.Flusher)
		_, _ = io.WriteString(w, `data: {"id":"c","object":"chat.completion.chunk","created":1,"model":"gpt-4o","choices":[{"index":0,"delta":{"content":"partial"},"finish_reason":null}]}`+"\n\n")
		if flusher != nil {
			flusher.Flush()
		}
		if upstreamCalls.Add(1) == 1 {
			// Only the first exchange is held open, so the gateway's transfer is
			// interrupted rather than completing normally. Later exchanges are
			// free to finish and show the slot is available again.
			upstreamStartedOnce.Do(func() { close(upstreamStarted) })
			select {
			case <-upstreamRelease:
			case <-r.Context().Done():
			}
		}
		_, _ = io.WriteString(w, `data: {"id":"c","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`+"\n\n")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer upstream.Close()

	h, store := newTestHandler(t)
	defer h.Close(context.Background())
	defer store.Close()
	seedProviderWithConcurrency(t, store, upstream, "openai", 1)

	// A real server and client, because the abort has to happen on the
	// network: httptest.NewRecorder would consume the whole response.
	front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.HandleMessages(w, r)
	}))
	defer front.Close()

	ctx, cancel := context.WithCancel(context.Background())
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, front.URL+"/v1/messages",
		strings.NewReader(`{"model":"gpt-4o","stream":true,"messages":[{"role":"user","content":"hi"}]}`))
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Session-ID", "sess-abort-1")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("first request: %v", err)
	}
	// Read one frame so the stream is genuinely in progress, then hang up.
	buf := make([]byte, 256)
	if _, err := resp.Body.Read(buf); err != nil {
		t.Fatalf("read first frame: %v", err)
	}
	<-upstreamStarted
	resp.Body.Close()
	cancel()
	close(upstreamRelease)

	// The abandoned slot must come back on its own.
	deadline := time.Now().Add(5 * time.Second)
	for {
		rec := streamOnce(t, h, "sess-abort-2")
		if rec.Code == http.StatusOK {
			if !strings.Contains(rec.Body.String(), "partial") {
				t.Fatalf("second stream body:\n%s", rec.Body.String())
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("slot never came back: status %d: %s", rec.Code, rec.Body.String())
		}
		time.Sleep(50 * time.Millisecond)
	}
}
