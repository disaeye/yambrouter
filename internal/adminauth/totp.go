// Package adminauth strengthens control-plane access: named admin tokens,
// per-token scopes, and optional TOTP second factors.
//
// Scope, stated first because it matters most: this is NOT a user system. It
// adds no accounts, no sessions, no password store and no identity provider.
// The gateway authenticates administration with a bearer token, and this package
// makes that token manageable (several of them, individually revocable and
// auditable) and optionally paired with a one-time code.
//
// That restraint is deliberate. Introducing users, passwords and sessions to a
// gateway whose entire admin surface is a token would add a credential store to
// protect and a much larger attack surface, in exchange for a feature the
// deployment does not need. Where an organisation requires federated identity,
// the right shape is an authenticating proxy in front of the control plane, and
// AdminToken.Name exists so the audit trail still records who acted.
//
// TOTP is implemented here from RFC 6238 with the standard library only
// (crypto/hmac + crypto/sha1), because the alternative is a dependency for
// roughly forty lines of well-specified arithmetic.
package adminauth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"fmt"
	"net/url"
	"strings"
	"time"
)

// TOTP parameters. Six digits and a thirty second step are what every
// authenticator application assumes, so they are the defaults rather than knobs.
const (
	// TOTPDigits is the code length.
	TOTPDigits = 6
	// TOTPPeriod is the time step.
	TOTPPeriod = 30 * time.Second
	// TOTPSecretBytes is the entropy of a generated secret (RFC 4226 recommends
	// at least 128 bits).
	TOTPSecretBytes = 20
)

// NewTOTPSecret returns a fresh base32 secret with no padding, which is the form
// authenticator applications expect.
func NewTOTPSecret() (string, error) {
	buf := make([]byte, TOTPSecretBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate TOTP secret: %w", err)
	}
	return base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(buf), nil
}

// TOTPCode computes the code for a secret at a given time.
func TOTPCode(secret string, at time.Time) (string, error) {
	key, err := decodeSecret(secret)
	if err != nil {
		return "", err
	}
	counter := uint64(at.Unix() / int64(TOTPPeriod.Seconds()))
	return hotp(key, counter), nil
}

// VerifyTOTP checks a submitted code, tolerating one step of clock drift in
// either direction.
//
// The tolerance exists because the server and the phone rarely agree to the
// second, and a rejected valid code is indistinguishable from a wrong one to the
// person holding the device. Two steps (a minute) would widen the guessing
// window more than necessary, so one is used.
func VerifyTOTP(secret, code string, at time.Time) bool {
	code = strings.TrimSpace(code)
	// Strip spaces and dashes, which people insert when reading a code aloud.
	code = strings.NewReplacer(" ", "", "-", "").Replace(code)
	if len(code) != TOTPDigits {
		return false
	}
	for _, digit := range code {
		if digit < '0' || digit > '9' {
			return false
		}
	}
	key, err := decodeSecret(secret)
	if err != nil {
		return false
	}
	counter := uint64(at.Unix() / int64(TOTPPeriod.Seconds()))
	// Constant-time comparison: a timing difference between "first digit wrong"
	// and "last digit wrong" leaks information about a valid code.
	for _, offset := range []int64{0, -1, 1} {
		c := counter
		if offset < 0 {
			if counter == 0 {
				continue
			}
			c = counter - 1
		} else if offset > 0 {
			c = counter + 1
		}
		if subtle.ConstantTimeCompare([]byte(hotp(key, c)), []byte(code)) == 1 {
			return true
		}
	}
	return false
}

// hotp implements RFC 4226 with SHA-1, which is what RFC 6238 specifies for the
// widely deployed TOTP profile (authenticator apps do not support SHA-256).
func hotp(key []byte, counter uint64) string {
	var buf [8]byte
	binary.BigEndian.PutUint64(buf[:], counter)

	mac := hmac.New(sha1.New, key)
	mac.Write(buf[:])
	sum := mac.Sum(nil)

	// Dynamic truncation: the low nibble of the last byte selects a 4-byte
	// window, and the high bit is masked off to stay positive.
	offset := sum[len(sum)-1] & 0x0f
	value := (uint32(sum[offset]&0x7f) << 24) |
		(uint32(sum[offset+1]) << 16) |
		(uint32(sum[offset+2]) << 8) |
		uint32(sum[offset+3])

	mod := uint32(1)
	for i := 0; i < TOTPDigits; i++ {
		mod *= 10
	}
	return fmt.Sprintf("%0*d", TOTPDigits, value%mod)
}

// decodeSecret normalizes a base32 secret for HMAC use.
func decodeSecret(secret string) ([]byte, error) {
	s := strings.ToUpper(strings.TrimSpace(secret))
	// Accept the spaced form authenticator apps display.
	s = strings.NewReplacer(" ", "", "-", "").Replace(s)
	// Tolerate padded input even though generation omits padding.
	s = strings.TrimRight(s, "=")
	if s == "" {
		return nil, fmt.Errorf("empty TOTP secret")
	}
	key, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(s)
	if err != nil {
		return nil, fmt.Errorf("invalid TOTP secret: %w", err)
	}
	return key, nil
}

// ProvisioningURI builds an otpauth:// URI for an authenticator application.
//
// It is returned instead of a QR image because rendering one would need an image
// encoder and a dependency; the URI is what a QR code encodes, and every
// authenticator can also accept it pasted directly.
func ProvisioningURI(secret, account, issuer string) string {
	if account == "" {
		account = "admin"
	}
	if issuer == "" {
		issuer = "YambRouter"
	}
	label := url.PathEscape(issuer + ":" + account)
	params := url.Values{}
	params.Set("secret", secret)
	params.Set("issuer", issuer)
	params.Set("algorithm", "SHA1")
	params.Set("digits", fmt.Sprintf("%d", TOTPDigits))
	params.Set("period", fmt.Sprintf("%d", int(TOTPPeriod.Seconds())))
	return "otpauth://totp/" + label + "?" + params.Encode()
}

// GenerateRecoveryCodes returns single-use recovery codes.
//
// A second factor that can lock an operator out of their own gateway is a
// liability, so recovery codes are provided rather than leaving the only way in
// behind a phone that may be lost.
func GenerateRecoveryCodes(n int) ([]string, error) {
	if n <= 0 {
		n = 8
	}
	out := make([]string, 0, n)
	for i := 0; i < n; i++ {
		buf := make([]byte, 5)
		if _, err := rand.Read(buf); err != nil {
			return nil, fmt.Errorf("generate recovery code: %w", err)
		}
		enc := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(buf)
		// Group for legibility when transcribed by hand.
		if len(enc) >= 8 {
			out = append(out, enc[:4]+"-"+enc[4:8])
		} else {
			out = append(out, enc)
		}
	}
	return out, nil
}
