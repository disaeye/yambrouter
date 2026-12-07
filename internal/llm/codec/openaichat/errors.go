package openaichat

import (
	"encoding/json"

	"github.com/yambrouter/yambrouter/internal/llm/codec"
	"github.com/yambrouter/yambrouter/internal/llm/ir"
)

// openAIErrorTypes maps the vendor error type onto a normalized type. Body
// keywords take precedence, because the same vendor type can cover an
// exhausted balance (insufficient_quota under 429) and a plain throttle.
var openAIErrorTypes = map[string]ir.ErrorType{
	"invalid_request_error":    ir.ErrInvalidRequest,
	"authentication_error":     ir.ErrAuth,
	"permission_error":         ir.ErrAuth,
	"insufficient_quota":       ir.ErrQuota,
	"rate_limit_error":         ir.ErrRateLimit,
	"server_error":             ir.ErrServer,
	"overloaded_error":         ir.ErrOverloaded,
	"context_length_exceeded":  ir.ErrContextLength,
	"content_policy_violation": ir.ErrContentFilter,
	"model_not_found":          ir.ErrModelNotFound,
	"not_found_error":          ir.ErrModelNotFound,
}

// decodeError normalizes an upstream OpenAI error response.
func decodeError(status int, body []byte) *ir.Error {
	msg := string(body)
	vendorType := ""
	code := ""
	param := ""

	var w struct {
		Error *wireError `json:"error"`
	}
	if err := json.Unmarshal(body, &w); err == nil && w.Error != nil {
		msg = w.Error.Message
		vendorType = w.Error.Type
		code = w.Error.Code
		param = w.Error.Param
	}

	// Status plus keywords is authoritative: it catches depleted-balance
	// errors that arrive as 429 insufficient_quota or 403 forbidden.
	typStr, _ := codec.ClassifyByStatus(status, msg)
	typ := ir.ErrorType(typStr)

	if typ == ir.ErrUnknown {
		if t, ok := openAIErrorTypes[vendorType]; ok {
			typ = t
		}
		if typ == ir.ErrUnknown && vendorType != "" {
			if t, ok := openAIErrorTypes[code]; ok {
				typ = t
			}
		}
	}
	// A throttling status that carries a quota code is really a balance issue.
	if typ == ir.ErrRateLimit {
		if t, ok := openAIErrorTypes[code]; ok && t == ir.ErrQuota {
			typ = ir.ErrQuota
		}
		if t, ok := openAIErrorTypes[vendorType]; ok && t == ir.ErrQuota {
			typ = ir.ErrQuota
		}
	}

	return &ir.Error{
		Type:       typ,
		Message:    msg,
		Code:       firstNonEmpty(code, vendorType),
		Param:      param,
		HTTPStatus: status,
		Raw:        json.RawMessage(body),
	}
}

// encodeError renders an IR error in OpenAI's error envelope, which is what
// the official SDKs parse.
func encodeError(e *ir.Error) ([]byte, error) {
	if e == nil {
		e = &ir.Error{Type: ir.ErrUnknown, Message: "unknown error"}
	}
	out := map[string]any{
		"error": map[string]any{
			"message": e.Message,
			"type":    openAIVendorType(e.Type),
			"code":    orDefault(e.Code, string(e.Type)),
		},
	}
	if e.Param != "" {
		out["error"].(map[string]any)["param"] = e.Param
	}
	return json.Marshal(out)
}

// openAIVendorType maps a normalized type onto an OpenAI error type string.
func openAIVendorType(t ir.ErrorType) string {
	switch t {
	case ir.ErrAuth:
		return "invalid_request_error"
	case ir.ErrQuota:
		return "insufficient_quota"
	case ir.ErrRateLimit:
		return "rate_limit_error"
	case ir.ErrOverloaded:
		return "overloaded_error"
	case ir.ErrModelNotFound:
		return "invalid_request_error"
	case ir.ErrInvalidRequest, ir.ErrContextLength, ir.ErrContentFilter:
		return "invalid_request_error"
	case ir.ErrServer, ir.ErrNetwork:
		return "server_error"
	default:
		return "server_error"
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
	case ir.ErrQuota:
		return 429
	case ir.ErrRateLimit:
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

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}
