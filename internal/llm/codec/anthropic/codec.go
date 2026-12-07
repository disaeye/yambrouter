package anthropic

import (
	"io"
	"net/http"
	"strings"

	"github.com/yambrouter/yambrouter/internal/llm/codec"
	"github.com/yambrouter/yambrouter/internal/llm/ir"
)

// Codec implements the Anthropic Messages protocol.
type Codec struct{}

// New returns an Anthropic codec.
func New() *Codec { return &Codec{} }

// Format implements codec.Codec.
func (c *Codec) Format() ir.APIFormat { return ir.FormatAnthropicMessages }

// Capability implements codec.Codec.
func (c *Codec) Capability() ir.Capability {
	return ir.Capability{
		Format:          ir.FormatAnthropicMessages,
		Stream:          true,
		Tools:           true,
		ParallelTools:   true,
		Vision:          true,
		Reasoning:       true,
		ReasoningBudget: true,
		PromptCache:     true,
		SystemBlocks:    true,
		TopK:            true,
		StopSequences:   true,
		UsageInStream:   true,
		ServerTools:     true,
	}
}

// DecodeRequest implements codec.Codec.
func (c *Codec) DecodeRequest(body []byte, h http.Header, losses *ir.LossSet) (*ir.Request, error) {
	req, err := decodeRequest(body, losses)
	if err != nil {
		return nil, err
	}
	if h != nil {
		req.BetaFeatures = parseBetaHeader(h.Get("anthropic-beta"))
	}
	return req, nil
}

// EncodeRequest implements codec.Codec.
func (c *Codec) EncodeRequest(req *ir.Request, opt codec.EncodeOptions) ([]byte, error) {
	return encodeRequest(req, opt)
}

// DecodeResponse implements codec.Codec.
func (c *Codec) DecodeResponse(body []byte, losses *ir.LossSet) (*ir.Response, error) {
	return decodeResponse(body)
}

// EncodeResponse implements codec.Codec.
func (c *Codec) EncodeResponse(resp *ir.Response, opt codec.EncodeOptions) ([]byte, error) {
	return encodeResponse(resp, opt)
}

// DecodeStream implements codec.Codec.
func (c *Codec) DecodeStream(r io.Reader, losses *ir.LossSet) (codec.FrameStream, error) {
	return decodeStream(r, losses), nil
}

// EncodeStream implements codec.Codec.
func (c *Codec) EncodeStream(w io.Writer, src codec.FrameStream, opt codec.EncodeOptions) error {
	return encodeStream(w, src, opt)
}

// DecodeError implements codec.Codec.
func (c *Codec) DecodeError(status int, body []byte) *ir.Error {
	return decodeError(status, body)
}

// EncodeError implements codec.Codec.
func (c *Codec) EncodeError(e *ir.Error) ([]byte, error) {
	return encodeError(e)
}

// RequestHeaders implements codec.RequestHeaderProvider. Anthropic carries
// API version and beta feature flags in headers, so they are part of the
// protocol rather than the driver's authentication concern.
func (c *Codec) RequestHeaders(req *ir.Request) map[string]string {
	h := map[string]string{"anthropic-version": DefaultVersion}
	if req != nil && len(req.BetaFeatures) > 0 {
		h["anthropic-beta"] = strings.Join(req.BetaFeatures, ",")
	}
	return h
}

// HTTPStatus implements the status mapping used when rendering errors.
func (c *Codec) HTTPStatus(e *ir.Error) int { return HTTPStatusFor(e) }

// parseBetaHeader splits a comma-separated beta feature header.
func parseBetaHeader(v string) []string {
	if v == "" {
		return nil
	}
	var out []string
	for _, part := range strings.Split(v, ",") {
		if p := strings.TrimSpace(part); p != "" {
			out = append(out, p)
		}
	}
	return out
}
