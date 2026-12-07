package ir

import "encoding/json"

// EmbeddingRequest is the normalized payload for an embedding call.
//
// Embeddings are not chat: there are no messages, no tools and no streaming.
// They travel in their own field rather than being squeezed into Messages, so
// the chat codecs never have to model a shape that does not apply to them.
type EmbeddingRequest struct {
	// Input is always a list in the IR. Protocols that accept a bare string are
	// normalized on decode, so every codec sees one shape.
	Input []string `json:"input"`

	// Dimensions requests a truncated output vector. Unsupported by some
	// providers, in which case a loss is recorded.
	Dimensions *int `json:"dimensions,omitempty"`

	// EncodingFormat selects float or base64 output. Empty means the target's
	// default.
	EncodingFormat string `json:"encoding_format,omitempty"`

	// TaskType is a vendor hint (Gemini's RETRIEVAL_QUERY and friends).
	TaskType string `json:"task_type,omitempty"`

	// Title is an optional document title for retrieval tasks.
	Title string `json:"title,omitempty"`

	Extra map[string]json.RawMessage `json:"extra,omitempty"`
}

// EmbeddingResponse is the normalized result of an embedding call.
type EmbeddingResponse struct {
	// Model is the model that produced the vectors.
	Model string `json:"model,omitempty"`
	// Vectors are ordered by input index.
	Vectors []EmbeddingVector `json:"vectors"`
	// Usage reports the tokens consumed.
	Usage Usage `json:"usage"`
	// Error is set when the upstream reported a failure.
	Error *Error `json:"error,omitempty"`

	Extra map[string]json.RawMessage `json:"extra,omitempty"`
}

// EmbeddingVector is one embedded input.
type EmbeddingVector struct {
	// Index identifies which input this vector corresponds to. It matters
	// because providers are not required to return them in order.
	Index int `json:"index"`
	// Values holds float output. It is nil when Encoded carries base64.
	Values []float32 `json:"values,omitempty"`
	// Encoded holds base64 output when the caller asked for that encoding.
	Encoded string `json:"encoded,omitempty"`
}

// VectorCount reports how many vectors were returned.
func (r *EmbeddingResponse) VectorCount() int {
	if r == nil {
		return 0
	}
	return len(r.Vectors)
}

// VectorFor returns the vector for an input index.
func (r *EmbeddingResponse) VectorFor(index int) (EmbeddingVector, bool) {
	if r == nil {
		return EmbeddingVector{}, false
	}
	for _, v := range r.Vectors {
		if v.Index == index {
			return v, true
		}
	}
	return EmbeddingVector{}, false
}
