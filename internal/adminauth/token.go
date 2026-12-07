package adminauth

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"strings"
	"sync"
	"time"
)

// Scope is a permission an admin token carries.
type Scope string

const (
	// ScopeAdmin grants full control-plane access.
	ScopeAdmin Scope = "admin"
	// ScopeReadonly permits reading state but not changing it, which is what a
	// monitoring integration needs and nothing more.
	ScopeReadonly Scope = "readonly"
)

// IsValidScope reports whether a scope name is known.
func IsValidScope(s Scope) bool {
	return s == ScopeAdmin || s == ScopeReadonly
}

// Token is a named control-plane credential.
//
// The secret itself is never stored in the clear: only its SHA-256 digest is
// kept, so a leaked configuration file or a dump of the running process does not
// hand over working credentials. This mirrors how client API keys are handled.
type Token struct {
	// Name identifies the token in the audit trail ("ci-bot", "grafana").
	Name string `json:"name"`
	// Hash is the hex SHA-256 of the secret. It is never returned by the API.
	Hash string `json:"hash"`
	// Scope is the permission level.
	Scope Scope `json:"scope"`
	// TOTPSecret enables a second factor when non-empty.
	TOTPSecret string `json:"totp_secret,omitempty"`
	// RecoveryCodes are single-use codes for use when the second factor is
	// unavailable. Only their hashes are stored.
	RecoveryCodes []string `json:"recovery_codes,omitempty"`
	// ExpiresAt disables the token once passed.
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
	// CreatedAt records issuance.
	CreatedAt time.Time `json:"created_at"`
	// Disabled revokes the token without deleting its record, so the audit
	// history of who acted stays intact.
	Disabled bool `json:"disabled,omitempty"`
}

// IsActive reports whether the token admits requests now.
func (t Token) IsActive() bool {
	if t.Disabled {
		return false
	}
	if t.ExpiresAt != nil && time.Now().After(*t.ExpiresAt) {
		return false
	}
	return true
}

// RequiresSecondFactor reports whether a code must accompany this token.
func (t Token) RequiresSecondFactor() bool { return t.TOTPSecret != "" }

// HashToken returns the digest stored for a secret.
func HashToken(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

// NewTokenSecret returns a fresh admin token secret.
func NewTokenSecret() (string, error) {
	buf := make([]byte, 24)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate admin token: %w", err)
	}
	return "yamb_admin_" + hex.EncodeToString(buf), nil
}

// Result describes an authentication attempt.
type Result struct {
	// OK is true when the request is authorized.
	OK bool `json:"ok"`
	// Name is the matched token's name, for the audit trail.
	Name string `json:"name,omitempty"`
	// Scope is the matched token's permission level.
	Scope Scope `json:"scope,omitempty"`
	// NeedsSecondFactor is true when the token is valid but a code is required
	// and was not supplied or was wrong. It is distinct from a flat failure so
	// the caller can respond with the right status and the UI can prompt.
	NeedsSecondFactor bool `json:"needs_second_factor,omitempty"`
	// Reason explains a failure for the log. It is not returned to the client,
	// which would help an attacker.
	Reason string `json:"reason,omitempty"`
}

// Store authenticates control-plane requests.
type Store struct {
	mu sync.RWMutex
	// tokens is keyed by hash, so lookup is O(1) and does not compare secrets
	// one by one.
	tokens map[string]Token
	// legacyHash holds a single pre-existing admin token from configuration, so
	// an existing deployment keeps working untouched.
	legacyHash string
	// now is injectable for tests (TOTP windows and expiry).
	now func() time.Time
	// maxAttempts bounds failed second-factor attempts per token name, so a
	// six-digit code cannot be brute forced by a holder of the first factor.
	failures map[string]*attemptRecord
}

type attemptRecord struct {
	count int
	until time.Time
}

// MaxTOTPAttempts is how many wrong codes are tolerated before a cool-down.
const (
	MaxTOTPAttempts = 5
	// TOTPLockout is how long a token name is refused after too many failures.
	TOTPLockout = 5 * time.Minute
)

// NewStore builds an authenticator. legacyToken may be empty.
func NewStore(legacyToken string) *Store {
	s := &Store{
		tokens:   map[string]Token{},
		failures: map[string]*attemptRecord{},
		now:      time.Now,
	}
	if strings.TrimSpace(legacyToken) != "" {
		s.legacyHash = HashToken(legacyToken)
	}
	return s
}

// SetNow overrides the clock, for tests.
func (s *Store) SetNow(f func() time.Time) {
	if s == nil || f == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.now = f
}

// AddToken registers a named token.
func (s *Store) AddToken(t Token) error {
	if s == nil {
		return fmt.Errorf("nil store")
	}
	if strings.TrimSpace(t.Name) == "" {
		return fmt.Errorf("admin token needs a name so the audit trail can attribute actions")
	}
	if t.Hash == "" {
		return fmt.Errorf("admin token %q has no hash", t.Name)
	}
	if t.Scope == "" {
		t.Scope = ScopeAdmin
	}
	if !IsValidScope(t.Scope) {
		return fmt.Errorf("admin token %q has unknown scope %q", t.Name, t.Scope)
	}
	if t.CreatedAt.IsZero() {
		t.CreatedAt = s.now()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tokens[t.Hash] = t
	return nil
}

// Tokens returns the registered tokens without their secrets, for display.
func (s *Store) Tokens() []Token {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Token, 0, len(s.tokens))
	for _, t := range s.tokens {
		cp := t
		// Never expose a second-factor secret through the API: it would let
		// anyone who can read the token list generate valid codes.
		cp.TOTPSecret = ""
		cp.RecoveryCodes = nil
		out = append(out, cp)
	}
	return out
}

// HasTokens reports whether any credential is configured. When none is, the
// control plane is unauthenticated (the documented default for a trusted
// network), and callers should say so loudly.
func (s *Store) HasTokens() bool {
	if s == nil {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.tokens) > 0 || s.legacyHash != ""
}

// Authenticate verifies a request.
//
// code is the optional second factor. A token that requires one but is presented
// without a valid code yields NeedsSecondFactor rather than a plain failure, so
// the caller can tell a client to supply a code rather than reporting bad
// credentials.
func (s *Store) Authenticate(secret, code string) Result {
	if s == nil {
		return Result{OK: true}
	}
	secret = strings.TrimSpace(secret)
	if secret == "" {
		s.mu.RLock()
		empty := len(s.tokens) == 0 && s.legacyHash == ""
		s.mu.RUnlock()
		if empty {
			// No credential configured: the control plane is open, which is the
			// documented behaviour for a trusted deployment.
			return Result{OK: true, Scope: ScopeAdmin}
		}
		return Result{Reason: "no credential supplied"}
	}

	hash := HashToken(secret)

	s.mu.RLock()
	tok, named := s.tokens[hash]
	legacy := s.legacyHash
	now := s.now
	s.mu.RUnlock()

	if named {
		if !tok.IsActive() {
			return Result{Reason: "token is disabled or expired"}
		}
		if tok.RequiresSecondFactor() {
			if s.lockedOut(tok.Name) {
				return Result{Reason: "too many failed second-factor attempts"}
			}
			if code == "" {
				return Result{NeedsSecondFactor: true, Name: tok.Name, Scope: tok.Scope,
					Reason: "second factor required"}
			}
			if VerifyTOTP(tok.TOTPSecret, code, now()) {
				s.clearFailures(tok.Name)
				return Result{OK: true, Name: tok.Name, Scope: tok.Scope}
			}
			if s.consumeRecoveryCode(tok.Name, code) {
				return Result{OK: true, Name: tok.Name, Scope: tok.Scope}
			}
			s.recordFailure(tok.Name)
			return Result{NeedsSecondFactor: true, Name: tok.Name, Scope: tok.Scope,
				Reason: "invalid second factor"}
		}
		return Result{OK: true, Name: tok.Name, Scope: tok.Scope}
	}

	// A configured legacy token is a single unnamed credential.
	if legacy != "" && subtle.ConstantTimeCompare([]byte(hash), []byte(legacy)) == 1 {
		return Result{OK: true, Name: "legacy", Scope: ScopeAdmin}
	}

	// An unknown secret still performed a hash, so the work is the same whether
	// or not a token exists; there is no early-exit timing signal beyond that.
	return Result{Reason: "unknown credential"}
}

// lockedOut reports whether a token name is in a cool-down.
//
// It keys off the lockout deadline rather than the counter: the counter is reset
// when the lockout begins, so requiring it to remain at the limit would make the
// lockout unreachable — which is precisely how a brute-force guard becomes dead
// code that still looks implemented.
func (s *Store) lockedOut(name string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rec, ok := s.failures[name]
	if !ok {
		return false
	}
	return !rec.until.IsZero() && s.now().Before(rec.until)
}

// recordFailure counts a wrong second factor and starts a cool-down at the limit.
func (s *Store) recordFailure(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.failures[name]
	if !ok {
		rec = &attemptRecord{}
		s.failures[name] = rec
	}
	// A failure inside an active lockout must not silently extend it forever,
	// but it should keep the window open, so the deadline is only set once per
	// window.
	if !rec.until.IsZero() && s.now().Before(rec.until) {
		return
	}
	rec.count++
	if rec.count >= MaxTOTPAttempts {
		rec.until = s.now().Add(TOTPLockout)
		rec.count = 0
	}
}

// clearFailures resets the counter after a success.
func (s *Store) clearFailures(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.failures, name)
}

// consumeRecoveryCode checks a recovery code and, on a match, removes it so it
// cannot be used twice.
func (s *Store) consumeRecoveryCode(name, code string) bool {
	want := HashToken(strings.ToUpper(strings.TrimSpace(code)))
	s.mu.Lock()
	defer s.mu.Unlock()
	var hash string
	for h, t := range s.tokens {
		if t.Name == name {
			hash = h
			break
		}
	}
	if hash == "" {
		return false
	}
	t := s.tokens[hash]
	for i, rc := range t.RecoveryCodes {
		if subtle.ConstantTimeCompare([]byte(rc), []byte(want)) == 1 {
			t.RecoveryCodes = append(t.RecoveryCodes[:i:i], t.RecoveryCodes[i+1:]...)
			s.tokens[hash] = t
			return true
		}
	}
	return false
}

// Allows reports whether a scope permits a mutating request.
func Allows(scope Scope, mutating bool) bool {
	if scope == ScopeAdmin {
		return true
	}
	return !mutating
}

// RevokeByName disables the token with the given name.
//
// Disabling rather than deleting keeps the name resolvable in the audit trail,
// so past actions stay attributable after a credential is retired.
func (s *Store) RevokeByName(name string) error {
	if s == nil {
		return fmt.Errorf("nil store")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for h, t := range s.tokens {
		if t.Name == name {
			t.Disabled = true
			s.tokens[h] = t
			return nil
		}
	}
	return fmt.Errorf("admin token %q not found", name)
}

// ScopeFor returns the scope of the token with the given hash.
func (s *Store) ScopeFor(hash string) (Scope, bool) {
	if s == nil {
		return "", false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	t, ok := s.tokens[hash]
	return t.Scope, ok
}
