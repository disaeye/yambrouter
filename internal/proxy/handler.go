package proxy

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yambrouter/yambrouter/internal/config"
	"github.com/yambrouter/yambrouter/internal/db"
	"github.com/yambrouter/yambrouter/internal/driver"
	"github.com/yambrouter/yambrouter/internal/gen"
	"github.com/yambrouter/yambrouter/internal/guardrail"
	"github.com/yambrouter/yambrouter/internal/keylimit"
	"github.com/yambrouter/yambrouter/internal/llm/codec"
	"github.com/yambrouter/yambrouter/internal/llm/codec/anthropic"
	"github.com/yambrouter/yambrouter/internal/llm/codec/gemini"
	"github.com/yambrouter/yambrouter/internal/llm/codec/openaichat"
	"github.com/yambrouter/yambrouter/internal/llm/codec/responses"
	"github.com/yambrouter/yambrouter/internal/llm/ir"
	"github.com/yambrouter/yambrouter/internal/llm/pipeline"
	"github.com/yambrouter/yambrouter/internal/metrics"
	"github.com/yambrouter/yambrouter/internal/model"
	"github.com/yambrouter/yambrouter/internal/pricing"
	"github.com/yambrouter/yambrouter/internal/prompt"
	"github.com/yambrouter/yambrouter/internal/protocol"
	"github.com/yambrouter/yambrouter/internal/resilience"
	"github.com/yambrouter/yambrouter/internal/responsecache"
	"github.com/yambrouter/yambrouter/internal/router"
	"github.com/yambrouter/yambrouter/internal/session"
	"github.com/yambrouter/yambrouter/internal/timeseries"
	"github.com/yambrouter/yambrouter/internal/trace"
	"github.com/yambrouter/yambrouter/internal/transport"
)

// Handler processes streaming and standard LLM requests with fallback.
type Handler struct {
	dispatcher  *router.Dispatcher
	sessions    *session.Store
	cb          *resilience.CircuitBreaker
	limiter     *resilience.ConcurrencyLimiter
	rateLimiter *resilience.RateLimiter
	transports  *transport.Manager
	store       *db.Store

	// codecs resolves the wire protocol implementations.
	codecs *codec.Registry
	// pipeline performs mixed-protocol dispatch.
	pipeline *pipeline.Pipeline
	// defaultModel is used when a request omits the model field.
	defaultModel string
	// registerCandidates hands the resolved provider records to the transport.
	registerCandidates func([]model.Provider)
	// providerLookup resolves a candidate ID back to its full record.
	providerLookup func(string) (model.Provider, bool)
	// keyLimits enforces per-key rate, concurrency and budget limits.
	keyLimits *keylimit.Limiter
	// series keeps recent per-minute metrics for the dashboard.
	series *timeseries.Ring
	// prices turns token usage into money for cost reporting and, when enabled,
	// cost-based routing. Nil means cost accounting is off.
	prices *pricing.Table
	// traces records per-request execution spans. Nil disables tracing.
	traces *trace.Recorder
	// prompts applies gateway-side prompt policy. Nil disables injection.
	prompts *prompt.Engine
	// guardrails inspect request and response content. Nil disables filtering.
	guardrails *guardrail.Engine
	// cache serves repeated identical requests without an upstream call. A nil
	// cache is inert, so caching is off unless installed.
	cache *responsecache.Cache
	// generations runs and tracks generation tasks.
	generations *gen.Executor
	// mediaPrices prices generations per produced item.
	mediaPrices *pricing.MediaTable
	// mediaDirPath is where produced artifacts are stored.
	mediaDirPath string
	// health records probe outcomes.
	health *resilience.HealthTracker
	// modelHealth tracks per-(provider, model) availability observations.
	modelHealth *resilience.ModelHealthTracker
	// prober runs the background probe loop.
	prober *resilience.Prober
	// stopProber ends the background probe loop.
	stopProber context.CancelFunc

	logQueue  chan *model.DecisionLog
	logDone   chan struct{}
	logMu     sync.RWMutex
	logClosed bool
}

// Options configures a Handler.
type Options struct {
	// DefaultModel is used when a request omits the model field.
	DefaultModel string
	// Retry bounds upstream attempts per request.
	Retry pipeline.RetryPolicy
	// DetectEmptyStreams retries a stream that produced no content.
	DetectEmptyStreams bool
	// ProbeInterval is the background health-probe period. Zero disables
	// probing.
	ProbeInterval time.Duration
	// ProbeTimeout bounds a single probe.
	ProbeTimeout time.Duration
	// Prices computes request cost from token usage. Nil disables cost
	// accounting, in which case spend is simply not reported (never as zero,
	// which would read as free).
	Prices *pricing.Table
	// Traces receives per-request execution spans. Nil installs a default
	// bounded recorder, so tracing works out of the box and stays bounded.
	Traces *trace.Recorder
	// Prompts applies gateway-side prompt policy. Nil disables injection.
	Prompts *prompt.Engine
	// Guardrails inspects request and response content. Nil disables filtering,
	// which is the correct default: a gateway that blocks traffic out of the
	// box breaks working deployments.
	Guardrails *guardrail.Engine
	// Cache serves repeated identical requests. Nil disables caching, which is
	// the correct default: a cache changes what a caller receives.
	Cache *responsecache.Cache
}

// NewHandler builds a handler wired to the protocol-neutral pipeline.
func NewHandler(d *router.Dispatcher, s *session.Store, cb *resilience.CircuitBreaker, store *db.Store, opts Options) *Handler {
	if opts.DefaultModel == "" {
		opts.DefaultModel = config.BuiltinDefaultModel
	}
	if opts.Retry.MaxAttempts == 0 {
		opts.Retry = pipeline.DefaultRetryPolicy()
	}

	h := &Handler{
		dispatcher:   d,
		sessions:     s,
		cb:           cb,
		limiter:      resilience.NewConcurrencyLimiter(),
		rateLimiter:  resilience.NewRateLimiter(),
		transports:   transport.NewManager(),
		store:        store,
		codecs:       codec.NewRegistry(anthropic.New(), openaichat.New(), gemini.New(), responses.New()),
		defaultModel: opts.DefaultModel,
		logQueue:     make(chan *model.DecisionLog, 4096),
		logDone:      make(chan struct{}),
	}

	// The pipeline carries only what it needs; credentials and admission
	// control live in the transport implementation.
	trans := &candidateTransport{
		transports:   h.transports,
		limiter:      h.limiter,
		rateLimiter:  h.rateLimiter,
		cb:           cb,
		providerByID: map[string]model.Provider{},
	}

	h.wireProviderLookup(trans)

	p, err := pipeline.New(pipeline.Config{
		Codecs:    h.codecs,
		Transport: trans,
		Retry:     opts.Retry,
		Defaults: codec.Defaults{
			MaxOutputTokens: 8192,
			Model:           opts.DefaultModel,
		},
		DetectEmptyStreams: opts.DetectEmptyStreams,
		// Attribute each attempt to the trace of the request that made it. The
		// tracer rides on the envelope, which is already threaded through
		// Dispatch, so no signature change or global state is needed.
		AttemptObserverFromRequest: func(env *ir.Envelope) func(pipeline.Attempt) {
			if env == nil {
				return nil
			}
			v, ok := env.MetaGet(metaTraceTracer)
			if !ok {
				return nil
			}
			tracer, isTracer := v.(*trace.Tracer)
			if !isTracer || tracer == nil {
				return nil
			}
			return func(a pipeline.Attempt) {
				n := nextAttemptNumber(env)
				span := tracer.StartAttempt(a.ProviderName, env.TargetModel, n)
				if span == nil {
					return
				}
				span.WithLosses(len(a.Losses))
				if a.Err != "" {
					span.EndWithErrorStatus(a.StatusCode, errors.New(a.Err))
					return
				}
				span.EndWithStatus(a.StatusCode)
			}
		},
	})
	if err != nil {
		panic(fmt.Sprintf("proxy: build pipeline: %v", err))
	}
	h.pipeline = p
	h.health = resilience.NewHealthTracker()
	h.modelHealth = resilience.NewModelHealthTracker()
	h.keyLimits = keylimit.New()
	h.series = timeseries.New(timeseries.DefaultBuckets)
	h.prices = opts.Prices
	h.traces = opts.Traces
	h.prompts = opts.Prompts
	h.guardrails = opts.Guardrails
	h.cache = opts.Cache
	if h.cache == nil {
		h.cache = responsecache.New(responsecache.Config{})
	}
	if h.traces == nil {
		h.traces = trace.New(trace.DefaultCapacity)
	}
	go h.processLogs()
	return h
}

// StartProbing launches the background health-probe loop. It is separate from
// NewHandler so tests can run without background probes.
func (h *Handler) StartProbing(ctx context.Context, interval, timeout time.Duration) {
	if interval <= 0 {
		return
	}
	probeCtx, cancel := context.WithCancel(ctx)
	h.stopProber = cancel

	h.prober = resilience.NewProber(
		h.health,
		h.probeProvider,
		h.probeTargets,
		resilience.ProberConfig{
			Interval: interval,
			Timeout:  timeout,
			Workers:  4,
			OnStateChange: func(providerID string, state resilience.HealthState) {
				metrics.SetCircuit(providerID, circuitNumericState(h.cb, providerID))
			},
		},
	)
	go h.prober.Run(probeCtx)
}

// ProbeNow runs one probe round immediately. It is used by the admin console so
// an operator can force a refresh instead of waiting for the next tick.
func (h *Handler) ProbeNow() {
	if h.prober == nil {
		return
	}
	h.prober.ProbeOnce(context.Background())
}

// Health returns the probe tracker.
func (h *Handler) Health() *resilience.HealthTracker { return h.health }

// ModelHealth returns the per-(provider, model) availability tracker.
func (h *Handler) ModelHealth() *resilience.ModelHealthTracker { return h.modelHealth }

// Transports returns the transport manager handling per-provider proxies and pooling.
func (h *Handler) Transports() *transport.Manager { return h.transports }

// StopProbing ends the background probe loop, if running.
func (h *Handler) StopProbing() {
	if h.stopProber != nil {
		h.stopProber()
		h.stopProber = nil
	}
}

// wireProviderLookup gives the transport the full provider records for the
// credentials and admission-control metadata the pipeline itself does not
// carry.
func (h *Handler) wireProviderLookup(trans *candidateTransport) {
	h.registerCandidates = trans.register
	h.providerLookup = trans.lookup
	trans.onQuotaExhausted = h.markProviderDepleted
}

// markProviderDepleted records that a provider has run out of credit, so
// routing skips it instead of retrying a dead channel on every request. The
// cached provider is updated immediately and the state is persisted so it
// survives a restart.
func (h *Handler) markProviderDepleted(providerID string) {
	p, ok := h.registeredProvider(providerID)
	if !ok {
		stored, err := h.store.GetProvider(providerID)
		if err != nil || stored == nil {
			return
		}
		p = *stored
	}
	if p.Quota != nil && p.Quota.IsDepleted {
		return
	}
	quota := &model.ProviderQuota{Type: model.QuotaTypeCurrency, IsDepleted: true, LastCheckedAt: time.Now()}
	if p.Quota != nil {
		copied := *p.Quota
		copied.IsDepleted = true
		copied.LastCheckedAt = time.Now()
		quota = &copied
	}
	if err := h.store.UpdateProviderQuota(providerID, quota); err != nil {
		return
	}
	// Refresh the cached record the transport consults.
	if updated, err := h.store.GetProvider(providerID); err == nil && updated != nil {
		if h.registerCandidates != nil {
			h.registerCandidates([]model.Provider{*updated})
		}
	}
}

func (h *Handler) processLogs() {
	defer close(h.logDone)
	for entry := range h.logQueue {
		_ = h.store.SaveDecisionLog(entry)
	}
}

// Close stops accepting new audit entries and waits for queued entries to be
// persisted. It is safe to call more than once.
func (h *Handler) Close(ctx context.Context) error {
	h.StopProbing()
	h.logMu.Lock()
	if !h.logClosed {
		h.logClosed = true
		close(h.logQueue)
	}
	h.logMu.Unlock()

	select {
	case <-h.logDone:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// HandleMessages handles Anthropic /v1/messages with SSE streaming and failover.
func (h *Handler) HandleMessages(w http.ResponseWriter, r *http.Request) {
	h.serve(w, r, ir.FormatAnthropicMessages)
}

// HandleChatCompletions handles OpenAI /v1/chat/completions with streaming and
// failover, converting to/from whatever each upstream provider speaks.
func (h *Handler) HandleChatCompletions(w http.ResponseWriter, r *http.Request) {
	h.serve(w, r, ir.FormatOpenAIChat)
}

// HandleResponses handles the OpenAI Responses protocol (/v1/responses), which
// is also the protocol the Codex CLI speaks.
func (h *Handler) HandleResponses(w http.ResponseWriter, r *http.Request) {
	h.serve(w, r, ir.FormatOpenAIResponses)
}

// HandleGeminiGenerateContent handles the native Gemini generateContent API.
func (h *Handler) HandleGeminiGenerateContent(w http.ResponseWriter, r *http.Request) {
	h.serve(w, r, ir.FormatGeminiContents)
}

// serve is the shared dispatch core for both inbound protocols.
//
// The request is decoded into the protocol-neutral IR exactly once, then the
// pipeline encodes it for whichever protocol each candidate upstream speaks.
// This is what makes mixed-protocol routing work: the client's protocol and
// the upstream's protocol are independent choices.
func (h *Handler) serve(w http.ResponseWriter, r *http.Request, inFormat ir.APIFormat) {
	start := time.Now()
	requestID := ExtractOrGenerateRequestID(r)
	w.Header().Set("X-Request-ID", requestID)

	metrics.IncActive()
	defer metrics.DecActive()

	reqType := ir.RequestChat

	// 1. Read the body first: the quota reservation depends on the estimate,
	// and the IR decode needs the bytes anyway.
	r.Body = http.MaxBytesReader(w, r.Body, 16*1024*1024)
	bodyBytes, err := io.ReadAll(r.Body)
	if err != nil {
		h.writeError(w, inFormat, &ir.Error{
			Type: ir.ErrInvalidRequest, Message: "failed to read request body or body too large",
		})
		return
	}

	// 2. Decode into the IR once. Losses recorded here are conversion costs of
	// the inbound protocol itself.
	env := &ir.Envelope{InFormat: inFormat, Losses: &ir.LossSet{}, Meta: map[string]any{}}

	// Open the root trace span. It is attached to the envelope so attempt spans
	// created inside the pipeline land in the same trace. A nil recorder makes
	// this a no-op rather than a branch at every call site.
	//
	// The trace id is the request id, so a trace and its audit-log row can be
	// correlated from either side: an operator pasting an X-Request-ID finds the
	// spans without a second lookup.
	tracer := trace.NewTracer(h.traces, requestID)
	WithTracer(env, tracer)
	requestSpan := tracer.StartRequest(string(inFormat), "")
	defer func() {
		if requestSpan == nil {
			return
		}
		if env.Request != nil {
			requestSpan.WithModel(env.Request.Model)
		}
		// Losses on the root span are the total conversion cost of the request.
		if env.Losses != nil {
			requestSpan.WithLosses(env.Losses.Count())
		}
		requestSpan.End()
	}()
	inCodec, ok := h.codecs.For(inFormat)
	if !ok {
		h.writeError(w, inFormat, &ir.Error{
			Type: ir.ErrInvalidRequest, Message: "unsupported inbound protocol " + string(inFormat),
		})
		return
	}
	irReq, err := inCodec.DecodeRequest(bodyBytes, r.Header, env.Losses)
	if err != nil {
		h.writeError(w, inFormat, &ir.Error{
			Type: ir.ErrInvalidRequest, Message: "malformed request: " + err.Error(),
		})
		return
	}
	if irReq.Model == "" {
		irReq.Model = h.defaultModel
	}
	env.Request = irReq
	env.RequestID = requestID
	requestedModel := irReq.Model

	// 2b. Apply gateway prompt policy.
	//
	// This runs after the inbound decode and before any conversion or dispatch,
	// so injected content is part of the IR that gets encoded and converted
	// normally. Injecting at the wire level instead would bypass loss
	// accounting and would be invisible to the audit trail.
	promptModified := false
	if h.prompts != nil {
		applied := h.prompts.Apply(irReq, env, requestedModel)
		promptModified = applied.Changed
	}

	// 2c. Content policy on the request.
	//
	// Checked before any upstream call so a rejected request costs nothing, and
	// after prompt injection so gateway-injected text is subject to the same
	// policy as client text.
	if h.guardrails != nil && h.guardrails.Active() {
		verdict := h.guardrails.InspectRequest(r.Context(), irReq, requestedModel)
		if !verdict.Allowed {
			h.writeError(w, inFormat, &ir.Error{
				Type:    ir.ErrInvalidRequest,
				Message: verdict.Reason,
				Code:    "content_policy",
			})
			h.recordLog(requestID, "", "", r.RemoteAddr, requestedModel, "",
				"", "", nil, 0, 0, 0, 0, http.StatusBadRequest,
				map[string]any{"guardrail": verdict.Summarize()})
			return
		}
		if verdict.Matched > 0 {
			// A redaction changes the IR, so the byte-level passthrough must be
			// disabled or the change would be discarded.
			promptModified = true
			env.MetaSet("guardrail.verdict", verdict.Summarize())
		}
	}

	// 3. Authenticate the client key and enforce its model allow-list.
	apiKeyID, authErr := h.authenticate(r, requestedModel)
	if authErr != nil {
		h.writeError(w, inFormat, authErr)
		return
	}
	env.APIKeyID = apiKeyID

	// 4. Enforce the key's own limits (rate, concurrency, windowed budget)
	// before touching quota reservation or any upstream.
	estimated := int64(protocol.CountTokensEstimate(bodyBytes))
	if apiKeyID != "" {
		keyLimits := h.limitsFor(apiKeyID)
		decision := h.keyLimits.Acquire(apiKeyID, keyLimits, estimated)
		if !decision.Allowed {
			if decision.RetryAfter > 0 {
				w.Header().Set("Retry-After", strconv.Itoa(int(decision.RetryAfter.Seconds())+1))
			}
			h.writeError(w, inFormat, &ir.Error{
				Type:    ir.ErrRateLimit,
				Message: decision.Reason,
				Code:    decision.Dimension,
			})
			return
		}
		defer h.keyLimits.Release(apiKeyID)
	}

	// 5. Session identity, hashed so credentials never reach the audit log.
	sessionID := extractSessionIDWithKey(r, apiKeyID)
	env.SessionID = sessionID

	// 5. Reserve quota before dispatching. The defer is registered immediately
	// after a successful reservation so every exit path settles correctly,
	// including early returns.
	var reservedTokens int64
	actualUsage := ir.Usage{}
	if apiKeyID != "" {
		reservedTokens = int64(protocol.CountTokensEstimate(bodyBytes))
		if reservedTokens < 1 {
			reservedTokens = 1
		}
		reserved, reserveErr := h.store.ReserveApiKeyTokens(r.Context(), apiKeyID, reservedTokens)
		if reserveErr != nil {
			h.writeError(w, inFormat, &ir.Error{
				Type: ir.ErrServer, Message: "failed to reserve API key token quota",
			})
			return
		}
		if !reserved {
			h.writeError(w, inFormat, &ir.Error{
				Type: ir.ErrQuota, Message: "API key token quota exceeded",
			})
			return
		}
		// Settle with whatever was actually consumed. actualUsage is updated
		// by the response paths below, so this is correct for every return.
		defer func() {
			settleCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			actual := h.billableTokens(actualUsage, env)
			_ = h.store.SettleApiKeyTokens(settleCtx, apiKeyID, reservedTokens, actual)
			// The windowed budget is kept in memory; record the settled usage
			// so the next request's check sees it.
			h.keyLimits.Settle(apiKeyID, actual)
		}()
	}

	// 5b. Reserve against the owning project's shared budget.
	//
	// This is separate from the per-key limit above because the two answer
	// different questions: the key limit caps one credential, the project limit
	// caps a team. A team could otherwise bypass its budget by minting more keys.
	//
	// The project check is deliberately independent of the key's own quota: a
	// key with no personal limit must still be stopped by its project's budget.
	var projectID string
	var projectReserved int64
	if apiKeyID != "" {
		if key, kerr := h.store.GetApiKey(apiKeyID); kerr == nil && key != nil {
			projectID = key.ProjectID
		}
	}
	if projectID != "" {
		project, perr := h.store.GetProject(projectID)
		if perr != nil {
			h.writeError(w, inFormat, &ir.Error{
				Type: ir.ErrServer, Message: "failed to load project for this API key",
			})
			return
		}
		if project == nil {
			// The key references a project that no longer exists. Refusing is
			// the safe choice: allowing it would make "delete the project" an
			// accidental way to lift a team's budget entirely.
			h.writeError(w, inFormat, &ir.Error{
				Type: ir.ErrAuth, Message: "API key references an unknown project",
			})
			return
		}
		if !project.IsActive() {
			h.writeError(w, inFormat, &ir.Error{
				Type: ir.ErrAuth, Message: "project is disabled or expired",
			})
			return
		}

		projectReserved = int64(protocol.CountTokensEstimate(bodyBytes))
		if projectReserved < 1 {
			projectReserved = 1
		}
		ok, rerr := h.store.ReserveProjectTokens(r.Context(), projectID, projectReserved)
		if rerr != nil {
			h.writeError(w, inFormat, &ir.Error{
				Type: ir.ErrServer, Message: "failed to reserve project token quota",
			})
			return
		}
		if !ok {
			h.writeError(w, inFormat, &ir.Error{
				Type:    ir.ErrQuota,
				Message: "project token quota exceeded",
				Code:    "project_quota_exceeded",
			})
			return
		}
		defer func() {
			settleCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			actual := h.billableTokens(actualUsage, env)
			cost, known, _ := h.costOf(requestedModel, actualUsage)
			if !known {
				cost = 0
			}
			_ = h.store.SettleProjectTokens(settleCtx, projectID, projectReserved, actual, cost)
		}()
	}

	// 6. Resolve candidates through the existing routing engine.
	//
	// The ordering strategy comes from a request header so a caller can opt in
	// per request (a batch job wants cheap, an interactive session wants fast)
	// without changing the deployment's default. An unrecognised value falls
	// back to the default rather than failing the request.
	resolution, err := h.dispatcher.ResolveWithHeaderStrategy(sessionID, requestedModel, r.Header.Get(HeaderRoutingStrategy))
	if err != nil || len(resolution.Candidates) == 0 {
		h.writeError(w, inFormat, &ir.Error{
			Type: ir.ErrOverloaded, Message: "no available healthy provider found for this request",
		})
		h.recordLog(requestID, apiKeyID, sessionID, r.RemoteAddr, requestedModel,
			resolution.ModelResolved, "", "", nil, 0, 0, 0,
			time.Since(start).Milliseconds(), http.StatusServiceUnavailable, nil)
		return
	}
	env.TargetModel = resolution.ModelResolved

	// 7. Dispatch through the pipeline, which selects the outbound protocol per
	// candidate and honors the retry budget.
	if h.registerCandidates != nil {
		h.registerCandidates(resolution.Candidates)
	}
	providers := buildPipelineProviders(resolution.Candidates, resolution.ModelResolved)
	pipelineReq := &pipeline.Request{
		InFormat:    inFormat,
		RequestType: reqType,
		IR:          irReq,
		Body:        bodyBytes,
		Headers:     r.Header,
		Envelope:    env,
		Candidates:  providers,
		// Prompt injection changes the IR, so the passthrough fast path (which
		// replays the client's original bytes verbatim) must not be taken or
		// the injected text would be silently dropped.
		IRModified: promptModified,
	}

	dispatchCtx := r.Context()
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		dispatchCtx = WithClientIP(dispatchCtx, host)
	} else if r.RemoteAddr != "" {
		dispatchCtx = WithClientIP(dispatchCtx, r.RemoteAddr)
	}

	// 7b. Response cache lookup.
	//
	// The lookup happens here, after routing resolved a provider and after the
	// quota reservation, so a hit still passes authentication and is accounted
	// for. It sits above the pipeline because the pipeline owns retries and
	// failover; caching inside it would interfere with both.
	//
	// Only non-streaming, non-tool requests are cached: a tool call is part of a
	// multi-turn exchange whose continuation the gateway cannot predict, so
	// replaying it would hand the client a result that assumes a conversation
	// state it does not have.
	var cacheKey string
	if h.cache.Enabled() && !irReq.Stream && len(irReq.Tools) == 0 {
		cacheKey = responsecache.Key(irReq, resolution.ModelResolved, h.cache.Config())
		// Handed to the relay so a successful response can be stored on the way
		// out. Empty disables storing for this request.
		env.MetaSet(metaCacheKey, cacheKey)
		if entry, ok := h.cache.Get(cacheKey); ok {
			env.MetaSet("cache.hit", true)
			env.MetaSet("cache.key", responsecache.DescribeKey(cacheKey))
			h.relayCached(w, r, inFormat, entry, env, apiKeyID, sessionID, requestedModel, start)
			return
		}
	}

	resp, dispatchErr := h.pipeline.Dispatch(dispatchCtx, pipelineReq)

	// Record the serving provider's cost multiplier so settlement charges the
	// key at the channel's rate.
	if resp != nil && resp.Provider.ID != "" {
		if sp, ok := h.registeredProvider(resp.Provider.ID); ok && sp.Meta != nil && sp.Meta.CostMultiplier > 0 {
			env.MetaSet("routing.cost_multiplier", sp.Meta.CostMultiplier)
		}
	}

	if dispatchErr != nil {
		h.finishFailedDispatch(w, r, inFormat, resolution, apiKeyID, sessionID,
			requestedModel, dispatchErr, start, env.Losses, resp)
		return
	}

	// 8. Relay the response, converting to the client's protocol.
	if resp.Stream != nil {
		h.relayStream(w, r, inFormat, resp, env, apiKeyID, sessionID, requestedModel, start, &actualUsage)
		return
	}
	h.relayUnary(w, r, inFormat, resp, env, apiKeyID, sessionID, requestedModel, start, &actualUsage)
}

// billableTokens converts a request's token usage into the amount charged
// against a key's quota.
//
// The provider's CostMultiplier scales the charge so a key that consumes an
// expensive channel draws down its budget faster than the same tokens on a
// cheap one. Without this the field was inert: it could be configured but had
// no effect on billing.
func (h *Handler) billableTokens(usage ir.Usage, env *ir.Envelope) int64 {
	raw := int64(usage.InputTokens + usage.OutputTokens)
	if raw <= 0 {
		return 0
	}
	multiplier := 1.0
	if env != nil {
		if v, ok := env.MetaGet("routing.cost_multiplier"); ok {
			if f, isFloat := v.(float64); isFloat && f > 0 {
				multiplier = f
			}
		}
	}
	if multiplier == 1.0 {
		return raw
	}
	scaled := float64(raw) * multiplier
	if scaled < 1 {
		return 1
	}
	return int64(scaled + 0.5)
}

// limitsFor returns the enforced limits for a key.
func (h *Handler) limitsFor(apiKeyID string) keylimit.Limits {
	key, err := h.store.GetApiKey(apiKeyID)
	if err != nil || key == nil {
		return keylimit.Limits{}
	}
	return keylimit.Limits{
		RPM:          key.RateLimitRPM,
		TPM:          key.RateLimitTPM,
		Concurrency:  key.ConcurrencyLimit,
		BudgetTokens: key.BudgetTokens,
		BudgetWindow: time.Duration(key.BudgetWindowSeconds) * time.Second,
	}
}

// KeyLimits exposes live per-key usage for the admin API.
func (h *Handler) KeyLimits() *keylimit.Limiter { return h.keyLimits }

// authenticate validates the client key and its model allow-list.
func (h *Handler) authenticate(r *http.Request, requestedModel string) (string, *ir.Error) {
	hasKeys, _ := h.store.HasApiKeys()
	if !hasKeys {
		return "", nil
	}
	clientKey := extractClientKey(r)
	if clientKey == "" {
		return "", &ir.Error{Type: ir.ErrAuth, Message: "API key required"}
	}
	keyObj, err := h.store.GetApiKeyByToken(clientKey)
	if err != nil || keyObj == nil {
		return "", &ir.Error{Type: ir.ErrAuth, Message: "Invalid API key"}
	}
	if keyObj.Status != "active" {
		return "", &ir.Error{Type: ir.ErrAuth, Message: "API key disabled"}
	}
	if keyObj.ExpiresAt != nil && time.Now().After(*keyObj.ExpiresAt) {
		return "", &ir.Error{Type: ir.ErrAuth, Message: "API key expired"}
	}
	if keyObj.Models != "" && keyObj.Models != "*" {
		allowed := false
		for _, pat := range strings.Split(keyObj.Models, ",") {
			if router.MatchPattern(strings.TrimSpace(pat), requestedModel) {
				allowed = true
				break
			}
		}
		if !allowed {
			return "", &ir.Error{
				Type:    ir.ErrAuth,
				Message: fmt.Sprintf("model %q is not permitted for this API key", requestedModel),
			}
		}
	}
	return keyObj.ID, nil
}

// relayUnary writes a complete (non-streaming) response back to the client.
func (h *Handler) relayUnary(
	w http.ResponseWriter,
	r *http.Request,
	inFormat ir.APIFormat,
	resp *pipeline.Response,
	env *ir.Envelope,
	apiKeyID, sessionID, requestedModel string,
	start time.Time,
	usage *ir.Usage,
) {
	outCodec, ok := h.codecs.For(inFormat)
	if !ok {
		h.writeError(w, inFormat, &ir.Error{Type: ir.ErrServer, Message: "no codec for client protocol"})
		return
	}

	// The upstream body may already be in the client's protocol: re-decode it
	// into the IR, then re-encode for the client. When the formats match this
	// is a cheap round trip; correctness is preferred over micro-optimization
	// because the decoded body also carries the usage we must settle.
	upCodec, _ := h.codecs.For(resp.Format)
	var irResp *ir.Response
	if upCodec != nil && upCodec.Format() != outCodec.Format() {
		decoded, err := upCodec.DecodeResponse(resp.Body, env.Losses)
		if err != nil {
			h.writeError(w, inFormat, &ir.Error{
				Type: ir.ErrServer, Message: "upstream response conversion failed: " + err.Error(),
			})
			return
		}
		irResp = decoded
	} else {
		decoded, err := outCodec.DecodeResponse(resp.Body, env.Losses)
		if err != nil {
			h.writeError(w, inFormat, &ir.Error{
				Type: ir.ErrServer, Message: "upstream response conversion failed: " + err.Error(),
			})
			return
		}
		irResp = decoded
	}

	*usage = irResp.Usage

	// Content policy on the response, before it is rendered for the client.
	//
	// The decoded IR is inspected rather than the raw upstream bytes so the
	// policy sees normalized text regardless of which protocol the upstream
	// spoke, and a redaction is re-encoded for the client's protocol normally.
	if h.guardrails != nil && h.guardrails.Active() {
		verdict := h.guardrails.InspectResponse(r.Context(), irResp, requestedModel)
		if !verdict.Allowed {
			// The upstream already ran, so the spend is real and must still be
			// settled; rejecting here reports the policy breach without
			// pretending the call was free.
			h.writeError(w, inFormat, &ir.Error{
				Type:    ir.ErrServer,
				Message: "response withheld by content policy",
				Code:    "content_policy",
			})
			return
		}
		if verdict.Matched > 0 {
			env.MetaSet("guardrail.response", verdict.Summarize())
		}
	}

	// Store the response for future identical requests.
	//
	// Storing happens AFTER the content policy ran, so a response that was
	// withheld or redacted is never cached: caching pre-policy content would let
	// a later request bypass the policy that rejected it the first time.
	if h.cache.Enabled() {
		if v, ok := env.MetaGet(metaCacheKey); ok {
			if key, isStr := v.(string); isStr && key != "" {
				h.cache.Put(key, env.TargetModel, irResp,
					irResp.Usage.InputTokens, irResp.Usage.OutputTokens)
			}
		}
	}

	clientBody, err := outCodec.EncodeResponse(irResp, codec.EncodeOptions{
		Losses: env.Losses,
		Defaults: codec.Defaults{
			Model:     requestedModel,
			RequestID: env.RequestID,
		},
	})
	if err != nil {
		h.writeError(w, inFormat, &ir.Error{
			Type: ir.ErrServer, Message: "client response conversion failed: " + err.Error(),
		})
		return
	}

	for k, v := range responseHeaders(resp) {
		w.Header().Set(k, v)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(resp.StatusCode)
	_, _ = w.Write(clientBody)

	h.finishSuccess(inFormat, resp, requestedModel, start, irResp, env, apiKeyID, sessionID)
}

// relayStream streams frames to the client while accounting for usage.
func (h *Handler) relayStream(
	w http.ResponseWriter,
	r *http.Request,
	inFormat ir.APIFormat,
	resp *pipeline.Response,
	env *ir.Envelope,
	apiKeyID, sessionID, requestedModel string,
	start time.Time,
	usage *ir.Usage,
) {
	// The stream owns the upstream response body, and closing it is what
	// releases the provider concurrency slot and returns the connection to
	// the pool. Every exit from here must go through it, including the
	// client hanging up part-way through.
	defer resp.Stream.Close()

	outCodec, ok := h.codecs.For(inFormat)
	if !ok {
		h.writeError(w, inFormat, &ir.Error{Type: ir.ErrServer, Message: "no codec for client protocol"})
		return
	}

	// Streaming responses must not be buffered by an intermediate proxy.
	w.Header().Set("X-Accel-Buffering", "no")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Content-Type", "text/event-stream")
	for k, v := range responseHeaders(resp) {
		if k == "Content-Length" || k == "Content-Encoding" {
			continue
		}
		w.Header().Set(k, v)
	}
	w.WriteHeader(resp.StatusCode)

	// Echo usage to the client only when it asked for it; accounting reads the
	// tap regardless, so the gateway's numbers stay complete either way.
	includeUsage := env.Request != nil && env.Request.StreamOptions.IncludeUsage

	// Encode frames for the client protocol. The encoder reads from the tap, so
	// usage is observed on the same pass that produces the client stream.
	streamErr := outCodec.EncodeStream(w, resp.Stream, codec.EncodeOptions{
		Losses: env.Losses,
		Defaults: codec.Defaults{
			Model:                requestedModel,
			RequestID:            env.RequestID,
			IncludeUsageToClient: includeUsage,
		},
	})

	*usage = resp.StreamTap.Usage()

	// A truncated stream must be visible in the audit trail rather than
	// disappearing as a successful request. The client already has its
	// response header by this point, so this only corrects what is recorded.
	if streamErr != nil && !errors.Is(streamErr, io.EOF) {
		resp.StatusCode = http.StatusBadGateway
	}
	if resp.StreamTap.Err() != nil {
		resp.StatusCode = http.StatusBadGateway
	}

	fakeResp := &ir.Response{
		ID:    env.RequestID,
		Model: requestedModel,
		Usage: *usage,
		Choices: []ir.Choice{{
			Index:      0,
			StopReason: resp.StreamTap.StopReason(),
		}},
	}
	h.finishSuccess(inFormat, resp, requestedModel, start, fakeResp, env, apiKeyID, sessionID)
}

// finishSuccess records metrics and the audit log for a served request.
func (h *Handler) finishSuccess(
	inFormat ir.APIFormat,
	resp *pipeline.Response,
	requestedModel string,
	start time.Time,
	irResp *ir.Response,
	env *ir.Envelope,
	apiKeyID, sessionID string,
) {
	_ = inFormat
	status := resp.StatusCode
	metrics.RecordRequest(string(inFormat), requestedModel, status)
	metrics.RecordTokens(requestedModel, irResp.Usage.InputTokens, irResp.Usage.OutputTokens, irResp.Usage.CacheReadTokens)
	metrics.RecordLatency(time.Since(start))

	// Bind the session to the provider that actually served the request, so
	// subsequent turns in the same conversation reuse the upstream and its
	// prompt cache. This also rebinds after a failover, which is the whole
	// point of the affinity mechanism.
	h.bindSession(sessionID, resp, env)

	chain := decisionChainFromAttempts(resp.Chain, env)
	h.recordSample(resp, irResp.Usage, requestedModel, status, time.Since(start))

	cost, costKnown, breakdown := h.costOf(requestedModel, irResp.Usage)

	if status >= 200 && status < 300 && resp.Provider.ID != "" {
		h.recordModelHealth(resilience.ModelHealthRecord{
			ProviderID:   resp.Provider.ID,
			ProviderName: resp.Provider.Name,
			Model:        requestedModel,
			TargetModel:  env.TargetModel,
			State:        resilience.ModelAvailable,
			LatencyMs:    time.Since(start).Milliseconds(),
			StatusCode:   status,
			ProbedAt:     time.Now(),
			Mode:         "passive",
		})
	}

	totalTokens := int64(irResp.Usage.InputTokens + irResp.Usage.OutputTokens)
	if updatedQuota, qErr := h.store.RecordProviderWindowUsage(resp.Provider.ID, 1, totalTokens, cost); qErr == nil && updatedQuota != nil {
		if updated, err := h.store.GetProvider(resp.Provider.ID); err == nil && updated != nil {
			if h.registerCandidates != nil {
				h.registerCandidates([]model.Provider{*updated})
			}
		}
	}

	h.recordLogFull(env.RequestID, apiKeyID, sessionID, "", requestedModel, env.TargetModel,
		resp.Provider.ID, resp.Provider.Name, chain,
		irResp.Usage.InputTokens, irResp.Usage.OutputTokens, irResp.Usage.CacheReadTokens,
		time.Since(start).Milliseconds(), status, nil, cost, costKnown, breakdown)
}

// costOf prices a completed request.
//
// The model used for pricing is the one the client asked for, not the resolved
// upstream alias: an alias like "fast" would have no price, and silently
// reporting every alias as unpriced would make the cost report useless.
// When the requested model has no entry the resolved target is tried, so an
// alias pointing at a priced model still reports a cost.
//
// The returned bool distinguishes "genuinely free" from "no price known"; the
// caller must not collapse the two, or an unpriced model would be reported as
// costing nothing.
func (h *Handler) costOf(requestedModel string, usage ir.Usage) (float64, bool, *model.CostBreakdown) {
	if h.prices == nil {
		return 0, false, nil
	}
	u := pricing.Usage{
		InputTokens:      usage.InputTokens,
		OutputTokens:     usage.OutputTokens,
		CacheReadTokens:  usage.CacheReadTokens,
		CacheWriteTokens: usage.CacheWriteTokens,
		ReasoningTokens:  usage.ReasoningTokens,
	}
	c := h.prices.Compute(requestedModel, u)
	if !c.Known {
		return 0, false, nil
	}
	return c.Total, true, &model.CostBreakdown{
		Input:      c.Input,
		Output:     c.Output,
		CacheRead:  c.CacheRead,
		CacheWrite: c.CacheWrite,
		Reasoning:  c.Reasoning,
		PricedAs:   c.PricedAs,
	}
}

// recordSample folds a completed request into the time-series ring.
func (h *Handler) recordSample(resp *pipeline.Response, usage ir.Usage, modelName string, status int, latency time.Duration) {
	if h.series == nil {
		return
	}
	sample := timeseries.Sample{
		At:           time.Now(),
		PromptTokens: usage.InputTokens,
		OutputTokens: usage.OutputTokens,
		CachedTokens: usage.CacheReadTokens,
		LatencyMs:    latency.Milliseconds(),
		StatusCode:   status,
		Model:        modelName,
	}
	if resp != nil {
		sample.Provider = resp.Provider.Name
		sample.APIFormat = string(resp.Format)
	}
	h.series.Record(sample)
}

// Series exposes the metric ring.
func (h *Handler) Series() *timeseries.Ring { return h.series }

// bindSession records the provider that served a request for session affinity.
// A provider configured to opt out of session reuse is never bound.
func (h *Handler) bindSession(sessionID string, resp *pipeline.Response, env *ir.Envelope) {
	if sessionID == "" || resp == nil || resp.Provider.ID == "" {
		return
	}
	if h.sessions == nil {
		return
	}
	if p, ok := h.registeredProvider(resp.Provider.ID); ok {
		if p.Meta != nil && p.Meta.DisableSessionReuse {
			return
		}
	}
	modelName := ""
	if env != nil {
		modelName = env.TargetModel
	}
	h.sessions.Bind(sessionID, resp.Provider.ID, modelName)
}

// finishFailedDispatch reports a dispatch that exhausted its budget.
func (h *Handler) finishFailedDispatch(
	w http.ResponseWriter,
	r *http.Request,
	inFormat ir.APIFormat,
	resolution *router.Resolution,
	apiKeyID, sessionID, requestedModel string,
	dispatchErr error,
	start time.Time,
	losses *ir.LossSet,
	resp *pipeline.Response,
) {
	var chain []model.DecisionStep
	if resp != nil {
		chain = decisionChainFromAttempts(resp.Chain, nil)
	}

	// Prefer the upstream's own status and error shape when available.
	var upErr *pipeline.UpstreamError
	if errors.As(dispatchErr, &upErr) && upErr.Err != nil {
		h.writeError(w, inFormat, upErr.Err)
		metrics.RecordRequest(string(inFormat), requestedModel, upErr.Status)
	} else {
		// No single upstream error explains the failure: every candidate was
		// refused by the gateway's own admission control, or failed for
		// different reasons. Report the reasons so the failure is diagnosable
		// without turning on debug logging.
		msg := "all upstream providers failed or were unavailable"
		if reasons := attemptReasons(chain); reasons != "" {
			msg += ": " + reasons
		}
		// Local admission control declining every candidate is a rate-limit
		// condition from the client's perspective, so report it as one: SDKs
		// back off on 429 rather than giving up.
		rejected := resp != nil && len(resp.Chain) > 0 && allRejected(resp.Chain)
		errType := ir.ErrOverloaded
		if rejected {
			errType = ir.ErrRateLimit
		}
		h.writeErrorWithChain(w, inFormat, &ir.Error{Type: errType, Message: msg}, chain)
		metrics.RecordRequest(string(inFormat), requestedModel, http.StatusTooManyRequests)
	}
	metrics.RecordLatency(time.Since(start))

	var providerID, providerName string
	if resp != nil {
		if resp.Provider.ID != "" {
			providerID = resp.Provider.ID
			providerName = resp.Provider.Name
		}
	}
	_ = losses
	requestID := ExtractOrGenerateRequestID(r)
	h.recordLog(requestID, apiKeyID, sessionID, r.RemoteAddr, requestedModel,
		resolution.ModelResolved, providerID, providerName, chain, 0, 0, 0,
		time.Since(start).Milliseconds(), http.StatusBadGateway, nil)
}

// allRejected reports whether every recorded attempt was declined by the
// gateway's own admission control rather than by an upstream.
func allRejected(chain []pipeline.Attempt) bool {
	saw := false
	for _, step := range chain {
		if step.StatusCode == 0 {
			continue
		}
		saw = true
		// Admission control reports 429 with a locally-generated reason; a real
		// upstream 429 would have been classified from its response body.
		if step.StatusCode != http.StatusTooManyRequests {
			return false
		}
	}
	return saw
}

// registeredProvider returns the full provider record for a candidate ID.
func (h *Handler) registeredProvider(id string) (model.Provider, bool) {
	if h.providerLookup == nil {
		return model.Provider{}, false
	}
	return h.providerLookup(id)
}

// attemptReasons renders the distinct failure reasons from a decision chain,
// so a client-visible error explains which stage refused the request.
func attemptReasons(chain []model.DecisionStep) string {
	seen := map[string]bool{}
	var parts []string
	for _, step := range chain {
		if step.Error == "" || seen[step.Error] {
			continue
		}
		seen[step.Error] = true
		parts = append(parts, step.Error)
		if len(parts) >= 3 {
			break
		}
	}
	return strings.Join(parts, "; ")
}

// writeErrorWithChain attaches the per-attempt decision chain to the error
// body, so a caller can see which stage refused the request without reading
// gateway logs.
func (h *Handler) writeErrorWithChain(
	w http.ResponseWriter,
	inFormat ir.APIFormat,
	e *ir.Error,
	chain []model.DecisionStep,
) {
	if len(chain) == 0 {
		h.writeError(w, inFormat, e)
		return
	}
	codecFor, ok := h.codecs.For(inFormat)
	if !ok {
		h.writeError(w, inFormat, e)
		return
	}
	status := http.StatusBadGateway
	if hs, isStatus := codecFor.(interface{ HTTPStatus(*ir.Error) int }); isStatus {
		status = hs.HTTPStatus(e)
	}
	body, err := codecFor.EncodeError(e)
	if err != nil {
		h.writeError(w, inFormat, e)
		return
	}
	// Merge the chain into the protocol-shaped error object.
	var m map[string]any
	if json.Unmarshal(body, &m) == nil {
		m["decision_chain"] = chain
		if merged, mErr := json.Marshal(m); mErr == nil {
			body = merged
		}
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

// writeError renders an error in the client's protocol shape, which is what the
// official SDKs parse.
func (h *Handler) writeError(w http.ResponseWriter, inFormat ir.APIFormat, e *ir.Error) {
	if e == nil {
		e = &ir.Error{Type: ir.ErrServer, Message: "unknown error"}
	}
	codecFor, ok := h.codecs.For(inFormat)
	status := http.StatusBadGateway
	body := []byte(nil)
	if ok {
		if hs, isStatus := codecFor.(interface{ HTTPStatus(*ir.Error) int }); isStatus {
			status = hs.HTTPStatus(e)
		}
		if b, err := codecFor.EncodeError(e); err == nil {
			body = b
		}
	}
	if body == nil {
		body = []byte(`{"error":{"message":"` + e.Message + `","type":"server_error"}}`)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

// responseHeaders extracts upstream headers worth propagating.
func responseHeaders(resp *pipeline.Response) map[string]string {
	out := map[string]string{}
	if resp == nil || resp.UpstreamHeaders == nil {
		return out
	}
	for _, k := range []string{"anthropic-version", "Request-Id", "X-Request-Id", "OpenAI-Processing-Ms"} {
		if v := resp.UpstreamHeaders.Get(k); v != "" {
			out[k] = v
		}
	}
	return out
}

// decisionChainFromAttempts converts pipeline attempts into the audit chain.
func decisionChainFromAttempts(attempts []pipeline.Attempt, _ *ir.Envelope) []model.DecisionStep {
	chain := make([]model.DecisionStep, 0, len(attempts))
	for i, a := range attempts {
		step := model.DecisionStep{
			Step:         i + 1,
			ProviderID:   a.ProviderID,
			ProviderName: a.ProviderName,
			Action:       a.Action,
			StatusCode:   a.StatusCode,
			LatencyMs:    a.LatencyMs,
			Error:        a.Err,
		}
		step.APIFormat = string(a.Format)
		if len(a.Losses) > 0 {
			step.Losses = lossSummaries(a.Losses)
		}
		chain = append(chain, step)
	}
	return chain
}

// lossSummaries renders losses for the audit log.
func lossSummaries(losses []ir.Loss) []string {
	out := make([]string, 0, len(losses))
	for _, l := range losses {
		s := string(l.Kind) + " " + l.Field
		if l.Note != "" {
			s += " (" + l.Note + ")"
		}
		out = append(out, s)
	}
	return out
}

// HandleEmbeddings implements POST /v1/embeddings.
//
// Embeddings are routed through the same pipeline as chat, which means they get
// the same protocol mixing, failover and accounting: a request can arrive as
// OpenAI and go out as Gemini, or the reverse.
func (h *Handler) HandleEmbeddings(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	requestID := ExtractOrGenerateRequestID(r)
	w.Header().Set("X-Request-ID", requestID)

	metrics.IncActive()
	defer metrics.DecActive()

	r.Body = http.MaxBytesReader(w, r.Body, 16*1024*1024)
	bodyBytes, err := io.ReadAll(r.Body)
	if err != nil {
		h.writeError(w, ir.FormatOpenAIChat, &ir.Error{
			Type: ir.ErrInvalidRequest, Message: "failed to read request body or body too large",
		})
		return
	}

	// The client speaks OpenAI here; the IR holds the embedding payload.
	inCodec, ok := h.codecs.EmbeddingCodecFor(ir.FormatOpenAIChat)
	if !ok {
		h.writeError(w, ir.FormatOpenAIChat, &ir.Error{
			Type: ir.ErrServer, Message: "embedding support is not configured",
		})
		return
	}
	env := &ir.Envelope{InFormat: ir.FormatOpenAIChat, Losses: &ir.LossSet{}, Meta: map[string]any{}}
	irReq, err := inCodec.DecodeEmbeddingRequest(bodyBytes, env.Losses)
	if err != nil {
		h.writeError(w, ir.FormatOpenAIChat, &ir.Error{
			Type: ir.ErrInvalidRequest, Message: "malformed embedding request: " + err.Error(),
		})
		return
	}
	if irReq.Model == "" {
		irReq.Model = h.defaultModel
	}
	env.Request = irReq
	env.RequestID = requestID
	requestedModel := irReq.Model

	apiKeyID, authErr := h.authenticate(r, requestedModel)
	if authErr != nil {
		h.writeError(w, ir.FormatOpenAIChat, authErr)
		return
	}
	env.APIKeyID = apiKeyID
	sessionID := extractSessionIDWithKey(r, apiKeyID)
	env.SessionID = sessionID

	// Quota accounting mirrors the chat path.
	var reservedTokens int64
	embeddingUsage := ir.Usage{}
	if apiKeyID != "" {
		reservedTokens = int64(protocol.CountTokensEstimate(bodyBytes))
		if reservedTokens < 1 {
			reservedTokens = 1
		}
		reserved, reserveErr := h.store.ReserveApiKeyTokens(r.Context(), apiKeyID, reservedTokens)
		if reserveErr != nil {
			h.writeError(w, ir.FormatOpenAIChat, &ir.Error{
				Type: ir.ErrServer, Message: "failed to reserve API key token quota",
			})
			return
		}
		if !reserved {
			h.writeError(w, ir.FormatOpenAIChat, &ir.Error{
				Type: ir.ErrQuota, Message: "API key token quota exceeded",
			})
			return
		}
		defer func() {
			settleCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_ = h.store.SettleApiKeyTokens(settleCtx, apiKeyID, reservedTokens,
				int64(embeddingUsage.InputTokens+embeddingUsage.OutputTokens))
		}()
	}

	resolution, err := h.dispatcher.Resolve(sessionID, requestedModel)
	if err != nil || len(resolution.Candidates) == 0 {
		h.writeError(w, ir.FormatOpenAIChat, &ir.Error{
			Type: ir.ErrOverloaded, Message: "no provider available that supports embeddings",
		})
		return
	}
	if h.registerCandidates != nil {
		h.registerCandidates(resolution.Candidates)
	}

	// Only providers whose capability surface includes an embedding-capable
	// protocol are viable; the format selector enforces this per candidate.
	providers := buildPipelineProviders(resolution.Candidates, resolution.ModelResolved)

	dispatchCtx := r.Context()
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		dispatchCtx = WithClientIP(dispatchCtx, host)
	}

	resp, dispatchErr := h.pipeline.Dispatch(dispatchCtx, &pipeline.Request{
		InFormat:    ir.FormatOpenAIChat,
		RequestType: ir.RequestEmbedding,
		IR:          irReq,
		Body:        bodyBytes,
		Headers:     r.Header,
		Envelope:    env,
		Candidates:  providers,
	})
	if dispatchErr != nil {
		h.writeError(w, ir.FormatOpenAIChat, &ir.Error{
			Type: ir.ErrOverloaded, Message: "embedding request failed: " + dispatchErr.Error(),
		})
		metrics.RecordRequest("/v1/embeddings", requestedModel, http.StatusBadGateway)
		return
	}

	// Decode the upstream body with the protocol that served it, then render it
	// for the client.
	upCodec, _ := h.codecs.EmbeddingCodecFor(resp.Format)
	if upCodec == nil {
		h.writeError(w, ir.FormatOpenAIChat, &ir.Error{
			Type: ir.ErrServer, Message: "no embedding codec for the serving protocol",
		})
		return
	}
	irResp, err := upCodec.DecodeEmbeddingResponse(resp.Body, env.Losses)
	if err != nil {
		h.writeError(w, ir.FormatOpenAIChat, &ir.Error{
			Type: ir.ErrServer, Message: "embedding response conversion failed: " + err.Error(),
		})
		return
	}
	if irResp.Error != nil {
		h.writeError(w, ir.FormatOpenAIChat, irResp.Error)
		return
	}
	if irResp.Model == "" {
		irResp.Model = requestedModel
	}
	embeddingUsage = irResp.Usage

	clientBody, err := inCodec.EncodeEmbeddingResponse(irResp, codec.EncodeOptions{
		Defaults: codec.Defaults{Model: requestedModel, RequestID: requestID},
	})
	if err != nil {
		h.writeError(w, ir.FormatOpenAIChat, &ir.Error{
			Type: ir.ErrServer, Message: "embedding response encoding failed: " + err.Error(),
		})
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(resp.StatusCode)
	_, _ = w.Write(clientBody)

	metrics.RecordRequest("/v1/embeddings", requestedModel, resp.StatusCode)
	metrics.RecordTokens(requestedModel, embeddingUsage.InputTokens, embeddingUsage.OutputTokens, 0)
	metrics.RecordLatency(time.Since(start))
	h.series.Record(timeseries.Sample{
		At:           time.Now(),
		PromptTokens: embeddingUsage.InputTokens,
		OutputTokens: embeddingUsage.OutputTokens,
		LatencyMs:    time.Since(start).Milliseconds(),
		StatusCode:   resp.StatusCode,
		Provider:     resp.Provider.Name,
		Model:        requestedModel,
	})
}

// HandleCountTokens implements POST /v1/messages/count_tokens.
//
// The request is authorized and model-checked exactly like a generation call
// (it used to bypass the allow-list), then forwarded to an upstream that
// supports the endpoint. The path is built by the codec so a base URL that
// already ends in /v1 is not doubled, and a local estimate is only used when
// no upstream can answer.
func (h *Handler) HandleCountTokens(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 16*1024*1024)
	bodyBytes, err := io.ReadAll(r.Body)
	if err != nil {
		h.writeError(w, ir.FormatAnthropicMessages, &ir.Error{
			Type: ir.ErrInvalidRequest, Message: "failed to read request body or body too large",
		})
		return
	}

	var req struct {
		Model string `json:"model"`
	}
	_ = json.Unmarshal(bodyBytes, &req)
	requestedModel := req.Model
	if requestedModel == "" {
		requestedModel = h.defaultModel
	}

	// Same authorization and model allow-list as a generation request.
	if _, authErr := h.authenticate(r, requestedModel); authErr != nil {
		h.writeError(w, ir.FormatAnthropicMessages, authErr)
		return
	}

	resolution, err := h.dispatcher.Resolve(extractSessionIDWithKey(r, ""), requestedModel)
	if err == nil && len(resolution.Candidates) > 0 {
		for _, provider := range resolution.Candidates {
			eps := endpointsForProvider(provider)
			// Only a provider whose endpoint surface includes the Anthropic
			// protocol can answer a count_tokens call.
			if !ir.SupportsFormat(eps, ir.FormatAnthropicMessages) {
				continue
			}
			if h.countTokensUpstream(w, r, provider, resolution.ModelResolved, bodyBytes) {
				return
			}
		}
	}

	// Fallback: local estimate.
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"input_tokens": protocol.CountTokensEstimate(bodyBytes),
	})
}

// countTokensUpstream forwards a count_tokens request. It reports whether the
// response was written.
func (h *Handler) countTokensUpstream(
	w http.ResponseWriter,
	r *http.Request,
	provider model.Provider,
	resolvedModel string,
	bodyBytes []byte,
) bool {
	if resolvedModel != "" {
		var bodyMap map[string]any
		if json.Unmarshal(bodyBytes, &bodyMap) == nil {
			bodyMap["model"] = resolvedModel
			if rewritten, err := json.Marshal(bodyMap); err == nil {
				bodyBytes = rewritten
			}
		}
	}

	// The path comes from the codec, so a base URL that already carries /v1 is
	// not doubled into /v1/v1/... which used to fail silently.
	outCodec, ok := h.codecs.For(ir.FormatAnthropicMessages)
	if !ok {
		return false
	}
	path := "/v1/messages/count_tokens"
	if pb, isPB := outCodec.(codec.PathBuilder); isPB {
		if p, err := pb.BuildPath(&ir.Request{Model: resolvedModel}, codec.OpCountTokens); err == nil {
			path = p
		}
	}

	targetURL, err := buildUpstreamURL(&provider, path, ir.FormatAnthropicMessages)
	if err != nil {
		return false
	}

	req, err := http.NewRequestWithContext(r.Context(), http.MethodPost, targetURL, bytes.NewReader(bodyBytes))
	if err != nil {
		return false
	}
	for k, vv := range r.Header {
		if isHopByHopHeader(k) || isEncodingHeader(k) || isCredentialHeader(k) {
			continue
		}
		for _, v := range vv {
			req.Header.Add(k, v)
		}
	}
	if headers, isHP := outCodec.(codec.RequestHeaderProvider); isHP {
		for k, v := range headers.RequestHeaders(&ir.Request{Model: resolvedModel}) {
			req.Header.Set(k, v)
		}
	}
	driver.Get(provider.Driver).ApplyHeaders(&provider, &req.Header)

	resp, err := h.transports.Client(&provider).Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return false
	}

	for k, vv := range resp.Header {
		if k == "Content-Length" || k == "Content-Encoding" {
			continue
		}
		for _, v := range vv {
			w.Header().Add(k, v)
		}
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
	return true
}

// isHopByHopHeader reports connection-scoped headers.
func isHopByHopHeader(k string) bool {
	switch http.CanonicalHeaderKey(k) {
	case "Connection", "Keep-Alive", "Proxy-Authenticate", "Proxy-Authorization",
		"Te", "Trailer", "Transfer-Encoding", "Upgrade", "Host", "Content-Length":
		return true
	}
	return false
}

// isEncodingHeader reports headers that would change the body encoding.
func isEncodingHeader(k string) bool {
	switch http.CanonicalHeaderKey(k) {
	case "Accept-Encoding", "Content-Encoding":
		return true
	}
	return false
}

// isCredentialHeader reports client credentials that must not reach upstream.
func isCredentialHeader(k string) bool {
	switch http.CanonicalHeaderKey(k) {
	case "Authorization", "X-Api-Key", "X-Admin-Token":
		return true
	}
	return false
}

func circuitNumericState(cb *resilience.CircuitBreaker, providerID string) int {
	state, _, _ := cb.GetState(providerID)
	switch state {
	case resilience.StateOpen:
		return 2
	case resilience.StateHalfOpen:
		return 1
	default:
		return 0
	}
}

// extractSessionIDWithKey derives a stable session identity for affinity.
//
// Credentials are never used verbatim: when no API key record matched (an
// unauthenticated deployment, or a key the gateway does not know), the
// presented token is hashed. Writing it raw would leak live credentials into
// the audit log, which is exported by the admin API.
func extractSessionIDWithKey(r *http.Request, apiKeyID string) string {
	if s := r.Header.Get("X-Session-ID"); s != "" {
		return s
	}
	if ua := r.Header.Get("User-Agent"); ua != "" && strings.Contains(ua, "claude-cli") {
		return "ua_" + strings.Join(strings.Fields(ua), "_")
	}
	if apiKeyID == "" {
		if presented := extractClientKey(r); presented != "" {
			return "key_" + hashCredential(presented)
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	return "ip_" + host
}

// hashCredential returns a short, stable, non-reversible digest of a secret.
func hashCredential(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:8])
}

func (h *Handler) recordLog(requestID, apiKeyID, sessionID, clientIP, reqModel, resModel, pID, pName string, chain []model.DecisionStep, pt, ct, ckt int, latency int64, status int, rawMeta interface{}) {
	h.recordLogFull(requestID, apiKeyID, sessionID, clientIP, reqModel, resModel, pID, pName, chain,
		pt, ct, ckt, latency, status, rawMeta, 0, false, nil)
}

// recordLogFull is recordLog plus cost accounting.
//
// It is a separate function rather than a wider recordLog because cost is only
// known on the success path: an error path has no usage to price, and passing
// zeros there would be indistinguishable from a priced request that cost
// nothing.
// recordLogFull writes an audit entry with cost information.
func (h *Handler) recordLogFull(requestID, apiKeyID, sessionID, clientIP, reqModel, resModel, pID, pName string, chain []model.DecisionStep, pt, ct, ckt int, latency int64, status int, rawMeta interface{}, costUSD float64, costKnown bool, breakdown *model.CostBreakdown) {
	h.recordLogKind(requestID, apiKeyID, sessionID, clientIP, reqModel, resModel, pID, pName,
		chain, pt, ct, ckt, latency, status, rawMeta, costUSD, costKnown, breakdown, "", "")
}

// recordLogKind writes an audit entry that also names the request kind and the
// generation task it belongs to.
//
// The two fields are columns rather than metadata because the cost report and
// the task page both need to find them by value.
func (h *Handler) recordLogKind(requestID, apiKeyID, sessionID, clientIP, reqModel, resModel, pID, pName string, chain []model.DecisionStep, pt, ct, ckt int, latency int64, status int, rawMeta interface{}, costUSD float64, costKnown bool, breakdown *model.CostBreakdown, requestKind, taskID string) {
	var meta map[string]interface{}
	if rawMeta != nil {
		if m, ok := rawMeta.(map[string]interface{}); ok {
			meta = m
		}
	}
	entry := &model.DecisionLog{
		RequestID:         requestID,
		APIKeyID:          apiKeyID,
		SessionID:         sessionID,
		ClientIP:          clientIP,
		ModelRequested:    reqModel,
		ModelResolved:     resModel,
		FinalProviderID:   pID,
		FinalProviderName: pName,
		DecisionChain:     chain,
		PromptTokens:      pt,
		CompletionTokens:  ct,
		CachedTokens:      ckt,
		LatencyMs:         latency,
		StatusCode:        status,
		Metadata:          meta,
		CostUSD:           costUSD,
		CostKnown:         costKnown,
		CostBreakdown:     breakdown,
		RequestKind:       requestKind,
		TaskID:            taskID,
		// Requests that carry a client API key settle usage in serve before
		// this asynchronous audit record is persisted.
		UsageAccounted: apiKeyID != "",
	}
	h.logMu.RLock()
	defer h.logMu.RUnlock()
	if h.logClosed {
		return
	}
	select {
	case h.logQueue <- entry:
	default:
		// Queue full; track drop rather than blocking or spawning unbounded goroutines
		metrics.IncDroppedLogs()
	}
}

func extractClientKey(r *http.Request) string {
	if k := r.Header.Get("x-api-key"); k != "" {
		return k
	}
	if auth := r.Header.Get("Authorization"); auth != "" {
		if strings.HasPrefix(auth, "Bearer ") {
			return strings.TrimPrefix(auth, "Bearer ")
		}
		return auth
	}
	return ""
}

// Traces exposes the span recorder for the admin API.
func (h *Handler) Traces() *trace.Recorder { return h.traces }

// SetPrompts installs gateway prompt policy. It exists so a test (or a reload)
// can enable injection on an already-built handler.
func (h *Handler) SetPrompts(e *prompt.Engine) { h.prompts = e }

// relayCached serves a response from the cache.
//
// It mirrors relayUnary's contract — account for usage, record the audit row,
// render in the client's protocol — but with no upstream call. The cached entry
// holds the IR response, so the client may speak any protocol and either
// streaming mode: nothing protocol-specific was ever stored.
func (h *Handler) relayCached(
	w http.ResponseWriter,
	r *http.Request,
	inFormat ir.APIFormat,
	entry *responsecache.Entry,
	env *ir.Envelope,
	apiKeyID, sessionID, requestedModel string,
	start time.Time,
) {
	irResp := entry.Response
	outCodec, ok := h.codecs.For(inFormat)
	if !ok || irResp == nil {
		// A codec for the inbound protocol always exists here (it decrypted the
		// request), so this is defensive rather than expected.
		h.writeError(w, inFormat, &ir.Error{
			Type: ir.ErrServer, Message: "cached response could not be rendered",
		})
		return
	}

	// A cache hit spends nothing upstream. Reporting the ORIGINAL usage keeps
	// the token accounting honest about what was actually produced, while the
	// billing path is told to charge zero because nothing new was consumed.
	actualUsage := irResp.Usage
	env.MetaSet("cache.saved_tokens", actualUsage.InputTokens+actualUsage.OutputTokens)

	clientBody, err := outCodec.EncodeResponse(irResp, codec.EncodeOptions{
		Losses: env.Losses,
		Defaults: codec.Defaults{
			Model:                requestedModel,
			MaxOutputTokens:      8192,
			IncludeUsageToClient: irResp.Usage.Total() > 0,
			RequestID:            env.RequestID,
		},
	})
	if err != nil {
		h.writeError(w, inFormat, &ir.Error{
			Type: ir.ErrServer, Message: "cached response conversion failed: " + err.Error(),
		})
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Yamb-Cache", "hit")
	if env.RequestID != "" {
		w.Header().Set("X-Request-ID", env.RequestID)
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(clientBody)

	status := http.StatusOK
	metrics.RecordRequest(string(inFormat), requestedModel, status)
	metrics.RecordLatency(time.Since(start))

	chain := []model.DecisionStep{{
		Step:       1,
		ProviderID: "cache",
		Action:     "cache_hit",
		StatusCode: status,
		LatencyMs:  time.Since(start).Milliseconds(),
	}}
	h.recordLogFull(env.RequestID, apiKeyID, sessionID, clientIPFromRequest(r), requestedModel,
		env.TargetModel, "cache", "response-cache", chain,
		actualUsage.InputTokens, actualUsage.OutputTokens, actualUsage.CacheReadTokens,
		time.Since(start).Milliseconds(), status, map[string]any{"cache": "hit"},
		0, false, nil)
}

// clientIPFromRequest extracts the client address without a port.
func clientIPFromRequest(r *http.Request) string {
	if r == nil {
		return ""
	}
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return host
	}
	return r.RemoteAddr
}

// Cache exposes the response cache for the admin API.
func (h *Handler) Cache() *responsecache.Cache { return h.cache }

// RetryPolicy exposes the retry budget the pipeline was built with, so the
// console can report the values that are actually in force.
func (h *Handler) RetryPolicy() pipeline.RetryPolicy {
	opt, ok := h.pipelineConfig()
	if !ok {
		return pipeline.DefaultRetryPolicy()
	}
	return opt
}

// pipelineConfig returns the retry policy held by the pipeline, if the handler
// owns one.
func (h *Handler) pipelineConfig() (pipeline.RetryPolicy, bool) {
	if h.pipeline == nil {
		return pipeline.RetryPolicy{}, false
	}
	return h.pipeline.RetryPolicy(), true
}
