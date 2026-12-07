package openaichat

import (
	"encoding/json"
	"fmt"

	"github.com/yambrouter/yambrouter/internal/llm/codec"
	"github.com/yambrouter/yambrouter/internal/llm/ir"
)

// embeddingRequest is the wire shape of an /v1/embeddings request.
type embeddingRequest struct {
	Model          string          `json:"model"`
	Input          json.RawMessage `json:"input"` // string or []string or [][]int
	Dimensions     *int            `json:"dimensions,omitempty"`
	EncodingFormat string          `json:"encoding_format,omitempty"`
	User           string          `json:"user,omitempty"`

	Extra map[string]json.RawMessage `json:"-"`
}

// MarshalJSON preserves unknown request fields.
func (r embeddingRequest) MarshalJSON() ([]byte, error) {
	type alias embeddingRequest
	return marshalWithExtra(alias(r), r.Extra)
}

// embeddingResponse is the wire shape of an embedding result.
type embeddingResponse struct {
	Object string `json:"object"`
	Model  string `json:"model"`
	Data   []struct {
		Object    string    `json:"object"`
		Index     int       `json:"index"`
		Embedding []float32 `json:"embedding"`
		// Some providers return base64 when asked.
		Encoding string `json:"encoding,omitempty"`
	} `json:"data"`
	Usage *usage     `json:"usage,omitempty"`
	Error *wireError `json:"error,omitempty"`

	Extra map[string]json.RawMessage `json:"-"`
}

// MarshalJSON preserves unknown response fields.
func (r embeddingResponse) MarshalJSON() ([]byte, error) {
	type alias embeddingResponse
	return marshalWithExtra(alias(r), r.Extra)
}

var embeddingKnownFields = []string{
	"model", "input", "dimensions", "encoding_format", "user",
}

// SupportsEmbeddings implements codec.EmbeddingCodec.
func (c *Codec) SupportsEmbeddings() bool { return true }

// DecodeEmbeddingRequest implements codec.EmbeddingCodec.
func (c *Codec) DecodeEmbeddingRequest(body []byte, losses *ir.LossSet) (*ir.Request, error) {
	fields, err := rawObjectFields(body)
	if err != nil {
		return nil, fmt.Errorf("openai: parse embedding request: %w", err)
	}

	var w embeddingRequest
	if err := json.Unmarshal(body, &w); err != nil {
		return nil, fmt.Errorf("openai: parse embedding request: %w", err)
	}

	emb := &ir.EmbeddingRequest{
		Dimensions:     w.Dimensions,
		EncodingFormat: w.EncodingFormat,
	}
	inputs, err := decodeEmbeddingInput(w.Input)
	if err != nil {
		return nil, err
	}
	emb.Input = inputs

	out := &ir.Request{
		Model:     w.Model,
		User:      w.User,
		Embedding: emb,
		Extra:     takeFields(fields, embeddingKnownFields...),
	}
	return out, nil
}

// decodeEmbeddingInput normalizes the three accepted input shapes into a list
// of strings. Token-array inputs are stringified so a provider that only takes
// text can still answer; the conversion is recorded as a loss by the encoder
// because the exact tokenization is lost.
func decodeEmbeddingInput(raw json.RawMessage) ([]string, error) {
	trimmed := string(raw)
	if trimmed == "" || trimmed == "null" {
		return nil, fmt.Errorf("openai: embedding input is required")
	}

	// A bare string.
	var single string
	if err := json.Unmarshal(raw, &single); err == nil {
		return []string{single}, nil
	}

	// An array of strings.
	var many []string
	if err := json.Unmarshal(raw, &many); err == nil {
		return many, nil
	}

	// An array of token arrays.
	var tokenArrays [][]int
	if err := json.Unmarshal(raw, &tokenArrays); err == nil {
		out := make([]string, 0, len(tokenArrays))
		for _, toks := range tokenArrays {
			parts := make([]string, 0, len(toks))
			for _, t := range toks {
				parts = append(parts, fmt.Sprint(t))
			}
			out = append(out, joinTokens(parts))
		}
		return out, nil
	}

	// A single token array.
	var tokens []int
	if err := json.Unmarshal(raw, &tokens); err == nil {
		parts := make([]string, 0, len(tokens))
		for _, t := range tokens {
			parts = append(parts, fmt.Sprint(t))
		}
		return []string{joinTokens(parts)}, nil
	}

	return nil, fmt.Errorf("openai: unrecognized embedding input shape")
}

// joinTokens renders a token list as a single string input.
func joinTokens(parts []string) string {
	out := ""
	for i, p := range parts {
		if i > 0 {
			out += " "
		}
		out += p
	}
	return out
}

// EncodeEmbeddingRequest implements codec.EmbeddingCodec.
func (c *Codec) EncodeEmbeddingRequest(req *ir.Request, opt codec.EncodeOptions) ([]byte, error) {
	if req == nil || req.Embedding == nil {
		return nil, fmt.Errorf("openai: request has no embedding payload")
	}
	emb := req.Embedding

	model := req.Model
	if model == "" {
		model = opt.Defaults.Model
	}

	// A single input is sent as a bare string, matching what clients send.
	var input json.RawMessage
	switch len(emb.Input) {
	case 0:
		return nil, fmt.Errorf("openai: embedding input is required")
	case 1:
		input = mustRaw(emb.Input[0])
	default:
		input = mustRaw(emb.Input)
	}

	w := embeddingRequest{
		Model:          model,
		Input:          input,
		Dimensions:     emb.Dimensions,
		EncodingFormat: emb.EncodingFormat,
		User:           req.User,
		Extra:          req.Extra,
	}

	// TaskType and Title are Gemini-specific concepts with no OpenAI analog.
	if emb.TaskType != "" {
		opt.Losses.Addf(ir.LossDropped, "embedding.task_type", "request.embedding.task_type",
			"target has no task type", ir.FormatGeminiContents, ir.FormatOpenAIChat)
	}
	if emb.Title != "" {
		opt.Losses.Addf(ir.LossDropped, "embedding.title", "request.embedding.title",
			"target has no document title", ir.FormatGeminiContents, ir.FormatOpenAIChat)
	}

	return marshalWithExtra(w, nil)
}

// DecodeEmbeddingResponse implements codec.EmbeddingCodec.
func (c *Codec) DecodeEmbeddingResponse(body []byte, losses *ir.LossSet) (*ir.EmbeddingResponse, error) {
	fields, _ := rawObjectFields(body)
	var w embeddingResponse
	if err := json.Unmarshal(body, &w); err != nil {
		return nil, fmt.Errorf("openai: parse embedding response: %w", err)
	}

	out := &ir.EmbeddingResponse{
		Model: w.Model,
		Usage: decodeUsage(w.Usage, usageFields(body)),
		Extra: takeFields(fields, "object", "model", "data", "usage", "error"),
	}
	if w.Error != nil {
		out.Error = &ir.Error{Type: ir.ErrUnknown, Message: w.Error.Message, Code: w.Error.Code}
	}

	for _, d := range w.Data {
		out.Vectors = append(out.Vectors, ir.EmbeddingVector{
			Index:   d.Index,
			Values:  d.Embedding,
			Encoded: d.Encoding,
		})
	}
	return out, nil
}

// EncodeEmbeddingResponse implements codec.EmbeddingCodec.
func (c *Codec) EncodeEmbeddingResponse(resp *ir.EmbeddingResponse, opt codec.EncodeOptions) ([]byte, error) {
	if resp == nil {
		return nil, fmt.Errorf("openai: nil embedding response")
	}
	if resp.Error != nil {
		return encodeError(resp.Error)
	}

	w := embeddingResponse{
		Object: "list",
		Model:  resp.Model,
		Usage:  encodeUsage(resp.Usage),
		Extra:  resp.Extra,
	}
	// Order by index so clients that assume positional alignment are correct.
	vectors := append([]ir.EmbeddingVector(nil), resp.Vectors...)
	sortVectorsByIndex(vectors)

	for _, v := range vectors {
		entry := struct {
			Object    string    `json:"object"`
			Index     int       `json:"index"`
			Embedding []float32 `json:"embedding"`
			Encoding  string    `json:"encoding,omitempty"`
		}{
			Object:    "embedding",
			Index:     v.Index,
			Embedding: v.Values,
			Encoding:  v.Encoded,
		}
		w.Data = append(w.Data, entry)
	}
	if w.Data == nil {
		w.Data = []struct {
			Object    string    `json:"object"`
			Index     int       `json:"index"`
			Embedding []float32 `json:"embedding"`
			Encoding  string    `json:"encoding,omitempty"`
		}{}
	}

	return marshalWithExtra(w, nil)
}

// sortVectorsByIndex orders vectors by their input index.
func sortVectorsByIndex(v []ir.EmbeddingVector) {
	for i := 1; i < len(v); i++ {
		for j := i; j > 0 && v[j].Index < v[j-1].Index; j-- {
			v[j], v[j-1] = v[j-1], v[j]
		}
	}
}
