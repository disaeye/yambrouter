package responses

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"testing"

	"github.com/yambrouter/yambrouter/internal/llm/codec"
	"github.com/yambrouter/yambrouter/internal/llm/ir"
)

// TestDecodeRequestFullFields covers the request surface.
func TestDecodeRequestFullFields(t *testing.T) {
	body := []byte(`{
	  "model":"gpt-5-codex",
	  "instructions":"be concise",
	  "input":[
	    {"type":"message","role":"user","content":[{"type":"input_text","text":"hi"}]}
	  ],
	  "max_output_tokens":4096,
	  "temperature":0.4,
	  "top_p":0.9,
	  "parallel_tool_calls":false,
	  "reasoning":{"effort":"high","summary":"auto"},
	  "text":{"format":{"type":"json_schema","name":"out","schema":{"type":"object"},"strict":true}},
	  "stream":true,
	  "prompt_cache_key":"cache-1",
	  "safety_identifier":"user-1",
	  "tools":[{"type":"function","name":"f","description":"d","parameters":{"type":"object"}}],
	  "tool_choice":"required"
	}`)
	req, err := decodeRequest(body)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}

	if req.Model != "gpt-5-codex" {
		t.Errorf("model: %q", req.Model)
	}
	if !req.Stream {
		t.Error("stream flag lost")
	}
	if len(req.System) != 1 || req.System[0].Text != "be concise" {
		t.Errorf("instructions not mapped: %+v", req.System)
	}
	if req.Generation.MaxOutputTokens == nil || *req.Generation.MaxOutputTokens != 4096 {
		t.Errorf("max_output_tokens: %v", req.Generation.MaxOutputTokens)
	}
	if req.Generation.Temperature == nil || *req.Generation.Temperature != 0.4 {
		t.Errorf("temperature: %v", req.Generation.Temperature)
	}
	if req.Generation.ParallelToolCalls == nil || *req.Generation.ParallelToolCalls {
		t.Errorf("parallel_tool_calls: %v", req.Generation.ParallelToolCalls)
	}
	if req.Reasoning == nil || req.Reasoning.Effort != "high" || req.Reasoning.Summary != "auto" {
		t.Errorf("reasoning: %+v", req.Reasoning)
	}
	if req.ResponseFormat == nil || req.ResponseFormat.Kind != "json_schema" {
		t.Errorf("text.format: %+v", req.ResponseFormat)
	}
	if req.ResponseFormat.Name != "out" {
		t.Errorf("schema name: %q", req.ResponseFormat.Name)
	}
	if req.PromptCacheKey != "cache-1" {
		t.Errorf("prompt_cache_key: %q", req.PromptCacheKey)
	}
	if req.User != "user-1" {
		t.Errorf("safety_identifier: %q", req.User)
	}
	if len(req.Tools) != 1 || req.Tools[0].Name != "f" {
		t.Errorf("tools: %+v", req.Tools)
	}
	if req.ToolChoice == nil || req.ToolChoice.Mode != "required" {
		t.Errorf("tool_choice: %+v", req.ToolChoice)
	}
}

// TestInputStringForm covers the bare-string input shorthand.
func TestInputStringForm(t *testing.T) {
	body := []byte(`{"model":"m","input":"hello there"}`)
	req, err := decodeRequest(body)
	if err != nil {
		t.Fatal(err)
	}
	if len(req.Messages) != 1 || req.Messages[0].Parts[0].Text != "hello there" {
		t.Fatalf("string input: %+v", req.Messages)
	}
}

// TestFunctionCallRoundTrip covers tool calls and their outputs.
func TestFunctionCallRoundTrip(t *testing.T) {
	body := []byte(`{
	  "model":"m",
	  "input":[
	    {"type":"message","role":"user","content":[{"type":"input_text","text":"weather?"}]},
	    {"type":"function_call","call_id":"call_1","name":"get_weather","arguments":"{\"city\":\"NYC\"}"},
	    {"type":"function_call_output","call_id":"call_1","output":"sunny"}
	  ],
	  "tools":[{"type":"function","name":"get_weather","parameters":{"type":"object"}}]
	}`)
	req, err := decodeRequest(body)
	if err != nil {
		t.Fatal(err)
	}

	var sawToolUse, sawToolResult bool
	for _, m := range req.Messages {
		for _, p := range m.Parts {
			if p.Kind == ir.PartToolUse && p.ToolUse.Name == "get_weather" {
				sawToolUse = true
				if string(p.ToolUse.Arguments) != `{"city":"NYC"}` {
					t.Errorf("arguments: %s", p.ToolUse.Arguments)
				}
			}
			if p.Kind == ir.PartToolResult && p.ToolResult.ToolUseID == "call_1" {
				sawToolResult = true
				if len(p.ToolResult.Parts) == 0 || p.ToolResult.Parts[0].Text != "sunny" {
					t.Errorf("output: %+v", p.ToolResult.Parts)
				}
			}
		}
	}
	if !sawToolUse {
		t.Error("function_call lost")
	}
	if !sawToolResult {
		t.Error("function_call_output lost")
	}

	// Round trip back to the wire.
	var losses ir.LossSet
	out, err := encodeRequest(req, codec.EncodeOptions{Losses: &losses})
	if err != nil {
		t.Fatal(err)
	}
	back, err := decodeRequest(out)
	if err != nil {
		t.Fatalf("re-decode: %v\n%s", err, out)
	}
	var roundTripOK bool
	for _, m := range back.Messages {
		for _, p := range m.Parts {
			if p.Kind == ir.PartToolUse && p.ToolUse.Name == "get_weather" {
				roundTripOK = true
			}
		}
	}
	if !roundTripOK {
		t.Fatalf("function_call lost in round trip: %s", out)
	}
}

// TestReasoningRoundTrip covers reasoning items and the encrypted payload that
// preserves continuity across turns.
func TestReasoningRoundTrip(t *testing.T) {
	body := []byte(`{
	  "model":"m",
	  "input":[
	    {"type":"reasoning","summary":[{"type":"summary_text","text":"thinking hard"}],"encrypted_content":"ENC"},
	    {"type":"message","role":"assistant","content":[{"type":"output_text","text":"answer"}]}
	  ]
	}`)
	req, err := decodeRequest(body)
	if err != nil {
		t.Fatal(err)
	}

	var sawThinking bool
	for _, m := range req.Messages {
		for _, p := range m.Parts {
			if p.Kind == ir.PartThinking {
				sawThinking = true
				if p.Thinking.Text != "thinking hard" {
					t.Errorf("summary: %q", p.Thinking.Text)
				}
				if p.Thinking.Signature != "ENC" {
					t.Errorf("encrypted_content lost: %q", p.Thinking.Signature)
				}
			}
		}
	}
	if !sawThinking {
		t.Fatal("reasoning item lost")
	}

	var losses ir.LossSet
	out, _ := encodeRequest(req, codec.EncodeOptions{Losses: &losses})
	if !bytes.Contains(out, []byte("reasoning")) {
		t.Fatalf("reasoning lost on encode: %s", out)
	}
	if !bytes.Contains(out, []byte("ENC")) {
		t.Fatalf("encrypted_content lost on encode: %s", out)
	}
}

// TestImageRoundTrip covers input_image handling.
func TestImageRoundTrip(t *testing.T) {
	body := []byte(`{"model":"m","input":[
	  {"type":"message","role":"user","content":[
	    {"type":"input_text","text":"what is this"},
	    {"type":"input_image","image_url":"data:image/png;base64,iVBORw0KGgo="},
	    {"type":"input_image","image_url":"https://example.com/x.jpg"}
	  ]}
	]}`)
	req, err := decodeRequest(body)
	if err != nil {
		t.Fatal(err)
	}
	parts := req.Messages[0].Parts
	if len(parts) != 3 {
		t.Fatalf("parts: %+v", parts)
	}
	if parts[1].Image == nil || parts[1].Image.Source != "base64" {
		t.Fatalf("data image: %+v", parts[1])
	}
	if string(parts[1].Image.Data) != "iVBORw0KGgo=" {
		t.Fatalf("image data: %q", string(parts[1].Image.Data))
	}
	if parts[2].Image == nil || parts[2].Image.URL != "https://example.com/x.jpg" {
		t.Fatalf("url image: %+v", parts[2])
	}

	var losses ir.LossSet
	out, err := encodeRequest(req, codec.EncodeOptions{Losses: &losses})
	if err != nil {
		t.Fatal(err)
	}
	if !losses.Empty() {
		t.Fatalf("losses: %s", losses.Summary())
	}
	back, _ := decodeRequest(out)
	bp := back.Messages[0].Parts
	if len(bp) != 3 || string(bp[1].Image.Data) != "iVBORw0KGgo=" {
		t.Fatalf("image lost in round trip: %+v", bp)
	}
}

// TestDecodeResponse covers the output item array.
func TestDecodeResponse(t *testing.T) {
	body := []byte(`{
	  "id":"resp_1","object":"response","created_at":1700000000,"model":"gpt-5-codex",
	  "status":"completed",
	  "output":[
	    {"type":"reasoning","summary":[{"type":"summary_text","text":"hmm"}]},
	    {"type":"message","role":"assistant","content":[{"type":"output_text","text":"Hello"}]},
	    {"type":"function_call","call_id":"c1","name":"f","arguments":"{\"a\":1}"}
	  ],
	  "usage":{"input_tokens":10,"output_tokens":5,"total_tokens":15,
	           "input_tokens_details":{"cached_tokens":4},
	           "output_tokens_details":{"reasoning_tokens":3}}
	}`)
	resp, err := decodeResponse(body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.ID != "resp_1" || resp.Model != "gpt-5-codex" {
		t.Fatalf("meta: %+v", resp)
	}
	parts := resp.Choices[0].Parts
	if len(parts) != 3 {
		t.Fatalf("parts: %+v", parts)
	}
	if parts[0].Kind != ir.PartThinking || parts[0].Thinking.Text != "hmm" {
		t.Errorf("reasoning: %+v", parts[0])
	}
	if parts[1].Kind != ir.PartText || parts[1].Text != "Hello" {
		t.Errorf("text: %+v", parts[1])
	}
	if parts[2].Kind != ir.PartToolUse || parts[2].ToolUse.Name != "f" {
		t.Errorf("tool call: %+v", parts[2])
	}
	if resp.Usage.InputTokens != 10 || resp.Usage.OutputTokens != 5 {
		t.Errorf("usage: %+v", resp.Usage)
	}
	if resp.Usage.CacheReadTokens != 4 {
		t.Errorf("cached_tokens: %+v", resp.Usage)
	}
	if resp.Usage.ReasoningTokens != 3 {
		t.Errorf("reasoning_tokens: %+v", resp.Usage)
	}
	if resp.Choices[0].StopReason != ir.StopEndTurn {
		t.Errorf("stop: %v", resp.Choices[0].StopReason)
	}
}

// TestIncompleteStatusMapping covers the status/incomplete_details pair.
func TestIncompleteStatusMapping(t *testing.T) {
	cases := []struct {
		status string
		reason string
		want   ir.StopReason
	}{
		{"completed", "", ir.StopEndTurn},
		{"incomplete", "max_output_tokens", ir.StopMaxTokens},
		{"incomplete", "content_filter", ir.StopContentFilter},
		{"incomplete", "", ir.StopIncomplete},
	}
	for _, c := range cases {
		body := []byte(`{"id":"r","status":"` + c.status + `","output":[],"incomplete_details":{"reason":"` + c.reason + `"}}`)
		resp, err := decodeResponse(body)
		if err != nil {
			t.Fatal(err)
		}
		if resp.Choices[0].StopReason != c.want {
			t.Errorf("%s/%s -> %v, want %v", c.status, c.reason, resp.Choices[0].StopReason, c.want)
		}
	}
}

// TestResponseEncodeRoundTrip covers IR -> wire -> IR.
func TestResponseEncodeRoundTrip(t *testing.T) {
	resp := &ir.Response{
		ID:      "resp_x",
		Model:   "gpt-5-codex",
		Created: 1700000000,
		Choices: []ir.Choice{{
			Index: 0,
			Parts: []ir.Part{
				{Kind: ir.PartText, Text: "checking"},
				{Kind: ir.PartToolUse, ToolUse: &ir.ToolUse{ID: "c1", Name: "f", Arguments: json.RawMessage(`{"a":1}`)}},
			},
			StopReason: ir.StopToolUse,
		}},
		Usage: ir.Usage{InputTokens: 7, OutputTokens: 3},
	}
	var losses ir.LossSet
	out, err := encodeResponse(resp, codec.EncodeOptions{Losses: &losses})
	if err != nil {
		t.Fatal(err)
	}
	if !losses.Empty() {
		t.Fatalf("losses: %s", losses.Summary())
	}
	back, err := decodeResponse(out)
	if err != nil {
		t.Fatal(err)
	}
	if len(back.Choices[0].Parts) != 2 {
		t.Fatalf("parts: %+v", back.Choices[0].Parts)
	}
	// output_text must be populated so simple clients can read it directly.
	var m struct {
		OutputText string `json:"output_text"`
	}
	_ = json.Unmarshal(out, &m)
	if m.OutputText != "checking" {
		t.Errorf("output_text: %q", m.OutputText)
	}
}

// TestStreamDecode covers the event sequence with interleaved reasoning, text
// and a function call.
func TestStreamDecode(t *testing.T) {
	stream := strings.Join([]string{
		`event: response.created`,
		`data: {"type":"response.created","sequence_number":0,"response":{"id":"resp_1","model":"gpt-5-codex","created_at":1700000000,"status":"in_progress","output":[]}}`,
		``,
		`event: response.output_item.added`,
		`data: {"type":"response.output_item.added","sequence_number":1,"output_index":0,"item":{"type":"reasoning","summary":[]}}`,
		``,
		`event: response.reasoning_summary_text.delta`,
		`data: {"type":"response.reasoning_summary_text.delta","sequence_number":2,"output_index":0,"summary_index":0,"delta":"thinking"}`,
		``,
		`event: response.output_item.done`,
		`data: {"type":"response.output_item.done","sequence_number":3,"output_index":0,"item":{"type":"reasoning"}}`,
		``,
		`event: response.content_part.added`,
		`data: {"type":"response.content_part.added","sequence_number":4,"output_index":1,"content_index":0,"part":{"type":"output_text","text":""}}`,
		``,
		`event: response.output_text.delta`,
		`data: {"type":"response.output_text.delta","sequence_number":5,"output_index":1,"content_index":0,"delta":"Hello"}`,
		``,
		`event: response.output_item.added`,
		`data: {"type":"response.output_item.added","sequence_number":6,"output_index":2,"item":{"type":"function_call","call_id":"c1","name":"f","arguments":""}}`,
		``,
		`event: response.function_call_arguments.delta`,
		`data: {"type":"response.function_call_arguments.delta","sequence_number":7,"output_index":2,"delta":"{\"a\":1}"}`,
		``,
		`event: response.completed`,
		`data: {"type":"response.completed","sequence_number":8,"response":{"id":"resp_1","status":"completed","output":[],"usage":{"input_tokens":11,"output_tokens":6,"total_tokens":17,"input_tokens_details":{"cached_tokens":3}}}}`,
		``,
		`data: [DONE]`,
		``,
	}, "\n")

	var l ir.LossSet
	fs, _ := New().DecodeStream(strings.NewReader(stream), &l)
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
	if r.ID != "resp_1" || r.Model != "gpt-5-codex" {
		t.Fatalf("meta: %+v", r)
	}
	parts := r.Choices[0].Parts
	if len(parts) != 3 {
		t.Fatalf("want 3 parts, got %d: %+v", len(parts), parts)
	}
	if parts[0].Kind != ir.PartThinking || parts[0].Thinking.Text != "thinking" {
		t.Errorf("reasoning: %+v", parts[0])
	}
	if parts[1].Kind != ir.PartText || parts[1].Text != "Hello" {
		t.Errorf("text: %+v", parts[1])
	}
	if parts[2].Kind != ir.PartToolUse || parts[2].ToolUse.Name != "f" {
		t.Errorf("tool call: %+v", parts[2])
	}
	if string(parts[2].ToolUse.Arguments) != `{"a":1}` {
		t.Errorf("arguments: %s", parts[2].ToolUse.Arguments)
	}
	if r.Usage.InputTokens != 11 || r.Usage.OutputTokens != 6 {
		t.Errorf("usage: %+v", r.Usage)
	}
	if r.Usage.CacheReadTokens != 3 {
		t.Errorf("cached tokens: %+v", r.Usage)
	}
}

// TestStreamDecodeTruncated is the B-05 regression for this protocol: a stream
// without response.completed must not look finished.
func TestStreamDecodeTruncated(t *testing.T) {
	stream := strings.Join([]string{
		`event: response.created`,
		`data: {"type":"response.created","response":{"id":"r","model":"m","status":"in_progress","output":[]}}`,
		``,
		`event: response.output_text.delta`,
		`data: {"type":"response.output_text.delta","output_index":0,"delta":"partial"}`,
		``,
	}, "\n")

	var l ir.LossSet
	fs, _ := New().DecodeStream(strings.NewReader(stream), &l)
	sawTruncation := false
	for {
		_, err := fs.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			if strings.Contains(err.Error(), "truncated") {
				sawTruncation = true
				break
			}
			t.Fatalf("unexpected error: %v", err)
		}
	}
	if !sawTruncation {
		t.Fatal("truncated stream reported as complete")
	}
}

// TestStreamEncodeProducesEvents renders IR frames as Responses events.
func TestStreamEncodeProducesEvents(t *testing.T) {
	stop := ir.StopToolUse
	frames := []ir.StreamFrame{
		{Kind: ir.FrameStart, ID: "resp_1", Model: "gpt-5-codex", Created: 1700000000},
		{Kind: ir.FramePartStart, PartIndex: 0, PartKind: ir.PartText},
		{Kind: ir.FramePartDelta, PartIndex: 0, Text: "hi"},
		{Kind: ir.FramePartStop, PartIndex: 0},
		{Kind: ir.FramePartStart, PartIndex: 1, PartKind: ir.PartToolUse, ToolUse: &ir.ToolUse{ID: "c1", Name: "f"}},
		{Kind: ir.FramePartDelta, PartIndex: 1, ToolArgDelta: `{"a":1}`},
		{Kind: ir.FramePartStop, PartIndex: 1},
		{Kind: ir.FrameUsage, Usage: &ir.Usage{InputTokens: 4, OutputTokens: 2}},
		{Kind: ir.FrameFinish, Finish: &stop},
	}
	var buf bytes.Buffer
	if err := New().EncodeStream(&buf, &sliceStream{frames: frames}, codec.EncodeOptions{}); err != nil {
		t.Fatalf("encode: %v", err)
	}
	got := buf.String()

	for _, want := range []string{
		"event: response.created",
		"event: response.output_text.delta",
		`"delta":"hi"`,
		"event: response.output_item.added",
		`"name":"f"`,
		"event: response.function_call_arguments.delta",
		`"delta":"{\"a\":1}"`,
		"event: response.completed",
		`"input_tokens":4`,
		"data: [DONE]",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in:\n%s", want, got)
		}
	}
}

// TestStreamRoundTripThroughIR re-encodes a decoded stream.
func TestStreamRoundTripThroughIR(t *testing.T) {
	stream := strings.Join([]string{
		`event: response.created`,
		`data: {"type":"response.created","response":{"id":"r1","model":"m1","created_at":1700000000,"status":"in_progress","output":[]}}`,
		``,
		`event: response.content_part.added`,
		`data: {"type":"response.content_part.added","output_index":0,"content_index":0,"part":{"type":"output_text","text":""}}`,
		``,
		`event: response.output_text.delta`,
		`data: {"type":"response.output_text.delta","output_index":0,"content_index":0,"delta":"Hello"}`,
		``,
		`event: response.completed`,
		`data: {"type":"response.completed","response":{"id":"r1","status":"completed","output":[],"usage":{"input_tokens":3,"output_tokens":1,"total_tokens":4}}}`,
		``,
		`data: [DONE]`,
		``,
	}, "\n")

	var l ir.LossSet
	fs, _ := New().DecodeStream(strings.NewReader(stream), &l)
	var out bytes.Buffer
	if err := New().EncodeStream(&out, fs, codec.EncodeOptions{}); err != nil {
		t.Fatalf("re-encode: %v", err)
	}
	got := out.String()
	if !strings.Contains(got, `"delta":"Hello"`) {
		t.Fatalf("text lost:\n%s", got)
	}
	if !strings.Contains(got, `"input_tokens":3`) {
		t.Fatalf("usage lost:\n%s", got)
	}
	if !strings.Contains(got, `"status":"completed"`) {
		t.Fatalf("terminal status missing:\n%s", got)
	}
}

// TestDecodeErrorClassification covers the Responses error shapes.
func TestDecodeErrorClassification(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		want   ir.ErrorType
	}{
		{
			name:   "insufficient quota",
			status: 429,
			body:   `{"error":{"message":"You exceeded your current quota","type":"insufficient_quota","code":"insufficient_quota"}}`,
			want:   ir.ErrQuota,
		},
		{
			name:   "rate limit",
			status: 429,
			body:   `{"error":{"message":"Rate limit reached","type":"rate_limit_error","code":"rate_limit_exceeded"}}`,
			want:   ir.ErrRateLimit,
		},
		{
			name:   "auth",
			status: 401,
			body:   `{"error":{"message":"Incorrect API key","code":"invalid_api_key"}}`,
			want:   ir.ErrAuth,
		},
		{
			name:   "context length",
			status: 400,
			body:   `{"error":{"message":"maximum context length exceeded","code":"context_length_exceeded"}}`,
			want:   ir.ErrContextLength,
		},
		{
			name:   "model missing",
			status: 404,
			body:   `{"error":{"message":"The model does not exist","code":"model_not_found"}}`,
			want:   ir.ErrModelNotFound,
		},
		{
			name:   "server",
			status: 500,
			body:   `{"error":{"message":"internal error","code":"server_error"}}`,
			want:   ir.ErrServer,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := New().DecodeError(c.status, []byte(c.body))
			if e.Type != c.want {
				t.Fatalf("got %s want %s", e.Type, c.want)
			}
		})
	}
}

// TestCapabilityDeclaration checks the advertised capabilities.
func TestCapabilityDeclaration(t *testing.T) {
	c := New().Capability()
	if !c.Stream || !c.Tools || !c.Vision || !c.Reasoning {
		t.Fatalf("capability: %+v", c)
	}
	if !c.UsageInStream {
		t.Fatal("responses reports usage in stream")
	}
	if c.Format != ir.FormatOpenAIResponses {
		t.Fatalf("format: %s", c.Format)
	}
}

// TestUnknownFieldPreservation covers the Extra escape hatch.
func TestUnknownFieldPreservation(t *testing.T) {
	body := []byte(`{"model":"m","input":"hi","vendorField":{"a":1},"futureThing":true}`)
	req, err := decodeRequest(body)
	if err != nil {
		t.Fatal(err)
	}
	if req.Extra["vendorField"] == nil || req.Extra["futureThing"] == nil {
		t.Fatalf("unknown fields not captured: %+v", req.Extra)
	}
	var losses ir.LossSet
	out, _ := encodeRequest(req, codec.EncodeOptions{Losses: &losses})
	if !bytes.Contains(out, []byte("vendorField")) {
		t.Fatalf("unknown field lost: %s", out)
	}
}

// TestBuildPath covers the endpoint shape.
func TestBuildPath(t *testing.T) {
	path, err := New().BuildPath(&ir.Request{Model: "gpt-5"}, codec.OpGenerate)
	if err != nil {
		t.Fatal(err)
	}
	if path != "/responses" {
		t.Fatalf("path: %q", path)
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
