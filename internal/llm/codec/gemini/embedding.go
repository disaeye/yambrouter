package gemini

import (
	"encoding/json"
	"fmt"

	"github.com/yambrouter/yambrouter/internal/llm/codec"
	"github.com/yambrouter/yambrouter/internal/llm/ir"
)

// embeddingRequest is the wire shape of an embedContent call. Gemini embeds one
// input per request, so a multi-input embedding request becomes several calls.
type embeddingRequest struct {
	Model                string              `json:"model,omitempty"`
	Content              *content            `json:"content,omitempty"`
	TaskType             string              `json:"taskType,omitempty"`
	Title                string              `json:"title,omitempty"`
	OutputDimensionality *int                `json:"outputDimensionality,omitempty"`
	EmbedContentConfig   *embedContentConfig `json:"embedContentConfig,omitempty"`

	// Dimensions is the OpenAI spelling of OutputDimensionality. It is decoded
	// so an OpenAI-shaped client request is not silently stripped of the field.
	Dimensions *int `json:"dimensions,omitempty"`

	Extra map[string]json.RawMessage `json:"-"`
}

func (r embeddingRequest) MarshalJSON() ([]byte, error) {
	type alias embeddingRequest
	return marshalWithExtra(alias(r), r.Extra)
}

// embedContentConfig carries the newer configuration block.
type embedContentConfig struct {
	TaskType             string `json:"taskType,omitempty"`
	Title                string `json:"title,omitempty"`
	OutputDimensionality *int   `json:"outputDimensionality,omitempty"`
}

// batchEmbeddingRequest embeds several inputs in one call.
type batchEmbeddingRequest struct {
	Requests []embeddingRequest `json:"requests"`
}

// embeddingResponse is the wire shape of an embedContent result.
type embeddingResponse struct {
	Embedding *struct {
		Values []float32 `json:"values"`
	} `json:"embedding,omitempty"`
	UsageMetadata *usageMetadata `json:"usageMetadata,omitempty"`

	Extra map[string]json.RawMessage `json:"-"`
}

func (r embeddingResponse) MarshalJSON() ([]byte, error) {
	type alias embeddingResponse
	return marshalWithExtra(alias(r), r.Extra)
}

// batchEmbeddingResponse is the batch result shape.
type batchEmbeddingResponse struct {
	Embeddings []struct {
		Values []float32 `json:"values"`
	} `json:"embeddings"`
	UsageMetadata *usageMetadata `json:"usageMetadata,omitempty"`
}

var embeddingKnownFields = []string{
	"model", "input", "content", "task_type", "taskType", "title",
	"dimensions", "outputDimensionality", "encoding_format", "requests",
	"embedContentConfig",
}

// SupportsEmbeddings implements codec.EmbeddingCodec.
func (c *Codec) SupportsEmbeddings() bool { return true }

// DecodeEmbeddingRequest implements codec.EmbeddingCodec.
//
// It accepts both the OpenAI-shaped body ({"input": ...}) and the native Gemini
// shape ({"content": ..., "taskType": ...}) so a provider can be reached from
// whichever client protocol the caller is using.
func (c *Codec) DecodeEmbeddingRequest(body []byte, losses *ir.LossSet) (*ir.Request, error) {
	fields, err := rawObjectFields(body)
	if err != nil {
		return nil, fmt.Errorf("gemini: parse embedding request: %w", err)
	}

	var w embeddingRequest
	if err := json.Unmarshal(body, &w); err != nil {
		return nil, fmt.Errorf("gemini: parse embedding request: %w", err)
	}

	emb := &ir.EmbeddingRequest{
		TaskType: firstNonEmpty(w.TaskType, configTaskType(w.EmbedContentConfig)),
		Title:    firstNonEmpty(w.Title, configTitle(w.EmbedContentConfig)),
	}
	emb.Dimensions = firstNonNilInt(w.OutputDimensionality, w.Dimensions, configDims(w.EmbedContentConfig))

	// Native shape: a single content block.
	if w.Content != nil {
		text := flattenContentText(w.Content)
		if text != "" {
			emb.Input = []string{text}
		}
	}

	// OpenAI-ish shape: an input field.
	if len(emb.Input) == 0 {
		if raw, ok := fields["input"]; ok {
			inputs, err := decodeEmbeddingInput(raw)
			if err != nil {
				return nil, err
			}
			emb.Input = inputs
		}
	}

	// Batch shape.
	var batch batchEmbeddingRequest
	if err := json.Unmarshal(body, &batch); err == nil && len(batch.Requests) > 0 {
		for _, r := range batch.Requests {
			if r.Content != nil {
				if text := flattenContentText(r.Content); text != "" {
					emb.Input = append(emb.Input, text)
				}
			}
		}
	}

	if len(emb.Input) == 0 {
		return nil, fmt.Errorf("gemini: embedding request has no input")
	}

	return &ir.Request{
		Model:     firstNonEmpty(w.Model, ""),
		Embedding: emb,
		Extra:     takeFields(fields, embeddingKnownFields...),
	}, nil
}

// decodeEmbeddingInput normalizes the accepted input shapes into a list.
func decodeEmbeddingInput(raw json.RawMessage) ([]string, error) {
	var single string
	if err := json.Unmarshal(raw, &single); err == nil {
		return []string{single}, nil
	}
	var many []string
	if err := json.Unmarshal(raw, &many); err == nil {
		return many, nil
	}
	return nil, fmt.Errorf("gemini: unrecognized embedding input shape")
}

func configTaskType(c *embedContentConfig) string {
	if c == nil {
		return ""
	}
	return c.TaskType
}

func configTitle(c *embedContentConfig) string {
	if c == nil {
		return ""
	}
	return c.Title
}

func configDims(c *embedContentConfig) *int {
	if c == nil {
		return nil
	}
	return c.OutputDimensionality
}

// flattenContentText joins the text parts of a content block.
func flattenContentText(c *content) string {
	if c == nil {
		return ""
	}
	out := ""
	for _, p := range c.Parts {
		out += p.Text
	}
	return out
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func firstNonNilInt(vals ...*int) *int {
	for _, v := range vals {
		if v != nil {
			return v
		}
	}
	return nil
}

// EncodeEmbeddingRequest implements codec.EmbeddingCodec.
//
// Gemini persists embeddings per request, so a multi-input request is encoded
// as the batch shape when more than one input is present.
func (c *Codec) EncodeEmbeddingRequest(req *ir.Request, opt codec.EncodeOptions) ([]byte, error) {
	if req == nil || req.Embedding == nil {
		return nil, fmt.Errorf("gemini: request has no embedding payload")
	}
	emb := req.Embedding
	if len(emb.Input) == 0 {
		return nil, fmt.Errorf("gemini: embedding input is required")
	}

	model := req.Model
	if model == "" {
		model = opt.Defaults.Model
	}

	buildOne := func(text string) embeddingRequest {
		r := embeddingRequest{
			Model:   model,
			Content: &content{Parts: []part{{Text: text}}},
		}
		// Prefer the newer config block; the top-level fields remain for
		// compatibility with older deployments.
		if emb.TaskType != "" {
			r.TaskType = emb.TaskType
			r.EmbedContentConfig = &embedContentConfig{TaskType: emb.TaskType}
		}
		if emb.Title != "" {
			r.Title = emb.Title
			if r.EmbedContentConfig == nil {
				r.EmbedContentConfig = &embedContentConfig{}
			}
			r.EmbedContentConfig.Title = emb.Title
		}
		if emb.Dimensions != nil {
			r.OutputDimensionality = emb.Dimensions
			if r.EmbedContentConfig == nil {
				r.EmbedContentConfig = &embedContentConfig{}
			}
			r.EmbedContentConfig.OutputDimensionality = emb.Dimensions
		}
		return r
	}

	// The encoding format is an OpenAI concept with no Gemini analog.
	if emb.EncodingFormat != "" {
		opt.Losses.Addf(ir.LossDropped, "embedding.encoding_format", "request.embedding.encoding_format",
			"target always returns float vectors", ir.FormatOpenAIChat, ir.FormatGeminiContents)
	}

	if len(emb.Input) == 1 {
		return marshalWithExtra(buildOne(emb.Input[0]), req.Extra)
	}

	batch := batchEmbeddingRequest{}
	for _, text := range emb.Input {
		batch.Requests = append(batch.Requests, buildOne(text))
	}
	return marshalWithExtra(batch, req.Extra)
}

// DecodeEmbeddingResponse implements codec.EmbeddingCodec.
func (c *Codec) DecodeEmbeddingResponse(body []byte, losses *ir.LossSet) (*ir.EmbeddingResponse, error) {
	// The single shape first.
	var single embeddingResponse
	if err := json.Unmarshal(body, &single); err == nil && single.Embedding != nil {
		return &ir.EmbeddingResponse{
			Vectors: []ir.EmbeddingVector{{Index: 0, Values: single.Embedding.Values}},
			Usage:   decodeUsage(single.UsageMetadata),
		}, nil
	}

	// Then the batch shape.
	var batch batchEmbeddingResponse
	if err := json.Unmarshal(body, &batch); err != nil {
		return nil, fmt.Errorf("gemini: parse embedding response: %w", err)
	}

	out := &ir.EmbeddingResponse{Usage: decodeUsage(batch.UsageMetadata)}
	for i, e := range batch.Embeddings {
		out.Vectors = append(out.Vectors, ir.EmbeddingVector{Index: i, Values: e.Values})
	}
	if len(out.Vectors) == 0 {
		return nil, fmt.Errorf("gemini: embedding response carried no vectors")
	}
	return out, nil
}

// EncodeEmbeddingResponse implements codec.EmbeddingCodec. Gemini has no
// batch response envelope of its own, so the OpenAI list shape is emitted,
// which is also what an OpenAI client expects.
func (c *Codec) EncodeEmbeddingResponse(resp *ir.EmbeddingResponse, opt codec.EncodeOptions) ([]byte, error) {
	if resp == nil {
		return nil, fmt.Errorf("gemini: nil embedding response")
	}
	if resp.Error != nil {
		return encodeError(resp.Error)
	}

	type entry struct {
		Object    string    `json:"object"`
		Index     int       `json:"index"`
		Embedding []float32 `json:"embedding"`
	}
	payload := map[string]any{
		"object": "list",
		"model":  resp.Model,
		"data":   []entry{},
	}

	entries := make([]entry, 0, len(resp.Vectors))
	for _, v := range resp.Vectors {
		entries = append(entries, entry{Object: "embedding", Index: v.Index, Embedding: v.Values})
	}
	payload["data"] = entries
	if resp.Usage.InputTokens > 0 {
		payload["usage"] = map[string]any{
			"prompt_tokens": resp.Usage.InputTokens,
			"total_tokens":  resp.Usage.Total(),
		}
	}
	return json.Marshal(payload)
}
