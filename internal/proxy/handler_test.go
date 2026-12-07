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

func TestSessionAffinityAndFallback(t *testing.T) {
	// 1. Mock Upstream Provider A (Primary, fails with 429)
	var p1Calls int
	mockP1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p1Calls++
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error": "rate limit exceeded"}`))
	}))
	defer mockP1.Close()

	// 2. Mock Upstream Provider B (Backup, succeeds with SSE response)
	var p2Calls int
	mockP2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p2Calls++
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":100,\"output_tokens\":20,\"cache_read_input_tokens\":80}}}\n\n"))
		_, _ = w.Write([]byte("event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"delta\":{\"text\":\"Hello from backup!\"}}\n\n"))
		_, _ = w.Write([]byte("event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"))
	}))
	defer mockP2.Close()

	// 3. Initialize in-memory SQLite store
	store, err := db.NewStore(":memory:")
	if err != nil {
		t.Fatalf("Failed to initialize SQLite store: %v", err)
	}
	defer store.Close()

	// Seed Providers
	p1 := model.Provider{
		ID:        "provider-p1",
		Name:      "Mock Primary",
		BaseURL:   mockP1.URL,
		APIKey:    "test-key-p1",
		Protocol:  "anthropic",
		Priority:  1,
		Weight:    10,
		Status:    "active",
		CreatedAt: time.Now(),
		UpdatedAt: time.Now(),
	}
	p2 := model.Provider{
		ID:        "provider-p2",
		Name:      "Mock Backup",
		BaseURL:   mockP2.URL,
		APIKey:    "test-key-p2",
		Protocol:  "anthropic",
		Priority:  2,
		Weight:    10,
		Status:    "active",
		CreatedAt: time.Now(),
		UpdatedAt: time.Now(),
	}
	_ = store.UpsertProvider(&p1)
	_ = store.UpsertProvider(&p2)

	sessionStore := session.NewStore(5 * time.Minute)
	cb := resilience.NewCircuitBreaker(3, 10*time.Second)
	dispatcher := router.NewDispatcher(store, sessionStore, cb)
	handler := NewHandler(dispatcher, sessionStore, cb, store, Options{})

	// 4. Send Claude Code request with Session ID
	reqBody := `{"model":"claude-3-7-sonnet-20250219","stream":true,"messages":[{"role":"user","content":"Hello Claude"}]}`
	req := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(reqBody))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Session-ID", "sess_claude_code_test_123")

	rec := httptest.NewRecorder()
	handler.HandleMessages(rec, req)
	resp := rec.Result()
	body, _ := io.ReadAll(resp.Body)

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("Expected 200 OK, got %d: %s", resp.StatusCode, string(body))
	}

	if !strings.Contains(string(body), "Hello from backup!") {
		t.Fatalf("Expected backup stream response, got: %s", string(body))
	}

	if p1Calls == 0 || p2Calls == 0 {
		t.Fatalf("Expected both P1 (failed) and P2 (fallback) to be called. p1=%d, p2=%d", p1Calls, p2Calls)
	}

	// 5. Verify Session Affinity has rebounded to provider-p2
	boundProvider, exists := sessionStore.Get("sess_claude_code_test_123")
	if !exists || boundProvider != "provider-p2" {
		t.Fatalf("Expected session to be rebound to provider-p2, got %s (exists=%v)", boundProvider, exists)
	}

	// 6. Verify Decision Log was recorded
	time.Sleep(100 * time.Millisecond)
	logs, _, err := store.ListDecisionLogs(db.DecisionLogFilter{}, 10, 0)
	if err != nil || len(logs) == 0 {
		t.Fatalf("Expected decision log to be saved, err: %v, count: %d", err, len(logs))
	}

	logEntry := logs[0]
	if logEntry.FinalProviderID != "provider-p2" {
		t.Fatalf("Expected log final provider to be provider-p2, got %s", logEntry.FinalProviderID)
	}

	fmt.Printf("✅ Decision Chain Verified: %+v\n", logEntry.DecisionChain)
}
