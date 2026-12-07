package gemini

import (
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/yambrouter/yambrouter/internal/llm/codec"
	"github.com/yambrouter/yambrouter/internal/llm/ir"
)

// Codec implements the Gemini Contents protocol.
type Codec struct{}

// New returns a Gemini codec.
func New() *Codec { return &Codec{} }

// Format implements codec.Codec.
func (c *Codec) Format() ir.APIFormat { return ir.FormatGeminiContents }

// Capability implements codec.Codec.
func (c *Codec) Capability() ir.Capability {
	return ir.Capability{
		Format:          ir.FormatGeminiContents,
		Stream:          true,
		Tools:           true,
		ParallelTools:   true,
		Vision:          true,
		Reasoning:       true,
		ReasoningBudget: true,
		PromptCache:     true,
		JSONMode:        true,
		JSONSchema:      true,
		SystemBlocks:    false, // single systemInstruction, not a block array
		TopK:            true,
		Seed:            true,
		MultiCandidate:  true,
		StopSequences:   true,
		UsageInStream:   true,
		ServerTools:     true,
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

// BuildPath implements codec.PathBuilder. Gemini encodes the model in the URL
// path and distinguishes streaming by the method name, so the pipeline must ask
// the codec for the path instead of using a fixed one.
func (c *Codec) BuildPath(req *ir.Request, op codec.PathOp) (string, error) {
	if op == codec.OpModels {
		return "/models", nil
	}
	model := ""
	if req != nil {
		model = req.Model
	}
	if model == "" {
		return "", fmt.Errorf("gemini: model is required to build the request path")
	}

	method := "generateContent"
	switch op {
	case codec.OpStream:
		method = "streamGenerateContent"
	case codec.OpCountTokens:
		method = "countTokens"
	case codec.OpEmbeddings:
		// Several inputs use the batch method; Gemini has no single call that
		// embeds a list.
		if req != nil && req.Embedding != nil && len(req.Embedding.Input) > 1 {
			method = "batchEmbedContents"
		} else {
			method = "embedContent"
		}
	}

	// Accept both a bare model id and a fully qualified "models/x" form.
	model = strings.TrimPrefix(model, "models/")
	path := "/models/" + model + ":" + method
	if op == codec.OpStream {
		// The streaming endpoint requires alt=sse to emit a server-sent event
		// stream rather than a JSON array.
		path += "?alt=sse"
	}
	return path, nil
}

// StreamPathSuffix marks that the streaming call returns SSE.
func (c *Codec) StreamPathSuffix() string { return "?alt=sse" }
