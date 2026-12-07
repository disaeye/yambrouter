package api

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/yambrouter/yambrouter/internal/trace"
)

// SetTraces attaches the span recorder for the trace API.
func (a *AdminHandler) SetTraces(r *trace.Recorder) { a.traces = r }

// GetTraces returns recent spans, newest first.
//
// Query parameters:
//
//	limit=<n>   how many spans (default 100, capped)
//	trace=<id>  every retained span for one trace, oldest first
//	kind=<k>    filter by "request", "attempt" or "convert"
//
// The trace form is what a waterfall view needs: it returns the whole request,
// in order, so an operator can see which provider was attempted and why.
func (a *AdminHandler) GetTraces(w http.ResponseWriter, r *http.Request) {
	if a.traces == nil {
		jsonResponse(w, map[string]any{"enabled": false, "items": []any{}})
		return
	}
	q := r.URL.Query()

	if id := strings.TrimSpace(q.Get("trace")); id != "" {
		spans := a.traces.ByTrace(id)
		if spans == nil {
			spans = []trace.Span{}
		}
		jsonResponse(w, map[string]any{
			"enabled":  true,
			"trace_id": id,
			"items":    spans,
			"total":    len(spans),
		})
		return
	}

	limit := 100
	if v := q.Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			limit = n
		}
	}
	// Cap the response so a large limit cannot turn a dashboard refresh into a
	// multi-megabyte payload.
	if limit > 1000 {
		limit = 1000
	}

	spans := a.traces.Recent(limit)
	if kind := trace.SpanKind(strings.TrimSpace(q.Get("kind"))); kind != "" {
		filtered := make([]trace.Span, 0, len(spans))
		for _, s := range spans {
			if s.Kind == kind {
				filtered = append(filtered, s)
			}
		}
		spans = filtered
	}
	if spans == nil {
		spans = []trace.Span{}
	}
	jsonResponse(w, map[string]any{
		"enabled": true,
		"items":   spans,
		"total":   len(spans),
		"stats":   a.traces.Stats(),
	})
}

// GetTraceSummary returns the aggregate view: request rate, failures, latency
// percentiles and conversion losses over the retained window.
//
// It is a separate endpoint from /metrics because it answers a different
// question: /metrics is for a time-series system scraping counters, while this
// is the "what is happening right now" panel an operator reads.
func (a *AdminHandler) GetTraceSummary(w http.ResponseWriter, r *http.Request) {
	if a.traces == nil {
		jsonResponse(w, map[string]any{"enabled": false})
		return
	}
	limit := 1000
	if v := r.URL.Query().Get("window"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 10000 {
			limit = n
		}
	}
	jsonResponse(w, map[string]any{
		"enabled": true,
		"summary": a.traces.Summarize(limit),
		"stats":   a.traces.Stats(),
	})
}

// SetTraceEnabled toggles recording at runtime, so tracing can be turned off
// without a restart when it is not needed.
func (a *AdminHandler) SetTraceEnabled(w http.ResponseWriter, r *http.Request) {
	if a.traces == nil {
		jsonError(w, "tracing is not available", http.StatusServiceUnavailable)
		return
	}
	on := r.URL.Query().Get("enabled") != "false"
	a.traces.SetEnabled(on)
	jsonResponse(w, map[string]any{"enabled": on})
}
