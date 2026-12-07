package openaichat

import (
	"encoding/json"
	"testing"

	"github.com/yambrouter/yambrouter/internal/llm/codec"
	"github.com/yambrouter/yambrouter/internal/llm/ir"
)

// TestEmbeddingRequestDecode covers the three accepted input shapes.
func TestEmbeddingRequestDecode(t *testing.T) {
	c := New()
	cases := []struct {
		name string
		body string
		want []string
	}{
		{"bare string", `{"model":"m","input":"hello"}`, []string{"hello"}},
		{"string array", `{"model":"m","input":["a","b"]}`, []string{"a", "b"}},
		{"token array", `{"model":"m","input":[1,2,3]}`, []string{"1 2 3"}},
		{"token array list", `{"model":"m","input":[[1,2],[3]]}`, []string{"1 2", "3"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var losses ir.LossSet
			req, err := c.DecodeEmbeddingRequest([]byte(tc.body), &losses)
			if err != nil {
				t.Fatalf("decode: %v", err)
			}
			if req.Embedding == nil {
				t.Fatal("embedding payload missing")
			}
			if len(req.Embedding.Input) != len(tc.want) {
				t.Fatalf("input count: %d want %d (%v)", len(req.Embedding.Input), len(tc.want), req.Embedding.Input)
			}
			for i, w := range tc.want {
				if req.Embedding.Input[i] != w {
					t.Errorf("input[%d] = %q want %q", i, req.Embedding.Input[i], w)
				}
			}
		})
	}
}

// TestEmbeddingRequestDecodeOptionalFields covers dimensions and encoding.
func TestEmbeddingRequestDecodeOptionalFields(t *testing.T) {
	c := New()
	body := []byte(`{"model":"text-embedding-3-small","input":"x","dimensions":256,"encoding_format":"base64","user":"u1"}`)
	var losses ir.LossSet
	req, err := c.DecodeEmbeddingRequest(body, &losses)
	if err != nil {
		t.Fatal(err)
	}
	if req.Embedding.Dimensions == nil || *req.Embedding.Dimensions != 256 {
		t.Errorf("dimensions lost: %v", req.Embedding.Dimensions)
	}
	if req.Embedding.EncodingFormat != "base64" {
		t.Errorf("encoding format lost: %q", req.Embedding.EncodingFormat)
	}
	if req.User != "u1" {
		t.Errorf("user lost: %q", req.User)
	}
}

// TestEmbeddingRequestMissingInput is rejected rather than sent upstream as an
// empty request.
func TestEmbeddingRequestMissingInput(t *testing.T) {
	c := New()
	if _, err := c.DecodeEmbeddingRequest([]byte(`{"model":"m"}`), &ir.LossSet{}); err == nil {
		t.Fatal("a request without input must be rejected")
	}
}

// TestEmbeddingRequestEncodeShape verifies a single input is sent as a bare
// string and multiple inputs as an array, matching what providers expect.
func TestEmbeddingRequestEncodeShape(t *testing.T) {
	c := New()

	single := &ir.Request{Model: "m", Embedding: &ir.EmbeddingRequest{Input: []string{"one"}}}
	out, err := c.EncodeEmbeddingRequest(single, codec.EncodeOptions{Losses: &ir.LossSet{}})
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]json.RawMessage
	_ = json.Unmarshal(out, &m)
	if string(m["input"]) != `"one"` {
		t.Errorf("single input should be a bare string, got %s", m["input"])
	}

	multi := &ir.Request{Model: "m", Embedding: &ir.EmbeddingRequest{Input: []string{"a", "b"}}}
	out, err = c.EncodeEmbeddingRequest(multi, codec.EncodeOptions{Losses: &ir.LossSet{}})
	if err != nil {
		t.Fatal(err)
	}
	_ = json.Unmarshal(out, &m)
	if string(m["input"]) != `["a","b"]` {
		t.Errorf("multiple inputs should be an array, got %s", m["input"])
	}
}

// TestEmbeddingRoundTrip verifies decode -> encode -> decode is stable.
func TestEmbeddingRoundTrip(t *testing.T) {
	c := New()
	body := []byte(`{"model":"m","input":["hello","world"],"dimensions":8}`)

	var l1 ir.LossSet
	req, err := c.DecodeEmbeddingRequest(body, &l1)
	if err != nil {
		t.Fatal(err)
	}
	out, err := c.EncodeEmbeddingRequest(req, codec.EncodeOptions{Losses: &ir.LossSet{}})
	if err != nil {
		t.Fatal(err)
	}
	var l2 ir.LossSet
	back, err := c.DecodeEmbeddingRequest(out, &l2)
	if err != nil {
		t.Fatal(err)
	}
	if len(back.Embedding.Input) != 2 || back.Embedding.Input[1] != "world" {
		t.Fatalf("inputs lost: %+v", back.Embedding.Input)
	}
	if back.Embedding.Dimensions == nil || *back.Embedding.Dimensions != 8 {
		t.Errorf("dimensions lost: %v", back.Embedding.Dimensions)
	}
}

// TestEmbeddingResponseDecode covers vectors and usage.
func TestEmbeddingResponseDecode(t *testing.T) {
	c := New()
	body := []byte(`{
	  "object":"list","model":"text-embedding-3-small",
	  "data":[
	    {"object":"embedding","index":0,"embedding":[0.1,0.2,0.3]},
	    {"object":"embedding","index":1,"embedding":[0.4,0.5,0.6]}
	  ],
	  "usage":{"prompt_tokens":5,"total_tokens":5}
	}`)
	resp, err := c.DecodeEmbeddingResponse(body, &ir.LossSet{})
	if err != nil {
		t.Fatal(err)
	}
	if resp.VectorCount() != 2 {
		t.Fatalf("vectors: %d", resp.VectorCount())
	}
	v, ok := resp.VectorFor(1)
	if !ok {
		t.Fatal("vector 1 missing")
	}
	if len(v.Values) != 3 || v.Values[0] != 0.4 {
		t.Errorf("vector 1 values: %v", v.Values)
	}
	if resp.Usage.InputTokens != 5 {
		t.Errorf("usage: %+v", resp.Usage)
	}
}

// TestEmbeddingResponseEncodeOrdersByIndex verifies vectors are emitted in
// input order even if the provider returned them shuffled, since clients
// commonly align by position.
func TestEmbeddingResponseEncodeOrdersByIndex(t *testing.T) {
	c := New()
	resp := &ir.EmbeddingResponse{
		Model: "m",
		Vectors: []ir.EmbeddingVector{
			{Index: 2, Values: []float32{3}},
			{Index: 0, Values: []float32{1}},
			{Index: 1, Values: []float32{2}},
		},
	}
	out, err := c.EncodeEmbeddingResponse(resp, codec.EncodeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var parsed struct {
		Data []struct {
			Index     int       `json:"index"`
			Embedding []float32 `json:"embedding"`
		} `json:"data"`
	}
	if err := json.Unmarshal(out, &parsed); err != nil {
		t.Fatal(err)
	}
	for i, d := range parsed.Data {
		if d.Index != i {
			t.Fatalf("vector %d has index %d; output must be ordered", i, d.Index)
		}
	}
}

// TestEmbeddingPath covers the endpoint.
func TestEmbeddingPath(t *testing.T) {
	path, err := New().BuildPath(&ir.Request{}, codec.OpEmbeddings)
	if err != nil {
		t.Fatal(err)
	}
	if path != "/v1/embeddings" {
		t.Fatalf("path: %q", path)
	}
}

// TestEmbeddingCodecRegistered verifies the registry exposes embedding support.
func TestEmbeddingCodecRegistered(t *testing.T) {
	reg := codec.NewRegistry(New())
	if _, ok := reg.EmbeddingCodecFor(ir.FormatOpenAIChat); !ok {
		t.Fatal("openai.chat should support embeddings")
	}
	formats := reg.EmbeddingFormats()
	if len(formats) != 1 || formats[0] != ir.FormatOpenAIChat {
		t.Fatalf("embedding formats: %v", formats)
	}
}
