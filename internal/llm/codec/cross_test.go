// Package codec_test exercises cross-protocol conversion through the IR.
// It lives in its own package because mixing protocols is the property under
// test: a request decoded from one protocol must encode correctly into any
// other.
package codec_test

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"testing"

	"github.com/yambrouter/yambrouter/internal/llm/codec"
	"github.com/yambrouter/yambrouter/internal/llm/codec/anthropic"
	"github.com/yambrouter/yambrouter/internal/llm/codec/gemini"
	"github.com/yambrouter/yambrouter/internal/llm/codec/openaichat"
	"github.com/yambrouter/yambrouter/internal/llm/codec/responses"
	"github.com/yambrouter/yambrouter/internal/llm/ir"
)

// registry builds the codec set used by the pipeline.
func registry() *codec.Registry {
	return codec.NewRegistry(anthropic.New(), openaichat.New(), gemini.New(), responses.New())
}

// TestAnthropicToOpenAIMixing is the headline scenario: a client speaks
// Anthropic while the upstream speaks OpenAI. Semantic fields that survive in
// the IR must arrive at the upstream.
func TestAnthropicToOpenAIMixing(t *testing.T) {
	reg := registry()
	anth, _ := reg.For(ir.FormatAnthropicMessages)
	oai, _ := reg.For(ir.FormatOpenAIChat)

	// A Claude Code style request.
	body := []byte(`{
	  "model":"claude-3-7-sonnet",
	  "max_tokens":4096,
	  "temperature":0.6,
	  "top_p":0.9,
	  "stop_sequences":["END"],
	  "thinking":{"type":"enabled","budget_tokens":2048},
	  "system":"be helpful",
	  "messages":[
	    {"role":"user","content":"What is the weather?"},
	    {"role":"assistant","content":[{"type":"tool_use","id":"t1","name":"get_weather","input":{"city":"NYC"}}]},
	    {"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"sunny"}]}
	  ],
	  "tools":[{"name":"get_weather","description":"Get weather","input_schema":{"type":"object","properties":{"city":{"type":"string"}}}}],
	  "tool_choice":{"type":"auto"}
	}`)

	var losses ir.LossSet
	req, err := anth.DecodeRequest(body, nil, &losses)
	if err != nil {
		t.Fatalf("anthropic decode: %v", err)
	}

	// Encode for an OpenAI upstream.
	out, err := oai.EncodeRequest(req, codec.EncodeOptions{Losses: &losses})
	if err != nil {
		t.Fatalf("openai encode: %v", err)
	}

	var m struct {
		Model       string          `json:"model"`
		MaxTokens   *int            `json:"max_tokens"`
		MaxComp     *int            `json:"max_completion_tokens"`
		Temperature *float64        `json:"temperature"`
		TopP        *float64        `json:"top_p"`
		Stop        json.RawMessage `json:"stop"`
		Messages    []struct {
			Role      string          `json:"role"`
			Content   json.RawMessage `json:"content"`
			ToolCalls []struct {
				ID       string `json:"id"`
				Function struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
			ToolCallID string `json:"tool_call_id"`
		} `json:"messages"`
		Tools           []json.RawMessage `json:"tools"`
		ToolChoice      json.RawMessage   `json:"tool_choice"`
		ReasoningEffort string            `json:"reasoning_effort"`
	}
	if err := json.Unmarshal(out, &m); err != nil {
		t.Fatalf("unmarshal encoded: %v\n%s", err, out)
	}

	if m.Model != "claude-3-7-sonnet" {
		t.Errorf("model = %q", m.Model)
	}
	// max_tokens must land somewhere valid.
	if (m.MaxTokens == nil || *m.MaxTokens != 4096) && (m.MaxComp == nil || *m.MaxComp != 4096) {
		t.Errorf("max tokens lost: max_tokens=%v max_completion_tokens=%v", m.MaxTokens, m.MaxComp)
	}
	if m.Temperature == nil || *m.Temperature != 0.6 {
		t.Errorf("temperature = %v", m.Temperature)
	}
	if m.TopP == nil || *m.TopP != 0.9 {
		t.Errorf("top_p = %v", m.TopP)
	}
	if m.Stop == nil {
		t.Error("stop sequences lost")
	}
	// Thinking budget has no direct OpenAI analog, but must not be silently
	// dropped: it becomes a reasoning effort with a recorded downgrade.
	if m.ReasoningEffort == "" {
		t.Error("reasoning effort not derived from thinking budget")
	}
	if !losses.Has(ir.LossDowngraded, "reasoning.budget") {
		t.Errorf("reasoning downgrade not recorded: %s", losses.Summary())
	}
	// System became a leading system message.
	if len(m.Messages) < 1 || m.Messages[0].Role != "system" {
		t.Errorf("system message missing: %+v", m.Messages)
	}
	// The assistant tool call must be present with its arguments.
	var sawToolCall, sawToolResult bool
	for _, msg := range m.Messages {
		if len(msg.ToolCalls) > 0 && msg.ToolCalls[0].Function.Name == "get_weather" {
			sawToolCall = true
			if msg.ToolCalls[0].Function.Arguments != `{"city":"NYC"}` {
				t.Errorf("tool arguments = %q", msg.ToolCalls[0].Function.Arguments)
			}
		}
		if msg.Role == "tool" && msg.ToolCallID == "t1" {
			sawToolResult = true
		}
	}
	if !sawToolCall {
		t.Error("tool call lost in conversion")
	}
	if !sawToolResult {
		t.Errorf("tool result lost in conversion: %+v", m.Messages)
	}
	if len(m.Tools) != 1 {
		t.Errorf("tools lost: %d", len(m.Tools))
	}
	if m.ToolChoice == nil {
		t.Error("tool_choice lost")
	}
}

// TestOpenAIToAnthropicMixing is the reverse direction.
func TestOpenAIToAnthropicMixing(t *testing.T) {
	reg := registry()
	oai, _ := reg.For(ir.FormatOpenAIChat)
	anth, _ := reg.For(ir.FormatAnthropicMessages)

	body := []byte(`{
	  "model":"gpt-4o",
	  "max_completion_tokens":2048,
	  "temperature":0.3,
	  "response_format":{"type":"json_object"},
	  "messages":[
	    {"role":"system","content":"be brief"},
	    {"role":"user","content":"hi"}
	  ],
	  "tools":[{"type":"function","function":{"name":"f","description":"d","parameters":{"type":"object"}}}],
	  "tool_choice":"required"
	}`)

	var losses ir.LossSet
	req, err := oai.DecodeRequest(body, nil, &losses)
	if err != nil {
		t.Fatalf("openai decode: %v", err)
	}
	out, err := anth.EncodeRequest(req, codec.EncodeOptions{Losses: &losses})
	if err != nil {
		t.Fatalf("anthropic encode: %v", err)
	}

	var m struct {
		Model     string          `json:"model"`
		MaxTokens *int            `json:"max_tokens"`
		System    json.RawMessage `json:"system"`
		Messages  []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
		Tools      []json.RawMessage `json:"tools"`
		ToolChoice *struct {
			Type string `json:"type"`
		} `json:"tool_choice"`
	}
	if err := json.Unmarshal(out, &m); err != nil {
		t.Fatalf("unmarshal: %v\n%s", err, out)
	}

	// Anthropic requires max_tokens.
	if m.MaxTokens == nil || *m.MaxTokens != 2048 {
		t.Errorf("max_tokens = %v", m.MaxTokens)
	}
	if len(m.System) == 0 {
		t.Error("system lost")
	}
	if len(m.Messages) != 1 || m.Messages[0].Role != "user" {
		t.Errorf("messages: %+v", m.Messages)
	}
	if len(m.Tools) != 1 {
		t.Errorf("tools lost: %d", len(m.Tools))
	}
	// OpenAI "required" must become Anthropic "any".
	if m.ToolChoice == nil || m.ToolChoice.Type != "any" {
		t.Errorf("tool_choice mapping wrong: %+v", m.ToolChoice)
	}
	// JSON mode has no Anthropic analog; must be reported, not silently lost.
	if !losses.Has(ir.LossDowngraded, "response_format") {
		t.Errorf("response_format loss not recorded: %s", losses.Summary())
	}
}

// TestAnthropicStreamToOpenAIStream pipes an Anthropic upstream stream through
// the IR and out as an OpenAI stream, verifying text and usage survive.
func TestAnthropicStreamToOpenAIStream(t *testing.T) {
	reg := registry()
	anth, _ := reg.For(ir.FormatAnthropicMessages)
	oai, _ := reg.For(ir.FormatOpenAIChat)

	upstream := strings.Join([]string{
		`event: message_start`,
		`data: {"type":"message_start","message":{"id":"msg_1","model":"claude-3-7","usage":{"input_tokens":9}}}`,
		``,
		`event: content_block_start`,
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		``,
		`event: content_block_delta`,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Hello "}}`,
		``,
		`event: content_block_delta`,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"world"}}`,
		``,
		`event: content_block_stop`,
		`data: {"type":"content_block_stop","index":0}`,
		``,
		`event: message_delta`,
		`data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":4}}`,
		``,
		`event: message_stop`,
		`data: {"type":"message_stop"}`,
		``,
	}, "\n")

	frames, err := anth.DecodeStream(strings.NewReader(upstream), &ir.LossSet{})
	if err != nil {
		t.Fatalf("decode stream: %v", err)
	}

	var out bytes.Buffer
	if err := oai.EncodeStream(&out, frames, codec.EncodeOptions{
		Defaults: codec.Defaults{IncludeUsageToClient: true},
	}); err != nil {
		t.Fatalf("encode stream: %v", err)
	}

	got := out.String()
	if !strings.Contains(got, `"content":"Hello "`) || !strings.Contains(got, `"content":"world"`) {
		t.Fatalf("text not converted:\n%s", got)
	}
	if !strings.Contains(got, `"finish_reason":"stop"`) {
		t.Fatalf("finish reason not converted:\n%s", got)
	}
	if !strings.Contains(got, `"prompt_tokens":9`) {
		t.Fatalf("input tokens lost in stream conversion:\n%s", got)
	}
	if !strings.Contains(got, `"completion_tokens":4`) {
		t.Fatalf("output tokens lost in stream conversion:\n%s", got)
	}
	if !strings.Contains(got, "data: [DONE]") {
		t.Fatalf("DONE sentinel missing:\n%s", got)
	}
}

// TestOpenAIStreamToAnthropicStream is the reverse streaming direction.
func TestOpenAIStreamToAnthropicStream(t *testing.T) {
	reg := registry()
	oai, _ := reg.For(ir.FormatOpenAIChat)
	anth, _ := reg.For(ir.FormatAnthropicMessages)

	upstream := strings.Join([]string{
		`data: {"id":"c1","object":"chat.completion.chunk","created":1700000000,"model":"gpt-4o","choices":[{"index":0,"delta":{"role":"assistant"},"finish_reason":null}]}`,
		``,
		`data: {"id":"c1","choices":[{"index":0,"delta":{"content":"Hi"},"finish_reason":null}]}`,
		``,
		`data: {"id":"c1","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
		``,
		`data: {"id":"c1","choices":[],"usage":{"prompt_tokens":3,"completion_tokens":1}}`,
		``,
		`data: [DONE]`,
		``,
	}, "\n")

	frames, _ := oai.DecodeStream(strings.NewReader(upstream), &ir.LossSet{})
	var out bytes.Buffer
	if err := anth.EncodeStream(&out, frames, codec.EncodeOptions{}); err != nil {
		t.Fatalf("encode stream: %v", err)
	}

	got := out.String()
	for _, want := range []string{
		"event: message_start",
		`"text":"Hi"`,
		`"stop_reason":"end_turn"`,
		"event: message_stop",
		`"output_tokens":1`,
		`"input_tokens":3`,
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in converted stream:\n%s", want, got)
		}
	}
}

// TestStreamingToolCallCrossProtocol is the sharpest mixing test: an OpenAI
// upstream emitting parallel tool calls must reach an Anthropic client as two
// distinct tool_use blocks with correct indices.
func TestStreamingToolCallCrossProtocol(t *testing.T) {
	reg := registry()
	oai, _ := reg.For(ir.FormatOpenAIChat)
	anth, _ := reg.For(ir.FormatAnthropicMessages)

	upstream := strings.Join([]string{
		`data: {"id":"c","choices":[{"index":0,"delta":{"role":"assistant"},"finish_reason":null}]}`,
		``,
		`data: {"id":"c","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_a","type":"function","function":{"name":"alpha","arguments":""}}]},"finish_reason":null}]}`,
		``,
		`data: {"id":"c","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"x\":1}"}}]},"finish_reason":null}]}`,
		``,
		`data: {"id":"c","choices":[{"index":0,"delta":{"tool_calls":[{"index":1,"id":"call_b","type":"function","function":{"name":"beta","arguments":"{\"y\":2}"}}]},"finish_reason":null}]}`,
		``,
		`data: {"id":"c","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
		``,
		`data: [DONE]`,
		``,
	}, "\n")

	frames, _ := oai.DecodeStream(strings.NewReader(upstream), &ir.LossSet{})
	var out bytes.Buffer
	if err := anth.EncodeStream(&out, frames, codec.EncodeOptions{}); err != nil {
		t.Fatalf("encode stream: %v", err)
	}

	got := out.String()
	// Two distinct tool_use blocks with different names.
	if !strings.Contains(got, `"name":"alpha"`) || !strings.Contains(got, `"name":"beta"`) {
		t.Fatalf("both tool calls must appear:\n%s", got)
	}
	if !strings.Contains(got, `"id":"call_a"`) || !strings.Contains(got, `"id":"call_b"`) {
		t.Fatalf("tool call ids lost:\n%s", got)
	}
	// Arguments must be attributed to the right call.
	if !strings.Contains(got, `"partial_json":"{\"x\":1}"`) {
		t.Fatalf("alpha arguments lost:\n%s", got)
	}
	if !strings.Contains(got, `"partial_json":"{\"y\":2}"`) {
		t.Fatalf("beta arguments lost:\n%s", got)
	}
	if !strings.Contains(got, `"stop_reason":"tool_use"`) {
		t.Fatalf("stop reason not converted:\n%s", got)
	}
	// Two separate content blocks, so at least two distinct indices.
	if !strings.Contains(got, `"index":0`) || !strings.Contains(got, `"index":1`) {
		t.Fatalf("tool calls share a block index:\n%s", got)
	}
}

// TestNonStreamingCrossProtocolRoundTrip sends an Anthropic response through
// the IR into OpenAI and back, checking the payload is stable.
func TestNonStreamingCrossProtocolRoundTrip(t *testing.T) {
	reg := registry()
	anth, _ := reg.For(ir.FormatAnthropicMessages)
	oai, _ := reg.For(ir.FormatOpenAIChat)

	anthBody := []byte(`{
	  "id":"msg_1","type":"message","role":"assistant","model":"claude-3-7",
	  "content":[{"type":"text","text":"The answer is 42."}],
	  "stop_reason":"end_turn",
	  "usage":{"input_tokens":12,"output_tokens":6}
	}`)

	var l ir.LossSet
	irResp, err := anth.DecodeResponse(anthBody, &l)
	if err != nil {
		t.Fatal(err)
	}
	oaiBody, err := oai.EncodeResponse(irResp, codec.EncodeOptions{Losses: &l})
	if err != nil {
		t.Fatal(err)
	}

	var oaiResp struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
			FinishReason string `json:"finish_reason"`
		} `json:"choices"`
		Usage struct {
			PromptTokens     int `json:"prompt_tokens"`
			CompletionTokens int `json:"completion_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(oaiBody, &oaiResp); err != nil {
		t.Fatalf("unmarshal: %v\n%s", err, oaiBody)
	}
	if oaiResp.Choices[0].Message.Content != "The answer is 42." {
		t.Errorf("content: %q", oaiResp.Choices[0].Message.Content)
	}
	if oaiResp.Choices[0].FinishReason != "stop" {
		t.Errorf("finish: %q", oaiResp.Choices[0].FinishReason)
	}
	if oaiResp.Usage.PromptTokens != 12 || oaiResp.Usage.CompletionTokens != 6 {
		t.Errorf("usage: %+v", oaiResp.Usage)
	}

	// And back again.
	back, err := oai.DecodeResponse(oaiBody, &l)
	if err != nil {
		t.Fatal(err)
	}
	if back.Choices[0].Parts[0].Text != "The answer is 42." {
		t.Errorf("content lost on the way back: %+v", back.Choices[0].Parts)
	}
}

// TestRegistryEnumeratesFormats ensures the supported protocol set is
// inspectable, which the capability matrix and the format selector rely on.
func TestRegistryEnumeratesFormats(t *testing.T) {
	reg := registry()
	formats := reg.Formats()
	if len(formats) != 4 {
		t.Fatalf("formats: %v", formats)
	}
	caps := reg.Capabilities()
	if len(caps) != 4 {
		t.Fatalf("capabilities: %d", len(caps))
	}
	for _, c := range caps {
		if !c.Stream {
			t.Errorf("%s should support streaming", c.Format)
		}
		if !c.Tools {
			t.Errorf("%s should support tools", c.Format)
		}
		if !c.UsageInStream {
			t.Errorf("%s should report usage in stream", c.Format)
		}
	}
}

// TestAnthropicToGeminiMixing covers the third protocol pair: a client
// speaking Anthropic against a Gemini upstream.
func TestAnthropicToGeminiMixing(t *testing.T) {
	reg := registry()
	anth, _ := reg.For(ir.FormatAnthropicMessages)
	gem, _ := reg.For(ir.FormatGeminiContents)

	body := []byte(`{
	  "model":"gemini-2.5-pro",
	  "max_tokens":4096,
	  "temperature":0.5,
	  "system":"be concise",
	  "messages":[
	    {"role":"user","content":[
	      {"type":"text","text":"what is in this image?"},
	      {"type":"image","source":{"type":"base64","media_type":"image/png","data":"iVBORw0KGgo="}}
	    ]}
	  ],
	  "tools":[{"name":"lookup","description":"d","input_schema":{"type":"object"}}]
	}`)

	var losses ir.LossSet
	req, err := anth.DecodeRequest(body, nil, &losses)
	if err != nil {
		t.Fatalf("anthropic decode: %v", err)
	}
	out, err := gem.EncodeRequest(req, codec.EncodeOptions{Losses: &losses})
	if err != nil {
		t.Fatalf("gemini encode: %v", err)
	}

	var m map[string]any
	if err := json.Unmarshal(out, &m); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, out)
	}
	if _, ok := m["systemInstruction"]; !ok {
		t.Errorf("system not mapped to systemInstruction: %s", out)
	}
	// The image must survive as inlineData with its payload intact.
	if !strings.Contains(string(out), "inlineData") {
		t.Fatalf("image lost converting Anthropic -> Gemini: %s", out)
	}
	if !strings.Contains(string(out), "iVBORw0KGgo=") {
		t.Fatalf("image payload lost: %s", out)
	}
	// generationConfig must carry the translated sampling parameters.
	gc, ok := m["generationConfig"].(map[string]any)
	if !ok {
		t.Fatalf("generationConfig missing: %s", out)
	}
	if gc["maxOutputTokens"] != float64(4096) {
		t.Errorf("maxOutputTokens: %v", gc["maxOutputTokens"])
	}
	if gc["temperature"] != 0.5 {
		t.Errorf("temperature: %v", gc["temperature"])
	}
	if !strings.Contains(string(out), "functionDeclarations") {
		t.Errorf("tools not converted: %s", out)
	}
}

// TestGeminiToOpenAIStreaming pipes a Gemini upstream stream out to an OpenAI
// client, verifying the diffed deltas and usage arrive correctly.
func TestGeminiToOpenAIStreaming(t *testing.T) {
	reg := registry()
	gem, _ := reg.For(ir.FormatGeminiContents)
	oai, _ := reg.For(ir.FormatOpenAIChat)

	upstream := strings.Join([]string{
		`data: {"candidates":[{"content":{"role":"model","parts":[{"text":"Once"}]},"index":0}],"modelVersion":"gemini-2.5-pro"}`,
		``,
		`data: {"candidates":[{"content":{"role":"model","parts":[{"text":"Once upon"}]},"index":0}]}`,
		``,
		`data: {"candidates":[{"content":{"role":"model","parts":[{"text":"Once upon a time"}]},"finishReason":"STOP","index":0}],"usageMetadata":{"promptTokenCount":7,"candidatesTokenCount":4,"totalTokenCount":11,"cachedContentTokenCount":3}}`,
		``,
	}, "\n")

	frames, _ := gem.DecodeStream(strings.NewReader(upstream), &ir.LossSet{})
	var out bytes.Buffer
	if err := oai.EncodeStream(&out, frames, codec.EncodeOptions{
		Defaults: codec.Defaults{IncludeUsageToClient: true},
	}); err != nil {
		t.Fatalf("encode: %v", err)
	}
	got := out.String()

	// The accumulated Gemini payload must be diffed, so the OpenAI client sees
	// each fragment exactly once and the concatenation equals the full text.
	var sb strings.Builder
	for _, line := range strings.Split(got, "\n") {
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		payload := strings.TrimPrefix(line, "data: ")
		if payload == "[DONE]" {
			continue
		}
		var ck struct {
			Choices []struct {
				Delta struct {
					Content string `json:"content"`
				} `json:"delta"`
			} `json:"choices"`
		}
		if json.Unmarshal([]byte(payload), &ck) != nil || len(ck.Choices) == 0 {
			continue
		}
		sb.WriteString(ck.Choices[0].Delta.Content)
	}
	if sb.String() != "Once upon a time" {
		t.Fatalf("streamed text reconstructed as %q, want %q\n%s", sb.String(), "Once upon a time", got)
	}
	if !strings.Contains(got, `"prompt_tokens":7`) {
		t.Fatalf("usage not carried across protocols:\n%s", got)
	}
	if !strings.Contains(got, `"cached_tokens":3`) {
		t.Fatalf("cached tokens not carried across protocols:\n%s", got)
	}
	if !strings.Contains(got, `"finish_reason":"stop"`) {
		t.Fatalf("finish reason not converted:\n%s", got)
	}
}

// TestThreeWayMixSameIR proves one IR request can be encoded for all three
// upstream protocols, which is what makes arbitrary mixing possible.
func TestThreeWayMixSameIR(t *testing.T) {
	reg := registry()

	req := &ir.Request{
		Model:  "some-model",
		System: []ir.Part{{Kind: ir.PartText, Text: "sys"}},
		Messages: []ir.Message{
			{Role: ir.RoleUser, Parts: []ir.Part{{Kind: ir.PartText, Text: "hi"}}},
		},
		Tools: []ir.Tool{{Type: "function", Name: "f", Parameters: json.RawMessage(`{"type":"object"}`)}},
	}
	maxtok := 100
	req.Generation.MaxOutputTokens = &maxtok

	for _, format := range reg.Formats() {
		t.Run(string(format), func(t *testing.T) {
			c, _ := reg.For(format)
			var losses ir.LossSet
			out, err := c.EncodeRequest(req, codec.EncodeOptions{
				Losses:   &losses,
				Defaults: codec.Defaults{MaxOutputTokens: 8192},
			})
			if err != nil {
				t.Fatalf("encode for %s: %v", format, err)
			}
			var m map[string]any
			if err := json.Unmarshal(out, &m); err != nil {
				t.Fatalf("invalid JSON for %s: %v\n%s", format, err, out)
			}
			// Every protocol must carry the user message. Gemini puts the model
			// in the URL path rather than the body, so only the payload is
			// checked here; the model travels via the request URL instead.
			if format != ir.FormatGeminiContents && m["model"] != "some-model" {
				t.Errorf("model missing for %s: %s", format, out)
			}
			// And it must be decodable back into the IR.
			back, err := c.DecodeRequest(out, nil, &ir.LossSet{})
			if err != nil {
				t.Fatalf("re-decode for %s: %v", format, err)
			}
			if len(back.Messages) == 0 {
				t.Errorf("messages lost for %s", format)
			}
		})
	}
}

// TestInterleavedThinkingAndToolUse crosses protocols with the most complex
// stream shape: thinking, then text, then a tool call.
func TestInterleavedThinkingAndToolUse(t *testing.T) {
	reg := registry()
	anth, _ := reg.For(ir.FormatAnthropicMessages)
	oai, _ := reg.For(ir.FormatOpenAIChat)

	upstream := strings.Join([]string{
		`event: message_start`,
		`data: {"type":"message_start","message":{"id":"m","model":"c","usage":{"input_tokens":2}}}`,
		``,
		`event: content_block_start`,
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}`,
		``,
		`event: content_block_delta`,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"let me think"}}`,
		``,
		`event: content_block_delta`,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"SIG"}}`,
		``,
		`event: content_block_stop`,
		`data: {"type":"content_block_stop","index":0}`,
		``,
		`event: content_block_start`,
		`data: {"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}`,
		``,
		`event: content_block_delta`,
		`data: {"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"answer"}}`,
		``,
		`event: content_block_stop`,
		`data: {"type":"content_block_stop","index":1}`,
		``,
		`event: content_block_start`,
		`data: {"type":"content_block_start","index":2,"content_block":{"type":"tool_use","id":"tu","name":"f"}}`,
		``,
		`event: content_block_delta`,
		`data: {"type":"content_block_delta","index":2,"delta":{"type":"input_json_delta","partial_json":"{\"k\":1}"}}`,
		``,
		`event: content_block_stop`,
		`data: {"type":"content_block_stop","index":2}`,
		``,
		`event: message_delta`,
		`data: {"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":5}}`,
		``,
		`event: message_stop`,
		`data: {"type":"message_stop"}`,
		``,
	}, "\n")

	frames, _ := anth.DecodeStream(strings.NewReader(upstream), &ir.LossSet{})
	var out bytes.Buffer
	if err := oai.EncodeStream(&out, frames, codec.EncodeOptions{}); err != nil {
		t.Fatalf("encode: %v", err)
	}
	got := out.String()

	// The thinking block has no OpenAI chat wire representation; the conversion
	// must still deliver text and the tool call.
	if !strings.Contains(got, `"content":"answer"`) {
		t.Fatalf("text lost when thinking present:\n%s", got)
	}
	if !strings.Contains(got, `"name":"f"`) {
		t.Fatalf("tool call lost when thinking present:\n%s", got)
	}
	if !strings.Contains(got, `"arguments":"{\"k\":1}"`) {
		t.Fatalf("tool arguments lost:\n%s", got)
	}
}

// TestStreamTruncationPropagatesAcrossProtocols ensures a broken upstream
// stream surfaces as an error event to a client speaking another protocol,
// rather than a clean finish.
func TestStreamTruncationPropagatesAcrossProtocols(t *testing.T) {
	reg := registry()
	anth, _ := reg.For(ir.FormatAnthropicMessages)
	oai, _ := reg.For(ir.FormatOpenAIChat)

	// Ends after a partial text delta with no message_stop.
	upstream := strings.Join([]string{
		`event: message_start`,
		`data: {"type":"message_start","message":{"id":"m","model":"c","usage":{"input_tokens":1}}}`,
		``,
		`event: content_block_start`,
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		``,
		`event: content_block_delta`,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"cut off"}}`,
		``,
	}, "\n")

	frames, _ := anth.DecodeStream(strings.NewReader(upstream), &ir.LossSet{})
	var out bytes.Buffer
	err := oai.EncodeStream(&out, frames, codec.EncodeOptions{})

	if err == nil {
		t.Fatal("truncated upstream stream produced no error")
	}
	got := out.String()
	if !strings.Contains(got, `"error"`) {
		t.Fatalf("client was not told about the break:\n%s", got)
	}
	// The client must not receive a normal finish reason.
	if strings.Contains(got, `"finish_reason":"stop"`) {
		t.Fatalf("truncated stream finished normally:\n%s", got)
	}
}

var _ = io.EOF

// TestFullProtocolMatrix proves the complete 4x4 grid: every protocol can
// decode a request into the IR and every protocol can encode that IR. This is
// the structural guarantee behind arbitrary mixing.
func TestFullProtocolMatrix(t *testing.T) {
	reg := registry()
	formats := reg.Formats()
	if len(formats) != 4 {
		t.Fatalf("expected 4 protocols, got %v", formats)
	}

	// One representative request per protocol, each exercising the features
	// that protocol is best at.
	samples := map[ir.APIFormat]string{
		ir.FormatOpenAIChat: `{
		  "model":"gpt-4o","max_tokens":1024,"temperature":0.5,
		  "messages":[{"role":"system","content":"sys"},{"role":"user","content":"hi"}],
		  "tools":[{"type":"function","function":{"name":"f","parameters":{"type":"object"}}}],
		  "tool_choice":"auto","seed":1
		}`,
		ir.FormatAnthropicMessages: `{
		  "model":"claude-3-7","max_tokens":1024,"top_k":40,
		  "thinking":{"type":"enabled","budget_tokens":1024},
		  "system":[{"type":"text","text":"sys","cache_control":{"type":"ephemeral"}}],
		  "messages":[{"role":"user","content":"hi"}],
		  "tools":[{"name":"f","input_schema":{"type":"object"}}]
		}`,
		ir.FormatGeminiContents: `{
		  "systemInstruction":{"parts":[{"text":"sys"}]},
		  "contents":[{"role":"user","parts":[{"text":"hi"}]}],
		  "generationConfig":{"temperature":0.5,"topK":20,"maxOutputTokens":1024},
		  "tools":[{"functionDeclarations":[{"name":"f","parameters":{"type":"object"}}]}]
		}`,
		ir.FormatOpenAIResponses: `{
		  "model":"gpt-5","instructions":"sys","input":"hi",
		  "max_output_tokens":1024,"temperature":0.5,
		  "reasoning":{"effort":"medium"},
		  "tools":[{"type":"function","name":"f","parameters":{"type":"object"}}]
		}`,
	}

	// Every (inbound, outbound) pair must work.
	for _, in := range formats {
		body, ok := samples[in]
		if !ok {
			t.Fatalf("no sample for %s", in)
		}

		inCodec, _ := reg.For(in)
		var decodeLosses ir.LossSet
		req, err := inCodec.DecodeRequest([]byte(body), nil, &decodeLosses)
		if err != nil {
			t.Fatalf("%s decode: %v", in, err)
		}
		if len(req.Messages) == 0 {
			t.Fatalf("%s produced no messages", in)
		}

		for _, out := range formats {
			t.Run(string(in)+"->"+string(out), func(t *testing.T) {
				outCodec, _ := reg.For(out)
				var losses ir.LossSet
				encoded, err := outCodec.EncodeRequest(req, codec.EncodeOptions{
					Losses:   &losses,
					Defaults: codec.Defaults{MaxOutputTokens: 8192, Model: req.Model},
				})
				if err != nil {
					t.Fatalf("encode for %s: %v", out, err)
				}
				if !json.Valid(encoded) {
					t.Fatalf("encoded body is not valid JSON: %s", encoded)
				}
				// The output must be decodable by the target protocol.
				back, err := outCodec.DecodeRequest(encoded, nil, &ir.LossSet{})
				if err != nil {
					t.Fatalf("re-decode with %s: %v\n%s", out, err, encoded)
				}
				if len(back.Messages) == 0 {
					t.Fatalf("messages lost converting %s -> %s\n%s", in, out, encoded)
				}
				// Log the conversion cost so the matrix is visible in output.
				if n := losses.Count(); n > 0 {
					t.Logf("%s -> %s: %d loss(es): %s", in, out, n, losses.Summary())
				}
			})
		}
	}
}

// TestCodexEntryToAnthropicUpstream is a realistic mixed path: a Codex CLI
// client reaches an Anthropic upstream.
func TestCodexEntryToAnthropicUpstream(t *testing.T) {
	reg := registry()
	// Codex speaks the Responses format.
	respCodec, _ := reg.For(ir.FormatOpenAIResponses)
	anthCodec, _ := reg.For(ir.FormatAnthropicMessages)

	body := []byte(`{
	  "model":"claude-3-7-sonnet",
	  "instructions":"You are a coding assistant",
	  "input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"write a sort function"}]}],
	  "max_output_tokens":2048,
	  "reasoning":{"effort":"high"},
	  "tools":[{"type":"function","name":"run_tests","parameters":{"type":"object"}}]
	}`)

	var losses ir.LossSet
	req, err := respCodec.DecodeRequest(body, nil, &losses)
	if err != nil {
		t.Fatalf("codex decode: %v", err)
	}
	out, err := anthCodec.EncodeRequest(req, codec.EncodeOptions{
		Losses:   &losses,
		Defaults: codec.Defaults{MaxOutputTokens: 8192},
	})
	if err != nil {
		t.Fatalf("anthropic encode: %v", err)
	}

	var m struct {
		Model     string          `json:"model"`
		MaxTokens *int            `json:"max_tokens"`
		System    json.RawMessage `json:"system"`
		Messages  []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
		Thinking *struct {
			Type         string `json:"type"`
			BudgetTokens *int   `json:"budget_tokens"`
		} `json:"thinking"`
		Tools []json.RawMessage `json:"tools"`
	}
	if err := json.Unmarshal(out, &m); err != nil {
		t.Fatalf("unmarshal: %v\n%s", err, out)
	}

	if m.MaxTokens == nil || *m.MaxTokens != 2048 {
		t.Errorf("max_tokens: %v", m.MaxTokens)
	}
	if len(m.System) == 0 {
		t.Error("instructions lost")
	}
	if len(m.Messages) != 1 || m.Messages[0].Role != "user" {
		t.Errorf("messages: %+v", m.Messages)
	}
	if len(m.Tools) != 1 {
		t.Errorf("tools lost: %d", len(m.Tools))
	}
	// reasoning.effort has no Anthropic equivalent other than enabling
	// thinking, which must be reported as a downgrade rather than dropped.
	if m.Thinking == nil || m.Thinking.Type != "enabled" {
		t.Errorf("reasoning not mapped to thinking: %+v", m.Thinking)
	}
	if !losses.Has(ir.LossDowngraded, "reasoning.effort") {
		t.Errorf("reasoning.effort downgrade not recorded: %s", losses.Summary())
	}
}

// TestMatrixStreamingAllPairs verifies that a frame stream produced by any
// protocol's decoder can be encoded by any protocol's encoder.
func TestMatrixStreamingAllPairs(t *testing.T) {
	reg := registry()
	formats := reg.Formats()

	// A canonical frame sequence exercising text, tool call and usage.
	stop := ir.StopToolUse
	frames := []ir.StreamFrame{
		{Kind: ir.FrameStart, ID: "id1", Model: "m1", Created: 1700000000},
		{Kind: ir.FramePartStart, PartIndex: 0, PartKind: ir.PartText},
		{Kind: ir.FramePartDelta, PartIndex: 0, Text: "hello"},
		{Kind: ir.FramePartStop, PartIndex: 0},
		{Kind: ir.FramePartStart, PartIndex: 1, PartKind: ir.PartToolUse, ToolUse: &ir.ToolUse{ID: "c1", Name: "f"}},
		{Kind: ir.FramePartDelta, PartIndex: 1, ToolArgDelta: `{"a":1}`},
		{Kind: ir.FramePartStop, PartIndex: 1},
		{Kind: ir.FrameUsage, Usage: &ir.Usage{InputTokens: 5, OutputTokens: 3}},
		{Kind: ir.FrameFinish, Finish: &stop},
	}

	for _, out := range formats {
		t.Run(string(out), func(t *testing.T) {
			c, _ := reg.For(out)
			var buf bytes.Buffer
			err := c.EncodeStream(&buf, &sliceStream{frames: cloneFrames(frames)}, codec.EncodeOptions{
				Defaults: codec.Defaults{IncludeUsageToClient: true},
			})
			if err != nil {
				t.Fatalf("encode stream for %s: %v", out, err)
			}
			got := buf.String()
			if got == "" {
				t.Fatalf("%s produced an empty stream", out)
			}
			// The tool call name and the text must survive to every protocol.
			if !strings.Contains(got, "f") {
				t.Errorf("%s lost the tool call name:\n%s", out, got)
			}
			if !strings.Contains(got, "hello") {
				t.Errorf("%s lost the text:\n%s", out, got)
			}
		})
	}
}

func cloneFrames(in []ir.StreamFrame) []ir.StreamFrame {
	out := make([]ir.StreamFrame, len(in))
	copy(out, in)
	return out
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

// TestEmbeddingCrossProtocolMixing verifies an OpenAI-shaped embedding request
// can be encoded for Gemini and the vectors converted back. Embeddings are a
// distinct request type, so this exercises the request-type dispatch rather than
// the chat path.
func TestEmbeddingCrossProtocolMixing(t *testing.T) {
	reg := registry()
	oai, _ := reg.EmbeddingCodecFor(ir.FormatOpenAIChat)
	gem, _ := reg.EmbeddingCodecFor(ir.FormatGeminiContents)
	if oai == nil || gem == nil {
		t.Fatal("both protocols should support embeddings")
	}

	// A client sends the OpenAI shape.
	body := []byte(`{"model":"text-embedding-004","input":["alpha","beta"],"dimensions":64}`)
	var l1 ir.LossSet
	req, err := oai.DecodeEmbeddingRequest(body, &l1)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}

	// It is encoded for Gemini as a batch call.
	var l2 ir.LossSet
	encoded, err := gem.EncodeEmbeddingRequest(req, codec.EncodeOptions{Losses: &l2})
	if err != nil {
		t.Fatalf("encode for gemini: %v", err)
	}
	if !json.Valid(encoded) {
		t.Fatalf("encoded body is not JSON: %s", encoded)
	}
	if !strings.Contains(string(encoded), "batchEmbedContents") &&
		!strings.Contains(string(encoded), "requests") {
		t.Errorf("multi-input request should use the batch shape: %s", encoded)
	}
	if !strings.Contains(string(encoded), `"alpha"`) || !strings.Contains(string(encoded), `"beta"`) {
		t.Errorf("inputs lost in conversion: %s", encoded)
	}

	// The Gemini response converts back to the OpenAI list shape.
	gemResp := []byte(`{"embeddings":[{"values":[0.1,0.2]},{"values":[0.3,0.4]}],"usageMetadata":{"promptTokenCount":4}}`)
	var l3 ir.LossSet
	irResp, err := gem.DecodeEmbeddingResponse(gemResp, &l3)
	if err != nil {
		t.Fatalf("decode gemini response: %v", err)
	}
	if irResp.VectorCount() != 2 {
		t.Fatalf("vectors: %d", irResp.VectorCount())
	}

	out, err := oai.EncodeEmbeddingResponse(irResp, codec.EncodeOptions{})
	if err != nil {
		t.Fatalf("encode client response: %v", err)
	}
	var parsed struct {
		Object string `json:"object"`
		Data   []struct {
			Index     int       `json:"index"`
			Embedding []float32 `json:"embedding"`
		} `json:"data"`
		Usage struct {
			PromptTokens int `json:"prompt_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(out, &parsed); err != nil {
		t.Fatalf("client response is not the OpenAI shape: %v\n%s", err, out)
	}
	if parsed.Object != "list" || len(parsed.Data) != 2 {
		t.Fatalf("response shape: %+v", parsed)
	}
	if parsed.Data[1].Embedding[0] != 0.3 {
		t.Errorf("vector values lost: %+v", parsed.Data[1])
	}
	if parsed.Usage.PromptTokens != 4 {
		t.Errorf("usage lost: %+v", parsed.Usage)
	}
}

// TestEmbeddingFormatsExcludeResponses documents that the Responses protocol has
// no embedding surface, so a provider advertising only that protocol cannot
// serve an embedding request.
func TestEmbeddingFormatsExcludeResponses(t *testing.T) {
	reg := registry()
	if _, ok := reg.EmbeddingCodecFor(ir.FormatOpenAIResponses); ok {
		t.Error("responses has no embedding endpoint and must not claim support")
	}
	formats := reg.EmbeddingFormats()
	for _, f := range formats {
		if f == ir.FormatOpenAIResponses {
			t.Error("responses must not appear in the embedding format list")
		}
	}
	if len(formats) != 2 {
		t.Fatalf("expected two embedding-capable formats, got %v", formats)
	}
}
