package gemini

import (
	"encoding/json"

	"github.com/yambrouter/yambrouter/internal/llm/codec"
	"github.com/yambrouter/yambrouter/internal/llm/ir"
)

// geminiStatusTypes maps the vendor status string onto a normalized type.
var geminiStatusTypes = map[string]ir.ErrorType{
	"INVALID_ARGUMENT":    ir.ErrInvalidRequest,
	"FAILED_PRECONDITION": ir.ErrInvalidRequest,
	"OUT_OF_RANGE":        ir.ErrContextLength,
	"UNAUTHENTICATED":     ir.ErrAuth,
	"PERMISSION_DENIED":   ir.ErrAuth,
	"NOT_FOUND":           ir.ErrModelNotFound,
	"RESOURCE_EXHAUSTED":  ir.ErrQuota,
	"INTERNAL":            ir.ErrServer,
	"UNAVAILABLE":         ir.ErrOverloaded,
	"DEADLINE_EXCEEDED":   ir.ErrNetwork,
	"ABORTED":             ir.ErrServer,
	"UNKNOWN":             ir.ErrUnknown,
}

// decodeError normalizes an upstream Gemini error response.
func decodeError(status int, body []byte) *ir.Error {
	var w wireError
	msg := string(body)
	statusStr := ""
	if err := json.Unmarshal(body, &w); err == nil && w.Error.Message != "" {
		msg = w.Error.Message
		statusStr = w.Error.Status
	}

	typStr, _ := codec.ClassifyByStatus(status, msg)
	typ := ir.ErrorType(typStr)

	if typ == ir.ErrUnknown || typ == ir.ErrInvalidRequest {
		if t, ok := geminiStatusTypes[statusStr]; ok && typ == ir.ErrUnknown {
			typ = t
		}
	}
	// RESOURCE_EXHAUSTED is Gemini's quota/throttle signal; the keyword check
	// above already decided between the two, so only override a plain unknown.
	if typ == ir.ErrUnknown && statusStr == "RESOURCE_EXHAUSTED" {
		typ = ir.ErrQuota
	}

	return &ir.Error{
		Type:       typ,
		Message:    msg,
		Code:       statusStr,
		HTTPStatus: status,
		Raw:        json.RawMessage(body),
	}
}

// encodeError renders an IR error in Gemini's envelope.
func encodeError(e *ir.Error) ([]byte, error) {
	if e == nil {
		e = &ir.Error{Type: ir.ErrUnknown, Message: "unknown error"}
	}
	return json.Marshal(map[string]any{
		"error": map[string]any{
			"code":    HTTPStatusFor(e),
			"message": e.Message,
			"status":  geminiVendorStatus(e.Type),
		},
	})
}

// geminiVendorStatus maps a normalized type onto a Google RPC status.
func geminiVendorStatus(t ir.ErrorType) string {
	switch t {
	case ir.ErrAuth:
		return "UNAUTHENTICATED"
	case ir.ErrQuota, ir.ErrRateLimit:
		return "RESOURCE_EXHAUSTED"
	case ir.ErrModelNotFound:
		return "NOT_FOUND"
	case ir.ErrInvalidRequest, ir.ErrContentFilter:
		return "INVALID_ARGUMENT"
	case ir.ErrContextLength:
		return "OUT_OF_RANGE"
	case ir.ErrOverloaded:
		return "UNAVAILABLE"
	case ir.ErrServer, ir.ErrNetwork:
		return "INTERNAL"
	default:
		return "UNKNOWN"
	}
}

// HTTPStatusFor maps a normalized error onto a client-facing status.
func HTTPStatusFor(e *ir.Error) int {
	if e == nil {
		return 500
	}
	switch e.Type {
	case ir.ErrAuth:
		return 401
	case ir.ErrQuota, ir.ErrRateLimit:
		return 429
	case ir.ErrOverloaded:
		return 503
	case ir.ErrModelNotFound:
		return 404
	case ir.ErrInvalidRequest, ir.ErrContextLength, ir.ErrContentFilter:
		return 400
	case ir.ErrServer, ir.ErrNetwork, ir.ErrUnknown:
		if e.HTTPStatus >= 500 && e.HTTPStatus < 600 {
			return e.HTTPStatus
		}
		return 502
	default:
		return 502
	}
}
