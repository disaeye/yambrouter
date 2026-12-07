package pipeline

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/yambrouter/yambrouter/internal/llm/codec"
	"github.com/yambrouter/yambrouter/internal/llm/ir"
)

// Provider is what the pipeline needs to know about one upstream candidate.
// It is an interface so routing, storage and transport stay outside this
// package and remain independently testable.
type Provider struct {
	// ID identifies the candidate.
	ID string
	// Name is for logs.
	Name string
	// BaseURL is the upstream root.
	BaseURL string
	// Endpoints is the provider's capability surface.
	Endpoints []ir.Endpoint
	// PreferredFormats is an optional per-model protocol priority.
	PreferredFormats []ir.APIFormat
	// Depleted marks a provider known to have no credit.
	Depleted bool
	// ModelName is the upstream model name to send for this candidate. It
	// differs from the client's requested model when routing rewrites it or
	// the provider declares an alias.
	ModelName string
}

// Request carries everything needed for one dispatch.
type Request struct {
	// InFormat is the protocol the client spoke.
	InFormat ir.APIFormat
	// RequestType is the semantic kind.
	RequestType ir.RequestType
	// IR is the decoded request.
	IR *ir.Request
	// Body is the original client body, used for the passthrough fast path.
	Body []byte
	// Headers are the client headers, forwarded where appropriate.
	Headers http.Header
	// Envelope carries routing identity and collects losses.
	Envelope *ir.Envelope
	// Candidates are the pre-resolved upstreams, in preference order. When
	// set they take precedence over Config.Resolve, which lets routing stay
	// entirely outside the pipeline.
	Candidates []Provider
	// IRModified reports that the IR no longer matches Body, which invalidates
	// the passthrough fast path.
	IRModified bool
}

// Response is the outcome of a dispatch.
type Response struct {
	// Provider is the candidate that served the request.
	Provider Provider
	// Format is the protocol actually used upstream.
	Format ir.APIFormat
	// Passthrough reports whether the body was forwarded verbatim.
	Passthrough bool
	// StatusCode is the upstream HTTP status.
	StatusCode int
	// Body is the upstream response body for non-streaming responses.
	Body []byte
	// Stream is set for streaming responses; the caller must consume it.
	Stream codec.FrameStream
	// StreamTap observes usage while the caller consumes Stream.
	StreamTap *UsageTap
	// Usage is populated for non-streaming responses.
	Usage ir.Usage
	// StopReason is the terminal reason for non-streaming responses.
	StopReason ir.StopReason
	// Attempts is how many upstream calls were made.
	Attempts int
	// Chain records each attempt for the decision log.
	Chain []Attempt
	// Losses accumulates conversion losses across all attempts.
	Losses *ir.LossSet
	// UpstreamHeaders carries the response headers worth propagating.
	UpstreamHeaders http.Header
}

// Attempt records one upstream try.
type Attempt struct {
	ProviderID   string
	ProviderName string
	Format       ir.APIFormat
	Action       string
	StatusCode   int
	LatencyMs    int64
	Err          string
	// Losses are the losses attributable to this attempt's encoding.
	Losses []ir.Loss
}

// Transport performs the upstream HTTP exchange. Implementations own
// authentication, proxies and connection pooling.
type Transport interface {
	// Do sends the encoded request. The caller closes resp.Body.
	Do(ctx context.Context, p Provider, format ir.APIFormat, path string, body []byte, headers http.Header) (*http.Response, error)
}

// ResolveFunc returns the ordered candidates for a request.
type ResolveFunc func(ctx context.Context, req *Request) ([]Provider, error)

// Config configures the pipeline.
type Config struct {
	// Codecs resolves codecs by format.
	Codecs *codec.Registry
	// Resolve returns ordered candidates.
	Resolve ResolveFunc
	// Transport performs the upstream call.
	Transport Transport
	// Retry bounds attempts.
	Retry RetryPolicy
	// Defaults supplies encoder fallbacks.
	Defaults codec.Defaults
	// DetectEmptyStreams retries a stream that produced no content.
	DetectEmptyStreams bool
	// ModelLimits clamp per-model output-token ceilings.
	ModelLimits []ModelLimit
	// Clock allows tests to control time.
	Clock func() time.Time
	// Sleep allows tests to avoid real waiting.
	Sleep func(ctx context.Context, d time.Duration) error
	// ObserveAttempt, when set, is called after each upstream attempt with its
	// outcome. It exists so tracing can see the failover chain without this
	// package importing a tracer: the pipeline stays free of observability
	// concerns, and a nil hook costs one branch.
	ObserveAttempt func(Attempt)
	// AttemptObserverFromRequest, when set, resolves a per-request observer from
	// the envelope. It takes precedence over ObserveAttempt so a span can be
	// attributed to the trace that made the request rather than to a global
	// hook. Returning nil means "no observer for this request".
	AttemptObserverFromRequest func(env *ir.Envelope) func(Attempt)
}

// Pipeline dispatches requests across mixed-protocol providers.
type Pipeline struct {
	cfg Config
}

// New builds a pipeline.
func New(cfg Config) (*Pipeline, error) {
	if cfg.Codecs == nil {
		return nil, errors.New("pipeline: a codec registry is required")
	}
	if cfg.Transport == nil {
		return nil, errors.New("pipeline: a transport is required")
	}
	if cfg.Retry.MaxAttempts == 0 {
		cfg.Retry = DefaultRetryPolicy()
	}
	if cfg.ModelLimits == nil {
		cfg.ModelLimits = DefaultModelLimits()
	}
	if cfg.Clock == nil {
		cfg.Clock = time.Now
	}
	if cfg.Sleep == nil {
		cfg.Sleep = sleepContext
	}
	return &Pipeline{cfg: cfg}, nil
}

func sleepContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// recordAttempt appends an attempt to the result chain and notifies the
// observer hook, if one is installed.
//
// Funnelling every append through one helper keeps the failover chain and any
// trace consumers in sync by construction: an attempt visible in the decision
// log is always visible to the observer, and vice versa. Adding a hook call at
// each of the six append sites instead would eventually miss one.
// RetryPolicy returns the retry budget this pipeline enforces, for callers
// that need to report it rather than apply it.
func (p *Pipeline) RetryPolicy() RetryPolicy {
	return p.cfg.Retry
}

func (p *Pipeline) recordAttempt(out *Response, env *ir.Envelope, a Attempt) {
	out.Chain = append(out.Chain, a)
	if p.cfg.AttemptObserverFromRequest != nil && env != nil {
		if obs := p.cfg.AttemptObserverFromRequest(env); obs != nil {
			obs(a)
			return
		}
	}
	if p.cfg.ObserveAttempt != nil {
		p.cfg.ObserveAttempt(a)
	}
}

// Dispatch runs a request against the candidate list until one succeeds or the
// retry budget is exhausted.
//
// The IR is decoded once by the caller; this method re-encodes per candidate
// because different candidates may speak different protocols, and re-encodes
// only the body, never the semantics.
func (p *Pipeline) Dispatch(ctx context.Context, req *Request) (*Response, error) {
	if req == nil || req.IR == nil {
		return nil, errors.New("pipeline: request and IR are required")
	}
	start := p.cfg.Clock()

	// Clamp the output budget to the target model's ceiling before anything is
	// encoded, so no codec has to know about model limits. A modification makes
	// the original body stale, which disables the passthrough fast path.
	if ApplyModelLimits(req.IR, p.cfg.ModelLimits) {
		req.IRModified = true
	}

	candidates := req.Candidates
	if len(candidates) == 0 {
		if p.cfg.Resolve == nil {
			return nil, fmt.Errorf("pipeline: no candidates supplied and no resolver configured")
		}
		resolved, err := p.cfg.Resolve(ctx, req)
		if err != nil {
			return nil, fmt.Errorf("pipeline: resolve candidates: %w", err)
		}
		candidates = resolved
	}
	if len(candidates) == 0 {
		return nil, fmt.Errorf("pipeline: no candidate providers available")
	}

	out := &Response{Losses: &ir.LossSet{}}
	if req.Envelope != nil && req.Envelope.Losses != nil {
		out.Losses = req.Envelope.Losses
	}

	attempt := 0
	for i, candidate := range candidates {
		if candidate.Depleted {
			p.recordAttempt(out, req.Envelope, Attempt{
				ProviderID:   candidate.ID,
				ProviderName: candidate.Name,
				Action:       "skipped_depleted",
			})
			continue
		}

		remaining := len(candidates) - i - 1
		if p.cfg.Retry.MaxAttempts > 0 && attempt >= p.cfg.Retry.MaxAttempts {
			break
		}

		attempt++
		attemptStart := p.cfg.Clock()

		// Select the outbound protocol for this candidate.
		choice, err := SelectFormat(SelectionInput{
			InFormat:    req.InFormat,
			Request:     req.IR,
			RequestType: req.RequestType,
			Endpoints:   candidate.Endpoints,
			Preferred:   candidate.PreferredFormats,
			Capabilities: func(f ir.APIFormat) (ir.Capability, bool) {
				c, ok := p.cfg.Codecs.For(f)
				if !ok {
					return ir.Capability{}, false
				}
				return c.Capability(), true
			},
		})
		if err != nil {
			p.recordAttempt(out, req.Envelope, Attempt{
				ProviderID:   candidate.ID,
				ProviderName: candidate.Name,
				Action:       "no_capable_format",
				Err:          err.Error(),
				LatencyMs:    p.cfg.Clock().Sub(attemptStart).Milliseconds(),
			})
			continue
		}

		if req.IRModified {
			choice.Passthrough = false
		}

		body, err := p.encodeFor(req, candidate, choice, out.Losses, out)
		if err != nil {
			p.recordAttempt(out, req.Envelope, Attempt{
				ProviderID:   candidate.ID,
				ProviderName: candidate.Name,
				Format:       choice.Format,
				Action:       "encode_failed",
				Err:          err.Error(),
				LatencyMs:    p.cfg.Clock().Sub(attemptStart).Milliseconds(),
			})
			continue
		}

		action := "priority_dispatch"
		if i > 0 {
			action = "fallback_retry"
		}
		if choice.Passthrough {
			action = "passthrough"
		}

		// Resolve the request path.
		outCodec, _ := p.cfg.Codecs.For(choice.Format)
		op := codec.OpGenerate
		switch {
		case req.RequestType == ir.RequestEmbedding:
			op = codec.OpEmbeddings
		case req.IR.Stream:
			op = codec.OpStream
		}
		path := p.pathFor(outCodec, candidate, req.IR, op)

		headers := p.headersFor(outCodec, req, candidate)

		resp, err := p.cfg.Transport.Do(ctx, candidate, choice.Format, path, body, headers)
		latency := p.cfg.Clock().Sub(attemptStart).Milliseconds()

		if err != nil {
			rejected := IsRejected(err)
			p.recordAttempt(out, req.Envelope, Attempt{
				ProviderID:   candidate.ID,
				ProviderName: candidate.Name,
				Format:       choice.Format,
				Action:       action,
				StatusCode:   http.StatusTooManyRequests,
				LatencyMs:    latency,
				Err:          err.Error(),
			})
			if rejected {
				// Admission control declined this candidate locally. Move on
				// immediately: no upstream was contacted, so there is nothing
				// to back off from, and the attempt should not count against
				// the budget.
				attempt--
				continue
			}
			// A transport error is retryable.
			decision := p.cfg.Retry.Evaluate(attempt, &ir.Error{Type: ir.ErrNetwork}, "", p.cfg.Clock().Sub(start), remaining)
			if !decision.Retry {
				continue
			}
			if err := p.cfg.Sleep(ctx, decision.Delay); err != nil {
				return out, err
			}
			continue
		}

		// Classify an error status before considering the response successful.
		if resp.StatusCode >= 400 {
			errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
			resp.Body.Close()
			irErr := outCodec.DecodeError(resp.StatusCode, errBody)

			p.recordAttempt(out, req.Envelope, Attempt{
				ProviderID:   candidate.ID,
				ProviderName: candidate.Name,
				Format:       choice.Format,
				Action:       action,
				StatusCode:   resp.StatusCode,
				LatencyMs:    latency,
				Err:          irErr.Message,
			})

			decision := p.cfg.Retry.Evaluate(
				attempt, irErr,
				RetryAfterFromHeader(resp.Header),
				p.cfg.Clock().Sub(start), remaining,
			)
			if !decision.Retry {
				// Out of budget: surface the last upstream error.
				out.Attempts = attempt
				return out, &UpstreamError{Status: resp.StatusCode, Err: irErr}
			}
			if err := p.cfg.Sleep(ctx, decision.Delay); err != nil {
				return out, err
			}
			continue
		}

		// Success.
		out.Provider = candidate
		out.Format = choice.Format
		out.Passthrough = choice.Passthrough
		out.StatusCode = resp.StatusCode
		out.Attempts = attempt
		p.recordAttempt(out, req.Envelope, Attempt{
			ProviderID:   candidate.ID,
			ProviderName: candidate.Name,
			Format:       choice.Format,
			Action:       action,
			StatusCode:   resp.StatusCode,
			LatencyMs:    latency,
		})

		if req.IR.Stream && isEventStream(resp.Header) {
			stream, err := outCodec.DecodeStream(resp.Body, out.Losses)
			if err != nil {
				resp.Body.Close()
				out.Chain[len(out.Chain)-1].Err = err.Error()
				continue
			}
			// The upstream body carries the provider concurrency slot and the
			// pooled connection; closing it is what gives both back. Binding
			// that close to the stream means the slot is held for exactly the
			// lifetime of the client transfer and released on every ending,
			// including a client that disconnects before the last frame.
			tap := NewUsageTap(&bodyClosingStream{FrameStream: stream, body: resp.Body})
			out.Stream = tap
			out.StreamTap = tap
			out.UpstreamHeaders = resp.Header
			return out, nil
		}

		// Non-streaming (or a stream that the upstream returned as JSON).
		respBody, readErr := io.ReadAll(resp.Body)
		resp.Body.Close()
		if readErr != nil {
			out.Chain[len(out.Chain)-1].Err = readErr.Error()
			decision := p.cfg.Retry.Evaluate(attempt, &ir.Error{Type: ir.ErrNetwork}, "", p.cfg.Clock().Sub(start), remaining)
			if !decision.Retry {
				return out, &UpstreamError{Status: resp.StatusCode, Err: &ir.Error{Type: ir.ErrNetwork, Message: readErr.Error()}}
			}
			if err := p.cfg.Sleep(ctx, decision.Delay); err != nil {
				return out, err
			}
			continue
		}

		if req.RequestType == ir.RequestEmbedding {
			// Embedding responses are their own shape; the caller converts them
			// back to the client protocol.
			out.UpstreamHeaders = resp.Header
			out.Body = respBody
			out.Attempts = attempt
			return out, nil
		}

		irResp, decErr := outCodec.DecodeResponse(respBody, out.Losses)
		if decErr != nil {
			out.Chain[len(out.Chain)-1].Err = decErr.Error()
			continue
		}
		if irResp.Error != nil {
			out.Chain[len(out.Chain)-1].Err = irResp.Error.Message
			decision := p.cfg.Retry.Evaluate(attempt, irResp.Error, "", p.cfg.Clock().Sub(start), remaining)
			if !decision.Retry {
				return out, &UpstreamError{Status: resp.StatusCode, Err: irResp.Error}
			}
			if err := p.cfg.Sleep(ctx, decision.Delay); err != nil {
				return out, err
			}
			continue
		}

		out.UpstreamHeaders = resp.Header
		out.Usage = irResp.Usage
		out.Body = respBody
		if len(irResp.Choices) > 0 {
			out.StopReason = irResp.Choices[0].StopReason
		}
		return out, nil
	}

	out.Attempts = attempt
	return out, fmt.Errorf("pipeline: all %d candidate attempt(s) failed", attempt)
}

// encodeFor produces the upstream body for one candidate, recording losses.
//
// The candidate may rewrite the model name (routing target or provider alias),
// so the IR is copied and adjusted rather than mutated: the same IR is encoded
// again for the next candidate if this attempt fails.
func (p *Pipeline) encodeFor(
	req *Request,
	candidate Provider,
	choice FormatChoice,
	losses *ir.LossSet,
	out *Response,
) ([]byte, error) {
	// Fast path: identical protocol and the caller allowed passthrough means
	// the original body is forwarded unchanged.
	if choice.Passthrough && len(req.Body) > 0 {
		return req.Body, nil
	}

	outCodec, ok := p.cfg.Codecs.For(choice.Format)
	if !ok {
		return nil, fmt.Errorf("no codec for format %s", choice.Format)
	}

	irReq := req.IR
	if candidate.ModelName != "" && candidate.ModelName != irReq.Model {
		copyReq := *irReq
		copyReq.Model = candidate.ModelName
		irReq = &copyReq
	}

	attemptLosses := &ir.LossSet{}
	defaults := p.cfg.Defaults
	if defaults.Model == "" {
		defaults.Model = irReq.Model
	}
	if req.Envelope != nil {
		defaults.RequestID = req.Envelope.RequestID
	}

	// Embeddings travel through their own encoder: the chat request shape does
	// not apply to them.
	var (
		body []byte
		err  error
	)
	if req.RequestType == ir.RequestEmbedding {
		ec, isEmbedding := p.cfg.Codecs.EmbeddingCodecFor(choice.Format)
		if !isEmbedding {
			return nil, fmt.Errorf("format %s does not support embeddings", choice.Format)
		}
		body, err = ec.EncodeEmbeddingRequest(irReq, codec.EncodeOptions{
			Losses:   attemptLosses,
			Defaults: defaults,
		})
	} else {
		body, err = outCodec.EncodeRequest(irReq, codec.EncodeOptions{
			Losses:   attemptLosses,
			Defaults: defaults,
		})
	}
	if err != nil {
		return nil, err
	}

	// Fold this attempt's losses into the accumulated set and the chain.
	for _, l := range attemptLosses.Losses {
		if losses != nil {
			losses.Add(l)
		}
	}
	if len(attemptLosses.Losses) > 0 && len(out.Chain) > 0 {
		out.Chain[len(out.Chain)-1].Losses = attemptLosses.Losses
	}
	return body, nil
}

// pathFor asks the codec for its path, falling back to a protocol default. An
// endpoint-level override always wins, since the operator configured it against
// a specific upstream deployment.
func (p *Pipeline) pathFor(c codec.Codec, candidate Provider, req *ir.Request, op codec.PathOp) string {
	if ep, ok := endpointFor(candidate.Endpoints, c.Format()); ok && ep.Path != "" {
		return ep.Path
	}
	if pb, ok := c.(codec.PathBuilder); ok {
		if path, err := pb.BuildPath(req, op); err == nil {
			return path
		}
	}
	switch c.Format() {
	case ir.FormatAnthropicMessages:
		return "/v1/messages"
	case ir.FormatOpenAIChat:
		return "/v1/chat/completions"
	case ir.FormatOpenAIResponses:
		return "/responses"
	default:
		return "/"
	}
}

func endpointFor(endpoints []ir.Endpoint, f ir.APIFormat) (ir.Endpoint, bool) {
	for _, e := range endpoints {
		if e.Format == f {
			return e, true
		}
	}
	return ir.Endpoint{}, false
}

// headersFor merges the client headers with the codec's protocol headers.
func (p *Pipeline) headersFor(c codec.Codec, req *Request, candidate Provider) http.Header {
	h := http.Header{}
	if req.Headers != nil {
		for k, vv := range req.Headers {
			// Hop-by-hop and encoding headers are never forwarded: forwarding
			// Accept-Encoding would leave the response compressed and break
			// protocol conversion, and the rest are connection-scoped.
			if isHopByHop(k) || isEncodingHeader(k) || isCredentialHeader(k) {
				continue
			}
			for _, v := range vv {
				h.Add(k, v)
			}
		}
	}
	if hp, ok := c.(codec.RequestHeaderProvider); ok {
		for k, v := range hp.RequestHeaders(req.IR) {
			h.Set(k, v)
		}
	}
	return h
}

// isHopByHop reports connection-scoped headers that must not be forwarded.
func isHopByHop(k string) bool {
	switch http.CanonicalHeaderKey(k) {
	case "Connection", "Keep-Alive", "Proxy-Authenticate", "Proxy-Authorization",
		"Te", "Trailer", "Transfer-Encoding", "Upgrade", "Host", "Content-Length":
		return true
	}
	return false
}

// isEncodingHeader reports headers that change the response body encoding.
// They are stripped so the pipeline always reads a decodable body; the
// downstream writer re-applies compression if the client asked for it.
func isEncodingHeader(k string) bool {
	switch http.CanonicalHeaderKey(k) {
	case "Accept-Encoding", "Content-Encoding":
		return true
	}
	return false
}

// isCredentialHeader reports client credentials that must never reach an
// upstream; the provider's own credentials are applied by the transport.
func isCredentialHeader(k string) bool {
	switch http.CanonicalHeaderKey(k) {
	case "Authorization", "X-Api-Key", "X-Admin-Token":
		return true
	}
	return false
}

// isEventStream reports whether a response is a server-sent event stream.
func isEventStream(h http.Header) bool {
	if h == nil {
		return false
	}
	return strings.Contains(strings.ToLower(h.Get("Content-Type")), "text/event-stream")
}

// RejectedError reports that a candidate was refused by the gateway's own
// admission control (concurrency, rate limit, circuit breaker) rather than by
// the upstream. Such a refusal is not an upstream failure: it should move the
// request to the next candidate without consuming the retry budget or waiting
// out a backoff, because nothing upstream was attempted.
type RejectedError struct {
	Reason string
}

// Error implements the error interface.
func (e *RejectedError) Error() string { return e.Reason }

// IsRejected reports whether an error came from admission control.
func IsRejected(err error) bool {
	var re *RejectedError
	return errors.As(err, &re)
}

// UpstreamError wraps a normalized upstream failure with its HTTP status.
type UpstreamError struct {
	Status int
	Err    *ir.Error
}

// Error implements the error interface.
func (e *UpstreamError) Error() string {
	if e == nil || e.Err == nil {
		return "upstream error"
	}
	return fmt.Sprintf("upstream %d: %s", e.Status, e.Err.Message)
}

// Unwrap exposes the normalized error for errors.As.
func (e *UpstreamError) Unwrap() error { return e.Err }
