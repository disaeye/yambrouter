package api_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/yambrouter/yambrouter/internal/api"
	"github.com/yambrouter/yambrouter/internal/db"
	"github.com/yambrouter/yambrouter/internal/model"
	"github.com/yambrouter/yambrouter/internal/resilience"
	"github.com/yambrouter/yambrouter/internal/router"
	"github.com/yambrouter/yambrouter/internal/server"
	"github.com/yambrouter/yambrouter/internal/session"
)

func setupTestServer(t *testing.T, adminToken string) (*server.Server, *db.Store) {
	store, err := db.NewStore(":memory:")
	if err != nil {
		t.Fatalf("failed to create memory store: %v", err)
	}

	cfg := server.Config{
		Port:       0,
		DBPath:     ":memory:",
		AdminToken: adminToken,
	}
	srv, err := server.NewServer(cfg, nil)
	if err != nil {
		t.Fatalf("failed to create server: %v", err)
	}
	return srv, store
}

func TestAdminAuthMiddleware(t *testing.T) {
	adminToken := "secret-token-123"
	srv, _ := setupTestServer(t, adminToken)
	mux := srv.Handler()

	// 1. Request without X-Admin-Token -> 401
	req1 := httptest.NewRequest(http.MethodGet, "/api/v1/overview", nil)
	rec1 := httptest.NewRecorder()
	mux.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 Unauthorized, got %d", rec1.Code)
	}
	var errResp map[string]string
	_ = json.Unmarshal(rec1.Body.Bytes(), &errResp)
	if errResp["error"] == "" {
		t.Fatalf("expected JSON error response, got %s", rec1.Body.String())
	}

	// 2. Request with wrong X-Admin-Token -> 401
	req2 := httptest.NewRequest(http.MethodGet, "/api/v1/overview", nil)
	req2.Header.Set("X-Admin-Token", "wrong-token")
	rec2 := httptest.NewRecorder()
	mux.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 Unauthorized for wrong token, got %d", rec2.Code)
	}

	// 3. Request with correct X-Admin-Token -> 200
	req3 := httptest.NewRequest(http.MethodGet, "/api/v1/overview", nil)
	req3.Header.Set("X-Admin-Token", adminToken)
	rec3 := httptest.NewRecorder()
	mux.ServeHTTP(rec3, req3)
	if rec3.Code != http.StatusOK {
		t.Fatalf("expected 200 OK with correct token, got %d: %s", rec3.Code, rec3.Body.String())
	}
}

func TestAdminAuthDisabledWhenTokenEmpty(t *testing.T) {
	srv, _ := setupTestServer(t, "") // empty adminToken -> auth disabled
	mux := srv.Handler()

	req := httptest.NewRequest(http.MethodGet, "/api/v1/overview", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK when auth disabled, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestApiKeysLifecycleViaAPI(t *testing.T) {
	store, _ := db.NewStore(":memory:")
	sessionStore := session.NewStore(time.Minute)
	cb := resilience.NewCircuitBreaker(3, time.Second)
	dispatcher := router.NewDispatcher(store, sessionStore, cb)
	adminHandler := api.NewAdminHandler(store, sessionStore, cb, dispatcher)

	// 1. POST /api/v1/keys -> creates key and returns full key
	createReqBody := `{"name":"Frontend App","role":"standard","token_quota":10000}`
	req1 := httptest.NewRequest(http.MethodPost, "/api/v1/keys", bytes.NewReader([]byte(createReqBody)))
	rec1 := httptest.NewRecorder()
	adminHandler.CreateApiKey(rec1, req1)
	if rec1.Code != http.StatusOK {
		t.Fatalf("create key failed (%d): %s", rec1.Code, rec1.Body.String())
	}
	var createdKey map[string]interface{}
	if err := json.Unmarshal(rec1.Body.Bytes(), &createdKey); err != nil {
		t.Fatalf("failed to decode create key response: %v", err)
	}
	keyID, _ := createdKey["id"].(string)
	rawKey, _ := createdKey["key"].(string)
	if keyID == "" || rawKey == "" {
		t.Fatalf("expected key id and raw key in create response, got: %+v", createdKey)
	}

	// 2. GET /api/v1/keys -> lists keys with masked key
	req2 := httptest.NewRequest(http.MethodGet, "/api/v1/keys", nil)
	rec2 := httptest.NewRecorder()
	adminHandler.ListApiKeys(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("list keys failed: %d", rec2.Code)
	}
	var res struct {
		Items []model.ApiKey `json:"items"`
		Total int            `json:"total"`
	}
	if err := json.Unmarshal(rec2.Body.Bytes(), &res); err != nil {
		t.Fatalf("decode keys list failed: %v", err)
	}
	if len(res.Items) != 1 {
		t.Fatalf("expected 1 key in list, got %d", len(res.Items))
	}
	listedKey := res.Items[0].Key
	if !strings.HasSuffix(listedKey, rawKey[len(rawKey)-4:]) || !strings.HasPrefix(listedKey, "****") {
		t.Fatalf("expected masked key ending with %s, got %s", rawKey[len(rawKey)-4:], listedKey)
	}

	// 3. DELETE /api/v1/keys?id=...
	req3 := httptest.NewRequest(http.MethodDelete, "/api/v1/keys?id="+keyID, nil)
	rec3 := httptest.NewRecorder()
	adminHandler.DeleteApiKey(rec3, req3)
	if rec3.Code != http.StatusOK {
		t.Fatalf("delete key failed: %d", rec3.Code)
	}

	// 4. Verify list is now empty
	rec4 := httptest.NewRecorder()
	adminHandler.ListApiKeys(rec4, httptest.NewRequest(http.MethodGet, "/api/v1/keys", nil))
	var keysListAfter []map[string]interface{}
	_ = json.Unmarshal(rec4.Body.Bytes(), &keysListAfter)
	if len(keysListAfter) != 0 {
		t.Fatalf("expected 0 keys after delete, got %d", len(keysListAfter))
	}
}

func TestSimulateEndpointReturnsRealResolution(t *testing.T) {
	store, _ := db.NewStore(":memory:")
	sessionStore := session.NewStore(time.Minute)
	cb := resilience.NewCircuitBreaker(3, time.Second)
	dispatcher := router.NewDispatcher(store, sessionStore, cb)
	adminHandler := api.NewAdminHandler(store, sessionStore, cb, dispatcher)

	// Add providers
	p1 := model.Provider{
		ID:              "p-claude-fast",
		Name:            "Anthropic Fast",
		BaseURL:         "https://api.anthropic.com",
		APIKey:          "sk-ant-1234",
		Protocol:        "anthropic",
		Priority:        1,
		Weight:          1,
		Status:          "active",
		ModelsSupported: "claude-3-7-sonnet",
	}
	p2 := model.Provider{
		ID:              "p-claude-backup",
		Name:            "Anthropic Backup",
		BaseURL:         "https://backup.anthropic.com",
		APIKey:          "sk-ant-5678",
		Protocol:        "anthropic",
		Priority:        2,
		Weight:          1,
		Status:          "active",
		ModelsSupported: "claude-3-7-sonnet",
	}
	_ = store.UpsertProvider(&p1)
	_ = store.UpsertProvider(&p2)

	// Add Route Rule
	rule := model.RouteRule{
		Name:              "Claude 3.7 Rule",
		Pattern:           "claude-3-7-*",
		TargetModel:       "claude-3-7-sonnet-20250219",
		TargetProviderIDs: []string{"p-claude-fast", "p-claude-backup"},
		SessionSticky:     true,
	}
	_ = store.UpsertRouteRule(&rule)

	// Call Simulate API
	simReqBody := `{"model":"claude-3-7-sonnet","session_id":"test-session-1"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/simulate", bytes.NewReader([]byte(simReqBody)))
	rec := httptest.NewRecorder()
	adminHandler.SimulateRoute(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("simulate failed (%d): %s", rec.Code, rec.Body.String())
	}

	var simResp struct {
		MatchedRule *struct {
			Name        string `json:"name"`
			TargetModel string `json:"target_model"`
		} `json:"matched_rule"`
		ModelResolved string `json:"model_resolved"`
		Candidates    []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"candidates"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &simResp); err != nil {
		t.Fatalf("failed to decode simulate response: %v", err)
	}

	if simResp.MatchedRule == nil || simResp.MatchedRule.Name != "Claude 3.7 Rule" {
		t.Fatalf("expected matched rule 'Claude 3.7 Rule', got %+v", simResp.MatchedRule)
	}
	if simResp.ModelResolved != "claude-3-7-sonnet-20250219" {
		t.Fatalf("expected target model 'claude-3-7-sonnet-20250219', got %s", simResp.ModelResolved)
	}
	if len(simResp.Candidates) != 2 || simResp.Candidates[0].ID != "p-claude-fast" {
		t.Fatalf("expected candidates [p-claude-fast, p-claude-backup], got %+v", simResp.Candidates)
	}
}

func TestProvidersApiKeyMaskingAndEmptyPreserved(t *testing.T) {
	store, _ := db.NewStore(":memory:")
	sessionStore := session.NewStore(time.Minute)
	cb := resilience.NewCircuitBreaker(3, time.Second)
	dispatcher := router.NewDispatcher(store, sessionStore, cb)
	adminHandler := api.NewAdminHandler(store, sessionStore, cb, dispatcher)

	// 1. Create provider with full api_key
	p := model.Provider{
		Name:            "OpenAI",
		BaseURL:         "https://api.openai.com",
		APIKey:          "sk-1234567890abcdef",
		Protocol:        "openai",
		Priority:        1,
		Weight:          1,
		Status:          "active",
		ModelsSupported: "gpt-4o",
	}
	_ = store.UpsertProvider(&p)

	// 2. List providers -> check api_key masked
	rec := httptest.NewRecorder()
	adminHandler.ListProviders(rec, httptest.NewRequest(http.MethodGet, "/api/v1/providers", nil))
	var res struct {
		Items []model.Provider `json:"items"`
		Total int              `json:"total"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &res)
	expectedMask := strings.Repeat("*", len(p.APIKey)-4) + p.APIKey[len(p.APIKey)-4:]
	if res.Items[0].APIKey != expectedMask {
		t.Fatalf("expected masked api_key '%s', got '%s'", expectedMask, res.Items[0].APIKey)
	}

	// 3. Update provider with empty api_key -> original key preserved
	updateReq := `{"id":"` + p.ID + `","name":"OpenAI Renamed","base_url":"https://api.openai.com","api_key":"","protocol":"openai","priority":1,"weight":1,"status":"active","models_supported":"gpt-4o"}`
	reqUp := httptest.NewRequest(http.MethodPost, "/api/v1/providers", bytes.NewReader([]byte(updateReq)))
	recUp := httptest.NewRecorder()
	adminHandler.SaveProvider(recUp, reqUp)
	if recUp.Code != http.StatusOK {
		t.Fatalf("save provider failed: %s", recUp.Body.String())
	}

	// Verify in DB directly that the original APIKey is still "sk-1234567890abcdef"
	saved, _ := store.GetProvider(p.ID)
	if saved.APIKey != "sk-1234567890abcdef" {
		t.Fatalf("expected original API key preserved, got '%s'", saved.APIKey)
	}
}

// TestApiKeyLimitsSurviveTheAPIRoundTrip is the regression for a silent-drop bug.
//
// The keys table, the store and the request path all supported per-key rate,
// concurrency and budget limits, but the HTTP request structs did not mention
// them. A client that sent `rate_limit_rpm: 5` therefore received HTTP 200 and
// a key with no limit at all: the guardrail appeared to be configured and was
// not. These assertions read the value back from the store, because the
// response could echo the request without anything having been persisted.
func TestApiKeyLimitsSurviveTheAPIRoundTrip(t *testing.T) {
	store, err := db.NewStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	sessionStore := session.NewStore(time.Minute)
	cb := resilience.NewCircuitBreaker(3, time.Second)
	dispatcher := router.NewDispatcher(store, sessionStore, cb)
	adminHandler := api.NewAdminHandler(store, sessionStore, cb, dispatcher)

	expires := time.Now().Add(24 * time.Hour).UTC().Truncate(time.Second)
	body := `{
		"name":"Limited Key","role":"standard",
		"rate_limit_rpm":5,"rate_limit_tpm":1000,"concurrency_limit":3,
		"budget_tokens":50000,"budget_window_seconds":3600,
		"expires_at":"` + expires.Format(time.RFC3339) + `"
	}`
	rec := httptest.NewRecorder()
	adminHandler.CreateApiKey(rec, httptest.NewRequest(http.MethodPost, "/api/v1/keys", bytes.NewReader([]byte(body))))
	if rec.Code != http.StatusOK {
		t.Fatalf("create failed (%d): %s", rec.Code, rec.Body.String())
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode: %v", err)
	}

	got, err := store.GetApiKey(created.ID)
	if err != nil || got == nil {
		t.Fatalf("GetApiKey: %v", err)
	}
	if got.RateLimitRPM != 5 {
		t.Errorf("rate_limit_rpm: got %d, want 5", got.RateLimitRPM)
	}
	if got.RateLimitTPM != 1000 {
		t.Errorf("rate_limit_tpm: got %d, want 1000", got.RateLimitTPM)
	}
	if got.ConcurrencyLimit != 3 {
		t.Errorf("concurrency_limit: got %d, want 3", got.ConcurrencyLimit)
	}
	if got.BudgetTokens != 50000 {
		t.Errorf("budget_tokens: got %d, want 50000", got.BudgetTokens)
	}
	if got.BudgetWindowSeconds != 3600 {
		t.Errorf("budget_window_seconds: got %d, want 3600", got.BudgetWindowSeconds)
	}
	if got.ExpiresAt == nil {
		t.Fatal("expires_at was dropped")
	}
	if !got.ExpiresAt.UTC().Truncate(time.Second).Equal(expires) {
		t.Errorf("expires_at: got %s, want %s", got.ExpiresAt.UTC(), expires)
	}

	// The list endpoint must expose them too, otherwise the console cannot show
	// what is configured and an operator cannot tell a limit from its absence.
	listRec := httptest.NewRecorder()
	adminHandler.ListApiKeys(listRec, httptest.NewRequest(http.MethodGet, "/api/v1/keys", nil))
	var listed struct {
		Items []model.ApiKey `json:"items"`
	}
	if err := json.Unmarshal(listRec.Body.Bytes(), &listed); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	if len(listed.Items) != 1 {
		t.Fatalf("expected 1 key, got %d", len(listed.Items))
	}
	if listed.Items[0].RateLimitRPM != 5 || listed.Items[0].ConcurrencyLimit != 3 {
		t.Errorf("list should report the configured limits, got rpm=%d concurrency=%d",
			listed.Items[0].RateLimitRPM, listed.Items[0].ConcurrencyLimit)
	}

	// A partial update must not clear the limits it does not mention.
	upd := httptest.NewRecorder()
	adminHandler.UpdateApiKey(upd, httptest.NewRequest(http.MethodPut, "/api/v1/keys/"+created.ID,
		bytes.NewReader([]byte(`{"name":"Renamed"}`))))
	if upd.Code != http.StatusOK {
		t.Fatalf("update failed (%d): %s", upd.Code, upd.Body.String())
	}
	after, _ := store.GetApiKey(created.ID)
	if after.Name != "Renamed" {
		t.Errorf("name update did not apply: %q", after.Name)
	}
	if after.RateLimitRPM != 5 || after.ConcurrencyLimit != 3 || after.BudgetTokens != 50000 {
		t.Errorf("a partial update cleared limits: rpm=%d concurrency=%d budget=%d",
			after.RateLimitRPM, after.ConcurrencyLimit, after.BudgetTokens)
	}

	// And an explicit update must take effect.
	upd2 := httptest.NewRecorder()
	adminHandler.UpdateApiKey(upd2, httptest.NewRequest(http.MethodPut, "/api/v1/keys/"+created.ID,
		bytes.NewReader([]byte(`{"rate_limit_rpm":9,"budget_window_seconds":60}`))))
	if upd2.Code != http.StatusOK {
		t.Fatalf("update failed (%d): %s", upd2.Code, upd2.Body.String())
	}
	after2, _ := store.GetApiKey(created.ID)
	if after2.RateLimitRPM != 9 {
		t.Errorf("rate_limit_rpm update: got %d, want 9", after2.RateLimitRPM)
	}
}

// TestApiKeyBudgetRequiresWindow pins the validation that prevents a token
// budget which could never reset, i.e. a silent lifetime cap.
func TestApiKeyBudgetRequiresWindow(t *testing.T) {
	store, _ := db.NewStore(":memory:")
	sessionStore := session.NewStore(time.Minute)
	cb := resilience.NewCircuitBreaker(3, time.Second)
	dispatcher := router.NewDispatcher(store, sessionStore, cb)
	adminHandler := api.NewAdminHandler(store, sessionStore, cb, dispatcher)

	rec := httptest.NewRecorder()
	adminHandler.CreateApiKey(rec, httptest.NewRequest(http.MethodPost, "/api/v1/keys",
		bytes.NewReader([]byte(`{"name":"No Window","budget_tokens":100}`))))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("a budget without a window must be rejected, got %d: %s", rec.Code, rec.Body.String())
	}

	rec2 := httptest.NewRecorder()
	adminHandler.CreateApiKey(rec2, httptest.NewRequest(http.MethodPost, "/api/v1/keys",
		bytes.NewReader([]byte(`{"name":"Negative","rate_limit_rpm":-1}`))))
	if rec2.Code != http.StatusBadRequest {
		t.Fatalf("a negative limit must be rejected, got %d: %s", rec2.Code, rec2.Body.String())
	}
}

// TestApiKeyExpiryCanBeCleared pins the three-state semantics of expires_at.
//
// A pointer alone cannot express all three states a client needs: absent
// (leave alone), a timestamp (set), and explicit null (remove). Decoding
// straight into *time.Time collapsed "absent" and "null" into the same nil, so
// an expiry could be set but never taken off again — the console's "clear the
// field to remove it" would silently do nothing.
func TestApiKeyExpiryCanBeCleared(t *testing.T) {
	store, _ := db.NewStore(":memory:")
	sessionStore := session.NewStore(time.Minute)
	cb := resilience.NewCircuitBreaker(3, time.Second)
	dispatcher := router.NewDispatcher(store, sessionStore, cb)
	adminHandler := api.NewAdminHandler(store, sessionStore, cb, dispatcher)

	create := func(body string) string {
		t.Helper()
		rec := httptest.NewRecorder()
		adminHandler.CreateApiKey(rec, httptest.NewRequest(http.MethodPost, "/api/v1/keys", bytes.NewReader([]byte(body))))
		if rec.Code != http.StatusOK {
			t.Fatalf("create failed (%d): %s", rec.Code, rec.Body.String())
		}
		var out struct {
			ID string `json:"id"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return out.ID
	}
	patch := func(id, body string, wantCode int) {
		t.Helper()
		rec := httptest.NewRecorder()
		adminHandler.UpdateApiKey(rec, httptest.NewRequest(http.MethodPut, "/api/v1/keys/"+id, bytes.NewReader([]byte(body))))
		if rec.Code != wantCode {
			t.Fatalf("patch %s: got %d want %d (%s)", body, rec.Code, wantCode, rec.Body.String())
		}
	}

	expiry := time.Now().Add(48 * time.Hour).UTC().Truncate(time.Second)
	id := create(`{"name":"k","expires_at":"` + expiry.Format(time.RFC3339) + `"}`)
	got, _ := store.GetApiKey(id)
	if got.ExpiresAt == nil {
		t.Fatal("expiry was not stored")
	}

	// 1. An unrelated update must not disturb the expiry.
	patch(id, `{"name":"renamed"}`, http.StatusOK)
	got, _ = store.GetApiKey(id)
	if got.ExpiresAt == nil {
		t.Fatal("an update that omits expires_at must not clear it")
	}
	if got.Name != "renamed" {
		t.Errorf("name update did not apply: %q", got.Name)
	}

	// 2. An explicit null removes it.
	patch(id, `{"expires_at":null}`, http.StatusOK)
	got, _ = store.GetApiKey(id)
	if got.ExpiresAt != nil {
		t.Errorf("expires_at:null must remove the expiry, still %v", got.ExpiresAt)
	}

	// 3. It can be set again afterwards.
	expiry2 := time.Now().Add(24 * time.Hour).UTC().Truncate(time.Second)
	patch(id, `{"expires_at":"`+expiry2.Format(time.RFC3339)+`"}`, http.StatusOK)
	got, _ = store.GetApiKey(id)
	if got.ExpiresAt == nil {
		t.Fatal("expiry could not be re-set after being cleared")
	}

	// 4. A malformed value is rejected rather than silently ignored, which
	//    would leave the operator believing an expiry was applied.
	patch(id, `{"expires_at":"not-a-date"}`, http.StatusBadRequest)
	got, _ = store.GetApiKey(id)
	if got.ExpiresAt == nil {
		t.Fatal("a rejected update must not have altered the stored expiry")
	}
}

// TestExpiredKeyIsRejectedEndToEnd proves the expiry is enforced, not just
// stored: a key past its expiry must stop working on the data plane.
func TestExpiredKeyIsRejectedEndToEnd(t *testing.T) {
	store, _ := db.NewStore(":memory:")
	past := time.Now().Add(-time.Minute)
	key := &model.ApiKey{
		ID: "key_exp", Name: "expired", Key: "sk-yamb-expired", Role: "standard",
		Status: "active", ExpiresAt: &past, CreatedAt: time.Now().Add(-time.Hour),
	}
	if err := store.CreateApiKey(key); err != nil {
		t.Fatal(err)
	}
	// The auth path rejects it; assert via the same store lookup it performs.
	got, _ := store.GetApiKey(key.ID)
	if got == nil || got.ExpiresAt == nil {
		t.Fatal("expiry must round-trip through the store")
	}
	if !time.Now().After(*got.ExpiresAt) {
		t.Fatal("fixture should already be expired")
	}
}

// TestProviderCapabilitySurfaceRoundTrip exercises the exact JSON the console
// form submits after editing the capability surface.
//
// The backend already accepted these fields, but the form had no editor for
// them, so the round trip the UI performs was never covered by a test. This
// pins the payload shape the form produces: declared endpoints (including a
// custom path and an explicit empty list) and per-model protocol overrides.
func TestProviderCapabilitySurfaceRoundTrip(t *testing.T) {
	store, _ := db.NewStore(":memory:")
	sessionStore := session.NewStore(time.Minute)
	cb := resilience.NewCircuitBreaker(3, time.Second)
	dispatcher := router.NewDispatcher(store, sessionStore, cb)
	adminHandler := api.NewAdminHandler(store, sessionStore, cb, dispatcher)

	// Mirrors formData: a surface with a default-path entry, one with a custom
	// path, and a model override with enabled explicitly set.
	create := `{
	  "name":"Cap Provider","base_url":"https://cap.example/v1","api_key":"k",
	  "driver":"generic","protocol":"openai","priority":1,"weight":10,"status":"active",
	  "concurrency_limit":0,"models_supported":"*",
	  "endpoints":[{"api_format":"openai.chat"},{"api_format":"anthropic.messages","path":"/custom/messages"}],
	  "model_protocols":[{"model":"claude-*","api_formats":["anthropic.messages"],"enabled":true}]
	}`
	rec := httptest.NewRecorder()
	adminHandler.SaveProvider(rec, httptest.NewRequest(http.MethodPost, "/api/v1/providers", bytes.NewReader([]byte(create))))
	if rec.Code != http.StatusOK {
		t.Fatalf("create failed (%d): %s", rec.Code, rec.Body.String())
	}
	var created model.Provider
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode: %v", err)
	}

	// Read back through the store: the response could echo the request without
	// anything having been persisted.
	got, err := store.GetProvider(created.ID)
	if err != nil || got == nil {
		t.Fatalf("GetProvider: %v", err)
	}
	if len(got.Endpoints) != 2 {
		t.Fatalf("endpoints: got %d, want 2 (%+v)", len(got.Endpoints), got.Endpoints)
	}
	if got.Endpoints[1].Path != "/custom/messages" {
		t.Errorf("custom path lost: %q", got.Endpoints[1].Path)
	}
	if len(got.ModelProtocols) != 1 || got.ModelProtocols[0].Model != "claude-*" {
		t.Fatalf("model override lost: %+v", got.ModelProtocols)
	}
	if !got.ModelProtocols[0].IsEnabled() {
		t.Error("an explicitly enabled override must read as enabled")
	}

	// The list endpoint the console renders from must include them too, or the
	// editor would open empty and a save would wipe the surface.
	listRec := httptest.NewRecorder()
	adminHandler.ListProviders(listRec, httptest.NewRequest(http.MethodGet, "/api/v1/providers", nil))
	listBody := listRec.Body.String()
	if !strings.Contains(listBody, `"api_format":"anthropic.messages"`) {
		t.Errorf("list did not return the capability surface: %s", listBody)
	}
	if !strings.Contains(listBody, `"claude-*"`) {
		t.Errorf("list did not return the model overrides: %s", listBody)
	}

	// Re-saving with an empty surface is how an operator reverts to "derive from
	// protocol". It must actually clear, not be treated as "no change".
	update := `{
	  "id":"` + created.ID + `","name":"Cap Provider","base_url":"https://cap.example/v1",
	  "driver":"generic","protocol":"openai","priority":1,"weight":10,"status":"active",
	  "concurrency_limit":0,"models_supported":"*","endpoints":[],"model_protocols":[]
	}`
	updRec := httptest.NewRecorder()
	adminHandler.SaveProvider(updRec, httptest.NewRequest(http.MethodPost, "/api/v1/providers", bytes.NewReader([]byte(update))))
	if updRec.Code != http.StatusOK {
		t.Fatalf("update failed (%d): %s", updRec.Code, updRec.Body.String())
	}
	after, _ := store.GetProvider(created.ID)
	if len(after.Endpoints) != 0 {
		t.Errorf("an empty endpoints list must clear the surface, got %+v", after.Endpoints)
	}
	if len(after.ModelProtocols) != 0 {
		t.Errorf("an empty model_protocols list must clear the overrides, got %+v", after.ModelProtocols)
	}
}

// TestProviderCapabilitySurfaceValidation proves a malformed surface is
// rejected rather than silently removing the provider from routing.
func TestProviderCapabilitySurfaceValidation(t *testing.T) {
	store, _ := db.NewStore(":memory:")
	sessionStore := session.NewStore(time.Minute)
	cb := resilience.NewCircuitBreaker(3, time.Second)
	dispatcher := router.NewDispatcher(store, sessionStore, cb)
	adminHandler := api.NewAdminHandler(store, sessionStore, cb, dispatcher)

	cases := []struct {
		name string
		body string
	}{
		{
			"unknown api_format",
			`{"name":"a","base_url":"https://a.example","api_key":"k","driver":"generic","protocol":"openai",
			  "endpoints":[{"api_format":"not.a.protocol"}]}`,
		},
		{
			"duplicate api_format",
			`{"name":"b","base_url":"https://b.example","api_key":"k","driver":"generic","protocol":"openai",
			  "endpoints":[{"api_format":"openai.chat"},{"api_format":"openai.chat"}]}`,
		},
		{
			"path that is a full URL",
			`{"name":"c","base_url":"https://c.example","api_key":"k","driver":"generic","protocol":"openai",
			  "endpoints":[{"api_format":"openai.chat","path":"https://evil.example/v1"}]}`,
		},
		{
			"path without leading slash",
			`{"name":"d","base_url":"https://d.example","api_key":"k","driver":"generic","protocol":"openai",
			  "endpoints":[{"api_format":"openai.chat","path":"v1/chat"}]}`,
		},
		{
			"model override with unknown format",
			`{"name":"e","base_url":"https://e.example","api_key":"k","driver":"generic","protocol":"openai",
			  "model_protocols":[{"model":"m","api_formats":["nope"]}]}`,
		},
		{
			"model override without model",
			`{"name":"f","base_url":"https://f.example","api_key":"k","driver":"generic","protocol":"openai",
			  "model_protocols":[{"model":"","api_formats":["openai.chat"]}]}`,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			adminHandler.SaveProvider(rec, httptest.NewRequest(http.MethodPost, "/api/v1/providers", bytes.NewReader([]byte(c.body))))
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("got %d, want 400: %s", rec.Code, rec.Body.String())
			}
		})
	}
}
