package codex

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/yambrouter/yambrouter/internal/llm/codec"
	"github.com/yambrouter/yambrouter/internal/llm/ir"
)

// TestCodexReusesResponsesFormat proves Codex is a transport variant rather
// than a separate wire format: the adapter reports the Responses APIFormat so
// the pipeline treats it identically.
func TestCodexReusesResponsesFormat(t *testing.T) {
	a := New(Config{Tokens: StaticToken("tok")})
	if a.Format() != ir.FormatOpenAIResponses {
		t.Fatalf("codex must reuse the responses format, got %s", a.Format())
	}
}

// TestCodexHeaders covers the identifying headers the backend requires.
func TestCodexHeaders(t *testing.T) {
	a := New(Config{
		Originator:   "test-gw",
		Version:      "9.9.9",
		AccountID:    "acct_1",
		BetaFeatures: "remote_compaction_v2",
		Tokens:       StaticToken("tok"),
		ExtraHeaders: map[string]string{"X-Custom": "v"},
	})
	h := a.RequestHeaders(&ir.Request{Model: "gpt-5-codex"})

	if h["originator"] != "test-gw" {
		t.Errorf("originator: %q", h["originator"])
	}
	if h["version"] != "9.9.9" {
		t.Errorf("version: %q", h["version"])
	}
	if h["User-Agent"] != "test-gw/9.9.9" {
		t.Errorf("user-agent: %q", h["User-Agent"])
	}
	if h["chatgpt-account-id"] != "acct_1" {
		t.Errorf("account id: %q", h["chatgpt-account-id"])
	}
	if h["OpenAI-Beta"] != "responses=experimental" {
		t.Errorf("openai-beta: %q", h["OpenAI-Beta"])
	}
	if h["Accept"] != "text/event-stream" {
		t.Errorf("accept: %q", h["Accept"])
	}
	if h["X-Codex-Beta-Features"] != "remote_compaction_v2" {
		t.Errorf("beta features: %q", h["X-Codex-Beta-Features"])
	}
	if h["X-Custom"] != "v" {
		t.Errorf("extra header: %q", h["X-Custom"])
	}
}

// TestCodexPath covers the endpoint.
func TestCodexPath(t *testing.T) {
	a := New(Config{Tokens: StaticToken("tok")})
	path, err := a.BuildPath(&ir.Request{Model: "gpt-5-codex"}, codec.OpStream)
	if err != nil {
		t.Fatal(err)
	}
	if path != "/responses" {
		t.Fatalf("path: %q", path)
	}
}

// TestCodexAuthorize applies the bearer credential.
func TestCodexAuthorize(t *testing.T) {
	a := New(Config{Tokens: StaticToken("secret-token")})
	req, _ := http.NewRequest(http.MethodPost, "https://example.com/responses", nil)
	if err := a.Authorize(context.Background(), req); err != nil {
		t.Fatalf("authorize: %v", err)
	}
	if got := req.Header.Get("Authorization"); got != "Bearer secret-token" {
		t.Fatalf("authorization header: %q", got)
	}
}

// TestCodexAuthorizeWithoutTokenIsAnError avoids sending unauthenticated
// requests upstream.
func TestCodexAuthorizeWithoutTokenIsAnError(t *testing.T) {
	a := New(Config{})
	req, _ := http.NewRequest(http.MethodPost, "https://example.com/responses", nil)
	if err := a.Authorize(context.Background(), req); err == nil {
		t.Fatal("expected an error when no token source is configured")
	}
}

// TestCodexOfficialDetection distinguishes the real backend from a compatible
// relay, which matters because the official backend always streams SSE.
func TestCodexOfficialDetection(t *testing.T) {
	official := New(Config{Tokens: StaticToken("t")})
	if !official.IsOfficial() {
		t.Error("default base URL should be the official backend")
	}
	relay := New(Config{BaseURL: "https://relay.internal/v1", Tokens: StaticToken("t")})
	if relay.IsOfficial() {
		t.Error("a custom base URL is not the official backend")
	}
	if relay.BaseURL() != "https://relay.internal/v1" {
		t.Errorf("base url: %q", relay.BaseURL())
	}
}

// TestCodexDecodeRequestDelegates ensures the payload handling is the
// Responses implementation.
func TestCodexDecodeRequestDelegates(t *testing.T) {
	a := New(Config{Tokens: StaticToken("t")})
	body := []byte(`{"model":"gpt-5-codex","instructions":"be terse","input":"hello"}`)
	req, err := a.DecodeRequest(body, nil, &ir.LossSet{})
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if req.Model != "gpt-5-codex" {
		t.Errorf("model: %q", req.Model)
	}
	if len(req.System) != 1 || req.System[0].Text != "be terse" {
		t.Errorf("instructions: %+v", req.System)
	}
	if len(req.Messages) != 1 || req.Messages[0].Parts[0].Text != "hello" {
		t.Errorf("input: %+v", req.Messages)
	}
}

// TestCodexAnthropicToCodexMix is the headline Codex scenario: a client
// speaking Anthropic reaches the Codex backend.
func TestCodexAnthropicToCodexMix(t *testing.T) {
	a := New(Config{Tokens: StaticToken("t")})

	anthBody := []byte(`{
	  "model":"gpt-5-codex",
	  "max_tokens":2048,
	  "system":"be brief",
	  "messages":[{"role":"user","content":"write a function"}]
	}`)

	// The Anthropic side is decoded by the anthropic codec; here the IR is
	// built directly to keep this test focused on the Codex encode path.
	req := &ir.Request{
		Model:  "gpt-5-codex",
		System: []ir.Part{{Kind: ir.PartText, Text: "be brief"}},
		Messages: []ir.Message{{
			Role:  ir.RoleUser,
			Parts: []ir.Part{{Kind: ir.PartText, Text: "write a function"}},
		}},
	}
	maxtok := 2048
	req.Generation.MaxOutputTokens = &maxtok
	_ = anthBody

	var losses ir.LossSet
	out, err := a.EncodeRequest(req, codec.EncodeOptions{Losses: &losses})
	if err != nil {
		t.Fatalf("encode: %v", err)
	}

	var m map[string]any
	if err := json.Unmarshal(out, &m); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, out)
	}
	if m["instructions"] != "be brief" {
		t.Errorf("instructions: %v", m["instructions"])
	}
	if m["max_output_tokens"] != float64(2048) {
		t.Errorf("max_output_tokens: %v", m["max_output_tokens"])
	}
	// The input must be an item array in the Responses shape.
	items, ok := m["input"].([]any)
	if !ok || len(items) != 1 {
		t.Fatalf("input items: %v", m["input"])
	}
}

// TestCodexStreamEncode produces Responses events from IR frames, which is
// what the backend's SSE contract requires.
func TestCodexStreamEncode(t *testing.T) {
	a := New(Config{Tokens: StaticToken("t")})
	stop := ir.StopEndTurn
	frames := []ir.StreamFrame{
		{Kind: ir.FrameStart, ID: "resp_1", Model: "gpt-5-codex"},
		{Kind: ir.FramePartStart, PartIndex: 0, PartKind: ir.PartText},
		{Kind: ir.FramePartDelta, PartIndex: 0, Text: "code"},
		{Kind: ir.FramePartStop, PartIndex: 0},
		{Kind: ir.FrameUsage, Usage: &ir.Usage{InputTokens: 2, OutputTokens: 1}},
		{Kind: ir.FrameFinish, Finish: &stop},
	}
	var buf bytes.Buffer
	if err := a.EncodeStream(&buf, &sliceStream{frames: frames}, codec.EncodeOptions{}); err != nil {
		t.Fatalf("encode: %v", err)
	}
	got := buf.String()
	if !strings.Contains(got, "event: response.created") {
		t.Fatalf("missing created event:\n%s", got)
	}
	if !strings.Contains(got, `"delta":"code"`) {
		t.Fatalf("missing text delta:\n%s", got)
	}
	if !strings.Contains(got, "event: response.completed") {
		t.Fatalf("missing completed event:\n%s", got)
	}
}

// TestCodexStreamDecode handles the backend's SSE response.
func TestCodexStreamDecode(t *testing.T) {
	a := New(Config{Tokens: StaticToken("t")})
	stream := strings.Join([]string{
		`event: response.created`,
		`data: {"type":"response.created","response":{"id":"r1","model":"gpt-5-codex","status":"in_progress","output":[]}}`,
		``,
		`event: response.content_part.added`,
		`data: {"type":"response.content_part.added","output_index":0,"content_index":0,"part":{"type":"output_text","text":""}}`,
		``,
		`event: response.output_text.delta`,
		`data: {"type":"response.output_text.delta","output_index":0,"content_index":0,"delta":"hi"}`,
		``,
		`event: response.completed`,
		`data: {"type":"response.completed","response":{"id":"r1","status":"completed","output":[],"usage":{"input_tokens":1,"output_tokens":1,"total_tokens":2}}}`,
		``,
		`data: [DONE]`,
		``,
	}, "\n")

	fs, err := a.DecodeStream(strings.NewReader(stream), &ir.LossSet{})
	if err != nil {
		t.Fatal(err)
	}
	acc := ir.NewFrameAccumulator()
	for {
		f, err := fs.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("next: %v", err)
		}
		acc.Add(f)
	}
	r := acc.Result()
	if len(r.Choices) == 0 || len(r.Choices[0].Parts) == 0 {
		t.Fatalf("no content: %+v", r)
	}
	if r.Choices[0].Parts[0].Text != "hi" {
		t.Fatalf("text: %+v", r.Choices[0].Parts)
	}
	if r.Usage.InputTokens != 1 {
		t.Fatalf("usage: %+v", r.Usage)
	}
}

// TestCodexInterfaces asserts the optional interfaces the pipeline probes.
func TestCodexInterfaces(t *testing.T) {
	a := New(Config{Tokens: StaticToken("t")})
	var _ codec.Codec = a
	var _ codec.PathBuilder = a
	var _ codec.RequestHeaderProvider = a
	var _ Authorizer = a
}

// TestDefaultModels is non-empty and stable in shape.
func TestDefaultModels(t *testing.T) {
	models := DefaultModels()
	if len(models) == 0 {
		t.Fatal("expected a non-empty default model list")
	}
	for _, m := range models {
		if !strings.HasPrefix(m, "gpt-") {
			t.Errorf("unexpected model id: %q", m)
		}
	}
}

// TestSetTokenSource swaps credentials at runtime, which is how an OAuth
// refresh is applied.
func TestSetTokenSource(t *testing.T) {
	a := New(Config{Tokens: StaticToken("old")})
	a.SetTokenSource(StaticToken("new"))

	req, _ := http.NewRequest(http.MethodPost, "https://example.com", nil)
	if err := a.Authorize(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	if got := req.Header.Get("Authorization"); got != "Bearer new" {
		t.Fatalf("token not refreshed: %q", got)
	}
}

// sliceStream replays a fixed frame slice as a FrameStream.
type sliceStream struct {
	frames []ir.StreamFrame
	i      int
}

func (s *sliceStream) Next() (ir.StreamFrame, error) {
	if s.i >= len(s.frames) {
		return ir.StreamFrame{}, io.EOF
	}
	f := s.frames[s.i]
	s.i++
	return f, nil
}

func (s *sliceStream) Close() error { return nil }
