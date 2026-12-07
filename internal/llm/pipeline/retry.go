package pipeline

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/yambrouter/yambrouter/internal/llm/ir"
)

// RetryPolicy bounds how much work a single client request may cause upstream.
//
// The previous implementation walked every candidate with no ceiling at all:
// a request could fan out across every configured provider. A budget makes the
// worst case explicit and keeps one slow request from occupying a connection
// indefinitely.
type RetryPolicy struct {
	// MaxAttempts is the total number of upstream attempts, including the
	// first. Zero means "one attempt per candidate, unbounded" is NOT the
	// default: a positive value is required for predictable behavior.
	MaxAttempts int
	// TotalTimeout bounds the wall-clock time spent across all attempts. Zero
	// disables the bound.
	TotalTimeout time.Duration
	// BaseDelay is the initial backoff between attempts.
	BaseDelay time.Duration
	// MaxDelay caps the backoff, including any Retry-After hint.
	MaxDelay time.Duration
	// MaxRetryAfter caps how long an upstream's Retry-After hint may extend
	// the wait. A hint beyond this is treated as "do not retry this candidate"
	// rather than blocking the request.
	MaxRetryAfter time.Duration
	// RespectRetryAfter enables honoring the upstream hint.
	RespectRetryAfter bool
}

// DefaultRetryPolicy returns the built-in budget.
func DefaultRetryPolicy() RetryPolicy {
	return RetryPolicy{
		MaxAttempts:       3,
		TotalTimeout:      90 * time.Second,
		BaseDelay:         200 * time.Millisecond,
		MaxDelay:          5 * time.Second,
		MaxRetryAfter:     30 * time.Second,
		RespectRetryAfter: true,
	}
}

// Decision is the outcome of a retry evaluation.
type Decision struct {
	// Retry reports whether another attempt should be made.
	Retry bool
	// Delay is how long to wait before the next attempt.
	Delay time.Duration
	// Reason explains the decision.
	Reason string
	// MarkDepleted asks the caller to mark the provider as having no credit,
	// so it is skipped for subsequent requests instead of being retried.
	MarkDepleted bool
}

// Evaluate decides whether to retry after an attempt failed.
//
// retryAfter carries the upstream's Retry-After header when present. Both the
// delta-seconds and the HTTP-date forms are honored: ignoring the date form
// (as the previous implementation did) makes a gateway hammer an upstream that
// explicitly asked it to wait.
func (p RetryPolicy) Evaluate(
	attempt int,
	err *ir.Error,
	retryAfter string,
	elapsed time.Duration,
	candidatesRemaining int,
) Decision {
	if err == nil {
		return Decision{Reason: "success"}
	}
	if !err.Retryable() {
		return Decision{
			Retry:        false,
			Reason:       "error type is not retryable: " + string(err.Type),
			MarkDepleted: err.IsQuotaError(),
		}
	}
	if p.MaxAttempts > 0 && attempt >= p.MaxAttempts {
		return Decision{Reason: "attempt budget exhausted", MarkDepleted: err.IsQuotaError()}
	}
	if p.TotalTimeout > 0 && elapsed >= p.TotalTimeout {
		return Decision{Reason: "total timeout budget exhausted", MarkDepleted: err.IsQuotaError()}
	}
	if candidatesRemaining <= 0 {
		return Decision{Reason: "no further candidates", MarkDepleted: err.IsQuotaError()}
	}

	// Honor an upstream backoff hint, bounded by policy.
	delay := backoffFor(p, attempt)
	if p.RespectRetryAfter {
		if hint, ok := parseRetryAfter(retryAfter, time.Now()); ok {
			if p.MaxRetryAfter > 0 && hint > p.MaxRetryAfter {
				// The upstream wants a longer pause than this request may
				// take. Move on to another candidate instead of blocking.
				return Decision{
					Retry:        true,
					Delay:        0,
					Reason:       "retry-after exceeds the per-request cap; trying another candidate",
					MarkDepleted: err.IsQuotaError(),
				}
			}
			delay = hint
		}
	}
	if p.MaxDelay > 0 && delay > p.MaxDelay {
		delay = p.MaxDelay
	}

	// Never wait past the total budget.
	if p.TotalTimeout > 0 {
		if remaining := p.TotalTimeout - elapsed; delay > remaining {
			delay = remaining
			if delay < 0 {
				delay = 0
			}
		}
	}

	return Decision{
		Retry:        true,
		Delay:        delay,
		Reason:       "retryable error",
		MarkDepleted: err.IsQuotaError(),
	}
}

// backoffFor returns the exponential backoff for an attempt number.
func backoffFor(p RetryPolicy, attempt int) time.Duration {
	if p.BaseDelay <= 0 {
		return 0
	}
	d := p.BaseDelay
	for i := 1; i < attempt; i++ {
		d *= 2
		if p.MaxDelay > 0 && d >= p.MaxDelay {
			return p.MaxDelay
		}
	}
	if p.MaxDelay > 0 && d > p.MaxDelay {
		return p.MaxDelay
	}
	return d
}

// parseRetryAfter understands both forms defined by RFC 9110: a delay in
// seconds, and an HTTP-date.
func parseRetryAfter(v string, now time.Time) (time.Duration, bool) {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0, false
	}

	// Delta-seconds form.
	if secs, err := strconv.Atoi(v); err == nil {
		if secs < 0 {
			return 0, false
		}
		return time.Duration(secs) * time.Second, true
	}

	// HTTP-date form. http.ParseTime handles all three permitted formats.
	if t, err := http.ParseTime(v); err == nil {
		d := t.Sub(now)
		if d < 0 {
			// A date in the past means "retry now".
			return 0, true
		}
		return d, true
	}

	return 0, false
}

// RetryAfterFromHeader extracts the hint from a response.
func RetryAfterFromHeader(h http.Header) string {
	if h == nil {
		return ""
	}
	return h.Get("Retry-After")
}

// RetryAfterDuration converts a Retry-After header into a duration. It returns
// zero when the header is absent or unparseable.
func RetryAfterDuration(h http.Header) time.Duration {
	d, ok := parseRetryAfter(RetryAfterFromHeader(h), time.Now())
	if !ok {
		return 0
	}
	return d
}
