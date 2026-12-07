package proxy

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"time"

	"github.com/yambrouter/yambrouter/internal/llm/ir"
	"github.com/yambrouter/yambrouter/internal/trace"

	"github.com/yambrouter/yambrouter/internal/model"
	"github.com/yambrouter/yambrouter/internal/router"
)

// RequestContext carries per-request metadata through the gateway pipeline.
type RequestContext struct {
	Context         context.Context
	RequestID       string
	StartTime       time.Time
	Inbound         string
	RemoteAddr      string
	SessionID       string
	APIKeyID        string
	RequestedModel  string
	BodyBytes       []byte
	BodyMap         map[string]interface{}
	Resolution      *router.Resolution
	DecisionChain   []model.DecisionStep
	SuccessfulProv  *model.Provider
	PromptTokens    int64
	CompleteTokens  int64
	CachedTokens    int64
	FinalStatusCode int
	UsageAccounted  bool
	ReservedTokens  int64
}

// clientIPContextKey carries the client address to the transport layer.
type clientIPContextKey struct{}

// HeaderRoutingStrategy lets a caller choose the candidate tie-break strategy
// for one request: "weight" (default), "latency" or "cost".
//
// It is a request header rather than a global setting because the right choice
// is per-workload: an interactive coding session wants the fastest healthy
// channel, while a batch summarisation job wants the cheapest. A global
// setting would force one workload to pay for the other's preference.
const HeaderRoutingStrategy = "X-Yamb-Routing-Strategy"

// WithClientIP attaches the client address to a context.
func WithClientIP(ctx context.Context, ip string) context.Context {
	return context.WithValue(ctx, clientIPContextKey{}, ip)
}

// clientIPFromContext reads the client address attached by WithClientIP.
func clientIPFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	ip, _ := ctx.Value(clientIPContextKey{}).(string)
	return ip
}

// GenerateRequestID creates a 16-hex random identifier prefixed with "req_".
func GenerateRequestID() string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "req_fallback"
	}
	return "req_" + hex.EncodeToString(b)
}

// ExtractOrGenerateRequestID inspects client headers or generates a fresh request ID.
func ExtractOrGenerateRequestID(r *http.Request) string {
	if id := r.Header.Get("X-Request-ID"); id != "" {
		return id
	}
	if id := r.Header.Get("Request-ID"); id != "" {
		return id
	}
	return GenerateRequestID()
}

// metaTraceTracer is the envelope metadata key carrying the request's tracer.
//
// Envelope.Meta is explicitly runtime-only and never serialized, which makes it
// the right place for a pointer to a live tracer: it threads the span recorder
// through the pipeline without adding a context key or a global.
const metaTraceTracer = "trace.tracer"

// metaCacheKey carries the computed cache key to the response relay, so a
// successful response can be stored without recomputing or re-deriving it.
const metaCacheKey = "cache.key"

// metaTraceAttempt counts upstream attempts within one request, so a failover
// chain reads as attempt 1, 2, 3 in the trace.
const metaTraceAttempt = "trace.attempt"

// nextAttemptNumber increments and returns the per-request attempt counter.
func nextAttemptNumber(env *ir.Envelope) int {
	if env == nil {
		return 1
	}
	n := 1
	if v, ok := env.MetaGet(metaTraceAttempt); ok {
		if prev, isInt := v.(int); isInt {
			n = prev + 1
		}
	}
	env.MetaSet(metaTraceAttempt, n)
	return n
}

// WithTracer attaches a tracer to the envelope.
func WithTracer(env *ir.Envelope, t *trace.Tracer) {
	if env == nil || t == nil {
		return
	}
	env.MetaSet(metaTraceTracer, t)
}
