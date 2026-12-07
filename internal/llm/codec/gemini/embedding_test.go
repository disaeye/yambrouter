package gemini

import (
	"encoding/json"
	"testing"

	"github.com/yambrouter/yambrouter/internal/llm/codec"
	"github.com/yambrouter/yambrouter/internal/llm/ir"
)

// TestEmbeddingDecodeOpenAIShape accepts the OpenAI body so an OpenAI client can
// reach a Gemini embedding model.
func TestEmbeddingDecodeOpenAIShape(t *testing.T) {
	body := []byte(`{"model":"text-embedding-004","input":["a","b"],"dimensions":128}`)
	req, err := New().DecodeEmbeddingRequest(body, &ir.LossSet{})
	if err != nil {
		t.Fatal(err)
	}
	if len(req.Embedding.Input) != 2 {
		t.Fatalf("inputs: %+v", req.Embedding.Input)
	}
	if req.Embedding.Dimensions == nil || *req.Embedding.Dimensions != 128 {
		t.Errorf("dimensions lost: %v", req.Embedding.Dimensions)
	}
}

// TestEmbeddingDecodeGeminiShape accepts the native shape.
func TestEmbeddingDecodeGeminiShape(t *testing.T) {
	body := []byte(`{"model":"models/text-embedding-004","content":{"parts":[{"text":"hello"}]},"taskType":"RETRIEVAL_QUERY"}`)
	req, err := New().DecodeEmbeddingRequest(body, &ir.LossSet{})
	if err != nil {
		t.Fatal(err)
	}
	if len(req.Embedding.Input) != 1 || req.Embedding.Input[0] != "hello" {
		t.Fatalf("content text not extracted: %+v", req.Embedding.Input)
	}
	if req.Embedding.TaskType != "RETRIEVAL_QUERY" {
		t.Errorf("task type lost: %q", req.Embedding.TaskType)
	}
}

// TestEmbeddingEncodeSingleUsesEmbedContent verifies a single input uses the
// single-call method and a batch uses the batch method, since Gemini has no
// list-capable single endpoint.
func TestEmbeddingEncodeSingleUsesEmbedContent(t *testing.T) {
	c := New()

	single := &ir.Request{
		Model:     "text-embedding-004",
		Embedding: &ir.EmbeddingRequest{Input: []string{"one"}},
	}
	path, err := c.BuildPath(single, codec.OpEmbeddings)
	if err != nil {
		t.Fatal(err)
	}
	if path != "/models/text-embedding-004:embedContent" {
		t.Fatalf("single path: %q", path)
	}

	batch := &ir.Request{
		Model:     "text-embedding-004",
		Embedding: &ir.EmbeddingRequest{Input: []string{"one", "two"}},
	}
	path, err = c.BuildPath(batch, codec.OpEmbeddings)
	if err != nil {
		t.Fatal(err)
	}
	if path != "/models/text-embedding-004:batchEmbedContents" {
		t.Fatalf("batch path: %q", path)
	}
}

// TestEmbeddingEncodeBatchShape verifies the batch body wraps each input.
func TestEmbeddingEncodeBatchShape(t *testing.T) {
	c := New()
	req := &ir.Request{
		Model: "text-embedding-004",
		Embedding: &ir.EmbeddingRequest{
			Input:    []string{"a", "b"},
			TaskType: "RETRIEVAL_DOCUMENT",
			Title:    "doc",
		},
	}
	out, err := c.EncodeEmbeddingRequest(req, codec.EncodeOptions{Losses: &ir.LossSet{}})
	if err != nil {
		t.Fatal(err)
	}

	var parsed struct {
		Requests []struct {
			Model   string `json:"model"`
			Content struct {
				Parts []struct {
					Text string `json:"text"`
				} `json:"parts"`
			} `json:"content"`
			TaskType string `json:"taskType"`
			Title    string `json:"title"`
		} `json:"requests"`
	}
	if err := json.Unmarshal(out, &parsed); err != nil {
		t.Fatalf("batch body is not the expected shape: %v\n%s", err, out)
	}
	if len(parsed.Requests) != 2 {
		t.Fatalf("batch requests: %d", len(parsed.Requests))
	}
	if parsed.Requests[0].Content.Parts[0].Text != "a" {
		t.Errorf("first text: %q", parsed.Requests[0].Content.Parts[0].Text)
	}
	if parsed.Requests[1].Model != "text-embedding-004" {
		t.Errorf("model not set on each request: %q", parsed.Requests[1].Model)
	}
	if parsed.Requests[0].TaskType != "RETRIEVAL_DOCUMENT" {
		t.Errorf("task type lost: %q", parsed.Requests[0].TaskType)
	}
}

// TestEmbeddingResponseSingle covers the embedContent response shape.
func TestEmbeddingResponseSingle(t *testing.T) {
	body := []byte(`{"embedding":{"values":[0.1,0.2]},"usageMetadata":{"promptTokenCount":3}}`)
	resp, err := New().DecodeEmbeddingResponse(body, &ir.LossSet{})
	if err != nil {
		t.Fatal(err)
	}
	if resp.VectorCount() != 1 {
		t.Fatalf("vectors: %d", resp.VectorCount())
	}
	if len(resp.Vectors[0].Values) != 2 {
		t.Errorf("values: %v", resp.Vectors[0].Values)
	}
	if resp.Usage.InputTokens != 3 {
		t.Errorf("usage: %+v", resp.Usage)
	}
}

// TestEmbeddingResponseBatch covers the batchEmbedContents response shape.
func TestEmbeddingResponseBatch(t *testing.T) {
	body := []byte(`{"embeddings":[{"values":[1,2]},{"values":[3,4]}]}`)
	resp, err := New().DecodeEmbeddingResponse(body, &ir.LossSet{})
	if err != nil {
		t.Fatal(err)
	}
	if resp.VectorCount() != 2 {
		t.Fatalf("vectors: %d", resp.VectorCount())
	}
	if resp.Vectors[1].Index != 1 {
		t.Errorf("batch index not assigned: %+v", resp.Vectors[1])
	}
}

// TestEmbeddingEncodingFormatLossRecorded verifies an OpenAI-only concept is
// reported rather than silently dropped.
func TestEmbeddingEncodingFormatLossRecorded(t *testing.T) {
	c := New()
	req := &ir.Request{
		Model: "m",
		Embedding: &ir.EmbeddingRequest{
			Input:          []string{"x"},
			EncodingFormat: "base64",
		},
	}
	var losses ir.LossSet
	if _, err := c.EncodeEmbeddingRequest(req, codec.EncodeOptions{Losses: &losses}); err != nil {
		t.Fatal(err)
	}
	if !losses.Has(ir.LossDropped, "embedding.encoding_format") {
		t.Fatalf("encoding format loss not recorded: %s", losses.Summary())
	}
}

// TestGeminiEmbeddingCodecRegistered verifies registry discovery.
func TestGeminiEmbeddingCodecRegistered(t *testing.T) {
	reg := codec.NewRegistry(New())
	if _, ok := reg.EmbeddingCodecFor(ir.FormatGeminiContents); !ok {
		t.Fatal("gemini.contents should support embeddings")
	}
}
