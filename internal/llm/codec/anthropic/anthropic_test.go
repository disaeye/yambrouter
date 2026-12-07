package anthropic

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/yambrouter/yambrouter/internal/llm/codec"
	"github.com/yambrouter/yambrouter/internal/llm/ir"
)

// TestDecodeRequestCacheControlAndThinking is the core regression for the
// fields that used to be dropped: cache_control, thinking, top_k.
func TestDecodeRequestCacheControlAndThinking(t *testing.T) {
	body := []byte(`{
	  "model":"claude-3-7-sonnet",
	  "max_tokens":4096,
	  "top_k":40,
	  "thinking":{"type":"enabled","budget_tokens":2048},
	  "system":[{"type":"text","text":"you are helpful","cache_control":{"type":"ephemeral"}}],
	  "messages":[{"role":"user","content":[{"type":"text","text":"hi","cache_control":{"type":"ephemeral","ttl":"5m"}}]}]
	}`)
	var losses ir.LossSet
	req, err := decodeRequest(body, &losses)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}

	if req.Generation.TopK == nil || *req.Generation.TopK != 40 {
		t.Fatalf("top_k lost: %+v", req.Generation.TopK)
	}
	if req.Reasoning == nil || !req.Reasoning.Enabled {
		t.Fatalf("thinking lost: %+v", req.Reasoning)
	}
	if req.Reasoning.Budget == nil || *req.Reasoning.Budget != 2048 {
		t.Fatalf("thinking budget lost: %+v", req.Reasoning.Budget)
	}
	if len(req.System) != 1 || req.System[0].CacheControl == nil {
		t.Fatalf("system cache_control lost: %+v", req.System)
	}
	if req.System[0].CacheControl.Type != "ephemeral" {
		t.Fatalf("cache type = %q", req.System[0].CacheControl.Type)
	}
	msgParts := req.Messages[0].Parts
	if len(msgParts) != 1 || msgParts[0].CacheControl == nil {
		t.Fatalf("message cache_control lost: %+v", msgParts)
	}
	if msgParts[0].CacheControl.TTL != "5m" {
		t.Fatalf("cache ttl lost: %+v", msgParts[0].CacheControl)
	}
	if !losses.Empty() {
		t.Fatalf("decode should be lossless, got %s", losses.Summary())
	}
}

// TestRequestRoundTrip proves decode->encode preserves a rich Claude Code
// style request without loss.
func TestRequestRoundTrip(t *testing.T) {
	body := []byte(`{
	  "model":"claude-3-7-sonnet",
	  "max_tokens":4096,
	  "top_k":40,
	  "temperature":0.7,
	  "thinking":{"type":"enabled","budget_tokens":2048},
	  "system":[{"type":"text","text":"sys","cache_control":{"type":"ephemeral"}}],
	  "messages":[
	    {"role":"user","content":[{"type":"text","text":"hi","cache_control":{"type":"ephemeral"}}]},
	    {"role":"assistant","content":[{"type":"thinking","thinking":"hmm","signature":"sig"}]},
	    {"role":"assistant","content":[{"type":"tool_use","id":"t1","name":"f","input":{"a":1}}]},
	    {"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"result","is_error":false}]}
	  ],
	  "tools":[{"name":"f","description":"desc","input_schema":{"type":"object"}}],
	  "tool_choice":{"type":"tool","name":"f","disable_parallel_tool_use":true}
	}`)

	var losses1 ir.LossSet
	req, err := decodeRequest(body, &losses1)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !losses1.Empty() {
		t.Fatalf("decode losses: %s", losses1.Summary())
	}

	var losses2 ir.LossSet
	out, err := encodeRequest(req, codec.EncodeOptions{Losses: &losses2})
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	if !losses2.Empty() {
		t.Fatalf("encode losses: %s", losses2.Summary())
	}

	// Re-decode and compare the semantics that matter.
	var losses3 ir.LossSet
	back, err := decodeRequest(out, &losses3)
	if err != nil {
		t.Fatalf("re-decode: %v", err)
	}

	if back.Generation.TopK == nil || *back.Generation.TopK != 40 {
		t.Fatalf("top_k lost in round trip")
	}
	if back.Reasoning == nil || back.Reasoning.Budget == nil || *back.Reasoning.Budget != 2048 {
		t.Fatalf("thinking budget lost in round trip")
	}
	if back.System[0].CacheControl == nil {
		t.Fatalf("system cache_control lost in round trip")
	}
	if back.Messages[0].Parts[0].CacheControl == nil {
		t.Fatalf("message cache_control lost in round trip")
	}
	if back.ToolChoice == nil || back.ToolChoice.Mode != "specific" || back.ToolChoice.Name != "f" {
		t.Fatalf("tool_choice lost: %+v", back.ToolChoice)
	}
	if back.ToolChoice.DisableParallel == nil || !*back.ToolChoice.DisableParallel {
		t.Fatalf("disable_parallel_tool_use lost")
	}
	// thinking block preserved with signature
	if back.Messages[1].Parts[0].Kind != ir.PartThinking {
		t.Fatalf("thinking part lost: %+v", back.Messages[1].Parts[0])
	}
	if back.Messages[1].Parts[0].Thinking.Signature != "sig" {
		t.Fatalf("signature lost: %+v", back.Messages[1].Parts[0].Thinking)
	}
	// tool_use and tool_result preserved
	if back.Messages[2].Parts[0].Kind != ir.PartToolUse || back.Messages[2].Parts[0].ToolUse.Name != "f" {
		t.Fatalf("tool_use lost: %+v", back.Messages[2].Parts[0])
	}
	tr := back.Messages[3].Parts[0]
	if tr.Kind != ir.PartToolResult || tr.ToolResult.ToolUseID != "t1" {
		t.Fatalf("tool_result lost: %+v", tr)
	}
}

// TestImageRoundTrip proves image data survives the A->IR->A path. This used
// to be broken because the block struct had no source field.
func TestImageRoundTrip(t *testing.T) {
	body := []byte(`{
	  "model":"claude-3-7","max_tokens":100,
	  "messages":[{"role":"user","content":[
	    {"type":"image","source":{"type":"base64","media_type":"image/png","data":"iVBORw0KGgo="}},
	    {"type":"text","text":"what is this"}
	  ]}]
	}`)
	var l1 ir.LossSet
	req, err := decodeRequest(body, &l1)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}

	img := req.Messages[0].Parts[0]
	if img.Kind != ir.PartImage || img.Image == nil {
		t.Fatalf("image part lost: %+v", img)
	}
	if img.Image.MediaType != "image/png" {
		t.Fatalf("media type = %q", img.Image.MediaType)
	}
	if string(img.Image.Data) != "iVBORw0KGgo=" {
		t.Fatalf("image data = %q", string(img.Image.Data))
	}

	var l2 ir.LossSet
	out, err := encodeRequest(req, codec.EncodeOptions{Losses: &l2})
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	if !l2.Empty() {
		t.Fatalf("encode losses: %s", l2.Summary())
	}

	// The encoded body must carry the data inside source (not content).
	var m map[string]any
	_ = json.Unmarshal(out, &m)
	blocks := m["messages"].([]any)[0].(map[string]any)["content"].([]any)
	first := blocks[0].(map[string]any)
	if first["type"] != "image" {
		t.Fatalf("expected image block, got %v", first["type"])
	}
	src, ok := first["source"].(map[string]any)
	if !ok {
		t.Fatalf("image block missing source: %v", first)
	}
	if src["data"] != "iVBORw0KGgo=" || src["media_type"] != "image/png" {
		t.Fatalf("image source wrong: %v", src)
	}
}

// TestImageURLRoundTrip covers the URL image variant.
func TestImageURLRoundTrip(t *testing.T) {
	body := []byte(`{"model":"m","max_tokens":10,"messages":[{"role":"user","content":[
	  {"type":"image","source":{"type":"url","url":"https://example.com/a.png"}}]}]}`)
	var l ir.LossSet
	req, err := decodeRequest(body, &l)
	if err != nil {
		t.Fatal(err)
	}
	if req.Messages[0].Parts[0].Image.URL != "https://example.com/a.png" {
		t.Fatalf("url lost: %+v", req.Messages[0].Parts[0].Image)
	}
	var l2 ir.LossSet
	out, _ := encodeRequest(req, codec.EncodeOptions{Losses: &l2})
	if !bytes.Contains(out, []byte("example.com/a.png")) {
		t.Fatalf("url not in output: %s", out)
	}
}

// TestUnknownFieldPreservation is the regression for silent field loss:
// unrecognized top-level fields must survive the round trip via Extra.
func TestUnknownFieldPreservation(t *testing.T) {
	body := []byte(`{
	  "model":"m","max_tokens":10,"messages":[{"role":"user","content":"hi"}],
	  "vendor_extension":{"nested":true},"another_unknown":[1,2,3]
	}`)
	var l1 ir.LossSet
	req, err := decodeRequest(body, &l1)
	if err != nil {
		t.Fatal(err)
	}
	if req.Extra["vendor_extension"] == nil || req.Extra["another_unknown"] == nil {
		t.Fatalf("unknown fields not captured: %+v", req.Extra)
	}

	var l2 ir.LossSet
	out, err := encodeRequest(req, codec.EncodeOptions{Losses: &l2})
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]json.RawMessage
	_ = json.Unmarshal(out, &m)
	if m["vendor_extension"] == nil {
		t.Fatalf("vendor_extension lost on encode: %s", out)
	}
	if string(m["another_unknown"]) != "[1,2,3]" {
		t.Fatalf("another_unknown lost: %s", m["another_unknown"])
	}
}

// TestBetaHeaderForwarding covers anthropic-beta passthrough.
func TestBetaHeaderForwarding(t *testing.T) {
	c := New()
	h := http.Header{}
	h.Set("anthropic-beta", "context-1m-2025-08-07,fine-grained-tool-streaming")
	body := []byte(`{"model":"m","max_tokens":10,"messages":[{"role":"user","content":"hi"}]}`)
	var l ir.LossSet
	req, err := c.DecodeRequest(body, h, &l)
	if err != nil {
		t.Fatal(err)
	}
	if len(req.BetaFeatures) != 2 {
		t.Fatalf("beta features: %+v", req.BetaFeatures)
	}

	hdrs := c.RequestHeaders(req)
	if hdrs["anthropic-beta"] != "context-1m-2025-08-07,fine-grained-tool-streaming" {
		t.Fatalf("beta header not forwarded: %q", hdrs["anthropic-beta"])
	}
	if hdrs["anthropic-version"] != DefaultVersion {
		t.Fatalf("version header: %q", hdrs["anthropic-version"])
	}
}

// TestSystemStringVsBlocks covers both system encodings.
func TestSystemStringVsBlocks(t *testing.T) {
	// plain string
	body := []byte(`{"model":"m","max_tokens":10,"system":"be nice","messages":[{"role":"user","content":"hi"}]}`)
	var l ir.LossSet
	req, err := decodeRequest(body, &l)
	if err != nil {
		t.Fatal(err)
	}
	if len(req.System) != 1 || req.System[0].Text != "be nice" {
		t.Fatalf("system string: %+v", req.System)
	}
	out, _ := encodeRequest(req, codec.EncodeOptions{Losses: &ir.LossSet{}})
	var m map[string]any
	_ = json.Unmarshal(out, &m)
	if m["system"] != "be nice" {
		t.Fatalf("system should encode as string, got %v", m["system"])
	}
}

// TestDecodeResponse covers non-streaming response parsing.
func TestDecodeResponse(t *testing.T) {
	body := []byte(`{
	  "id":"msg_1","type":"message","role":"assistant","model":"claude-3-7",
	  "content":[{"type":"text","text":"Hello"}],
	  "stop_reason":"end_turn",
	  "usage":{"input_tokens":10,"output_tokens":5,"cache_read_input_tokens":3,"cache_creation_input_tokens":2}
	}`)
	resp, err := decodeResponse(body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.ID != "msg_1" || resp.Model != "claude-3-7" {
		t.Fatalf("meta: %+v", resp)
	}
	if len(resp.Choices[0].Parts) != 1 || resp.Choices[0].Parts[0].Text != "Hello" {
		t.Fatalf("content: %+v", resp.Choices[0].Parts)
	}
	if resp.Choices[0].StopReason != ir.StopEndTurn {
		t.Fatalf("stop: %v", resp.Choices[0].StopReason)
	}
	if resp.Usage.InputTokens != 10 || resp.Usage.OutputTokens != 5 {
		t.Fatalf("usage: %+v", resp.Usage)
	}
	if resp.Usage.CacheReadTokens != 3 || resp.Usage.CacheWriteTokens != 2 {
		t.Fatalf("cache usage: %+v", resp.Usage)
	}
}

// TestResponseRoundTrip covers IR -> wire -> IR for a tool_use response.
func TestResponseRoundTrip(t *testing.T) {
	resp := &ir.Response{
		ID:    "msg_x",
		Model: "claude-3-7",
		Choices: []ir.Choice{{
			Index: 0,
			Parts: []ir.Part{
				{Kind: ir.PartText, Text: "let me check"},
				{Kind: ir.PartToolUse, ToolUse: &ir.ToolUse{ID: "t1", Name: "f", Arguments: json.RawMessage(`{"a":1}`)}},
			},
			StopReason: ir.StopToolUse,
		}},
		Usage: ir.Usage{InputTokens: 7, OutputTokens: 3},
	}
	var l ir.LossSet
	out, err := encodeResponse(resp, codec.EncodeOptions{Losses: &l})
	if err != nil {
		t.Fatal(err)
	}
	if !l.Empty() {
		t.Fatalf("losses: %s", l.Summary())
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
	if string(back.Choices[0].Parts[1].ToolUse.Arguments) != `{"a":1}` {
		t.Fatalf("tool args: %s", back.Choices[0].Parts[1].ToolUse.Arguments)
	}
	if back.Choices[0].StopReason != ir.StopToolUse {
		t.Fatalf("stop: %v", back.Choices[0].StopReason)
	}
}

// TestStreamDecodeInterleaved decodes an Anthropic stream with thinking, text
// and a tool call, verifying part indices are preserved.
func TestStreamDecodeInterleaved(t *testing.T) {
	stream := strings.Join([]string{
		`event: message_start`,
		`data: {"type":"message_start","message":{"id":"msg_1","model":"claude-3-7","usage":{"input_tokens":11,"cache_read_input_tokens":4}}}`,
		``,
		`event: content_block_start`,
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}`,
		``,
		`event: content_block_delta`,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"hmm"}}`,
		``,
		`event: content_block_delta`,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"sig1"}}`,
		``,
		`event: content_block_stop`,
		`data: {"type":"content_block_stop","index":0}`,
		``,
		`event: content_block_start`,
		`data: {"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"t1","name":"f"}}`,
		``,
		`event: content_block_delta`,
		`data: {"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"a\":"}}`,
		``,
		`event: content_block_delta`,
		`data: {"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"1}"}}`,
		``,
		`event: content_block_stop`,
		`data: {"type":"content_block_stop","index":1}`,
		``,
		`event: message_delta`,
		`data: {"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":9}}`,
		``,
		`event: message_stop`,
		`data: {"type":"message_stop"}`,
		``,
	}, "\n")

	var l ir.LossSet
	fs, err := New().DecodeStream(strings.NewReader(stream), &l)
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

	if r.ID != "msg_1" || r.Model != "claude-3-7" {
		t.Fatalf("start meta: %+v", r)
	}
	parts := r.Choices[0].Parts
	if len(parts) != 2 {
		t.Fatalf("want 2 parts, got %d: %+v", len(parts), parts)
	}
	if parts[0].Kind != ir.PartThinking || parts[0].Thinking.Text != "hmm" {
		t.Fatalf("thinking: %+v", parts[0])
	}
	if parts[0].Thinking.Signature != "sig1" {
		t.Fatalf("signature: %+v", parts[0].Thinking)
	}
	if parts[1].Kind != ir.PartToolUse || parts[1].ToolUse.Name != "f" {
		t.Fatalf("tool: %+v", parts[1])
	}
	if string(parts[1].ToolUse.Arguments) != `{"a":1}` {
		t.Fatalf("args: %s", parts[1].ToolUse.Arguments)
	}
	if r.Choices[0].StopReason != ir.StopToolUse {
		t.Fatalf("stop: %v", r.Choices[0].StopReason)
	}
	// usage must merge the input from message_start with the output from
	// message_delta.
	if r.Usage.InputTokens != 11 {
		t.Fatalf("input tokens lost: %+v", r.Usage)
	}
	if r.Usage.OutputTokens != 9 {
		t.Fatalf("output tokens: %+v", r.Usage)
	}
	if r.Usage.CacheReadTokens != 4 {
		t.Fatalf("cache read tokens: %+v", r.Usage)
	}
}

// TestStreamDecodeTruncated is the regression for B-05: a stream that ends
// without message_stop must not look like a clean completion.
func TestStreamDecodeTruncated(t *testing.T) {
	stream := strings.Join([]string{
		`event: message_start`,
		`data: {"type":"message_start","message":{"id":"m","model":"c","usage":{"input_tokens":1}}}`,
		``,
		`event: content_block_start`,
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		``,
		`event: content_block_delta`,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"partial"}}`,
		``,
		// stream ends abruptly: no message_stop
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
		t.Fatal("truncated stream was reported as a clean completion")
	}
}

// TestStreamEncodeProducesValidEvents renders IR frames as Anthropic SSE and
// verifies the event sequence and part indexing.
func TestStreamEncodeProducesValidEvents(t *testing.T) {
	// Build a frame stream from a slice.
	stop := ir.StopToolUse
	frames := []ir.StreamFrame{
		{Kind: ir.FrameStart, ID: "msg_1", Model: "claude-3-7", Usage: &ir.Usage{InputTokens: 5}},
		{Kind: ir.FramePartStart, PartIndex: 0, PartKind: ir.PartText},
		{Kind: ir.FramePartDelta, PartIndex: 0, Text: "hi"},
		{Kind: ir.FramePartStop, PartIndex: 0},
		{Kind: ir.FramePartStart, PartIndex: 1, PartKind: ir.PartToolUse, ToolUse: &ir.ToolUse{ID: "t1", Name: "f"}},
		{Kind: ir.FramePartDelta, PartIndex: 1, ToolArgDelta: `{"a":1}`},
		{Kind: ir.FramePartStop, PartIndex: 1},
		{Kind: ir.FrameUsage, Usage: &ir.Usage{OutputTokens: 7}},
		{Kind: ir.FrameFinish, Finish: &stop},
	}

	var buf bytes.Buffer
	err := New().EncodeStream(&buf, &sliceStream{frames: frames}, codec.EncodeOptions{})
	if err != nil {
		t.Fatalf("encode stream: %v", err)
	}
	out := buf.String()

	for _, want := range []string{
		"event: message_start",
		"event: content_block_start",
		"event: content_block_delta",
		"event: content_block_stop",
		"event: message_delta",
		"event: message_stop",
		`"stop_reason":"tool_use"`,
		`"text":"hi"`,
		`"partial_json":"{\"a\":1}"`,
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in:\n%s", want, out)
		}
	}

	// Part indices must be dense and increasing (0 then 1), not both 0.
	if strings.Count(out, `"index":0`) < 2 {
		t.Fatalf("expected block index 0 events:\n%s", out)
	}
	if !strings.Contains(out, `"index":1`) {
		t.Fatalf("second block should have index 1:\n%s", out)
	}
}

// TestStreamRoundTripThroughIR decodes then re-encodes a stream, verifying the
// frame model is stable.
func TestStreamRoundTripThroughIR(t *testing.T) {
	stream := strings.Join([]string{
		`event: message_start`,
		`data: {"type":"message_start","message":{"id":"m1","model":"c1","usage":{"input_tokens":3}}}`,
		``,
		`event: content_block_start`,
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		``,
		`event: content_block_delta`,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Hello"}}`,
		``,
		`event: content_block_stop`,
		`data: {"type":"content_block_stop","index":0}`,
		``,
		`event: message_delta`,
		`data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":2}}`,
		``,
		`event: message_stop`,
		`data: {"type":"message_stop"}`,
		``,
	}, "\n")

	var l ir.LossSet
	fs, _ := New().DecodeStream(strings.NewReader(stream), &l)
	var buf bytes.Buffer
	if err := New().EncodeStream(&buf, fs, codec.EncodeOptions{}); err != nil {
		t.Fatalf("re-encode: %v", err)
	}
	out := buf.String()
	if !strings.Contains(out, `"text":"Hello"`) {
		t.Fatalf("text lost in stream round trip:\n%s", out)
	}
	if !strings.Contains(out, `"stop_reason":"end_turn"`) {
		t.Fatalf("stop reason lost:\n%s", out)
	}
	if !strings.Contains(out, `"input_tokens":3`) {
		t.Fatalf("input tokens lost:\n%s", out)
	}
	if !strings.Contains(out, `"output_tokens":2`) {
		t.Fatalf("output tokens lost:\n%s", out)
	}
}

// TestDecodeErrorQuota is the regression for B-10: Anthropic reports a
// depleted balance as HTTP 400 invalid_request_error.
func TestDecodeErrorQuota(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		want   ir.ErrorType
	}{
		{
			name:   "credit balance too low (400)",
			status: 400,
			body:   `{"type":"error","error":{"type":"invalid_request_error","message":"Your credit balance is too low to access the Anthropic API."}}`,
			want:   ir.ErrQuota,
		},
		{
			name:   "rate limit (429)",
			status: 429,
			body:   `{"type":"error","error":{"type":"rate_limit_error","message":"Number of request tokens has exceeded your rate limit."}}`,
			want:   ir.ErrRateLimit,
		},
		{
			name:   "overloaded (529)",
			status: 529,
			body:   `{"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}`,
			want:   ir.ErrOverloaded,
		},
		{
			name:   "auth (401)",
			status: 401,
			body:   `{"type":"error","error":{"type":"authentication_error","message":"invalid x-api-key"}}`,
			want:   ir.ErrAuth,
		},
		{
			name:   "model not found (404)",
			status: 404,
			body:   `{"type":"error","error":{"type":"not_found_error","message":"model: claude-99"}}`,
			want:   ir.ErrModelNotFound,
		},
		{
			name:   "context too long (400)",
			status: 400,
			body:   `{"type":"error","error":{"type":"invalid_request_error","message":"prompt is too long: 250000 tokens > 200000 maximum"}}`,
			want:   ir.ErrContextLength,
		},
		{
			name:   "genuine bad request (400)",
			status: 400,
			body:   `{"type":"error","error":{"type":"invalid_request_error","message":"messages: at least one message is required"}}`,
			want:   ir.ErrInvalidRequest,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := New().DecodeError(c.status, []byte(c.body))
			if e.Type != c.want {
				t.Fatalf("got %s, want %s (msg=%q)", e.Type, c.want, e.Message)
			}
			if e.Message == "" {
				t.Fatal("message should be extracted")
			}
		})
	}
}

// TestEncodeErrorShape verifies the Anthropic error envelope that official
// SDKs expect.
func TestEncodeErrorShape(t *testing.T) {
	e := &ir.Error{Type: ir.ErrQuota, Message: "no credit"}
	b, err := New().EncodeError(e)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	if m["type"] != "error" {
		t.Fatalf("type: %v", m["type"])
	}
	inner, ok := m["error"].(map[string]any)
	if !ok {
		t.Fatalf("error object missing: %v", m)
	}
	if inner["message"] != "no credit" {
		t.Fatalf("message: %v", inner["message"])
	}
	if inner["type"] != "invalid_request_error" {
		t.Fatalf("vendor type: %v", inner["type"])
	}
}

// TestCapabilityDeclaresCacheAndThinking ensures the codec advertises the
// capabilities it actually supports.
func TestCapabilityDeclaresCacheAndThinking(t *testing.T) {
	cap := New().Capability()
	if !cap.PromptCache {
		t.Fatal("anthropic supports prompt cache")
	}
	if !cap.ReasoningBudget {
		t.Fatal("anthropic supports reasoning budget")
	}
	if !cap.TopK {
		t.Fatal("anthropic supports top_k")
	}
	if !cap.UsageInStream {
		t.Fatal("anthropic reports usage in stream")
	}
	if cap.Format != ir.FormatAnthropicMessages {
		t.Fatalf("format: %s", cap.Format)
	}
}

// TestUnsupportedGenerationRecorded checks that fields Anthropic cannot carry
// produce explicit losses rather than disappearing.
func TestUnsupportedGenerationRecorded(t *testing.T) {
	seed := int64(42)
	n := 3
	req := &ir.Request{
		Model:      "m",
		Messages:   []ir.Message{{Role: ir.RoleUser, Parts: []ir.Part{{Kind: ir.PartText, Text: "hi"}}}},
		Generation: ir.Generation{Seed: &seed, N: &n},
	}
	var l ir.LossSet
	if _, err := encodeRequest(req, codec.EncodeOptions{Losses: &l}); err != nil {
		t.Fatal(err)
	}
	if !l.Has(ir.LossDropped, "generation.seed") {
		t.Fatalf("seed loss not recorded: %s", l.Summary())
	}
	if !l.Has(ir.LossDowngraded, "generation.n") {
		t.Fatalf("n loss not recorded: %s", l.Summary())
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
