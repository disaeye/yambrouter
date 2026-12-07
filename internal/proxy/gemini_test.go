package proxy

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/yambrouter/yambrouter/internal/db"
	"github.com/yambrouter/yambrouter/internal/model"
	"github.com/yambrouter/yambrouter/internal/resilience"
	"github.com/yambrouter/yambrouter/internal/router"
	"github.com/yambrouter/yambrouter/internal/session"
)

func TestProxy_GeminiUpstreamRoundtrip(t *testing.T) {
	geminiServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"candidates": []map[string]interface{}{
				{
					"content": map[string]interface{}{
						"role": "model",
						"parts": []map[string]interface{}{
							{"text": "Hello from Gemini Native!"},
						},
					},
					"finishReason": "STOP",
					"index":        0,
				},
			},
			"usageMetadata": map[string]interface{}{
				"promptTokenCount":     15,
				"candidatesTokenCount": 25,
				"totalTokenCount":      40,
			},
		})
	}))
	defer geminiServer.Close()

	store, err := db.NewStore(":memory:")
	if err != nil {
		t.Fatalf("store: %v", err)
	}
	defer store.Close()

	p := model.Provider{
		ID:              "gemini-1",
		Name:            "Google Gemini Native",
		Protocol:        model.ProtoGemini,
		BaseURL:         geminiServer.URL,
		APIKey:          "test-key",
		Status:          "active",
		ModelsSupported: "gemini-2.5-flash",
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

	reqBody := `{"model":"gemini-2.5-flash","messages":[{"role":"user","content":"hello"}]}`
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader([]byte(reqBody)))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	h.HandleChatCompletions(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}

	var resp map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	choices, ok := resp["choices"].([]interface{})
	if !ok || len(choices) == 0 {
		t.Fatalf("expected non-empty choices, got: %v", resp)
	}
	msg := choices[0].(map[string]interface{})["message"].(map[string]interface{})
	if msg["content"] != "Hello from Gemini Native!" {
		t.Fatalf("content = %v, want Hello from Gemini Native!", msg["content"])
	}
}
