package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/yambrouter/yambrouter/internal/adminauth"
)

// SetAdminAuth attaches the admin authenticator for token management.
func (a *AdminHandler) SetAdminAuth(s *adminauth.Store) { a.adminAuth = s }

// ListAdminTokens returns the configured control-plane tokens.
//
// Secrets are never returned: a token is shown once at creation, and the list
// exposes only the name, scope and metadata. Returning them would make the list
// endpoint a credential-disclosure bug.
func (a *AdminHandler) ListAdminTokens(w http.ResponseWriter, r *http.Request) {
	if a.adminAuth == nil {
		jsonResponse(w, map[string]any{"enabled": false, "items": []any{}})
		return
	}
	tokens := a.adminAuth.Tokens()
	if tokens == nil {
		tokens = []adminauth.Token{}
	}
	jsonResponse(w, map[string]any{
		"enabled": a.adminAuth.HasTokens(),
		"items":   tokens,
		"total":   len(tokens),
	})
}

// CreateAdminToken mints a named control-plane token.
//
// The secret is returned exactly once. If it is lost the token must be revoked
// and replaced, because only its digest is stored.
func (a *AdminHandler) CreateAdminToken(w http.ResponseWriter, r *http.Request) {
	if a.adminAuth == nil {
		jsonError(w, "admin authentication is not configured", http.StatusServiceUnavailable)
		return
	}
	var req struct {
		Name string `json:"name"`
		// Scope defaults to admin when omitted.
		Scope string `json:"scope"`
		// RequireTOTP provisions a second factor for this token and returns the
		// provisioning URI with the secret, once.
		RequireTOTP bool `json:"require_totp"`
		// ExpiresIn is a human-friendly duration ("720h"); empty means no expiry.
		ExpiresIn string `json:"expires_in"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(req.Name) == "" {
		// A nameless token cannot be attributed in the audit trail, which is
		// most of the value of named tokens.
		jsonError(w, "name is required so the audit trail can attribute actions", http.StatusBadRequest)
		return
	}
	scope := adminauth.Scope(req.Scope)
	if req.Scope == "" {
		scope = adminauth.ScopeAdmin
	}
	if !adminauth.IsValidScope(scope) {
		jsonError(w, `scope must be "admin" or "readonly"`, http.StatusBadRequest)
		return
	}

	var expiresAt *time.Time
	if strings.TrimSpace(req.ExpiresIn) != "" {
		d, err := time.ParseDuration(req.ExpiresIn)
		if err != nil {
			jsonError(w, `expires_in must be a duration such as "720h"`, http.StatusBadRequest)
			return
		}
		t := time.Now().Add(d)
		expiresAt = &t
	}

	secret, err := adminauth.NewTokenSecret()
	if err != nil {
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}

	token := adminauth.Token{
		Name:      req.Name,
		Hash:      adminauth.HashToken(secret),
		Scope:     scope,
		ExpiresAt: expiresAt,
		CreatedAt: time.Now(),
	}

	resp := map[string]any{
		"name":   token.Name,
		"scope":  token.Scope,
		"secret": secret,
		"notice": "this secret is shown once; store it now",
	}

	if req.RequireTOTP {
		totpSecret, terr := adminauth.NewTOTPSecret()
		if terr != nil {
			jsonError(w, terr.Error(), http.StatusInternalServerError)
			return
		}
		codes, cerr := adminauth.GenerateRecoveryCodes(8)
		if cerr != nil {
			jsonError(w, cerr.Error(), http.StatusInternalServerError)
			return
		}
		token.TOTPSecret = totpSecret
		hashed := make([]string, len(codes))
		for i, c := range codes {
			hashed[i] = adminauth.HashToken(c)
		}
		token.RecoveryCodes = hashed

		// The secret, the URI and the recovery codes are returned exactly once.
		// The URI is provided instead of a QR image because rendering one would
		// need an image encoder; every authenticator accepts the URI pasted.
		resp["totp_secret"] = totpSecret
		resp["totp_uri"] = adminauth.ProvisioningURI(totpSecret, token.Name, "YambRouter")
		resp["recovery_codes"] = codes
		resp["totp_notice"] = "scan or paste the URI, then store the recovery codes; neither is shown again"
	}

	if err := a.adminAuth.AddToken(token); err != nil {
		jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}
	if expiresAt != nil {
		resp["expires_at"] = expiresAt
	}
	jsonResponse(w, resp)
}

// RevokeAdminToken disables a token.
//
// It disables rather than deletes so the audit history of who acted remains
// resolvable; a deleted token name would leave past actions unattributable.
func (a *AdminHandler) RevokeAdminToken(w http.ResponseWriter, r *http.Request) {
	if a.adminAuth == nil {
		jsonError(w, "admin authentication is not configured", http.StatusServiceUnavailable)
		return
	}
	name := strings.TrimPrefix(r.URL.Path, "/api/v1/admin/tokens/")
	name = strings.Trim(name, "/")
	if name == "" {
		jsonError(w, "missing token name", http.StatusBadRequest)
		return
	}
	if err := a.adminAuth.RevokeByName(name); err != nil {
		jsonError(w, err.Error(), http.StatusNotFound)
		return
	}
	jsonResponse(w, map[string]any{"status": "success", "revoked": name})
}

// WhoAmI reports the authenticated token, so an operator can confirm which
// credential a tool is actually using.
//
// The actor is placed in the request context by the server's auth middleware.
// Reading it through a small indirection keeps this package free of a server
// import, which would be a cycle.
func (a *AdminHandler) WhoAmI(w http.ResponseWriter, r *http.Request) {
	actor := ""
	if a.actorFromContext != nil {
		actor = a.actorFromContext(r.Context())
	}
	jsonResponse(w, map[string]any{
		"actor": actor,
		"scope": a.scopeFromContext(r.Context()),
	})
}

// SetActorResolver installs the function that reads the acting token's name from
// a request context. The server supplies it after construction.
func (a *AdminHandler) SetActorResolver(fn func(context.Context) string) {
	a.actorFromContext = fn
}

// SetScopeResolver installs the function that reads the acting token's scope.
func (a *AdminHandler) SetScopeResolver(fn func(context.Context) string) {
	a.scopeFromContext = fn
}
