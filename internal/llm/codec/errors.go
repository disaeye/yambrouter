package codec

import "strings"

// QuotaKeywords are substrings that identify a depleted-balance or
// out-of-credit error. Providers report these under several HTTP statuses,
// including 400 (Anthropic) and 403 (OpenAI account limits), so keyword
// detection is required in addition to status-code mapping. Missing them
// leaves a request pinned to a dead channel instead of failing over.
var QuotaKeywords = []string{
	"insufficient balance",
	"insufficient_quota",
	"insufficient quota",
	"credit balance is too low",
	"credits exhausted",
	"exceeded your current quota",
	"billing hard limit",
	"billing_not_active",
	"account is not active",
	"quota exceeded",
	"out of credits",
	"no credit",
	"payment required",
	"balance is insufficient",
	"欠费",
	"余额不足",
	"余额已耗尽",
	"额度不足",
	"配额不足",
}

// ContextKeywords identify a context-window overflow error.
var ContextKeywords = []string{
	"context length",
	"context_length_exceeded",
	"prompt is too long",
	"maximum context",
	"too many tokens",
	"reduce the length",
	"exceeds the maximum",
	"输入过长",
	"上下文过长",
}

// ContentFilterKeywords identify a safety/filter rejection.
var ContentFilterKeywords = []string{
	"content filter",
	"content_policy",
	"safety",
	"blocked",
	"responsible ai",
	"prohibited",
}

// OverloadedKeywords identify temporary provider overload.
var OverloadedKeywords = []string{
	"overloaded",
	"overloaded_error",
	"capacity",
	"temporarily unavailable",
}

// ModelNotFoundKeywords identify an unknown/unavailable model.
var ModelNotFoundKeywords = []string{
	"model not found",
	"unknown model",
	"no such model",
	"not supported",
	"does not exist",
	"unsupported model",
	"invalid model",
}

// containsAny reports whether s contains any of the substrings
// (case-insensitive).
func containsAny(s string, subs []string) bool {
	if s == "" {
		return false
	}
	lower := strings.ToLower(s)
	for _, sub := range subs {
		if strings.Contains(lower, strings.ToLower(sub)) {
			return true
		}
	}
	return false
}

// IsQuotaMessage reports whether a message body indicates exhausted credit.
func IsQuotaMessage(body string) bool { return containsAny(body, QuotaKeywords) }

// IsContextMessage reports whether a message body indicates context overflow.
func IsContextMessage(body string) bool { return containsAny(body, ContextKeywords) }

// IsContentFilterMessage reports whether a message body indicates filtering.
func IsContentFilterMessage(body string) bool { return containsAny(body, ContentFilterKeywords) }

// IsOverloadedMessage reports whether a message body indicates overload.
func IsOverloadedMessage(body string) bool { return containsAny(body, OverloadedKeywords) }

// IsModelNotFoundMessage reports whether a message body indicates a missing model.
func IsModelNotFoundMessage(body string) bool { return containsAny(body, ModelNotFoundKeywords) }

// ClassifyByStatus maps an HTTP status and body to a normalized error type
// using the shared keyword sets. Codecs call this first and may then apply
// protocol-specific refinements.
func ClassifyByStatus(status int, body string) (typ, message string) {
	switch {
	case status == 401:
		return "auth", body
	case status == 402:
		return "quota", body
	case status == 403:
		// OpenAI uses 403 for account/billing limits as well as permissions.
		if IsQuotaMessage(body) {
			return "quota", body
		}
		return "auth", body
	case status == 404:
		return "model_not_found", body
	case status == 408:
		return "network", body
	case status == 409:
		return "invalid_request", body
	case status == 413:
		return "context_length", body
	case status == 422:
		return "invalid_request", body
	case status == 429:
		// A 429 can still be a quota problem on some aggregators.
		if IsQuotaMessage(body) {
			return "quota", body
		}
		return "rate_limit", body
	case status == 529:
		return "overloaded", body
	case status == 503:
		// 503 covers both genuine outages and temporary overload; the body
		// distinguishes them. Both are retryable, but the distinction matters
		// for observability and cooldown heuristics.
		if IsOverloadedMessage(body) {
			return "overloaded", body
		}
		return "server", body
	case status >= 500:
		return "server", body
	case status == 400:
		// 400 carries several distinct conditions across providers.
		switch {
		case IsQuotaMessage(body):
			return "quota", body
		case IsContextMessage(body):
			return "context_length", body
		case IsContentFilterMessage(body):
			return "content_filter", body
		case IsModelNotFoundMessage(body):
			return "model_not_found", body
		default:
			return "invalid_request", body
		}
	default:
		return "unknown", body
	}
}

// Truncate bounds a message for storage and display.
func Truncate(s string, max int) string {
	if max <= 0 || len(s) <= max {
		return s
	}
	return s[:max] + "... [truncated]"
}

// ErrorTypeFromString converts a normalized type string to the ir.ErrorType
// value. It lives here to keep the string switch in one place.
func ErrorTypeFromString(s string) string { return s }
