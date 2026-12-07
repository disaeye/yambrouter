package openaichat

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"testing"

	"github.com/yambrouter/yambrouter/internal/llm/codec"
	"github.com/yambrouter/yambrouter/internal/llm/ir"
)

// TestNoFieldLoss is the core regression for B-01: the previous converter
// round-tripped the body through a 12-field struct and silently deleted
// everything it did not model.
func TestNoFieldLoss(t *testing.T) {
	body := []byte(`{
	  "model":"gpt-4o",
	  "messages":[{"role":"user","content":"hi"}],
	  "stream":true,
	  "stream_options":{"include_usage":true},
	  "seed":7,
	  "response_format":{"type":"json_object"},
	  "reasoning_effort":"high",
	  "parallel_tool_calls":false,
	  "user":"u1",
	  "temperature":0.5,
	  "logit_bias":{"50256":-100},
	  "presence_penalty":0.3,
	  "frequency_penalty":0.2,
	  "n":1,
	  "top_logprobs":5
	}`)

	req, err := decodeRequest(body)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}

	var losses ir.LossSet
	out, err := encodeRequest(req, codec.EncodeOptions{Losses: &losses})
	if err != nil {
		t.Fatalf("encode: %v", err)
	}

	var m map[string]json.RawMessage
	if err := json.Unmarshal(out, &m); err != nil {
		t.Fatal(err)
	}

	mustHave := []string{
		"stream_options", "seed", "response_format", "reasoning_effort",
		"parallel_tool_calls", "user", "temperature", "logit_bias",
		"presence_penalty", "frequency_penalty", "top_logprobs",
	}
	for _, f := range mustHave {
		if _, ok := m[f]; !ok {
			t.Errorf("FIELD LOST: %s (output: %s)", f, out)
		}
	}

	// Spot-check values, not just presence.
	var so struct {
		IncludeUsage bool `json:"include_usage"`
	}
	_ = json.Unmarshal(m["stream_options"], &so)
	if !so.IncludeUsage {
		t.Error("stream_options.include_usage value lost")
	}
	if string(m["reasoning_effort"]) != `"high"` {
		t.Errorf("reasoning_effort = %s", m["reasoning_effort"])
	}
	if string(m["parallel_tool_calls"]) != "false" {
		t.Errorf("parallel_tool_calls = %s", m["parallel_tool_calls"])
	}
	if string(m["temperature"]) != "0.5" {
		t.Errorf("temperature = %s", m["temperature"])
	}
}

// TestUnknownFieldPreservation proves unmodeled vendor fields survive via
// Extra rather than being dropped.
func TestUnknownFieldPreservation(t *testing.T) {
	body := []byte(`{
	  "model":"m","messages":[{"role":"user","content":"hi"}],
	  "vendor_thing":{"deep":{"nested":true}},
	  "top_k":40
	}`)
	req, err := decodeRequest(body)
	if err != nil {
		t.Fatal(err)
	}
	if req.Extra["vendor_thing"] == nil {
		t.Fatalf("unknown field not captured: %+v", req.Extra)
	}
	var losses ir.LossSet
	out, _ := encodeRequest(req, codec.EncodeOptions{Losses: &losses})
	if !bytes.Contains(out, []byte("vendor_thing")) {
		t.Fatalf("vendor field lost on encode: %s", out)
	}
	// top_k is an Anthropic/Gemini field; the OpenAI chat wire format has no
	// slot for it, so it rides along in Extra and is re-emitted verbatim.
	var m map[string]json.RawMessage
	_ = json.Unmarshal(out, &m)
	if string(m["top_k"]) != "40" {
		t.Fatalf("top_k lost: %s", out)
	}
}

// TestStreamUsageInjection is the regression for B-02: the gateway must ask
// the upstream for usage even when the client did not request it, otherwise
// streaming token accounting stays at zero.
func TestStreamUsageInjection(t *testing.T) {
	body := []byte(`{"model":"m","stream":true,"messages":[{"role":"user","content":"hi"}]}`)
	req, err := decodeRequest(body)
	if err != nil {
		t.Fatal(err)
	}
	var losses ir.LossSet
	out, err := encodeRequest(req, codec.EncodeOptions{Losses: &losses})
	if err != nil {
		t.Fatal(err)
	}

	var m struct {
		StreamOptions *struct {
			IncludeUsage bool `json:"include_usage"`
		} `json:"stream_options"`
	}
	if err := json.Unmarshal(out, &m); err != nil {
		t.Fatal(err)
	}
	if m.StreamOptions == nil || !m.StreamOptions.IncludeUsage {
		t.Fatalf("include_usage not injected for a streaming request: %s", out)
	}
	if !losses.Has(ir.LossDowngraded, "stream_options.include_usage") {
		t.Fatalf("injection not recorded as a loss: %s", losses.Summary())
	}
}

// TestNonStreamingDoesNotInjectUsage ensures the injection is scoped to
// streams.
func TestNonStreamingDoesNotInjectUsage(t *testing.T) {
	body := []byte(`{"model":"m","messages":[{"role":"user","content":"hi"}]}`)
	req, _ := decodeRequest(body)
	var losses ir.LossSet
	out, _ := encodeRequest(req, codec.EncodeOptions{Losses: &losses})
	if bytes.Contains(out, []byte("stream_options")) {
		t.Fatalf("stream_options should not appear for a non-stream request: %s", out)
	}
}

// TestImageRoundTrip covers both image shapes.
func TestImageRoundTrip(t *testing.T) {
	body := []byte(`{"model":"m","messages":[{"role":"user","content":[
	  {"type":"text","text":"look"},
	  {"type":"image_url","image_url":{"url":"data:image/png;base64,iVBORw0KGgo="}},
	  {"type":"image_url","image_url":{"url":"https://example.com/x.jpg"}}
	]}]}`)
	req, err := decodeRequest(body)
	if err != nil {
		t.Fatal(err)
	}
	parts := req.Messages[0].Parts
	if len(parts) != 3 {
		t.Fatalf("parts: %+v", parts)
	}
	if parts[1].Kind != ir.PartImage || parts[1].Image.Source != "base64" {
		t.Fatalf("part1: %+v", parts[1])
	}
	if parts[1].Image.MediaType != "image/png" {
		t.Fatalf("media type: %q", parts[1].Image.MediaType)
	}
	if string(parts[1].Image.Data) != "iVBORw0KGgo=" {
		t.Fatalf("data: %q", string(parts[1].Image.Data))
	}
	if parts[2].Image.Source != "url" || parts[2].Image.URL != "https://example.com/x.jpg" {
		t.Fatalf("part2: %+v", parts[2])
	}

	var losses ir.LossSet
	out, err := encodeRequest(req, codec.EncodeOptions{Losses: &losses})
	if err != nil {
		t.Fatal(err)
	}
	if !losses.Empty() {
		t.Fatalf("losses: %s", losses.Summary())
	}
	back, err := decodeRequest(out)
	if err != nil {
		t.Fatal(err)
	}
	bp := back.Messages[0].Parts
	if len(bp) != 3 {
		t.Fatalf("round trip parts: %+v", bp)
	}
	if string(bp[1].Image.Data) != "iVBORw0KGgo=" {
		t.Fatalf("base64 data lost: %q", string(bp[1].Image.Data))
	}
	if bp[2].Image.URL != "https://example.com/x.jpg" {
		t.Fatalf("url lost: %+v", bp[2].Image)
	}
}

// TestToolCallsAndChoice covers tools, tool_choice and tool results.
func TestToolCallsAndChoice(t *testing.T) {
	body := []byte(`{
	  "model":"m",
	  "messages":[
	    {"role":"user","content":"weather?"},
	    {"role":"assistant","tool_calls":[{"id":"c1","type":"function","function":{"name":"get_weather","arguments":"{\"city\":\"NYC\"}"}}]},
	    {"role":"tool","tool_call_id":"c1","content":"sunny"}
	  ],
	  "tools":[{"type":"function","function":{"name":"get_weather","description":"d","parameters":{"type":"object"}}}],
	  "tool_choice":{"type":"function","function":{"name":"get_weather"}}
	}`)
	req, err := decodeRequest(body)
	if err != nil {
		t.Fatal(err)
	}
	if len(req.Tools) != 1 || req.Tools[0].Name != "get_weather" {
		t.Fatalf("tools: %+v", req.Tools)
	}
	if req.ToolChoice == nil || req.ToolChoice.Mode != "specific" || req.ToolChoice.Name != "get_weather" {
		t.Fatalf("tool_choice: %+v", req.ToolChoice)
	}
	asst := req.Messages[1]
	if asst.Parts[0].Kind != ir.PartToolUse || asst.Parts[0].ToolUse.Name != "get_weather" {
		t.Fatalf("tool_use: %+v", asst.Parts[0])
	}
	tr := req.Messages[2]
	if tr.Parts[0].Kind != ir.PartToolResult || tr.Parts[0].ToolResult.ToolUseID != "c1" {
		t.Fatalf("tool_result: %+v", tr.Parts[0])
	}

	var losses ir.LossSet
	out, err := encodeRequest(req, codec.EncodeOptions{Losses: &losses})
	if err != nil {
		t.Fatal(err)
	}
	back, err := decodeRequest(out)
	if err != nil {
		t.Fatalf("re-decode: %v\n%s", err, out)
	}
	if len(back.Messages) != 3 {
		t.Fatalf("messages: %d", len(back.Messages))
	}
	if back.Messages[2].Parts[0].ToolResult.ToolUseID != "c1" {
		t.Fatalf("tool_call_id lost: %+v", back.Messages[2].Parts[0])
	}
	if string(back.Messages[1].Parts[0].ToolUse.Arguments) != `{"city":"NYC"}` {
		t.Fatalf("tool args lost: %s", back.Messages[1].Parts[0].ToolUse.Arguments)
	}
}

// TestResponseFormatRoundTrip covers both constraint shapes.
func TestResponseFormatRoundTrip(t *testing.T) {
	cases := []struct {
		name string
		body string
		kind string
	}{
		{"json_object", `{"type":"json_object"}`, "json"},
		{"json_schema", `{"type":"json_schema","json_schema":{"name":"out","schema":{"type":"object"},"strict":true}}`, "json_schema"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body := []byte(`{"model":"m","messages":[{"role":"user","content":"hi"}],"response_format":` + tc.body + `}`)
			req, err := decodeRequest(body)
			if err != nil {
				t.Fatal(err)
			}
			if req.ResponseFormat == nil || req.ResponseFormat.Kind != tc.kind {
				t.Fatalf("response_format: %+v", req.ResponseFormat)
			}
			var losses ir.LossSet
			out, err := encodeRequest(req, codec.EncodeOptions{Losses: &losses})
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Contains(out, []byte("response_format")) {
				t.Fatalf("response_format lost: %s", out)
			}
			back, err := decodeRequest(out)
			if err != nil {
				t.Fatal(err)
			}
			if back.ResponseFormat == nil || back.ResponseFormat.Kind != tc.kind {
				t.Fatalf("response_format lost in round trip: %+v", back.ResponseFormat)
			}
		})
	}
}

// TestSystemMessageExtraction covers system/developer message handling.
func TestSystemMessageExtraction(t *testing.T) {
	body := []byte(`{"model":"m","messages":[
	  {"role":"system","content":"be nice"},
	  {"role":"developer","content":"be terse"},
	  {"role":"user","content":"hi"}
	]}`)
	req, err := decodeRequest(body)
	if err != nil {
		t.Fatal(err)
	}
	if len(req.System) != 2 {
		t.Fatalf("system parts: %+v", req.System)
	}
	if req.System[0].Text != "be nice" || req.System[1].Text != "be terse" {
		t.Fatalf("system text: %+v", req.System)
	}
	if len(req.Messages) != 1 {
		t.Fatalf("expected only the user message to remain, got %d", len(req.Messages))
	}
}

// TestDecodeResponse covers non-streaming response parsing.
func TestDecodeResponse(t *testing.T) {
	body := []byte(`{
	  "id":"chatcmpl-1","object":"chat.completion","created":1700000000,"model":"gpt-4o",
	  "choices":[{"index":0,"message":{"role":"assistant","content":"Hello"},"finish_reason":"stop"}],
	  "usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15,
	           "prompt_tokens_details":{"cached_tokens":4},
	           "completion_tokens_details":{"reasoning_tokens":2}}
	}`)
	resp, err := decodeResponse(body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.ID != "chatcmpl-1" || resp.Created != 1700000000 {
		t.Fatalf("meta: %+v", resp)
	}
	if resp.Choices[0].Parts[0].Text != "Hello" {
		t.Fatalf("content: %+v", resp.Choices[0].Parts)
	}
	if resp.Choices[0].StopReason != ir.StopEndTurn {
		t.Fatalf("stop: %v", resp.Choices[0].StopReason)
	}
	if resp.Usage.InputTokens != 10 || resp.Usage.OutputTokens != 5 {
		t.Fatalf("usage: %+v", resp.Usage)
	}
	if resp.Usage.CacheReadTokens != 4 {
		t.Fatalf("cached tokens: %+v", resp.Usage)
	}
	if resp.Usage.ReasoningTokens != 2 {
		t.Fatalf("reasoning tokens: %+v", resp.Usage)
	}
}

// TestVendorCacheFields covers the DeepSeek-style top-level cache fields.
func TestVendorCacheFields(t *testing.T) {
	body := []byte(`{
	  "id":"c","model":"deepseek-chat","created":1,
	  "choices":[{"index":0,"message":{"role":"assistant","content":"x"},"finish_reason":"stop"}],
	  "usage":{"prompt_tokens":100,"completion_tokens":10,"total_tokens":110,
	           "prompt_cache_hit_tokens":80,"prompt_cache_miss_tokens":20}
	}`)
	resp, err := decodeResponse(body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Usage.CacheReadTokens != 80 {
		t.Fatalf("cache hit tokens not mapped: %+v", resp.Usage)
	}
	if resp.Usage.Extra["prompt_cache_miss_tokens"] != 20 {
		t.Fatalf("cache miss tokens not retained: %+v", resp.Usage.Extra)
	}
}

// TestResponseRoundTrip covers IR -> wire -> IR with tool calls.
func TestResponseRoundTrip(t *testing.T) {
	resp := &ir.Response{
		ID:      "chatcmpl-x",
		Model:   "gpt-4o",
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
	if back.Choices[0].Parts[1].ToolUse.Name != "f" {
		t.Fatalf("tool use: %+v", back.Choices[0].Parts[1])
	}
	if back.Choices[0].StopReason != ir.StopToolUse {
		t.Fatalf("stop: %v", back.Choices[0].StopReason)
	}
}

// TestStreamDecodeUsage covers the usage chunk that arrives when the upstream
// was asked for include_usage.
func TestStreamDecodeUsage(t *testing.T) {
	stream := strings.Join([]string{
		`data: {"id":"c1","object":"chat.completion.chunk","created":1700000000,"model":"gpt-4o","choices":[{"index":0,"delta":{"role":"assistant","content":""},"finish_reason":null}]}`,
		``,
		`data: {"id":"c1","choices":[{"index":0,"delta":{"content":"Hello"},"finish_reason":null}]}`,
		``,
		`data: {"id":"c1","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
		``,
		`data: {"id":"c1","choices":[],"usage":{"prompt_tokens":12,"completion_tokens":8,"total_tokens":20}}`,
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
	if r.Usage.InputTokens != 12 || r.Usage.OutputTokens != 8 {
		t.Fatalf("usage not captured from stream: %+v", r.Usage)
	}
	if r.Choices[0].Parts[0].Text != "Hello" {
		t.Fatalf("text: %+v", r.Choices[0].Parts)
	}
	if r.ID != "c1" || r.Created != 1700000000 {
		t.Fatalf("metadata: %+v", r)
	}
	if r.Choices[0].StopReason != ir.StopEndTurn {
		t.Fatalf("stop: %v", r.Choices[0].StopReason)
	}
}

// TestStreamDecodeParallelTools is the regression for B-13: parallel tool
// calls must land in separate parts, not overwrite each other.
func TestStreamDecodeParallelTools(t *testing.T) {
	stream := strings.Join([]string{
		`data: {"id":"c","choices":[{"index":0,"delta":{"role":"assistant"},"finish_reason":null}]}`,
		``,
		`data: {"id":"c","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"get_weather","arguments":""}}]},"finish_reason":null}]}`,
		``,
		`data: {"id":"c","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"city\":"}}]},"finish_reason":null}]}`,
		``,
		`data: {"id":"c","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"NYC\"}"}}]},"finish_reason":null}]}`,
		``,
		`data: {"id":"c","choices":[{"index":0,"delta":{"tool_calls":[{"index":1,"id":"call_2","type":"function","function":{"name":"get_time","arguments":""}}]},"finish_reason":null}]}`,
		``,
		`data: {"id":"c","choices":[{"index":0,"delta":{"tool_calls":[{"index":1,"function":{"arguments":"{\"tz\":\"EST\"}"}}]},"finish_reason":null}]}`,
		``,
		`data: {"id":"c","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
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
	parts := r.Choices[0].Parts
	if len(parts) != 2 {
		t.Fatalf("want 2 tool parts, got %d: %+v", len(parts), parts)
	}
	if parts[0].ToolUse == nil || parts[0].ToolUse.Name != "get_weather" {
		t.Fatalf("part0: %+v", parts[0])
	}
	if string(parts[0].ToolUse.Arguments) != `{"city":"NYC"}` {
		t.Fatalf("part0 args: %q", parts[0].ToolUse.Arguments)
	}
	if parts[1].ToolUse == nil || parts[1].ToolUse.Name != "get_time" {
		t.Fatalf("part1: %+v", parts[1])
	}
	if string(parts[1].ToolUse.Arguments) != `{"tz":"EST"}` {
		t.Fatalf("part1 args: %q", parts[1].ToolUse.Arguments)
	}
	if r.Choices[0].StopReason != ir.StopToolUse {
		t.Fatalf("stop: %v", r.Choices[0].StopReason)
	}
}

// TestStreamDecodeTruncated is the regression for B-05.
func TestStreamDecodeTruncated(t *testing.T) {
	// No [DONE] sentinel and no finish_reason: the stream was cut short.
	stream := strings.Join([]string{
		`data: {"id":"c","choices":[{"index":0,"delta":{"role":"assistant","content":"partial"},"finish_reason":null}]}`,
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
		t.Fatal("truncated stream reported as clean completion")
	}
}

// TestStreamEncodeProducesChunks verifies the encoder emits a well-formed
// chunk sequence with a usage chunk when the client asked for one.
func TestStreamEncodeProducesChunks(t *testing.T) {
	stop := ir.StopToolUse
	frames := []ir.StreamFrame{
		{Kind: ir.FrameStart, ID: "c1", Model: "gpt-4o", Created: 1700000000},
		{Kind: ir.FramePartStart, PartIndex: 0, PartKind: ir.PartText},
		{Kind: ir.FramePartDelta, PartIndex: 0, Text: "hi"},
		{Kind: ir.FramePartStop, PartIndex: 0},
		{Kind: ir.FramePartStart, PartIndex: 1, PartKind: ir.PartToolUse, ToolUse: &ir.ToolUse{ID: "call_1", Name: "f"}},
		{Kind: ir.FramePartDelta, PartIndex: 1, ToolArgDelta: `{"a":1}`},
		{Kind: ir.FramePartStop, PartIndex: 1},
		{Kind: ir.FrameUsage, Usage: &ir.Usage{InputTokens: 5, OutputTokens: 7}},
		{Kind: ir.FrameFinish, Finish: &stop},
	}

	var buf bytes.Buffer
	err := New().EncodeStream(&buf, &sliceStream{frames: frames}, codec.EncodeOptions{
		Defaults: codec.Defaults{IncludeUsageToClient: true},
	})
	if err != nil {
		t.Fatalf("encode stream: %v", err)
	}
	out := buf.String()

	if !strings.Contains(out, `"object":"chat.completion.chunk"`) {
		t.Fatalf("chunk object missing:\n%s", out)
	}
	if !strings.Contains(out, `"content":"hi"`) {
		t.Fatalf("text delta missing:\n%s", out)
	}
	if !strings.Contains(out, `"name":"f"`) {
		t.Fatalf("tool call start missing:\n%s", out)
	}
	if !strings.Contains(out, `"arguments":"{\"a\":1}"`) {
		t.Fatalf("tool arguments missing:\n%s", out)
	}
	if !strings.Contains(out, `"finish_reason":"tool_calls"`) {
		t.Fatalf("finish reason missing:\n%s", out)
	}
	if !strings.Contains(out, `"prompt_tokens":5`) {
		t.Fatalf("usage chunk missing:\n%s", out)
	}
	if !strings.Contains(out, "data: [DONE]") {
		t.Fatalf("[DONE] sentinel missing:\n%s", out)
	}
	// Every chunk must carry a real timestamp, not zero.
	if strings.Contains(out, `"created":0`) {
		t.Fatalf("chunk created timestamp is zero:\n%s", out)
	}
}

// TestStreamEncodeOmitsUsageWhenNotRequested verifies the client's preference
// is honored while gateway accounting still sees the frames.
func TestStreamEncodeOmitsUsageWhenNotRequested(t *testing.T) {
	stop := ir.StopEndTurn
	frames := []ir.StreamFrame{
		{Kind: ir.FrameStart, ID: "c", Model: "m"},
		{Kind: ir.FramePartStart, PartIndex: 0, PartKind: ir.PartText},
		{Kind: ir.FramePartDelta, PartIndex: 0, Text: "x"},
		{Kind: ir.FrameUsage, Usage: &ir.Usage{InputTokens: 1, OutputTokens: 1}},
		{Kind: ir.FrameFinish, Finish: &stop},
	}
	var buf bytes.Buffer
	if err := New().EncodeStream(&buf, &sliceStream{frames: frames}, codec.EncodeOptions{}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(buf.String(), "prompt_tokens") {
		t.Fatalf("usage should not be echoed when the client did not ask:\n%s", buf.String())
	}
}

// TestDecodeErrorClassification is the regression for B-10 on the OpenAI side.
func TestDecodeErrorClassification(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		want   ir.ErrorType
	}{
		{
			name:   "insufficient_quota under 429",
			status: 429,
			body:   `{"error":{"message":"You exceeded your current quota, please check your plan and billing details.","type":"insufficient_quota","code":"insufficient_quota"}}`,
			want:   ir.ErrQuota,
		},
		{
			name:   "billing hard limit under 403",
			status: 403,
			body:   `{"error":{"message":"Your account is not active, please check your billing details.","type":"invalid_request_error","code":"billing_not_active"}}`,
			want:   ir.ErrQuota,
		},
		{
			name:   "plain rate limit",
			status: 429,
			body:   `{"error":{"message":"Rate limit reached for requests","type":"requests","code":"rate_limit_exceeded"}}`,
			want:   ir.ErrRateLimit,
		},
		{
			name:   "context length",
			status: 400,
			body:   `{"error":{"message":"This model's maximum context length is 128000 tokens","type":"invalid_request_error","code":"context_length_exceeded"}}`,
			want:   ir.ErrContextLength,
		},
		{
			name:   "model not found",
			status: 404,
			body:   `{"error":{"message":"The model 'gpt-99' does not exist","type":"invalid_request_error","code":"model_not_found"}}`,
			want:   ir.ErrModelNotFound,
		},
		{
			name:   "auth",
			status: 401,
			body:   `{"error":{"message":"Incorrect API key provided","type":"invalid_request_error","code":"invalid_api_key"}}`,
			want:   ir.ErrAuth,
		},
		{
			name:   "server error",
			status: 500,
			body:   `{"error":{"message":"The server had an error","type":"server_error"}}`,
			want:   ir.ErrServer,
		},
		{
			name:   "genuine bad request",
			status: 400,
			body:   `{"error":{"message":"'messages' is a required property","type":"invalid_request_error"}}`,
			want:   ir.ErrInvalidRequest,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := New().DecodeError(c.status, []byte(c.body))
			if e.Type != c.want {
				t.Fatalf("got %s want %s (msg=%q)", e.Type, c.want, e.Message)
			}
			if e.Message == "" {
				t.Fatal("message should be extracted")
			}
		})
	}
}

// TestEncodeErrorShape verifies the OpenAI error envelope SDKs expect.
func TestEncodeErrorShape(t *testing.T) {
	b, err := New().EncodeError(&ir.Error{Type: ir.ErrQuota, Message: "out of credit"})
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	inner, ok := m["error"].(map[string]any)
	if !ok {
		t.Fatalf("error object missing: %v", m)
	}
	if inner["message"] != "out of credit" {
		t.Fatalf("message: %v", inner["message"])
	}
	if inner["type"] != "insufficient_quota" {
		t.Fatalf("type: %v", inner["type"])
	}
}

// TestReasoningModelTokenField checks that reasoning models get
// max_completion_tokens rather than the rejected max_tokens.
func TestReasoningModelTokenField(t *testing.T) {
	body := []byte(`{"model":"o3-mini","messages":[{"role":"user","content":"hi"}],"max_completion_tokens":1000}`)
	req, err := decodeRequest(body)
	if err != nil {
		t.Fatal(err)
	}
	if req.Generation.MaxOutputTokens == nil || *req.Generation.MaxOutputTokens != 1000 {
		t.Fatalf("max tokens: %+v", req.Generation.MaxOutputTokens)
	}
	var losses ir.LossSet
	out, _ := encodeRequest(req, codec.EncodeOptions{Losses: &losses})
	var m map[string]json.RawMessage
	_ = json.Unmarshal(out, &m)
	if _, ok := m["max_completion_tokens"]; !ok {
		t.Fatalf("reasoning model should use max_completion_tokens: %s", out)
	}
	if _, ok := m["max_tokens"]; ok {
		t.Fatalf("reasoning model must not receive max_tokens: %s", out)
	}
}

// TestCacheControlDowngradeRecorded verifies that an Anthropic-style
// per-block cache breakpoint is reported when targeting OpenAI rather than
// vanishing silently.
func TestCacheControlDowngradeRecorded(t *testing.T) {
	req := &ir.Request{
		Model: "gpt-4o",
		Messages: []ir.Message{{
			Role: ir.RoleUser,
			Parts: []ir.Part{{
				Kind:         ir.PartText,
				Text:         "hi",
				CacheControl: &ir.CacheHint{Type: "ephemeral"},
			}},
		}},
	}
	var losses ir.LossSet
	if _, err := encodeRequest(req, codec.EncodeOptions{Losses: &losses}); err != nil {
		t.Fatal(err)
	}
	if !losses.Has(ir.LossDowngraded, "cache_control") {
		t.Fatalf("cache_control downgrade not recorded: %s", losses.Summary())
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
