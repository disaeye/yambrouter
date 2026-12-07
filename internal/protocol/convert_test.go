package protocol

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestOpenAIToAnthropicBasic(t *testing.T) {
	raw := `{
		"model": "gpt-4o",
		"messages": [
			{"role": "system", "content": "You are helpful."},
			{"role": "user", "content": "Hello"},
			{"role": "assistant", "content": "Hi there"},
			{"role": "user", "content": "Bye"}
		],
		"max_tokens": 100,
		"temperature": 0.5
	}`
	var req OpenAIChatRequest
	if err := json.Unmarshal([]byte(raw), &req); err != nil {
		t.Fatal(err)
	}
	out, err := OpenAIToAnthropic(&req)
	if err != nil {
		t.Fatal(err)
	}

	if out.Model != "gpt-4o" || out.MaxTokens != 100 {
		t.Fatalf("model/max_tokens mismatch: %+v", out)
	}
	if out.Temperature == nil || *out.Temperature != 0.5 {
		t.Fatalf("temperature not converted: %v", out.Temperature)
	}
	if plain := plainText(out.System); plain != "You are helpful." {
		t.Fatalf("system not extracted: %q", plain)
	}
	if len(out.Messages) != 3 {
		t.Fatalf("expected 3 messages, got %d", len(out.Messages))
	}
	roles := []string{}
	for _, m := range out.Messages {
		roles = append(roles, m.Role)
	}
	if strings.Join(roles, ",") != "user,assistant,user" {
		t.Fatalf("roles: %v", roles)
	}
}

func TestOpenAIToAnthropicToolRoundtrip(t *testing.T) {
	raw := `{
		"model": "gpt-4o",
		"messages": [
			{"role": "user", "content": "What's the weather?"},
			{"role": "assistant", "tool_calls": [{"id": "call_1", "type": "function", "function": {"name": "get_weather", "arguments": "{\"city\":\"Paris\"}"}}]},
			{"role": "tool", "tool_call_id": "call_1", "content": "Sunny, 22C"}
		],
		"tools": [{"type": "function", "function": {"name": "get_weather", "description": "Get weather", "parameters": {"type": "object", "properties": {"city": {"type": "string"}}}}}]
	}`
	var req OpenAIChatRequest
	if err := json.Unmarshal([]byte(raw), &req); err != nil {
		t.Fatal(err)
	}
	out, err := OpenAIToAnthropic(&req)
	if err != nil {
		t.Fatal(err)
	}

	// user, assistant(tool_use), user(tool_result)
	if len(out.Messages) != 3 {
		t.Fatalf("expected 3 messages, got %d", len(out.Messages))
	}

	// assistant message should contain tool_use block
	var aBlocks []contentBlock
	if err := json.Unmarshal(out.Messages[1].Content, &aBlocks); err != nil {
		t.Fatal(err)
	}
	if len(aBlocks) != 1 || aBlocks[0].Type != "tool_use" || aBlocks[0].Name != "get_weather" {
		t.Fatalf("assistant blocks: %+v", aBlocks)
	}
	var input map[string]string
	if err := json.Unmarshal(aBlocks[0].Input, &input); err != nil || input["city"] != "Paris" {
		t.Fatalf("tool input: %s", aBlocks[0].Input)
	}

	// last user message should contain tool_result
	var uBlocks []contentBlock
	if err := json.Unmarshal(out.Messages[2].Content, &uBlocks); err != nil {
		t.Fatal(err)
	}
	if len(uBlocks) != 1 || uBlocks[0].Type != "tool_result" || uBlocks[0].ToolUseID != "call_1" {
		t.Fatalf("user blocks: %+v", uBlocks)
	}

	// tools converted
	if len(out.Tools) != 1 || out.Tools[0]["name"] != "get_weather" {
		t.Fatalf("tools: %+v", out.Tools)
	}
	schema, _ := out.Tools[0]["input_schema"].(map[string]interface{})
	if schema == nil || schema["type"] != "object" {
		t.Fatalf("input_schema: %+v", out.Tools[0]["input_schema"])
	}

	// round-trip back to OpenAI
	back, err := AnthropicToOpenAI(out)
	if err != nil {
		t.Fatal(err)
	}
	if len(back.Messages) != 3 {
		t.Fatalf("roundtrip messages: %d", len(back.Messages))
	}
	// tool_result -> tool message
	foundTool := false
	for _, m := range back.Messages {
		if m.Role == "tool" && m.ToolCallID == "call_1" {
			foundTool = true
			if strings.TrimSpace(string(m.Content)) == "" {
				t.Fatal("tool result content empty")
			}
		}
	}
	if !foundTool {
		t.Fatal("tool message not found in roundtrip")
	}
}

func TestAnthropicSSEToOpenAIStream(t *testing.T) {
	anthropicSSE := strings.Join([]string{
		`event: message_start`,
		`data: {"type":"message_start","message":{"id":"msg_1","model":"claude-3-7","usage":{"input_tokens":10}}}`,
		``,
		`event: content_block_start`,
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		``,
		`event: content_block_delta`,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Hi"}}`,
		``,
		`event: content_block_delta`,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":" there"}}`,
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

	var out bytes.Buffer
	pt, ct := AnthropicSSEToOpenAIStream(strings.NewReader(anthropicSSE), &out, "claude-3-7")
	if pt != 10 || ct != 2 {
		t.Fatalf("usage: pt=%d ct=%d", pt, ct)
	}

	s := out.String()
	if !strings.Contains(s, `"object":"chat.completion.chunk"`) {
		t.Fatalf("missing chunk object: %s", s)
	}
	if !strings.Contains(s, `"content":"Hi"`) || !strings.Contains(s, `"content":" there"`) {
		t.Fatalf("missing text deltas: %s", s)
	}
	if !strings.Contains(s, `"finish_reason":"stop"`) {
		t.Fatalf("missing finish_reason: %s", s)
	}
	if !strings.Contains(s, "data: [DONE]") {
		t.Fatalf("missing DONE: %s", s)
	}
	if !strings.Contains(s, `"id":"chatcmpl-msg_1"`) {
		t.Fatalf("missing id propagation: %s", s)
	}
}

func TestOpenAISSEToAnthropicStream(t *testing.T) {
	openaiSSE := strings.Join([]string{
		`data: {"id":"chatcmpl-1","choices":[{"index":0,"delta":{"role":"assistant","content":""},"finish_reason":null}]}`,
		`data: {"id":"chatcmpl-1","choices":[{"index":0,"delta":{"content":"Hel"},"finish_reason":null}]}`,
		`data: {"id":"chatcmpl-1","choices":[{"index":0,"delta":{"content":"lo"},"finish_reason":null}]}`,
		`data: {"id":"chatcmpl-1","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":5,"completion_tokens":2}}`,
		`data: [DONE]`,
	}, "\n")

	var out bytes.Buffer
	pt, ct := OpenAISSEToAnthropicStream(strings.NewReader(openaiSSE), &out, "gpt-4o")
	if pt != 5 || ct != 2 {
		t.Fatalf("usage: pt=%d ct=%d", pt, ct)
	}

	s := out.String()
	if !strings.Contains(s, "event: message_start") {
		t.Fatalf("missing message_start: %s", s)
	}
	if !strings.Contains(s, `"text":"Hel"`) || !strings.Contains(s, `"text":"lo"`) {
		t.Fatalf("missing deltas: %s", s)
	}
	if !strings.Contains(s, `"stop_reason":"end_turn"`) {
		t.Fatalf("missing stop_reason: %s", s)
	}
	if !strings.Contains(s, "event: message_stop") {
		t.Fatalf("missing message_stop: %s", s)
	}
}

func TestNonStreamingResponseConversion(t *testing.T) {
	anthropic := `{"id":"msg_9","model":"claude-3-7","role":"assistant","content":[{"type":"text","text":"Answer!"}],"stop_reason":"end_turn","usage":{"input_tokens":7,"output_tokens":3}}`
	oai, err := AnthropicToOpenAIResponse([]byte(anthropic), "m")
	if err != nil {
		t.Fatal(err)
	}
	var parsed map[string]interface{}
	if err := json.Unmarshal(oai, &parsed); err != nil {
		t.Fatal(err)
	}
	if parsed["id"] != "chatcmpl-msg_9" {
		t.Fatalf("id: %v", parsed["id"])
	}
	choices := parsed["choices"].([]interface{})
	msg := choices[0].(map[string]interface{})["message"].(map[string]interface{})
	if msg["content"] != "Answer!" {
		t.Fatalf("content: %v", msg["content"])
	}
	usage := parsed["usage"].(map[string]interface{})
	if usage["prompt_tokens"].(float64) != 7 || usage["total_tokens"].(float64) != 10 {
		t.Fatalf("usage: %v", usage)
	}

	// and back
	back, err := OpenAIToAnthropicResponse(oai, "m")
	if err != nil {
		t.Fatal(err)
	}
	var backParsed struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	}
	if err := json.Unmarshal(back, &backParsed); err != nil {
		t.Fatal(err)
	}
	if len(backParsed.Content) != 1 || backParsed.Content[0].Text != "Answer!" {
		t.Fatalf("roundtrip content: %+v", backParsed.Content)
	}
}

func TestCountTokensEstimate(t *testing.T) {
	body := []byte(`{"system":"You are helpful","messages":[{"role":"user","content":"Hello world"}]}`)
	n := CountTokensEstimate(body)
	if n <= 0 {
		t.Fatalf("estimate: %d", n)
	}
}

func TestNormalizeOpenAIOutputTokensForGemini(t *testing.T) {
	requested := 16384
	req := &OpenAIChatRequest{MaxCompletionTokens: &requested}
	NormalizeOpenAIOutputTokens(req, "gemini-3.8-flash-high")
	if req.MaxCompletionTokens == nil || *req.MaxCompletionTokens != requested {
		t.Fatalf("documented Gemini limit should allow 16384, got %+v", req.MaxCompletionTokens)
	}

	overLimit := 100000
	req = &OpenAIChatRequest{MaxCompletionTokens: &overLimit}
	NormalizeOpenAIOutputTokens(req, "gemini-3.8-flash-high")
	if req.MaxCompletionTokens == nil || *req.MaxCompletionTokens != 65536 {
		t.Fatalf("expected Gemini output budget to clamp to 65536, got %+v", req.MaxCompletionTokens)
	}
}

func TestNormalizeOpenAIOutputTokensLeavesUnknownModelUnchanged(t *testing.T) {
	requested := 100000
	req := &OpenAIChatRequest{MaxTokens: &requested}
	NormalizeOpenAIOutputTokens(req, "some-provider-model")
	if req.MaxTokens == nil || *req.MaxTokens != requested {
		t.Fatalf("unknown model budget changed unexpectedly: %+v", req.MaxTokens)
	}
}
