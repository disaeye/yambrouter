package adminauth

import (
	"testing"
	"time"
)

// --- TOTP ---

// TestTOTPMatchesRFC6238Vector pins the implementation against the RFC's own
// published test vector. A hand-rolled HOTP/TOTP is exactly the kind of code
// that looks right and is subtly wrong, so an external reference is required.
func TestTOTPMatchesRFC6238Vector(t *testing.T) {
	// RFC 6238 Appendix B uses the ASCII secret "12345678901234567890".
	secret := "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ"
	at := time.Unix(59, 0)
	code, err := TOTPCode(secret, at)
	if err != nil {
		t.Fatal(err)
	}
	if code != "287082" {
		t.Fatalf("RFC 6238 vector at T=59 should be 287082, got %s", code)
	}
}

func TestTOTPVerifiesWithinDriftTolerance(t *testing.T) {
	secret, err := NewTOTPSecret()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	code, err := TOTPCode(secret, now)
	if err != nil {
		t.Fatal(err)
	}
	if !VerifyTOTP(secret, code, now) {
		t.Error("the current code must verify")
	}
	// One step of drift either way is tolerated: server and phone rarely agree
	// to the second, and rejecting a valid code is indistinguishable from a
	// wrong one to the person holding the device.
	if !VerifyTOTP(secret, code, now.Add(-TOTPPeriod)) {
		t.Error("a code from the previous step should verify")
	}
	if !VerifyTOTP(secret, code, now.Add(TOTPPeriod)) {
		t.Error("a code from the next step should verify")
	}
	// Beyond that it must not.
	if VerifyTOTP(secret, code, now.Add(10*TOTPPeriod)) {
		t.Error("a stale code must not verify")
	}
}

func TestTOTPRejectsMalformedInput(t *testing.T) {
	secret, _ := NewTOTPSecret()
	now := time.Now()
	for _, bad := range []string{"", "12345", "1234567", "abcdef", "12 34 5", "!!!", "  "} {
		if VerifyTOTP(secret, bad, now) {
			t.Errorf("%q must not verify", bad)
		}
	}
	// A malformed secret must not verify anything, and must not panic.
	if VerifyTOTP("not-base32!!", "123456", now) {
		t.Error("an invalid secret must not verify")
	}
	if _, err := TOTPCode("", now); err == nil {
		t.Error("an empty secret should be an error")
	}
}

func TestTOTPAcceptsDisplayedSecretFormat(t *testing.T) {
	secret, _ := NewTOTPSecret()
	now := time.Now()
	code, _ := TOTPCode(secret, now)
	// Authenticator apps show secrets in spaced groups; a pasted value with
	// spaces or lowercase must still work.
	spaced := ""
	for i, r := range secret {
		if i > 0 && i%4 == 0 {
			spaced += " "
		}
		spaced += string(r)
	}
	if !VerifyTOTP(spaced, code, now) {
		t.Error("a spaced secret should verify")
	}
}

func TestProvisioningURI(t *testing.T) {
	uri := ProvisioningURI("ABCDEF", "alice", "YambRouter")
	for _, want := range []string{"otpauth://totp/", "secret=ABCDEF", "issuer=YambRouter", "digits=6", "period=30"} {
		if !contains(uri, want) {
			t.Errorf("provisioning URI missing %q: %s", want, uri)
		}
	}
	// Defaults must not produce an unusable URI.
	if !contains(ProvisioningURI("X", "", ""), "issuer=YambRouter") {
		t.Error("defaults should be applied")
	}
}

func TestRecoveryCodesAreUniqueAndGrouped(t *testing.T) {
	codes, err := GenerateRecoveryCodes(8)
	if err != nil {
		t.Fatal(err)
	}
	if len(codes) != 8 {
		t.Fatalf("expected 8 codes, got %d", len(codes))
	}
	seen := map[string]bool{}
	for _, c := range codes {
		if seen[c] {
			t.Errorf("duplicate recovery code %q", c)
		}
		seen[c] = true
		if !contains(c, "-") {
			t.Errorf("codes should be grouped for hand transcription, got %q", c)
		}
	}
}

// --- Tokens ---

func TestNoCredentialMeansOpenControlPlane(t *testing.T) {
	s := NewStore("")
	if s.HasTokens() {
		t.Fatal("an empty store has no credentials")
	}
	r := s.Authenticate("", "")
	if !r.OK {
		t.Error("with nothing configured the control plane is open (documented default)")
	}
}

func TestLegacyTokenStillWorks(t *testing.T) {
	s := NewStore("secret-admin-token")
	if !s.HasTokens() {
		t.Error("a legacy token counts as a configured credential")
	}
	if r := s.Authenticate("secret-admin-token", ""); !r.OK {
		t.Errorf("the configured legacy token must work: %+v", r)
	}
	if r := s.Authenticate("wrong", ""); r.OK {
		t.Error("a wrong token must not work")
	}
	// Once any credential exists, an empty one must not be treated as open.
	if r := s.Authenticate("", ""); r.OK {
		t.Error("an empty credential must fail when tokens are configured")
	}
}

func TestNamedTokensAreAttributed(t *testing.T) {
	s := NewStore("")
	secret, _ := NewTokenSecret()
	if err := s.AddToken(Token{Name: "grafana", Hash: HashToken(secret), Scope: ScopeReadonly}); err != nil {
		t.Fatal(err)
	}
	r := s.Authenticate(secret, "")
	if !r.OK {
		t.Fatalf("valid token rejected: %+v", r)
	}
	// The name is what makes the audit trail useful.
	if r.Name != "grafana" {
		t.Errorf("the acting token must be named, got %q", r.Name)
	}
	if r.Scope != ScopeReadonly {
		t.Errorf("scope must be carried, got %q", r.Scope)
	}
}

// TestSecretsAreNotStoredInTheClear is the property that makes a config leak
// non-fatal.
func TestSecretsAreNotStoredInTheClear(t *testing.T) {
	s := NewStore("")
	secret, _ := NewTokenSecret()
	_ = s.AddToken(Token{Name: "t", Hash: HashToken(secret)})
	for _, tok := range s.Tokens() {
		if tok.Hash == secret {
			t.Fatal("the raw secret must never be stored")
		}
	}
	if HashToken(secret) == secret {
		t.Fatal("hash must differ from the secret")
	}
}

func TestSecondFactorRequired(t *testing.T) {
	s := NewStore("")
	secret, _ := NewTokenSecret()
	totpSecret, _ := NewTOTPSecret()
	_ = s.AddToken(Token{Name: "alice", Hash: HashToken(secret), TOTPSecret: totpSecret})

	// First factor alone must not authorize, and must say why.
	r := s.Authenticate(secret, "")
	if r.OK {
		t.Fatal("a token with a second factor must not authorize on its own")
	}
	if !r.NeedsSecondFactor {
		t.Error("the result must distinguish 'need a code' from 'bad credentials'")
	}

	// With the correct code it authorizes.
	code, _ := TOTPCode(totpSecret, time.Now())
	r2 := s.Authenticate(secret, code)
	if !r2.OK {
		t.Fatalf("a valid code must authorize: %+v", r2)
	}
	if r2.Name != "alice" {
		t.Errorf("name: %q", r2.Name)
	}

	// A wrong code must not.
	if r3 := s.Authenticate(secret, "000000"); r3.OK {
		t.Error("a wrong code must not authorize")
	}
}

// TestBruteForceIsLockedOut: a six-digit code is only a million combinations, so
// someone holding the first factor must not be able to try them freely.
func TestBruteForceIsLockedOut(t *testing.T) {
	now := time.Now()
	s := NewStore("")
	s.SetNow(func() time.Time { return now })
	secret, _ := NewTokenSecret()
	totpSecret, _ := NewTOTPSecret()
	_ = s.AddToken(Token{Name: "bob", Hash: HashToken(secret), TOTPSecret: totpSecret})

	for i := 0; i < MaxTOTPAttempts; i++ {
		r := s.Authenticate(secret, "000000")
		if r.OK {
			t.Fatal("a wrong code must never pass")
		}
	}
	// During the lockout even a correct code is refused.
	if r := s.Authenticate(secret, mustCode(t, totpSecret, now)); r.OK {
		t.Error("a lockout must apply regardless of the submitted code")
	}
	// Failures during the lockout must not extend it indefinitely.
	for i := 0; i < 10; i++ {
		s.Authenticate(secret, "000000")
	}

	// After the cool-down it works again. The code is regenerated for the new
	// time: the earlier one is stale by then, so reusing it would test expiry
	// rather than the lockout.
	now = now.Add(TOTPLockout + time.Second)
	if r := s.Authenticate(secret, mustCode(t, totpSecret, now)); !r.OK {
		t.Errorf("the lockout should expire: %+v", r)
	}
}

func TestRecoveryCodeWorksOnce(t *testing.T) {
	s := NewStore("")
	secret, _ := NewTokenSecret()
	totpSecret, _ := NewTOTPSecret()
	codes, _ := GenerateRecoveryCodes(3)

	hashed := make([]string, len(codes))
	for i, c := range codes {
		hashed[i] = HashToken(c)
	}
	_ = s.AddToken(Token{Name: "carol", Hash: HashToken(secret), TOTPSecret: totpSecret, RecoveryCodes: hashed})

	// A recovery code stands in for the second factor.
	if r := s.Authenticate(secret, codes[0]); !r.OK {
		t.Fatalf("a recovery code must work when the second factor is unavailable: %+v", r)
	}
	// But only once.
	if r := s.Authenticate(secret, codes[0]); r.OK {
		t.Error("a recovery code must be single use")
	}
	// Other codes still work.
	if r := s.Authenticate(secret, codes[1]); !r.OK {
		t.Error("an unused recovery code should still work")
	}
}

func TestDisabledAndExpiredTokens(t *testing.T) {
	now := time.Now()
	s := NewStore("")
	s.SetNow(func() time.Time { return now })

	disabled, _ := NewTokenSecret()
	_ = s.AddToken(Token{Name: "old", Hash: HashToken(disabled), Disabled: true})
	if r := s.Authenticate(disabled, ""); r.OK {
		t.Error("a disabled token must be refused")
	}

	expiring, _ := NewTokenSecret()
	past := now.Add(-time.Minute)
	_ = s.AddToken(Token{Name: "temp", Hash: HashToken(expiring), ExpiresAt: &past})
	if r := s.Authenticate(expiring, ""); r.OK {
		t.Error("an expired token must be refused")
	}

	// Revoking is not deleting: the record survives so the audit history of who
	// acted stays intact.
	found := false
	for _, tok := range s.Tokens() {
		if tok.Name == "old" {
			found = true
		}
	}
	if !found {
		t.Error("a disabled token should remain listed for audit purposes")
	}
}

func TestAddTokenValidation(t *testing.T) {
	s := NewStore("")
	if err := s.AddToken(Token{Hash: "x"}); err == nil {
		t.Error("a token without a name must be rejected: the audit trail needs attribution")
	}
	if err := s.AddToken(Token{Name: "x"}); err == nil {
		t.Error("a token without a hash must be rejected")
	}
	if err := s.AddToken(Token{Name: "x", Hash: "h", Scope: Scope("nonsense")}); err == nil {
		t.Error("an unknown scope must be rejected")
	}
	// A default scope is applied rather than leaving it empty.
	if err := s.AddToken(Token{Name: "ok", Hash: "h2"}); err != nil {
		t.Fatal(err)
	}
	for _, tok := range s.Tokens() {
		if tok.Name == "ok" && tok.Scope != ScopeAdmin {
			t.Errorf("an unspecified scope should default to admin, got %q", tok.Scope)
		}
	}
}

// TestTOTPSecretIsNotExposed: anyone who can read the token list could otherwise
// generate valid codes, defeating the second factor entirely.
func TestTOTPSecretIsNotExposed(t *testing.T) {
	s := NewStore("")
	secret, _ := NewTokenSecret()
	totpSecret, _ := NewTOTPSecret()
	codes, _ := GenerateRecoveryCodes(2)
	_ = s.AddToken(Token{
		Name: "dave", Hash: HashToken(secret), TOTPSecret: totpSecret,
		RecoveryCodes: []string{HashToken(codes[0]), HashToken(codes[1])},
	})
	for _, tok := range s.Tokens() {
		if tok.TOTPSecret != "" {
			t.Error("the TOTP secret must never be returned")
		}
		if len(tok.RecoveryCodes) != 0 {
			t.Error("recovery codes must never be returned")
		}
	}
}

func TestAllows(t *testing.T) {
	if !Allows(ScopeAdmin, true) || !Allows(ScopeAdmin, false) {
		t.Error("admin allows everything")
	}
	if Allows(ScopeReadonly, true) {
		t.Error("readonly must not allow a mutating request")
	}
	if !Allows(ScopeReadonly, false) {
		t.Error("readonly allows reads")
	}
}

func TestScopeValidation(t *testing.T) {
	if !IsValidScope(ScopeAdmin) || !IsValidScope(ScopeReadonly) {
		t.Error("known scopes must validate")
	}
	if IsValidScope(Scope("superuser")) {
		t.Error("an unknown scope must not validate")
	}
}

func TestNilStoreIsPermissive(t *testing.T) {
	var s *Store
	if r := s.Authenticate("anything", ""); !r.OK {
		t.Error("a nil store must not block (it means admin auth is disabled)")
	}
	if s.HasTokens() {
		t.Error("a nil store has no tokens")
	}
	if s.Tokens() != nil {
		t.Error("a nil store lists nothing")
	}
}

// mustCode computes a TOTP code or fails the test.
func mustCode(t *testing.T, secret string, at time.Time) string {
	t.Helper()
	c, err := TOTPCode(secret, at)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func contains(s, sub string) bool {
	return len(s) >= len(sub) && (s == sub || len(sub) == 0 ||
		func() bool {
			for i := 0; i+len(sub) <= len(s); i++ {
				if s[i:i+len(sub)] == sub {
					return true
				}
			}
			return false
		}())
}
