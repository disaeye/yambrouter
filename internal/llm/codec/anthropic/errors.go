package anthropic

import (
	"encoding/json"

	"github.com/yambrouter/yambrouter/internal/llm/codec"
	"github.com/yambrouter/yambrouter/internal/llm/ir"
)

// anthropicErrorTypes maps the vendor error type to a normalized type. Body
// keywords take precedence over this mapping because the same vendor type can
// cover a depleted balance (invalid_request_error on 400).
var anthropicErrorTypes = map[string]ir.ErrorType{
	"authentication_error":  ir.ErrAuth,
	"permission_error":      ir.ErrAuth,
	"not_found_error":       ir.ErrModelNotFound,
	"rate_limit_error":      ir.ErrRateLimit,
	"overloaded_error":      ir.ErrOverloaded,
	"api_error":             ir.ErrServer,
	"request_too_large":     ir.ErrContextLength,
	"invalid_request_error": ir.ErrInvalidRequest,
}

// decodeError normalizes an upstream Anthropic error response.
func decodeError(status int, body []byte) *ir.Error {
	var w response
	msg := string(body)
	vendorType := ""
	if err := json.Unmarshal(body, &w); err == nil && w.Error != nil {
		msg = w.Error.Message
		vendorType = w.Error.Type
	}

	// Status + keyword classification is authoritative: it catches the
	// depleted-balance errors that Anthropic reports as 400
	// invalid_request_error ("Your credit balance is too low ...").
	typStr, _ := codec.ClassifyByStatus(status, msg)
	typ := ir.ErrorType(typStr)

	// The vendor type refines ambiguous statuses only.
	if typ == ir.ErrUnknown || typ == ir.ErrInvalidRequest {
		if t, ok := anthropicErrorTypes[vendorType]; ok && typ == ir.ErrUnknown {
			typ = t
		}
	}

	return &ir.Error{
		Type:       typ,
		Message:    msg,
		Code:       vendorType,
		HTTPStatus: status,
		Raw:        json.RawMessage(body),
	}
}

// encodeError renders an IR error in Anthropic's error envelope.
func encodeError(e *ir.Error) ([]byte, error) {
	if e == nil {
		e = &ir.Error{Type: ir.ErrUnknown, Message: "unknown error"}
	}
	out := map[string]any{
		"type": "error",
		"error": map[string]any{
			"type":    anthropicVendorType(e.Type),
			"message": e.Message,
		},
	}
	return json.Marshal(out)
}

// anthropicVendorType maps a normalized type back to a vendor error type.
func anthropicVendorType(t ir.ErrorType) string {
	switch t {
	case ir.ErrAuth:
		return "authentication_error"
	case ir.ErrRateLimit:
		return "rate_limit_error"
	case ir.ErrOverloaded:
		return "overloaded_error"
	case ir.ErrModelNotFound:
		return "not_found_error"
	case ir.ErrInvalidRequest, ir.ErrQuota:
		return "invalid_request_error"
	case ir.ErrContextLength:
		return "request_too_large"
	case ir.ErrServer, ir.ErrNetwork:
		return "api_error"
	default:
		return "api_error"
	}
}

// HTTPStatusFor maps a normalized error to a client-facing status code.
func HTTPStatusFor(e *ir.Error) int {
	if e == nil {
		return 500
	}
	if e.HTTPStatus >= 400 && e.HTTPStatus < 600 && e.Type != ir.ErrQuota && e.Type != ir.ErrModelNotFound {
		// Preserve an explicit upstream status for most cases.
		return e.HTTPStatus
	}
	switch e.Type {
	case ir.ErrAuth:
		return 401
	case ir.ErrQuota:
		return 402
	case ir.ErrRateLimit:
		return 429
	case ir.ErrOverloaded:
		return 529
	case ir.ErrModelNotFound:
		return 404
	case ir.ErrInvalidRequest:
		return 400
	case ir.ErrContextLength:
		return 400
	case ir.ErrContentFilter:
		return 400
	case ir.ErrServer, ir.ErrNetwork, ir.ErrUnknown:
		return 502
	default:
		return 502
	}
}
