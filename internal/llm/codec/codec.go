// Package codec defines the interface every wire-protocol codec implements,
// plus the registry that makes the supported protocol set enumerable.
//
// A codec owns exactly one wire protocol and all four conversion directions:
// decoding a client request, encoding an upstream request, decoding an
// upstream response, and encoding a client response. Keeping one codec per
// protocol (rather than separate inbound/outbound halves) keeps the protocol's
// schema knowledge in one place.
package codec

import (
	"fmt"
	"io"
	"net/http"
	"sort"

	"github.com/yambrouter/yambrouter/internal/llm/ir"
)

// FrameStream pulls IR stream frames one at a time.
//
// Next returns io.EOF when the stream is exhausted normally. Any other error
// means the stream broke — a truncated upstream response must never be
// presented to the client as a normal completion.
type FrameStream interface {
	Next() (ir.StreamFrame, error)
	Close() error
}

// EncodeOptions carries the context an encoder needs beyond the payload.
type EncodeOptions struct {
	// Losses collects conversion losses. Encoders must record any field they
	// cannot carry; it may be nil when the caller does not track losses.
	Losses *ir.LossSet

	// Defaults supplies fallbacks for protocols with required fields.
	Defaults Defaults
}

// Defaults are encoder fallbacks for protocols that require certain fields.
type Defaults struct {
	// MaxOutputTokens is used when the request does not specify one and the
	// target protocol requires it (Anthropic requires max_tokens).
	MaxOutputTokens int
	// Model overrides the model name when the request has none. It is also the
	// name reported back to the client so responses echo what was requested.
	Model string
	// InputTokensEstimate seeds early usage reporting for protocols whose
	// stream header carries input tokens before the upstream has computed
	// them (Anthropic message_start).
	InputTokensEstimate int
	// IncludeUsageToClient mirrors the client's original request for usage in
	// the stream tail. Gateway-side accounting is independent of this flag.
	IncludeUsageToClient bool
	// RequestID is used for synthesized response identifiers.
	RequestID string
}

// Codec converts between one wire protocol and the IR.
type Codec interface {
	// Format is the wire protocol this codec handles.
	Format() ir.APIFormat

	// Capability declares what the protocol can express natively.
	Capability() ir.Capability

	// DecodeRequest parses a client request body into the IR. Headers are
	// provided because some protocols carry semantics there (for example
	// Anthropic's anthropic-beta feature flags).
	DecodeRequest(body []byte, h http.Header, losses *ir.LossSet) (*ir.Request, error)

	// EncodeRequest renders an IR request as an upstream request body.
	EncodeRequest(req *ir.Request, opt EncodeOptions) ([]byte, error)

	// DecodeResponse parses an upstream response body into the IR.
	DecodeResponse(body []byte, losses *ir.LossSet) (*ir.Response, error)

	// EncodeResponse renders an IR response as a client response body.
	EncodeResponse(resp *ir.Response, opt EncodeOptions) ([]byte, error)

	// DecodeStream parses an upstream SSE stream into IR frames. Errors that
	// occur while reading surface from FrameStream.Next.
	DecodeStream(r io.Reader, losses *ir.LossSet) (FrameStream, error)

	// EncodeStream writes IR frames as a client SSE stream.
	EncodeStream(w io.Writer, src FrameStream, opt EncodeOptions) error

	// DecodeError normalizes an upstream error response.
	DecodeError(status int, body []byte) *ir.Error

	// EncodeError renders an IR error in this protocol's error shape.
	EncodeError(e *ir.Error) ([]byte, error)
}

// EmbeddingCodec is implemented by protocols that support embedding calls.
//
// It is a separate interface rather than part of Codec because only some
// protocols have embeddings; a chat-only codec should not have to stub methods
// it cannot meaningfully implement.
type EmbeddingCodec interface {
	// SupportsEmbeddings reports whether this protocol can serve embeddings.
	SupportsEmbeddings() bool

	// EncodeEmbeddingRequest renders an embedding request for upstream.
	EncodeEmbeddingRequest(req *ir.Request, opt EncodeOptions) ([]byte, error)

	// DecodeEmbeddingRequest parses a client embedding request.
	DecodeEmbeddingRequest(body []byte, losses *ir.LossSet) (*ir.Request, error)

	// DecodeEmbeddingResponse parses an upstream embedding response.
	DecodeEmbeddingResponse(body []byte, losses *ir.LossSet) (*ir.EmbeddingResponse, error)

	// EncodeEmbeddingResponse renders an embedding response for the client.
	EncodeEmbeddingResponse(resp *ir.EmbeddingResponse, opt EncodeOptions) ([]byte, error)
}

// EmbeddingCodecFor returns the embedding interface for a format, if supported.
func (r *Registry) EmbeddingCodecFor(f ir.APIFormat) (EmbeddingCodec, bool) {
	c, ok := r.For(f)
	if !ok {
		return nil, false
	}
	ec, ok := c.(EmbeddingCodec)
	if !ok || !ec.SupportsEmbeddings() {
		return nil, false
	}
	return ec, true
}

// EmbeddingFormats lists the registered formats that support embeddings.
func (r *Registry) EmbeddingFormats() []ir.APIFormat {
	var out []ir.APIFormat
	for _, f := range r.Formats() {
		if ec, ok := r.EmbeddingCodecFor(f); ok && ec != nil {
			out = append(out, f)
		}
	}
	return out
}

// RequestHeaderProvider is an optional interface for codecs whose protocol
// requires headers that are not part of the JSON body (Anthropic's
// anthropic-version and anthropic-beta). The pipeline applies these after the
// driver's authentication headers.
type RequestHeaderProvider interface {
	RequestHeaders(req *ir.Request) map[string]string
}

// ResponseHeaderProvider is an optional interface for codecs that need to
// emit response headers alongside the body.
type ResponseHeaderProvider interface {
	ResponseHeaders(resp *ir.Response) map[string]string
}

// PathBuilder is an optional interface for protocols whose endpoint encodes
// request data in the URL rather than the body. Gemini is the canonical case:
// its model identifier is part of the path
// (/v1beta/models/{model}:generateContent), so the pipeline cannot use a fixed
// path for it.
type PathBuilder interface {
	// BuildPath returns the request path for the given operation. op is a
	// method-neutral name such as "generate" or "stream" or "models".
	BuildPath(req *ir.Request, op PathOp) (string, error)
}

// PathOp names a logical operation for PathBuilder.
type PathOp string

const (
	// OpGenerate is a non-streaming generation call.
	OpGenerate PathOp = "generate"
	// OpStream is a streaming generation call.
	OpStream PathOp = "stream"
	// OpCountTokens is a token counting call.
	OpCountTokens PathOp = "count_tokens"
	// OpEmbeddings is an embedding call.
	OpEmbeddings PathOp = "embeddings"
	// OpModels lists available models.
	OpModels PathOp = "models"
)

// Registry holds the available codecs. It is populated explicitly rather than
// through init() side effects so the supported protocol set stays enumerable
// and testable.
type Registry struct {
	codecs map[ir.APIFormat]Codec
}

// NewRegistry builds a registry from the given codecs.
func NewRegistry(codecs ...Codec) *Registry {
	r := &Registry{codecs: map[ir.APIFormat]Codec{}}
	for _, c := range codecs {
		r.Register(c)
	}
	return r
}

// Register adds or replaces a codec.
func (r *Registry) Register(c Codec) {
	if c == nil {
		return
	}
	if r.codecs == nil {
		r.codecs = map[ir.APIFormat]Codec{}
	}
	r.codecs[c.Format()] = c
}

// For returns the codec for a format.
func (r *Registry) For(f ir.APIFormat) (Codec, bool) {
	c, ok := r.codecs[f]
	return c, ok
}

// MustGet returns the codec for a format or panics. Use during wiring only.
func (r *Registry) MustGet(f ir.APIFormat) Codec {
	c, ok := r.For(f)
	if !ok {
		panic(fmt.Sprintf("codec: no codec registered for format %s", f))
	}
	return c
}

// Formats lists registered formats in stable order.
func (r *Registry) Formats() []ir.APIFormat {
	out := make([]ir.APIFormat, 0, len(r.codecs))
	for f := range r.codecs {
		out = append(out, f)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// Capabilities returns the capability declarations of all registered codecs.
func (r *Registry) Capabilities() []ir.Capability {
	out := make([]ir.Capability, 0, len(r.codecs))
	for _, f := range r.Formats() {
		out = append(out, r.codecs[f].Capability())
	}
	return out
}
