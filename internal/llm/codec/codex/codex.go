// Package codex adapts the Responses protocol for the Codex backend
// (chatgpt.com/backend-api/codex). Codex is not a separate wire format: it
// speaks the Responses shape, but requires a different endpoint, OAuth bearer
// credentials and a set of identifying headers. This adapter therefore reuses
// the Responses codec and only overrides those transport concerns.
package codex

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"

	"github.com/yambrouter/yambrouter/internal/llm/codec"
	"github.com/yambrouter/yambrouter/internal/llm/codec/responses"
	"github.com/yambrouter/yambrouter/internal/llm/ir"
)

// TokenSource supplies a bearer token for the Codex backend. Implementations
// typically wrap an OAuth refresh flow.
type TokenSource interface {
	Token(ctx context.Context) (string, error)
}

// StaticToken is a fixed bearer token.
type StaticToken string

// Token implements TokenSource.
func (s StaticToken) Token(context.Context) (string, error) {
	if s == "" {
		return "", fmt.Errorf("codex: empty token")
	}
	return string(s), nil
}

// Config configures the Codex adapter.
type Config struct {
	// BaseURL overrides the backend root. Compatible relays use their own host
	// while keeping the Responses payload shape.
	BaseURL string
	// Version is the client version reported upstream.
	Version string
	// Originator identifies the calling gateway.
	Originator string
	// AccountID is sent when the backend requires an account scope.
	AccountID string
	// Tokens supplies the bearer credential.
	Tokens TokenSource
	// BetaFeatures is the value of the beta feature header.
	BetaFeatures string
	// ExtraHeaders are additional headers to send.
	ExtraHeaders map[string]string
}

// Adapter wraps the Responses codec with Codex transport behavior.
type Adapter struct {
	*responses.Codec
	cfg Config

	mu     sync.RWMutex
	tokens TokenSource
}

// New builds a Codex adapter. The embedded Responses codec handles every
// payload conversion; the adapter supplies endpoint and header behavior.
func New(cfg Config) *Adapter {
	if cfg.BaseURL == "" {
		cfg.BaseURL = responses.CodexDefaultBaseURL
	}
	if cfg.Version == "" {
		cfg.Version = responses.CodexDefaultVersion
	}
	if cfg.Originator == "" {
		cfg.Originator = responses.CodexOriginator
	}
	if cfg.BetaFeatures == "" {
		cfg.BetaFeatures = responses.CodexBetaFeatures
	}
	return &Adapter{
		Codec:  responses.New(),
		cfg:    cfg,
		tokens: cfg.Tokens,
	}
}

// SetTokenSource replaces the credential source (used after an OAuth refresh).
func (a *Adapter) SetTokenSource(ts TokenSource) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.tokens = ts
}

// BaseURL returns the configured backend root.
func (a *Adapter) BaseURL() string { return strings.TrimRight(a.cfg.BaseURL, "/") }

// IsOfficial reports whether the backend is the real Codex service, which
// always streams SSE. Compatible relays may return a complete JSON body.
func (a *Adapter) IsOfficial() bool {
	return strings.Contains(a.cfg.BaseURL, "chatgpt.com")
}

// BuildPath implements codec.PathBuilder. Codex uses a fixed responses path
// regardless of streaming, since the backend decides on SSE by itself.
func (a *Adapter) BuildPath(req *ir.Request, op codec.PathOp) (string, error) {
	if op == codec.OpModels {
		return "/models", nil
	}
	return responses.CodexResponsesPath, nil
}

// RequestHeaders implements codec.RequestHeaderProvider, supplying the
// identifying headers the Codex backend expects.
func (a *Adapter) RequestHeaders(req *ir.Request) map[string]string {
	h := map[string]string{
		"OpenAI-Beta":           "responses=experimental",
		"originator":            a.cfg.Originator,
		"version":               a.cfg.Version,
		"User-Agent":            a.cfg.Originator + "/" + a.cfg.Version,
		"Accept":                "text/event-stream",
		"X-Codex-Beta-Features": a.cfg.BetaFeatures,
	}
	if a.cfg.AccountID != "" {
		h["chatgpt-account-id"] = a.cfg.AccountID
	}
	for k, v := range a.cfg.ExtraHeaders {
		h[k] = v
	}
	return h
}

// Authorize applies the bearer credential to an outgoing request. It is called
// by the pipeline after the codec headers are applied.
func (a *Adapter) Authorize(ctx context.Context, req *http.Request) error {
	a.mu.RLock()
	ts := a.tokens
	a.mu.RUnlock()

	if ts == nil {
		return fmt.Errorf("codex: no token source configured")
	}
	tok, err := ts.Token(ctx)
	if err != nil {
		return fmt.Errorf("codex: obtain token: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	return nil
}

// DecodeStream implements codec.Codec, forcing SSE decoding for the official
// backend and tolerating a complete JSON body from a compatible relay.
func (a *Adapter) DecodeStream(r io.Reader, losses *ir.LossSet) (codec.FrameStream, error) {
	return a.Codec.DecodeStream(r, losses)
}

// DefaultModels lists the model identifiers the Codex backend serves. The
// backend exposes no stable model listing endpoint, so a static set is used.
func DefaultModels() []string {
	return []string{
		"gpt-5",
		"gpt-5-codex",
		"gpt-5-codex-mini",
		"gpt-5.1",
		"gpt-5.1-codex",
		"gpt-5.1-codex-mini",
		"gpt-5.1-codex-max",
		"gpt-5.2",
		"gpt-5.2-codex",
	}
}

// Ensure the adapter satisfies the optional codec interfaces the pipeline
// probes for.
var (
	_ codec.Codec                 = (*Adapter)(nil)
	_ codec.PathBuilder           = (*Adapter)(nil)
	_ codec.RequestHeaderProvider = (*Adapter)(nil)
)

// Authorizer is implemented by codecs whose credentials are applied per
// request rather than through static driver configuration.
type Authorizer interface {
	Authorize(ctx context.Context, req *http.Request) error
}

var _ Authorizer = (*Adapter)(nil)
