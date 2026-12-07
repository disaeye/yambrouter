package responses

import (
	"encoding/json"

	"github.com/yambrouter/yambrouter/internal/llm/codec"
	"github.com/yambrouter/yambrouter/internal/llm/ir"
)

// decodeError normalizes an upstream Responses error.
func decodeError(status int, body []byte) *ir.Error {
	var w response
	msg := string(body)
	code := ""

	// The error may be at the top level or nested under "error".
	var outer struct {
		Error *wireError `json:"error"`
	}
	if err := json.Unmarshal(body, &outer); err == nil && outer.Error != nil {
		msg = outer.Error.Message
		code = outer.Error.Code
	} else if err := json.Unmarshal(body, &w); err == nil && w.Error != nil {
		msg = w.Error.Message
		code = w.Error.Code
	}

	typStr, _ := codec.ClassifyByStatus(status, msg)
	typ := ir.ErrorType(typStr)
	if typ == ir.ErrUnknown && code != "" {
		switch code {
		case "insufficient_quota", "billing_hard_limit_reached", "billing_not_active":
			typ = ir.ErrQuota
		case "rate_limit_exceeded":
			typ = ir.ErrRateLimit
		case "context_length_exceeded":
			typ = ir.ErrContextLength
		case "model_not_found":
			typ = ir.ErrModelNotFound
		case "invalid_api_key":
			typ = ir.ErrAuth
		case "server_error":
			typ = ir.ErrServer
		}
	}

	return &ir.Error{
		Type:       typ,
		Message:    msg,
		Code:       code,
		HTTPStatus: status,
		Raw:        json.RawMessage(body),
	}
}

// encodeError renders an IR error in the Responses envelope.
func encodeError(e *ir.Error) ([]byte, error) {
	if e == nil {
		e = &ir.Error{Type: ir.ErrUnknown, Message: "unknown error"}
	}
	return json.Marshal(map[string]any{
		"error": map[string]any{
			"message": e.Message,
			"type":    responsesVendorType(e.Type),
			"code":    orDefault(e.Code, string(e.Type)),
		},
	})
}

func responsesVendorType(t ir.ErrorType) string {
	switch t {
	case ir.ErrAuth:
		return "invalid_request_error"
	case ir.ErrQuota:
		return "insufficient_quota"
	case ir.ErrRateLimit:
		return "rate_limit_error"
	case ir.ErrOverloaded:
		return "overloaded_error"
	case ir.ErrInvalidRequest, ir.ErrContextLength, ir.ErrContentFilter, ir.ErrModelNotFound:
		return "invalid_request_error"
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
