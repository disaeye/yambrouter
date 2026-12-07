package ir

import "encoding/json"

// ErrorType is the normalized error category. It serves both client-side
// rendering and retry classification.
type ErrorType string

const (
	ErrAuth           ErrorType = "auth"       // 401/403 credentials
	ErrRateLimit      ErrorType = "rate_limit" // 429
	ErrQuota          ErrorType = "quota"      // 402 / insufficient balance / depleted
	ErrOverloaded     ErrorType = "overloaded" // 529 / 503 overloaded
	ErrModelNotFound  ErrorType = "model_not_found"
	ErrInvalidRequest ErrorType = "invalid_request"
	ErrContextLength  ErrorType = "context_length"
	ErrContentFilter  ErrorType = "content_filter"
	ErrServer         ErrorType = "server"  // 5xx
	ErrNetwork        ErrorType = "network" // connection/timeout
	ErrUnknown        ErrorType = "unknown"
)

// Error is the normalized error.
type Error struct {
	Type       ErrorType       `json:"type"`
	Message    string          `json:"message"`
	Param      string          `json:"param,omitempty"`
	Code       string          `json:"code,omitempty"`
	HTTPStatus int             `json:"http_status,omitempty"`
	Raw        json.RawMessage `json:"raw,omitempty"`
}

// Error implements the error interface.
func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	return string(e.Type) + ": " + e.Message
}

// Retryable reports whether this error is worth retrying on another
// candidate. It is the single source of truth for retry classification across
// protocols (fixes the per-driver duplicate/missing classification).
func (e *Error) Retryable() bool {
	if e == nil {
		return false
	}
	switch e.Type {
	case ErrRateLimit, ErrOverloaded, ErrServer, ErrNetwork, ErrModelNotFound:
		return true
	case ErrQuota:
		// Depleted/balance errors: fail over to another candidate.
		return true
	default:
		return false
	}
}

// IsQuotaError reports whether this is a depleted/balance error, which should
// also mark the provider as depleted for routing.
func (e *Error) IsQuotaError() bool {
	return e != nil && e.Type == ErrQuota
}
