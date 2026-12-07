package proxy

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/yambrouter/yambrouter/internal/driver"
	"github.com/yambrouter/yambrouter/internal/llm/codec"
	"github.com/yambrouter/yambrouter/internal/llm/ir"
	"github.com/yambrouter/yambrouter/internal/llm/pipeline"
	"github.com/yambrouter/yambrouter/internal/metrics"
	"github.com/yambrouter/yambrouter/internal/model"
	"github.com/yambrouter/yambrouter/internal/resilience"
	"github.com/yambrouter/yambrouter/internal/router"
	"github.com/yambrouter/yambrouter/internal/transport"
)

// candidateTransport performs the upstream HTTP exchange for one pipeline
// candidate. It owns everything the protocol layer must not know about:
// connection pooling, per-provider credentials, concurrency limits, rate
// limits and circuit state.
type candidateTransport struct {
	transports  *transport.Manager
	limiter     *resilience.ConcurrencyLimiter
	rateLimiter *resilience.RateLimiter
	cb          *resilience.CircuitBreaker

	// providerByID holds the full provider model (credentials, driver, meta)
	// keyed by ID, because the pipeline carries only what it needs.
	mu           sync.RWMutex
	providerByID map[string]model.Provider

	// onQuotaExhausted marks a provider as out of credit.
	onQuotaExhausted func(providerID string)
}

// isQuotaResponse peeks at an error body to decide whether it reports an
// exhausted balance. The body is restored so the pipeline can still read it.
func isQuotaResponse(mp model.Provider, status int, resp *http.Response) bool {
	if resp == nil || resp.Body == nil {
		return false
	}
	if status != http.StatusBadRequest && status != http.StatusPaymentRequired &&
		status != http.StatusForbidden && status != http.StatusTooManyRequests {
		return false
	}
	peek, err := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	_ = resp.Body.Close()
	if err != nil {
		return false
	}
	resp.Body = io.NopCloser(bytes.NewReader(peek))

	typ, _ := codec.ClassifyByStatus(status, string(peek))
	return typ == "quota"
}

// register records the full provider records for the candidates that routing
// selected, so the transport can apply their credentials.
func (t *candidateTransport) register(candidates []model.Provider) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.providerByID == nil {
		t.providerByID = map[string]model.Provider{}
	}
	for _, c := range candidates {
		t.providerByID[c.ID] = c
	}
}

// lookup returns the provider record for an ID.
func (t *candidateTransport) lookup(id string) (model.Provider, bool) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	p, ok := t.providerByID[id]
	return p, ok
}

// Admission-control refusals. These are reported as RejectedError so the
// pipeline moves to the next candidate without spending the retry budget: the
// gateway declined to make the call, so there is no upstream failure to back
// off from.
var (
	errConcurrencyLimit = &pipeline.RejectedError{Reason: "concurrency limit exceeded"}
	errRateLimit        = &pipeline.RejectedError{Reason: "rate limit (RPM) exceeded"}
	errCircuitOpen      = &pipeline.RejectedError{Reason: "circuit breaker open"}
)

// Do implements pipeline.Transport.
func (t *candidateTransport) Do(
	ctx context.Context,
	p pipeline.Provider,
	format ir.APIFormat,
	path string,
	body []byte,
	headers http.Header,
) (*http.Response, error) {
	mp, ok := t.lookup(p.ID)
	if !ok {
		return nil, fmt.Errorf("unknown provider %s", p.ID)
	}

	// A provider already known to be out of credit is refused locally, so a
	// depleted channel is not contacted once per request.
	//
	// The allowance mode decides whether that is right. A pay-as-you-go
	// balance and a subscription package both block while exhausted, but for
	// different reasons: a pay-as-you-go balance stays empty until the
	// operator tops it up, while a package is restored on its period. An
	// unlimited channel is never blocked, because the gateway has no basis to
	// judge it and wrongly skipping it takes a working channel out of
	// rotation.
	if driver.BlocksNow(mp.Quota, driver.QuotaModeForProvider(&mp), time.Now()) {
		return nil, &pipeline.RejectedError{Reason: "provider has no remaining quota"}
	}

	// Admission control. A rejected candidate is not an upstream failure: it
	// simply moves the request to the next candidate.
	if !t.limiter.Acquire(mp.ID, mp.ConcurrencyLimit) {
		return nil, errConcurrencyLimit
	}
	release := func() { t.limiter.Release(mp.ID, mp.ConcurrencyLimit) }

	if mp.Meta != nil && mp.Meta.RateLimitRPM > 0 {
		if !t.rateLimiter.Allow(mp.ID, mp.Meta.RateLimitRPM) {
			release()
			return nil, errRateLimit
		}
	}
	if t.cb != nil && !t.cb.Allow(mp.ID) {
		release()
		return nil, errCircuitOpen
	}

	targetURL, err := buildUpstreamURL(&mp, path, format)
	if err != nil {
		release()
		if t.cb != nil {
			// The caller's circuit slot has to be handed back, or the provider
			// stays half-open with a probe that will never report.
			t.cb.RecordFailure(mp.ID)
		}
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(body))
	if err != nil {
		release()
		if t.cb != nil {
			t.cb.RecordFailure(mp.ID)
		}
		return nil, err
	}

	// Client headers first, then protocol headers, then credentials: later
	// layers must be able to override earlier ones.
	for k, vv := range headers {
		for _, v := range vv {
			req.Header.Add(k, v)
		}
	}
	provDriver := driver.Get(mp.Driver)
	provDriver.ApplyHeaders(&mp, &req.Header)

	// Forward the client address when the provider is configured to want it.
	// Some upstreams use it for regional routing or abuse controls, and the
	// gateway is otherwise a black box to them. Off by default because it
	// leaks client topology.
	if mp.Meta != nil && mp.Meta.PreserveClientIP {
		if clientIP := clientIPFromContext(ctx); clientIP != "" {
			prior := req.Header.Get("X-Forwarded-For")
			if prior != "" {
				req.Header.Set("X-Forwarded-For", prior+", "+clientIP)
			} else {
				req.Header.Set("X-Forwarded-For", clientIP)
			}
			if req.Header.Get("X-Real-IP") == "" {
				req.Header.Set("X-Real-IP", clientIP)
			}
		}
	}
	if mp.Meta != nil {
		for k, v := range mp.Meta.CustomHeaders {
			req.Header.Set(k, v)
		}
	}
	if err := applyTransportOverrides(&mp, format, req); err != nil {
		release()
		return nil, err
	}

	resp, err := t.transports.Client(&mp).Do(req)
	if err != nil {
		release()
		if t.cb != nil {
			t.cb.RecordFailure(mp.ID)
		}
		return nil, err
	}

	// Update circuit state from the status code. 5xx and 429 indicate an
	// unhealthy provider; other 4xx are the client's fault and must not trip
	// the breaker.
	status := resp.StatusCode
	if status >= 500 || status == http.StatusTooManyRequests {
		if t.cb != nil {
			cooldown := retryAfterDuration(resp.Header)
			if cooldown > 0 {
				t.cb.RecordFailureWithCooldown(mp.ID, cooldown)
			} else {
				t.cb.RecordFailure(mp.ID)
			}
		}
	} else if status < 400 && t.cb != nil {
		t.cb.RecordSuccess(mp.ID)
	}

	// A depleted-balance response is recorded against the provider so routing
	// skips it until the balance is refreshed. Without this the same dead
	// channel is retried on every request.
	//
	// The allowance mode decides whether that is right. An unlimited channel
	// is exempt: the gateway has no balance to judge, so an upstream error
	// there is an upstream error, not proof that the allowance ran out, and
	// retiring it would take a working channel out of rotation. A plan whose
	// period end is unknown is handled the same way, because the gateway
	// cannot tell when the allowance comes back.
	if status >= 400 && t.onQuotaExhausted != nil {
		mode := driver.QuotaModeForProvider(&mp)
		if driver.RetiresOnQuotaError(mode, mp.Quota) && isQuotaResponse(mp, status, resp) {
			t.onQuotaExhausted(mp.ID)
		}
	}

	// The concurrency slot must stay held while the body is being consumed:
	// for a stream that can be minutes. Releasing on close ties the slot to
	// the actual lifetime of the exchange.
	resp.Body = &releaseOnClose{ReadCloser: resp.Body, release: release}
	return resp, nil
}

// releaseOnClose releases a concurrency slot when the response body is closed.
type releaseOnClose struct {
	io.ReadCloser
	release func()
	once    sync.Once
}

func (r *releaseOnClose) Close() error {
	err := r.ReadCloser.Close()
	r.once.Do(func() {
		if r.release != nil {
			r.release()
		}
	})
	return err
}

// applyTransportOverrides lets the protocol family adjust the outgoing request
// for credentials that are not part of the driver's static configuration.
// Codex is the motivating case: its bearer token comes from an OAuth flow.
func applyTransportOverrides(mp *model.Provider, format ir.APIFormat, req *http.Request) error {
	// Reserved for transports that need per-request credential injection.
	return nil
}

// retryAfterDuration parses a Retry-After header, tolerating both the
// delta-seconds and HTTP-date forms.
func retryAfterDuration(h http.Header) time.Duration {
	return pipeline.RetryAfterDuration(h)
}

// probeProvider performs a driver-level health check for one provider.
// It is used by the background prober, not by the request path.
func (h *Handler) probeProvider(providerID string) (int64, error) {
	p, ok := h.registeredProvider(providerID)
	if !ok {
		// Fall back to the store: the prober may run before any request has
		// registered candidates.
		stored, err := h.store.GetProvider(providerID)
		if err != nil || stored == nil {
			return 0, fmt.Errorf("provider %s not found", providerID)
		}
		p = *stored
	}
	if p.Status != "active" {
		return 0, fmt.Errorf("provider %s is %s", providerID, p.Status)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	latency, err := driver.Get(p.Driver).Ping(ctx, &p)
	_ = h.store.UpdateProviderLatency(p.ID, latency)

	// Reconcile the circuit breaker with the probe result. Without this a
	// provider that recovered on its own would stay excluded from the
	// candidate pool until cooldown expiry, and the half-open transition would
	// never actually be exercised.
	if err == nil {
		h.cb.RecordSuccess(p.ID)
	} else {
		h.cb.RecordFailure(p.ID)
	}
	metrics.SetCircuit(p.ID, circuitNumericState(h.cb, p.ID))
	return latency, err
}

// probeTargets lists the providers eligible for background probing.
func (h *Handler) probeTargets() []resilience.ProbeTarget {
	providers, err := h.store.ListProviders()
	if err != nil {
		return nil
	}
	out := make([]resilience.ProbeTarget, 0, len(providers))
	for _, p := range providers {
		if p.Status != "active" {
			continue
		}
		out = append(out, resilience.ProbeTarget{ID: p.ID})
	}
	return out
}

// buildUpstreamURL joins the provider base URL with the endpoint path using
// the driver's canonicalization rules, so /v1 duplication is avoided.
func buildUpstreamURL(mp *model.Provider, path string, format ir.APIFormat) (string, error) {
	base := strings.TrimRight(mp.BaseURL, "/")
	if base == "" {
		base = driver.Get(mp.Driver).Spec().DefaultBaseURL
	}
	if base == "" {
		return "", fmt.Errorf("provider %s has no base URL", mp.ID)
	}
	if path == "" {
		path = "/v1/chat/completions"
	}

	// Gemini addresses the model through the path and expects the version
	// segment in the base URL, so it is joined directly.
	if format == ir.FormatGeminiContents {
		if !strings.HasSuffix(base, "/v1beta") && !strings.HasSuffix(base, "/v1") {
			base += "/v1beta"
		}
		return base + "/" + strings.TrimLeft(path, "/"), nil
	}

	return driver.Get(mp.Driver).CanonicalEndpoint(mp, path), nil
}

// endpointsForProvider derives the provider's capability surface.
//
// An explicitly configured surface wins. Otherwise the surface is derived from
// the legacy Protocol field, so providers saved before capability surfaces
// existed keep working with no migration.
func endpointsForProvider(p model.Provider) []ir.Endpoint {
	var eps []ir.Endpoint

	for _, configured := range p.Endpoints {
		f, ok := ir.ParseAPIFormat(configured.APIFormat)
		if !ok || f == "" {
			continue
		}
		if ir.SupportsFormat(eps, f) {
			continue
		}
		eps = append(eps, ir.Endpoint{
			Format:    f,
			Path:      configured.Path,
			Transport: configured.Transport,
		})
	}
	if len(eps) > 0 {
		return eps
	}

	// Fallback: derive from the legacy single-protocol field.
	format, ok := ir.ParseAPIFormat(p.Protocol)
	if !ok || format == "" {
		format = ir.FormatAnthropicMessages
	}
	eps = append(eps, ir.Endpoint{Format: format})

	// Meta.Protocols is an older extension point; keep honoring it.
	if p.Meta != nil {
		for _, extra := range p.Meta.Protocols {
			if f, ok := ir.ParseAPIFormat(extra); ok && !ir.SupportsFormat(eps, f) {
				eps = append(eps, ir.Endpoint{Format: f})
			}
		}
	}
	return eps
}

// preferredFormatsFor returns the configured protocol preference order for a
// model, or nil when the provider has no override for it.
//
// The model is matched against both the client-facing name and the provider's
// resolved alias, so an override written against either spelling takes effect.
// Matching uses the same pattern language as routing rules and the model
// allow-list (exact, glob, regex, or a trailing-* prefix), because an operator
// who writes claude-* here reasonably expects it to behave like claude-* there.
func preferredFormatsFor(p model.Provider, modelName string) []ir.APIFormat {
	if len(p.ModelProtocols) == 0 || modelName == "" {
		return nil
	}
	for _, mp := range p.ModelProtocols {
		if !mp.IsEnabled() || !modelProtocolMatches(mp.Model, modelName) {
			continue
		}
		var out []ir.APIFormat
		seen := map[ir.APIFormat]bool{}
		for _, raw := range mp.APIFormats {
			f, ok := ir.ParseAPIFormat(raw)
			if !ok || seen[f] {
				continue
			}
			seen[f] = true
			out = append(out, f)
		}
		return out
	}
	return nil
}

// modelProtocolMatches reports whether a ModelProtocol entry applies to a model
// name. An empty pattern matches nothing, so a half-filled form row cannot
// silently capture every model.
func modelProtocolMatches(pattern, modelName string) bool {
	pattern = strings.TrimSpace(pattern)
	if pattern == "" {
		return false
	}
	if pattern == modelName {
		return true
	}
	return router.MatchPattern(pattern, modelName)
}

// buildPipelineProviders converts router candidates into pipeline providers,
// resolving each candidate's upstream model name.
func buildPipelineProviders(candidates []model.Provider, resolvedModel string) []pipeline.Provider {
	out := make([]pipeline.Provider, 0, len(candidates))
	for _, c := range candidates {
		upstreamModel := router.ResolveProviderModel(c, resolvedModel)

		// A per-model protocol override may be keyed by either the client's
		// model name or the provider's alias, so both spellings are tried.
		preferred := preferredFormatsFor(c, resolvedModel)
		if preferred == nil {
			preferred = preferredFormatsFor(c, upstreamModel)
		}

		out = append(out, pipeline.Provider{
			ID:               c.ID,
			Name:             c.Name,
			BaseURL:          c.BaseURL,
			Endpoints:        endpointsForProvider(c),
			PreferredFormats: preferred,
			// Whether an exhausted channel is skipped depends on its
			// allowance mode: a pay-as-you-go balance and a plan block, an
			// unlimited channel does not. The mode is resolved here because
			// this is where a channel is taken out of the candidate list.
			Depleted:  driver.BlocksNow(c.Quota, driver.QuotaModeForProvider(&c), time.Now()),
			ModelName: upstreamModel,
		})
	}
	return out
}
