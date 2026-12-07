package trace

import (
	"crypto/rand"
	"encoding/hex"
	"sync/atomic"
	"time"
)

// spanCounter gives each span within a trace a unique suffix, so two attempts
// on the same provider are distinguishable without a RNG call per span.
var spanCounter atomic.Uint64

// NewTraceID returns a fresh trace identifier.
func NewTraceID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		// A trace id is diagnostic metadata: falling back to a counter keeps
		// tracing working rather than failing the request that is being traced.
		return "tr-" + itoa(spanCounter.Add(1))
	}
	return "tr-" + hex.EncodeToString(b[:])
}

func itoa(v uint64) string {
	if v == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	return string(buf[i:])
}

// Tracer records spans for one request.
//
// A Tracer, not a context value: the gateway already threads an *ir.Envelope
// through the request path, so hanging the tracer off it avoids adding a
// context key and keeps span ownership obvious.
type Tracer struct {
	rec     *Recorder
	traceID string
	// seq numbers spans within the trace.
	seq atomic.Uint64
}

// NewTracer starts a trace. A nil recorder yields a no-op tracer, so callers
// never need a nil check.
func NewTracer(rec *Recorder, traceID string) *Tracer {
	if rec == nil {
		return nil
	}
	if traceID == "" {
		traceID = NewTraceID()
	}
	return &Tracer{rec: rec, traceID: traceID}
}

// TraceID returns the trace identifier.
func (t *Tracer) TraceID() string {
	if t == nil {
		return ""
	}
	return t.traceID
}

// Enabled reports whether spans will be recorded.
func (t *Tracer) Enabled() bool {
	return t != nil && t.rec != nil && t.rec.Enabled()
}

// Recordor is the subset of *Recorder a Tracer needs, so a test can substitute
// a fake without a full ring.
type Recordor interface {
	Record(Span)
	Enabled() bool
}

// StartRequest opens the root span for a request.
func (t *Tracer) StartRequest(name, model string) *SpanBuilder {
	b := t.start(KindRequest, name, "", "")
	if b != nil {
		b.span.Model = model
	}
	return b
}

// StartAttempt opens a span for one upstream attempt. attempt is 1-based, so a
// failover chain reads as attempt 1, 2, 3.
func (t *Tracer) StartAttempt(provider, model string, attempt int) *SpanBuilder {
	b := t.start(KindAttempt, "dispatch", "", "")
	if b != nil {
		b.span.Provider = provider
		b.span.Model = model
		b.span.Attempt = attempt
	}
	return b
}

// StartConvert opens a span for a protocol conversion.
func (t *Tracer) StartConvert(inFormat, outFormat string) *SpanBuilder {
	return t.start(KindConvert, inFormat+"->"+outFormat, inFormat, outFormat)
}

func (t *Tracer) start(kind SpanKind, name, inFormat, outFormat string) *SpanBuilder {
	if t == nil || t.rec == nil {
		return nil
	}
	if !t.rec.Enabled() {
		// Return a builder anyway so call sites need no branching; the builder
		// simply discards its span.
		return &SpanBuilder{}
	}
	n := t.seq.Add(1)
	span := Span{
		TraceID:   t.traceID,
		SpanID:    t.traceID + "-" + itoa(n),
		Kind:      kind,
		Name:      name,
		Start:     time.Now(),
		InFormat:  inFormat,
		OutFormat: outFormat,
	}
	return &SpanBuilder{rec: t.rec, span: span}
}

// SpanBuilder accumulates attributes and records the span on End.
//
// A builder rather than a bare struct so the common case is a single deferred
// call at the call site, and so a disabled tracer costs nothing but a branch.
type SpanBuilder struct {
	rec  *Recorder
	span Span
	// done guards against recording twice if End is called again.
	done bool
}

// WithProvider sets the provider on an attempt span.
func (b *SpanBuilder) WithProvider(p string) *SpanBuilder {
	if b != nil {
		b.span.Provider = p
	}
	return b
}

// WithModel sets the model.
func (b *SpanBuilder) WithModel(m string) *SpanBuilder {
	if b != nil {
		b.span.Model = m
	}
	return b
}

// WithAttempt sets the 1-based attempt number.
func (b *SpanBuilder) WithAttempt(n int) *SpanBuilder {
	if b != nil {
		b.span.Attempt = n
	}
	return b
}

// WithLosses records how many fields the conversion could not carry.
func (b *SpanBuilder) WithLosses(n int) *SpanBuilder {
	if b != nil {
		b.span.Losses = n
	}
	return b
}

// End records the span with its elapsed duration.
func (b *SpanBuilder) End() {
	if b == nil || b.rec == nil || b.done {
		return
	}
	b.done = true
	b.span.DurationMs = time.Since(b.span.Start).Milliseconds()
	b.rec.Record(b.span)
}

// EndWithStatus records the span and its upstream status code. A status >= 400
// marks the span failed, which is what makes a failover chain readable.
func (b *SpanBuilder) EndWithStatus(code int) {
	if b == nil || b.rec == nil || b.done {
		return
	}
	b.span.StatusCode = code
	b.End()
}

// EndWithError records the span as failed with a message.
func (b *SpanBuilder) EndWithError(err error) {
	if b == nil || b.rec == nil || b.done {
		return
	}
	if err != nil {
		b.span.Error = err.Error()
	}
	b.End()
}

// EndWithErrorStatus records both a status code and an error.
func (b *SpanBuilder) EndWithErrorStatus(code int, err error) {
	if b == nil || b.rec == nil || b.done {
		return
	}
	b.span.StatusCode = code
	if err != nil {
		b.span.Error = err.Error()
	}
	b.End()
}

// RecordConversion is a convenience for the common "record a conversion of
// known duration" case, where a builder would be noise.
func (t *Tracer) RecordConversion(inFormat, outFormat string, losses int, d time.Duration) {
	if t == nil || t.rec == nil || !t.rec.Enabled() {
		return
	}
	n := t.seq.Add(1)
	t.rec.Record(Span{
		TraceID:    t.traceID,
		SpanID:     t.traceID + "-" + itoa(n),
		Kind:       KindConvert,
		Name:       inFormat + "->" + outFormat,
		InFormat:   inFormat,
		OutFormat:  outFormat,
		Losses:     losses,
		Start:      time.Now().Add(-d),
		DurationMs: d.Milliseconds(),
	})
}
