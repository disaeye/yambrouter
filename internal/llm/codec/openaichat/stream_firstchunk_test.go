package openaichat

import (
	"io"
	"strings"
	"testing"

	"github.com/yambrouter/yambrouter/internal/llm/ir"
)

// decodeAllStream drains a decoded stream into a frame accumulator.
func decodeAllStream(t *testing.T, s string) *ir.Response {
	t.Helper()
	var l ir.LossSet
	fs, err := New().DecodeStream(strings.NewReader(s), &l)
	if err != nil {
		t.Fatalf("decode stream: %v", err)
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
	return acc.Result()
}

// TestFirstChunkCarriesContent guards the first-token loss.
//
// The decoder used to return its start frame the moment it saw the first SSE
// event, which meant whatever that event carried was thrown away. An upstream
// whose opening chunk already contains text — the norm for a short answer, and
// for gateways that coalesce the role marker into the first token — lost that
// text entirely. The client got a well-formed stream with the first token
// missing and no error anywhere to explain it.
func TestFirstChunkCarriesContent(t *testing.T) {
	stream := strings.Join([]string{
		`data: {"id":"c1","object":"chat.completion.chunk","created":1,"model":"gpt-4o","choices":[{"index":0,"delta":{"content":"Hello"},"finish_reason":null}]}`,
		``,
		`data: {"id":"c1","choices":[{"index":0,"delta":{"content":" world"},"finish_reason":null}]}`,
		``,
		`data: {"id":"c1","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
		``,
		`data: [DONE]`,
		``,
	}, "\n")

	r := decodeAllStream(t, stream)
	var text string
	for _, c := range r.Choices {
		for _, p := range c.Parts {
			text += p.Text
		}
	}
	if text != "Hello world" {
		t.Fatalf("text lost from the opening chunk: got %q, want %q", text, "Hello world")
	}
}

// TestFirstChunkCarriesToolCall is the same opening-chunk case for tool calls,
// where the first event carries the whole call: id, name and the first
// argument fragment.
func TestFirstChunkCarriesToolCall(t *testing.T) {
	stream := strings.Join([]string{
		`data: {"id":"c1","object":"chat.completion.chunk","created":1,"model":"gpt-4o","choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"get_weather","arguments":"{\"city\":"}}]},"finish_reason":null}]}`,
		``,
		`data: {"id":"c1","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"Paris\"}"}}]},"finish_reason":null}]}`,
		``,
		`data: {"id":"c1","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
		``,
		`data: [DONE]`,
		``,
	}, "\n")

	r := decodeAllStream(t, stream)
	if len(r.Choices) == 0 || len(r.Choices[0].Parts) == 0 {
		t.Fatalf("tool call missing from the opening chunk: %+v", r)
	}
	part := r.Choices[0].Parts[0]
	if part.ToolUse == nil {
		t.Fatalf("part is not a tool call: %+v", part)
	}
	if part.ToolUse.Name != "get_weather" {
		t.Errorf("tool name lost: got %q", part.ToolUse.Name)
	}
	if part.ToolUse.ID != "call_1" {
		t.Errorf("tool id lost: got %q", part.ToolUse.ID)
	}
	if got := string(part.ToolUse.Arguments); got != `{"city":"Paris"}` {
		t.Errorf("tool arguments lost: got %q", got)
	}
}

// TestFirstChunkCarriesReasoning is the same opening-chunk case for
// chain-of-thought fields.
func TestFirstChunkCarriesReasoning(t *testing.T) {
	stream := strings.Join([]string{
		`data: {"id":"c1","object":"chat.completion.chunk","created":1,"model":"gpt-4o","choices":[{"index":0,"delta":{"reasoning_content":"thinking"},"finish_reason":null}]}`,
		``,
		`data: {"id":"c1","choices":[{"index":0,"delta":{"content":"answer"},"finish_reason":null}]}`,
		``,
		`data: {"id":"c1","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
		``,
		`data: [DONE]`,
		``,
	}, "\n")

	r := decodeAllStream(t, stream)
	if len(r.Choices) == 0 {
		t.Fatalf("no choice decoded: %+v", r)
	}
	var reasoning, text string
	for _, p := range r.Choices[0].Parts {
		if p.Thinking != nil {
			reasoning += p.Thinking.Text
		}
		text += p.Text
	}
	if reasoning != "thinking" {
		t.Errorf("reasoning lost from the opening chunk: got %q", reasoning)
	}
	if text != "answer" {
		t.Errorf("text lost: got %q", text)
	}
}
