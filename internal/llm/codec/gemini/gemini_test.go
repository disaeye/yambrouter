package gemini

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"testing"

	"github.com/yambrouter/yambrouter/internal/llm/codec"
	"github.com/yambrouter/yambrouter/internal/llm/ir"
)

// TestDecodeRequestFullConfig covers every generationConfig field the old
// implementation lacked.
func TestDecodeRequestFullConfig(t *testing.T) {
	body := []byte(`{
	  "systemInstruction":{"parts":[{"text":"be helpful"}]},
	  "contents":[{"role":"user","parts":[{"text":"hi"}]}],
	  "generationConfig":{
	    "temperature":0.7,"topP":0.9,"topK":40,"maxOutputTokens":2048,
	    "stopSequences":["END"],"candidateCount":2,"seed":42,
	    "presencePenalty":0.1,"frequencyPenalty":0.2,
	    "responseMimeType":"application/json",
	    "thinkingConfig":{"includeThoughts":true,"thinkingBudget":1024}
	  }
	}`)
	req, err := decodeRequest(body)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}

	g := req.Generation
	if g.TopK == nil || *g.TopK != 40 {
		t.Errorf("topK lost: %v", g.TopK)
	}
	if g.Seed == nil || *g.Seed != 42 {
		t.Errorf("seed lost: %v", g.Seed)
	}
	if g.N == nil || *g.N != 2 {
		t.Errorf("candidateCount lost: %v", g.N)
	}
	if len(g.Stop) != 1 || g.Stop[0] != "END" {
		t.Errorf("stopSequences lost: %v", g.Stop)
	}
	if g.PresencePenalty == nil || g.FrequencyPenalty == nil {
		t.Errorf("penalties lost: %v %v", g.PresencePenalty, g.FrequencyPenalty)
	}
	if g.MaxOutputTokens == nil || *g.MaxOutputTokens != 2048 {
		t.Errorf("maxOutputTokens lost: %v", g.MaxOutputTokens)
	}
	if req.ResponseFormat == nil || req.ResponseFormat.Kind != "json" {
		t.Errorf("responseMimeType not mapped: %+v", req.ResponseFormat)
	}
	if req.Reasoning == nil || !req.Reasoning.Enabled {
		t.Errorf("thinkingConfig not mapped: %+v", req.Reasoning)
	}
	if req.Reasoning.Budget == nil || *req.Reasoning.Budget != 1024 {
		t.Errorf("thinkingBudget lost: %+v", req.Reasoning.Budget)
	}
	if len(req.System) != 1 || req.System[0].Text != "be helpful" {
		t.Errorf("systemInstruction lost: %+v", req.System)
	}
}

// TestInlineDataImageRoundTrip is the regression for the multimodal gap: the
// previous implementation's part struct had only a Text field, so inline images
// could not survive at all.
func TestInlineDataImageRoundTrip(t *testing.T) {
	body := []byte(`{
	  "contents":[{"role":"user","parts":[
	    {"text":"what is this"},
	    {"inlineData":{"mimeType":"image/png","data":"iVBORw0KGgo="}}
	  ]}]
	}`)
	req, err := decodeRequest(body)
	if err != nil {
		t.Fatal(err)
	}
	parts := req.Messages[0].Parts
	if len(parts) != 2 {
		t.Fatalf("parts: %+v", parts)
	}
	if parts[1].Kind != ir.PartImage || parts[1].Image == nil {
		t.Fatalf("image part lost: %+v", parts[1])
	}
	if parts[1].Image.MediaType != "image/png" {
		t.Fatalf("mime lost: %+v", parts[1].Image)
	}
	if string(parts[1].Image.Data) != "iVBORw0KGgo=" {
		t.Fatalf("data lost: %q", string(parts[1].Image.Data))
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
	if len(bp) != 2 || bp[1].Kind != ir.PartImage {
		t.Fatalf("image lost in round trip: %+v", bp)
	}
	if string(bp[1].Image.Data) != "iVBORw0KGgo=" {
		t.Fatalf("image data lost in round trip: %q", string(bp[1].Image.Data))
	}
}

// TestFileDataRoundTrip covers the uploaded-file image variant.
func TestFileDataRoundTrip(t *testing.T) {
	body := []byte(`{"contents":[{"role":"user","parts":[
	  {"fileData":{"mimeType":"image/jpeg","fileUri":"https://generativelanguage.googleapis.com/v1/files/abc"}}
	]}]}`)
	req, err := decodeRequest(body)
	if err != nil {
		t.Fatal(err)
	}
	img := req.Messages[0].Parts[0].Image
	if img == nil || img.Source != "url" {
		t.Fatalf("fileData not mapped: %+v", img)
	}
	if img.URL != "https://generativelanguage.googleapis.com/v1/files/abc" {
		t.Fatalf("fileUri lost: %q", img.URL)
	}

	var losses ir.LossSet
	out, _ := encodeRequest(req, codec.EncodeOptions{Losses: &losses})
	back, _ := decodeRequest(out)
	if back.Messages[0].Parts[0].Image.URL != img.URL {
		t.Fatalf("fileUri lost in round trip: %+v", back.Messages[0].Parts[0].Image)
	}
}

// TestFunctionCallRoundTrip covers tool calls in both directions.
func TestFunctionCallRoundTrip(t *testing.T) {
	body := []byte(`{
	  "contents":[
	    {"role":"user","parts":[{"text":"weather?"}]},
	    {"role":"model","parts":[{"functionCall":{"name":"get_weather","args":{"city":"NYC"}}}]},
	    {"role":"user","parts":[{"functionResponse":{"name":"get_weather","response":{"output":"sunny"}}}]}
	  ],
	  "tools":[{"functionDeclarations":[{"name":"get_weather","description":"d","parameters":{"type":"object"}}]}],
	  "toolConfig":{"functionCallingConfig":{"mode":"ANY","allowedFunctionNames":["get_weather"]}}
	}`)
	req, err := decodeRequest(body)
	if err != nil {
		t.Fatal(err)
	}

	if len(req.Tools) != 1 || req.Tools[0].Name != "get_weather" {
		t.Fatalf("tools: %+v", req.Tools)
	}
	if req.ToolChoice == nil || req.ToolChoice.Mode != "specific" || req.ToolChoice.Name != "get_weather" {
		t.Fatalf("toolConfig: %+v", req.ToolChoice)
	}

	// model function call
	fc := req.Messages[1].Parts[0]
	if fc.Kind != ir.PartToolUse || fc.ToolUse.Name != "get_weather" {
		t.Fatalf("functionCall: %+v", fc)
	}
	if string(fc.ToolUse.Arguments) != `{"city":"NYC"}` {
		t.Fatalf("args: %s", fc.ToolUse.Arguments)
	}

	// function response
	fr := req.Messages[2].Parts[0]
	if fr.Kind != ir.PartToolResult {
		t.Fatalf("functionResponse: %+v", fr)
	}
	if len(fr.ToolResult.Parts) == 0 || fr.ToolResult.Parts[0].Text != "sunny" {
		t.Fatalf("response text: %+v", fr.ToolResult.Parts)
	}

	var losses ir.LossSet
	out, err := encodeRequest(req, codec.EncodeOptions{Losses: &losses})
	if err != nil {
		t.Fatal(err)
	}
	back, err := decodeRequest(out)
	if err != nil {
		t.Fatal(err)
	}
	if back.Messages[1].Parts[0].ToolUse == nil || back.Messages[1].Parts[0].ToolUse.Name != "get_weather" {
		t.Fatalf("functionCall lost: %+v", back.Messages[1].Parts[0])
	}
	if back.Messages[2].Parts[0].Kind != ir.PartToolResult {
		t.Fatalf("functionResponse lost: %+v", back.Messages[2].Parts[0])
	}
}

// TestThoughtRoundTrip covers reasoning parts and their signature.
func TestThoughtRoundTrip(t *testing.T) {
	body := []byte(`{"contents":[{"role":"model","parts":[
	  {"text":"let me think","thought":true,"thoughtSignature":"SIG"},
	  {"text":"the answer"}
	]}]}`)
	req, err := decodeRequest(body)
	if err != nil {
		t.Fatal(err)
	}
	parts := req.Messages[0].Parts
	if len(parts) != 2 {
		t.Fatalf("parts: %+v", parts)
	}
	if parts[0].Kind != ir.PartThinking || parts[0].Thinking.Text != "let me think" {
		t.Fatalf("thought not mapped: %+v", parts[0])
	}
	if parts[0].Thinking.Signature != "SIG" {
		t.Fatalf("thoughtSignature lost: %+v", parts[0].Thinking)
	}

	var losses ir.LossSet
	out, _ := encodeRequest(req, codec.EncodeOptions{Losses: &losses})
	back, _ := decodeRequest(out)
	if back.Messages[0].Parts[0].Kind != ir.PartThinking {
		t.Fatalf("thought lost in round trip: %+v", back.Messages[0].Parts[0])
	}
	if back.Messages[0].Parts[0].Thinking.Signature != "SIG" {
		t.Fatalf("signature lost in round trip: %+v", back.Messages[0].Parts[0].Thinking)
	}
}

// TestServerToolsRoundTrip covers the built-in Google tools.
func TestServerToolsRoundTrip(t *testing.T) {
	body := []byte(`{"contents":[{"role":"user","parts":[{"text":"search"}]}],
	  "tools":[{"googleSearch":{}},{"codeExecution":{}}]}`)
	req, err := decodeRequest(body)
	if err != nil {
		t.Fatal(err)
	}
	if len(req.Tools) != 2 {
		t.Fatalf("server tools: %+v", req.Tools)
	}
	var names []string
	for _, tl := range req.Tools {
		names = append(names, tl.Type)
	}
	if names[0] != "google_search" || names[1] != "code_execution" {
		t.Fatalf("server tool names: %v", names)
	}

	var losses ir.LossSet
	out, _ := encodeRequest(req, codec.EncodeOptions{Losses: &losses})
	if !bytes.Contains(out, []byte("googleSearch")) || !bytes.Contains(out, []byte("codeExecution")) {
		t.Fatalf("server tools lost: %s", out)
	}
}

// TestDecodeResponseUsage is the regression for the dropped usage counters.
func TestDecodeResponseUsage(t *testing.T) {
	body := []byte(`{
	  "candidates":[{"content":{"role":"model","parts":[{"text":"Hello"}]},"finishReason":"STOP","index":0}],
	  "usageMetadata":{"promptTokenCount":11,"candidatesTokenCount":7,
	    "totalTokenCount":18,"cachedContentTokenCount":3,"thoughtsTokenCount":2},
	  "modelVersion":"gemini-2.5-pro"
	}`)
	resp, err := decodeResponse(body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Usage.InputTokens != 11 || resp.Usage.OutputTokens != 7 {
		t.Fatalf("basic usage: %+v", resp.Usage)
	}
	if resp.Usage.CacheReadTokens != 3 {
		t.Fatalf("cachedContentTokenCount dropped: %+v", resp.Usage)
	}
	if resp.Usage.ReasoningTokens != 2 {
		t.Fatalf("thoughtsTokenCount dropped: %+v", resp.Usage)
	}
	if resp.Choices[0].StopReason != ir.StopEndTurn {
		t.Fatalf("finishReason: %v", resp.Choices[0].StopReason)
	}
	if resp.Model != "gemini-2.5-pro" {
		t.Fatalf("modelVersion: %q", resp.Model)
	}
}

// TestFinishReasonMapping is the regression for the hardcoded "stop".
func TestFinishReasonMapping(t *testing.T) {
	cases := map[string]ir.StopReason{
		"STOP":       ir.StopEndTurn,
		"MAX_TOKENS": ir.StopMaxTokens,
		"SAFETY":     ir.StopContentFilter,
		"RECITATION": ir.StopContentFilter,
		"OTHER":      ir.StopOther,
	}
	for wire, want := range cases {
		body := []byte(`{"candidates":[{"content":{"parts":[{"text":"x"}]},"finishReason":"` + wire + `"}]}`)
		resp, err := decodeResponse(body)
		if err != nil {
			t.Fatal(err)
		}
		if resp.Choices[0].StopReason != want {
			t.Errorf("finishReason %s -> %v, want %v", wire, resp.Choices[0].StopReason, want)
		}
	}
}

// TestMultiCandidate verifies candidate indices are preserved.
func TestMultiCandidate(t *testing.T) {
	body := []byte(`{"candidates":[
	  {"content":{"role":"model","parts":[{"text":"first"}]},"finishReason":"STOP","index":0},
	  {"content":{"role":"model","parts":[{"text":"second"}]},"finishReason":"STOP","index":1}
	]}`)
	resp, err := decodeResponse(body)
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Choices) != 2 {
		t.Fatalf("candidates: %d", len(resp.Choices))
	}
	if resp.Choices[0].Parts[0].Text != "first" || resp.Choices[1].Parts[0].Text != "second" {
		t.Fatalf("candidate content: %+v", resp.Choices)
	}
	if resp.Choices[1].Index != 1 {
		t.Fatalf("candidate index: %d", resp.Choices[1].Index)
	}
}

// TestPromptBlockedBecomesError covers request-level safety blocking.
func TestPromptBlockedBecomesError(t *testing.T) {
	body := []byte(`{"promptFeedback":{"blockReason":"SAFETY","safetyRatings":[{"category":"HARM_CATEGORY_DANGEROUS_CONTENT","probability":"HIGH","blocked":true}]}}`)
	resp, err := decodeResponse(body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Error == nil || resp.Error.Type != ir.ErrContentFilter {
		t.Fatalf("blocked prompt not surfaced: %+v", resp.Error)
	}
}

// TestStreamDecode covers the streamGenerateContent SSE form, where each event
// carries accumulated content that must be turned into deltas.
func TestStreamDecode(t *testing.T) {
	stream := strings.Join([]string{
		`data: {"candidates":[{"content":{"role":"model","parts":[{"text":"Hel"}]},"index":0}],"modelVersion":"gemini-2.5-pro"}`,
		``,
		`data: {"candidates":[{"content":{"role":"model","parts":[{"text":"Hello"}]},"index":0}]}`,
		``,
		`data: {"candidates":[{"content":{"role":"model","parts":[{"text":"Hello world"}]},"finishReason":"STOP","index":0}],"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":3,"totalTokenCount":8,"cachedContentTokenCount":2}}`,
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
	if len(r.Choices) == 0 || len(r.Choices[0].Parts) == 0 {
		t.Fatalf("no content: %+v", r)
	}
	// The accumulated payload must be diffed into real deltas, not repeated.
	if r.Choices[0].Parts[0].Text != "Hello world" {
		t.Fatalf("text: %q (expected the streamed text to reconstruct exactly once)", r.Choices[0].Parts[0].Text)
	}
	if r.Choices[0].StopReason != ir.StopEndTurn {
		t.Fatalf("stop: %v", r.Choices[0].StopReason)
	}
	if r.Usage.InputTokens != 5 || r.Usage.OutputTokens != 3 {
		t.Fatalf("usage: %+v", r.Usage)
	}
	if r.Usage.CacheReadTokens != 2 {
		t.Fatalf("cached tokens dropped in stream: %+v", r.Usage)
	}
}

// TestStreamDecodeTruncated is the regression for B-05 on the Gemini path: a
// stream that ends without finishReason must not look complete.
func TestStreamDecodeTruncated(t *testing.T) {
	stream := strings.Join([]string{
		`data: {"candidates":[{"content":{"role":"model","parts":[{"text":"partial"}]},"index":0}]}`,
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
		t.Fatal("truncated stream reported as clean")
	}
}

// TestStreamEncodeProducesCandidates renders IR frames as Gemini SSE.
func TestStreamEncodeProducesCandidates(t *testing.T) {
	stop := ir.StopEndTurn
	frames := []ir.StreamFrame{
		{Kind: ir.FrameStart, Model: "gemini-2.5-pro"},
		{Kind: ir.FramePartStart, PartIndex: 0, PartKind: ir.PartText},
		{Kind: ir.FramePartDelta, PartIndex: 0, Text: "Hello"},
		{Kind: ir.FrameUsage, Usage: &ir.Usage{InputTokens: 3, OutputTokens: 1, CacheReadTokens: 1}},
		{Kind: ir.FrameFinish, Finish: &stop},
	}

	var buf bytes.Buffer
	if err := New().EncodeStream(&buf, &sliceStream{frames: frames}, codec.EncodeOptions{}); err != nil {
		t.Fatalf("encode: %v", err)
	}
	got := buf.String()

	if !strings.Contains(got, `"text":"Hello"`) {
		t.Fatalf("text missing:\n%s", got)
	}
	if !strings.Contains(got, `"finishReason":"STOP"`) {
		t.Fatalf("finishReason missing:\n%s", got)
	}
	if !strings.Contains(got, `"promptTokenCount":3`) {
		t.Fatalf("usage missing:\n%s", got)
	}
	if !strings.Contains(got, `"cachedContentTokenCount":1`) {
		t.Fatalf("cached tokens missing:\n%s", got)
	}
	// Every emitted event must be a complete generateContentResponse.
	for _, line := range strings.Split(got, "\n") {
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &m); err != nil {
			t.Fatalf("event is not valid JSON: %v\n%s", err, line)
		}
		if _, ok := m["candidates"]; !ok {
			t.Fatalf("event missing candidates: %s", line)
		}
	}
}

// TestStreamRoundTripThroughIR decodes then re-encodes a Gemini stream.
func TestStreamRoundTripThroughIR(t *testing.T) {
	stream := strings.Join([]string{
		`data: {"candidates":[{"content":{"role":"model","parts":[{"text":"Hi there"}]},"finishReason":"STOP","index":0}],"modelVersion":"g","usageMetadata":{"promptTokenCount":4,"candidatesTokenCount":2,"totalTokenCount":6}}`,
		``,
	}, "\n")

	var l ir.LossSet
	fs, _ := New().DecodeStream(strings.NewReader(stream), &l)
	var buf bytes.Buffer
	if err := New().EncodeStream(&buf, fs, codec.EncodeOptions{}); err != nil {
		t.Fatalf("re-encode: %v", err)
	}
	got := buf.String()
	if !strings.Contains(got, `"text":"Hi there"`) {
		t.Fatalf("text lost in round trip:\n%s", got)
	}
	if !strings.Contains(got, `"promptTokenCount":4`) {
		t.Fatalf("usage lost in round trip:\n%s", got)
	}
}

// TestDecodeErrorClassification covers Gemini's RPC status vocabulary.
func TestDecodeErrorClassification(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		want   ir.ErrorType
	}{
		{
			name:   "resource exhausted quota",
			status: 429,
			body:   `{"error":{"code":429,"message":"Quota exceeded for quota metric 'Generate requests'","status":"RESOURCE_EXHAUSTED"}}`,
			want:   ir.ErrQuota,
		},
		{
			name:   "unauthenticated",
			status: 401,
			body:   `{"error":{"code":401,"message":"API key not valid","status":"UNAUTHENTICATED"}}`,
			want:   ir.ErrAuth,
		},
		{
			name:   "model not found",
			status: 404,
			body:   `{"error":{"code":404,"message":"models/gemini-99 is not found","status":"NOT_FOUND"}}`,
			want:   ir.ErrModelNotFound,
		},
		{
			name:   "context too long",
			status: 400,
			body:   `{"error":{"code":400,"message":"The input token count exceeds the maximum context length","status":"INVALID_ARGUMENT"}}`,
			want:   ir.ErrContextLength,
		},
		{
			name:   "unavailable",
			status: 503,
			body:   `{"error":{"code":503,"message":"The model is overloaded","status":"UNAVAILABLE"}}`,
			want:   ir.ErrOverloaded,
		},
		{
			name:   "genuine invalid argument",
			status: 400,
			body:   `{"error":{"code":400,"message":"Invalid JSON payload received","status":"INVALID_ARGUMENT"}}`,
			want:   ir.ErrInvalidRequest,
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

// TestEncodeErrorShape verifies the Gemini error envelope.
func TestEncodeErrorShape(t *testing.T) {
	b, err := New().EncodeError(&ir.Error{Type: ir.ErrQuota, Message: "quota exceeded"})
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	inner, ok := m["error"].(map[string]any)
	if !ok {
		t.Fatalf("error object missing: %v", m)
	}
	if inner["message"] != "quota exceeded" {
		t.Fatalf("message: %v", inner["message"])
	}
	if inner["status"] != "RESOURCE_EXHAUSTED" {
		t.Fatalf("status: %v", inner["status"])
	}
}

// TestCapabilityDeclaration checks the advertised capabilities.
func TestCapabilityDeclaration(t *testing.T) {
	c := New().Capability()
	if !c.Stream || !c.Vision || !c.ReasoningBudget || !c.ServerTools {
		t.Fatalf("capability: %+v", c)
	}
	if !c.UsageInStream {
		t.Fatal("gemini reports usage in stream")
	}
	if c.Format != ir.FormatGeminiContents {
		t.Fatalf("format: %s", c.Format)
	}
}

// TestUnknownFieldPreservation covers the Extra escape hatch.
func TestUnknownFieldPreservation(t *testing.T) {
	body := []byte(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}],
	  "vendorExtension":{"a":1},"futureField":true}`)
	req, err := decodeRequest(body)
	if err != nil {
		t.Fatal(err)
	}
	if req.Extra["vendorExtension"] == nil || req.Extra["futureField"] == nil {
		t.Fatalf("unknown fields not captured: %+v", req.Extra)
	}
	var losses ir.LossSet
	out, _ := encodeRequest(req, codec.EncodeOptions{Losses: &losses})
	if !bytes.Contains(out, []byte("vendorExtension")) || !bytes.Contains(out, []byte("futureField")) {
		t.Fatalf("unknown fields lost: %s", out)
	}
}

// TestCrossProtocolToGemini checks that an Anthropic-shaped IR request encodes
// into valid Gemini.
func TestCrossProtocolToGemini(t *testing.T) {
	req := &ir.Request{
		Model:  "gemini-2.5-pro",
		System: []ir.Part{{Kind: ir.PartText, Text: "be brief"}},
		Messages: []ir.Message{
			{Role: ir.RoleUser, Parts: []ir.Part{{Kind: ir.PartText, Text: "hello"}}},
			{Role: ir.RoleAssistant, Parts: []ir.Part{{
				Kind:    ir.PartToolUse,
				ToolUse: &ir.ToolUse{Name: "f", Arguments: json.RawMessage(`{"a":1}`)},
			}}},
			{Role: ir.RoleUser, Parts: []ir.Part{{
				Kind: ir.PartToolResult,
				ToolResult: &ir.ToolResult{
					ToolUseID: "call_1",
					Parts:     []ir.Part{{Kind: ir.PartText, Text: "result"}},
				},
			}}},
		},
		Tools: []ir.Tool{{Type: "function", Name: "f", Parameters: json.RawMessage(`{"type":"object"}`)}},
	}

	var losses ir.LossSet
	out, err := encodeRequest(req, codec.EncodeOptions{Losses: &losses})
	if err != nil {
		t.Fatalf("encode: %v", err)
	}

	var m map[string]any
	if err := json.Unmarshal(out, &m); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, out)
	}
	if _, ok := m["systemInstruction"]; !ok {
		t.Errorf("systemInstruction missing: %s", out)
	}
	contents := m["contents"].([]any)
	if len(contents) != 3 {
		t.Fatalf("contents: %d", len(contents))
	}
	// The assistant turn must use the "model" role.
	found := false
	for _, c := range contents {
		cm := c.(map[string]any)
		if cm["role"] == "model" {
			found = true
		}
	}
	if !found {
		t.Errorf("assistant turn not mapped to model role: %s", out)
	}
	// The tool result must be a functionResponse.
	if !bytes.Contains(out, []byte("functionResponse")) {
		t.Errorf("tool result not converted: %s", out)
	}
	if !bytes.Contains(out, []byte("functionDeclarations")) {
		t.Errorf("tool declaration not converted: %s", out)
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

// TestBuildPath covers Gemini's URL-embedded model and streaming variant.
func TestBuildPath(t *testing.T) {
	c := New()

	path, err := c.BuildPath(&ir.Request{Model: "gemini-2.5-pro"}, codec.OpGenerate)
	if err != nil {
		t.Fatal(err)
	}
	if path != "/models/gemini-2.5-pro:generateContent" {
		t.Fatalf("generate path: %q", path)
	}

	path, err = c.BuildPath(&ir.Request{Model: "gemini-2.5-pro"}, codec.OpStream)
	if err != nil {
		t.Fatal(err)
	}
	// The streaming endpoint must request SSE, otherwise Google returns a JSON
	// array instead of an event stream.
	if path != "/models/gemini-2.5-pro:streamGenerateContent?alt=sse" {
		t.Fatalf("stream path: %q", path)
	}

	// A fully qualified model name is normalized.
	path, _ = c.BuildPath(&ir.Request{Model: "models/gemini-2.5-pro"}, codec.OpGenerate)
	if path != "/models/gemini-2.5-pro:generateContent" {
		t.Fatalf("qualified model path: %q", path)
	}

	path, _ = c.BuildPath(&ir.Request{Model: "gemini-2.5-pro"}, codec.OpCountTokens)
	if path != "/models/gemini-2.5-pro:countTokens" {
		t.Fatalf("count tokens path: %q", path)
	}

	path, _ = c.BuildPath(nil, codec.OpModels)
	if path != "/models" {
		t.Fatalf("models path: %q", path)
	}

	// A missing model is an error rather than a silently malformed URL.
	if _, err := c.BuildPath(&ir.Request{}, codec.OpGenerate); err == nil {
		t.Fatal("expected an error when the model is missing")
	}
}

// TestImplementsPathBuilder asserts the optional interface is satisfied so the
// pipeline can rely on it.
func TestImplementsPathBuilder(t *testing.T) {
	var _ codec.PathBuilder = New()
}
