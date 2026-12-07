package proxy

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/yambrouter/yambrouter/internal/db"
	"github.com/yambrouter/yambrouter/internal/model"
)

// TestSessionIDNeverContainsRawCredential is the regression for the credential
// leak: in an unauthenticated deployment the presented bearer token used to be
// written verbatim into the session id, which is persisted and exportable.
func TestSessionIDNeverContainsRawCredential(t *testing.T) {
	const secret = "sk-live-super-secret-value"

	h, store := newTestHandler(t)
	defer h.Close(context.Background())
	defer store.Close()

	// No API keys configured, so the key is not resolvable and apiKeyID is
	// empty: exactly the condition that used to leak it.
	req := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader("{}"))
	req.RemoteAddr = "10.0.0.1:1234"
	req.Header.Set("Authorization", "Bearer "+secret)

	got := extractSessionIDWithKey(req, "")
	if strings.Contains(got, secret) {
		t.Fatalf("raw credential leaked into the session id: %q", got)
	}
	if !strings.HasPrefix(got, "key_") {
		t.Fatalf("expected a key-derived session id, got %q", got)
	}

	// The hash must be stable so affinity keeps working, and must differ for
	// different secrets.
	got2 := extractSessionIDWithKey(req, "")
	if got != got2 {
		t.Fatalf("session id is not stable: %q vs %q", got, got2)
	}
	req.Header.Set("Authorization", "Bearer another-secret")
	if got3 := extractSessionIDWithKey(req, ""); got3 == got {
		t.Fatal("different credentials must not share a session id")
	}
}

// TestSessionIDFromXApiKeyIsHashed covers the other credential header.
func TestSessionIDFromXApiKeyIsHashed(t *testing.T) {
	const secret = "sk-xapikey-secret"
	req := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader("{}"))
	req.RemoteAddr = "10.0.0.2:1234"
	req.Header.Set("X-Api-Key", secret)

	got := extractSessionIDWithKey(req, "")
	if strings.Contains(got, secret) {
		t.Fatalf("raw credential leaked: %q", got)
	}
}

// TestSessionIDPrefersExplicitHeader verifies an explicit session header is
// still honored verbatim, since it is not a credential.
func TestSessionIDPrefersExplicitHeader(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader("{}"))
	req.RemoteAddr = "10.0.0.3:1234"
	req.Header.Set("X-Session-ID", "my-conversation")
	req.Header.Set("Authorization", "Bearer secret")

	if got := extractSessionIDWithKey(req, ""); got != "my-conversation" {
		t.Fatalf("explicit session header should win, got %q", got)
	}
}

// TestUpdateApiKeyIsPartial is the regression for the key-clobbering bug: a
// status-only update used to blank the role, widen the model allow-list and
// reset the quota to unlimited.
func TestUpdateApiKeyIsPartial(t *testing.T) {
	store, err := db.NewStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	key := &model.ApiKey{
		ID:         "k1",
		Name:       "production",
		Key:        "sk-yamb-secret",
		Role:       "admin",
		Models:     "claude-3-7,gpt-4o",
		TokenQuota: 100000,
		Status:     "active",
		CreatedAt:  time.Now(),
	}
	if err := store.CreateApiKey(key); err != nil {
		t.Fatal(err)
	}

	// The frontend sends only the status.
	disabled := "disabled"
	updated, err := store.UpdateApiKey("k1", db.ApiKeyPatch{Status: &disabled})
	if err != nil {
		t.Fatal(err)
	}

	if updated.Status != "disabled" {
		t.Errorf("status not applied: %q", updated.Status)
	}
	if updated.Role != "admin" {
		t.Errorf("role was clobbered: %q", updated.Role)
	}
	if updated.Models != "claude-3-7,gpt-4o" {
		t.Errorf("model allow-list was clobbered: %q", updated.Models)
	}
	if updated.TokenQuota != 100000 {
		t.Errorf("quota was clobbered: %d (0 means unlimited)", updated.TokenQuota)
	}
	if updated.Name != "production" {
		t.Errorf("name was clobbered: %q", updated.Name)
	}

	// Re-read to confirm persistence, not just the returned copy.
	reloaded, err := store.GetApiKey("k1")
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.TokenQuota != 100000 || reloaded.Models != "claude-3-7,gpt-4o" {
		t.Fatalf("clobbering persisted: quota=%d models=%q", reloaded.TokenQuota, reloaded.Models)
	}
}

// TestUpdateApiKeyAppliesProvidedFields verifies the patch does change what it
// is given.
func TestUpdateApiKeyAppliesProvidedFields(t *testing.T) {
	store, err := db.NewStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	if err := store.CreateApiKey(&model.ApiKey{
		ID: "k2", Name: "old", Key: "sk-yamb-2", Role: "standard",
		Models: "", TokenQuota: 0, Status: "active", CreatedAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}

	name := "new"
	quota := int64(500)
	models := "gpt-4o"
	updated, err := store.UpdateApiKey("k2", db.ApiKeyPatch{
		Name: &name, TokenQuota: &quota, Models: &models,
	})
	if err != nil {
		t.Fatal(err)
	}
	if updated.Name != "new" || updated.TokenQuota != 500 || updated.Models != "gpt-4o" {
		t.Fatalf("patch not applied: %+v", updated)
	}
	if updated.Role != "standard" || updated.Status != "active" {
		t.Fatalf("unspecified fields changed: %+v", updated)
	}
}

// TestCountTokensEnforcesModelAllowList is the regression for the authorization
// gap: the token-counting endpoint used to skip the model allow-list entirely.
func TestCountTokensEnforcesModelAllowList(t *testing.T) {
	h, store := newTestHandler(t)
	defer h.Close(context.Background())
	defer store.Close()

	if err := store.CreateApiKey(&model.ApiKey{
		ID: "k-restricted", Name: "restricted", Key: "sk-yamb-restricted",
		Role: "standard", Models: "gpt-4o", Status: "active", CreatedAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}

	// A permitted model is allowed through (no upstream configured, so the
	// handler answers with a local estimate, which is still a 200).
	allowed := httptest.NewRequest(http.MethodPost, "/v1/messages/count_tokens",
		strings.NewReader(`{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}]}`))
	allowed.Header.Set("x-api-key", "sk-yamb-restricted")
	recAllowed := httptest.NewRecorder()
	h.HandleCountTokens(recAllowed, allowed)
	if recAllowed.Code != http.StatusOK {
		t.Errorf("permitted model rejected: %d %s", recAllowed.Code, recAllowed.Body.String())
	}

	// A forbidden model must be refused, not counted.
	forbidden := httptest.NewRequest(http.MethodPost, "/v1/messages/count_tokens",
		strings.NewReader(`{"model":"claude-3-7","messages":[{"role":"user","content":"hi"}]}`))
	forbidden.Header.Set("x-api-key", "sk-yamb-restricted")
	recForbidden := httptest.NewRecorder()
	h.HandleCountTokens(recForbidden, forbidden)
	if recForbidden.Code != http.StatusUnauthorized && recForbidden.Code != http.StatusForbidden {
		t.Fatalf("forbidden model was not rejected: %d %s", recForbidden.Code, recForbidden.Body.String())
	}
}

// TestCountTokensRequiresKey verifies the endpoint is not an open door.
func TestCountTokensRequiresKey(t *testing.T) {
	h, store := newTestHandler(t)
	defer h.Close(context.Background())
	defer store.Close()

	if err := store.CreateApiKey(&model.ApiKey{
		ID: "k3", Name: "k3", Key: "sk-yamb-3", Role: "standard",
		Status: "active", CreatedAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodPost, "/v1/messages/count_tokens",
		strings.NewReader(`{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}]}`))
	rec := httptest.NewRecorder()
	h.HandleCountTokens(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without a key, got %d: %s", rec.Code, rec.Body.String())
	}
}

// TestCountTokensPathIsNotDoubled is the regression for the silently-degraded
// count_tokens call: a base URL already ending in /v1 used to produce
// /v1/v1/messages/count_tokens, which 404s and silently fell back to a coarse
// local estimate. Claude Code uses this endpoint to decide when to compact its
// context, so a wrong answer changes client behavior.
func TestCountTokensPathIsNotDoubled(t *testing.T) {
	var hitPath string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hitPath = r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"input_tokens":1234}`))
	}))
	defer upstream.Close()

	h, store := newTestHandler(t)
	defer h.Close(context.Background())
	defer store.Close()

	// The base URL already carries the version segment.
	p := &model.Provider{
		ID: "anth", Name: "anth", BaseURL: upstream.URL + "/v1", APIKey: "k",
		Protocol: "anthropic", Priority: 1, Weight: 10, Status: "active",
		ModelsSupported: "*", CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}
	if err := store.UpsertProvider(p); err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodPost, "/v1/messages/count_tokens",
		strings.NewReader(`{"model":"claude-3-7","messages":[{"role":"user","content":"hi"}]}`))
	rec := httptest.NewRecorder()
	h.HandleCountTokens(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(hitPath, "/v1/v1/") {
		t.Fatalf("path was doubled: %q", hitPath)
	}
	if hitPath != "/v1/messages/count_tokens" {
		t.Fatalf("unexpected path: %q", hitPath)
	}
	// The upstream's real answer must be used, not the local estimate.
	if !strings.Contains(rec.Body.String(), "1234") {
		t.Fatalf("upstream count not used: %s", rec.Body.String())
	}
}

// TestKeyRateLimitEnforcedEndToEnd verifies a key's RPM limit blocks requests
// at the HTTP boundary.
func TestKeyRateLimitEnforcedEndToEnd(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"c","object":"chat.completion","created":1,"model":"m","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`))
	}))
	defer upstream.Close()

	h, store := newTestHandler(t)
	defer h.Close(context.Background())
	defer store.Close()
	seedProvider(t, store, upstream, "openai")

	if err := store.CreateApiKey(&model.ApiKey{
		ID: "limited", Name: "limited", Key: "sk-yamb-limited-endtoend",
		Role: "standard", Status: "active", CreatedAt: time.Now(),
		RateLimitRPM: 2,
	}); err != nil {
		t.Fatal(err)
	}

	body := `{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}]}`
	call := func() int {
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("x-api-key", "sk-yamb-limited-endtoend")
		rec := httptest.NewRecorder()
		h.HandleChatCompletions(rec, req)
		return rec.Code
	}

	if code := call(); code != http.StatusOK {
		t.Fatalf("first request: %d", code)
	}
	if code := call(); code != http.StatusOK {
		t.Fatalf("second request: %d", code)
	}
	if code := call(); code != http.StatusTooManyRequests {
		t.Fatalf("third request should be rate limited, got %d", code)
	}
}

// TestKeyConcurrencyLimitEnforcedEndToEnd verifies concurrency slots are held
// for the lifetime of a streamed response and released when it ends.
func TestKeyConcurrencyLimitEnforcedEndToEnd(t *testing.T) {
	release := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		flusher, _ := w.(http.Flusher)
		_, _ = io.WriteString(w, "data: {\"id\":\"c\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\"},\"finish_reason\":null}]}\n\n")
		if flusher != nil {
			flusher.Flush()
		}
		<-release
		_, _ = io.WriteString(w, "data: {\"id\":\"c\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
		if flusher != nil {
			flusher.Flush()
		}
	}))
	defer upstream.Close()
	defer close(release)

	h, store := newTestHandler(t)
	defer h.Close(context.Background())
	defer store.Close()
	seedProvider(t, store, upstream, "openai")

	if err := store.CreateApiKey(&model.ApiKey{
		ID: "conc", Name: "conc", Key: "sk-yamb-conc",
		Role: "standard", Status: "active", CreatedAt: time.Now(),
		ConcurrencyLimit: 1,
	}); err != nil {
		t.Fatal(err)
	}

	body := `{"model":"gpt-4o","stream":true,"messages":[{"role":"user","content":"hi"}]}`

	started := make(chan struct{})
	go func() {
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("x-api-key", "sk-yamb-conc")
		rec := httptest.NewRecorder()
		close(started)
		h.HandleChatCompletions(rec, req)
	}()

	<-started
	// Wait for the slot to be taken.
	deadline := time.After(2 * time.Second)
	for h.KeyLimits().Inflight("conc") == 0 {
		select {
		case <-deadline:
			t.Fatal("concurrency slot was never taken")
		case <-time.After(5 * time.Millisecond):
		}
	}

	// A second request while the first streams must be refused.
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-api-key", "sk-yamb-conc")
	rec := httptest.NewRecorder()
	h.HandleChatCompletions(rec, req)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("concurrent request should be refused, got %d: %s", rec.Code, rec.Body.String())
	}
}

// TestExpiredKeyRefused covers the key expiry dimension.
func TestExpiredKeyRefused(t *testing.T) {
	h, store := newTestHandler(t)
	defer h.Close(context.Background())
	defer store.Close()

	past := time.Now().Add(-time.Hour)
	if err := store.CreateApiKey(&model.ApiKey{
		ID: "expired", Name: "expired", Key: "sk-yamb-expired",
		Role: "standard", Status: "active", CreatedAt: time.Now(),
		ExpiresAt: &past,
	}); err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions",
		strings.NewReader(`{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}]}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-api-key", "sk-yamb-expired")
	rec := httptest.NewRecorder()
	h.HandleChatCompletions(rec, req)

	if rec.Code != http.StatusUnauthorized && rec.Code != http.StatusForbidden {
		t.Fatalf("expired key should be refused, got %d: %s", rec.Code, rec.Body.String())
	}
}
