package openaichat

import (
	"io"
	"net/http"

	"github.com/yambrouter/yambrouter/internal/llm/codec"
	"github.com/yambrouter/yambrouter/internal/llm/ir"
)

// Codec implements the OpenAI Chat Completions protocol.
type Codec struct{}

// New returns an OpenAI chat codec.
func New() *Codec { return &Codec{} }

// Format implements codec.Codec.
func (c *Codec) Format() ir.APIFormat { return ir.FormatOpenAIChat }

// Capability implements codec.Codec.
func (c *Codec) Capability() ir.Capability {
	return ir.Capability{
		Format:         ir.FormatOpenAIChat,
		Stream:         true,
		Tools:          true,
		ParallelTools:  true,
		Vision:         true,
		Reasoning:      true,
		PromptCache:    true,
		JSONMode:       true,
		JSONSchema:     true,
		Seed:           true,
		MultiCandidate: true,
		Logprobs:       true,
		StopSequences:  true,
		UsageInStream:  true,
	}
}

// DecodeRequest implements codec.Codec.
func (c *Codec) DecodeRequest(body []byte, h http.Header, losses *ir.LossSet) (*ir.Request, error) {
	return decodeRequest(body)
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

// HTTPStatus implements the status mapping used when rendering errors.
func (c *Codec) HTTPStatus(e *ir.Error) int { return HTTPStatusFor(e) }

// BuildPath implements codec.PathBuilder.
//
// Embeddings use their own endpoint, which is what makes them a separate
// request type rather than a chat variant.
func (c *Codec) BuildPath(req *ir.Request, op codec.PathOp) (string, error) {
	switch op {
	case codec.OpEmbeddings:
		return "/v1/embeddings", nil
	case codec.OpModels:
		return "/v1/models", nil
	default:
		return "/v1/chat/completions", nil
	}
}
