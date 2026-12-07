package server

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/yambrouter/yambrouter/internal/adminauth"
)

// TestTOTPSecondFactorThroughMiddleware is the end-to-end check of the second
// factor over the real HTTP middleware: a token with a provisioned factor must
// demand a code, accept a current one, and refuse a stale one.
//
// It lives in this package because the middleware is unexported, and exercising
// the real path is the point — a unit test of VerifyTOTP would not prove the
// middleware actually enforces it.
func TestTOTPSecondFactorThroughMiddleware(t *testing.T) {
	totpSecret, err := adminauth.NewTOTPSecret()
	if err != nil {
		t.Fatal(err)
	}
	store := adminauth.NewStore("")
	secret, _ := adminauth.NewTokenSecret()
	if err := store.AddToken(adminauth.Token{
		Name: "alice", Hash: adminauth.HashToken(secret),
		Scope: adminauth.ScopeAdmin, TOTPSecret: totpSecret,
	}); err != nil {
		t.Fatal(err)
	}

	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	h := adminAuthMiddleware(store, inner)

	call := func(token, code string) int {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/overview", nil)
		req.Header.Set("X-Admin-Token", token)
		if code != "" {
			req.Header.Set("X-Admin-TOTP", code)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}

	// First factor alone must not pass.
	if got := call(secret, ""); got != http.StatusUnauthorized {
		t.Errorf("a token with a second factor must not authorize alone, got %d", got)
	}

	// A current code must pass.
	now := time.Now()
	code, err := adminauth.TOTPCode(totpSecret, now)
	if err != nil {
		t.Fatal(err)
	}
	if got := call(secret, code); got != http.StatusOK {
		t.Errorf("a valid code must authorize, got %d", got)
	}

	// A stale code must not.
	stale, _ := adminauth.TOTPCode(totpSecret, now.Add(-10*time.Minute))
	if got := call(secret, stale); got != http.StatusUnauthorized {
		t.Errorf("a stale code must not authorize, got %d", got)
	}

	// A wrong token must not pass even with a valid code.
	if got := call("not-the-secret", code); got != http.StatusUnauthorized {
		t.Errorf("an unknown token must be refused, got %d", got)
	}
}

// TestReadonlyScopeBlocksMutationsThroughMiddleware proves a read-only token is
// actually restricted: without the scope check it would hold full control, which
// is the entire reason to have scopes.
func TestReadonlyScopeBlocksMutationsThroughMiddleware(t *testing.T) {
	store := adminauth.NewStore("")
	ro, _ := adminauth.NewTokenSecret()
	if err := store.AddToken(adminauth.Token{
		Name: "grafana", Hash: adminauth.HashToken(ro), Scope: adminauth.ScopeReadonly,
	}); err != nil {
		t.Fatal(err)
	}
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
	h := adminAuthMiddleware(store, inner)

	do := func(method string) int {
		req := httptest.NewRequest(method, "/api/v1/providers", nil)
		req.Header.Set("X-Admin-Token", ro)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}

	if got := do(http.MethodGet); got != http.StatusOK {
		t.Errorf("a read-only token must be able to read, got %d", got)
	}
	for _, m := range []string{http.MethodPost, http.MethodPut, http.MethodDelete} {
		if got := do(m); got != http.StatusForbidden {
			t.Errorf("%s must be forbidden for a read-only token, got %d", m, got)
		}
	}
}

// TestAdminActorIsRecordedInContext: without attribution a control-plane change
// is recorded as having happened but not by whom, which is the first question
// asked after an incident.
func TestAdminActorIsRecordedInContext(t *testing.T) {
	store := adminauth.NewStore("")
	secret, _ := adminauth.NewTokenSecret()
	if err := store.AddToken(adminauth.Token{Name: "ci-bot", Hash: adminauth.HashToken(secret)}); err != nil {
		t.Fatal(err)
	}

	var seenActor, seenScope string
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenActor = AdminActor(r.Context())
		seenScope = AdminScope(r.Context())
		w.WriteHeader(http.StatusOK)
	})
	h := adminAuthMiddleware(store, inner)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/overview", nil)
	req.Header.Set("X-Admin-Token", secret)
	h.ServeHTTP(httptest.NewRecorder(), req)

	if seenActor != "ci-bot" {
		t.Errorf("the acting token must be attributable, got %q", seenActor)
	}
	if seenScope != string(adminauth.ScopeAdmin) {
		t.Errorf("the scope should be available too, got %q", seenScope)
	}
}

// TestLegacyTokenStillAuthorizes keeps an existing deployment working: the single
// AdminToken must behave exactly as before named tokens existed.
func TestLegacyTokenStillAuthorizes(t *testing.T) {
	h := adminAuthMiddleware(adminauth.NewStore("legacy-token"),
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) }))

	ok := httptest.NewRequest(http.MethodGet, "/api/v1/overview", nil)
	ok.Header.Set("X-Admin-Token", "legacy-token")
	if rec := httptest.NewRecorder(); func() int { h.ServeHTTP(rec, ok); return rec.Code }() != http.StatusOK {
		t.Error("the legacy token must keep working")
	}

	bad := httptest.NewRequest(http.MethodGet, "/api/v1/overview", nil)
	bad.Header.Set("X-Admin-Token", "wrong")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, bad)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("a wrong token must be refused, got %d", rec.Code)
	}
}

// TestOpenControlPlaneWhenNothingConfigured documents the default: with no
// credential configured the control plane is reachable, which is only safe on a
// trusted network.
func TestOpenControlPlaneWhenNothingConfigured(t *testing.T) {
	h := adminAuthMiddleware(adminauth.NewStore(""),
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) }))
	req := httptest.NewRequest(http.MethodGet, "/api/v1/overview", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Errorf("with no credential configured the control plane is open, got %d", rec.Code)
	}
	// But the data plane is never touched by this middleware.
	if !isReservedPath("/v1/chat/completions") {
		t.Error("data-plane paths are reserved and never admin-authenticated")
	}
}
