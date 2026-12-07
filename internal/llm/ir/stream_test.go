package ir

import "testing"

// TestFrameAccumulatorTextStream reduces a simple text stream into a response.
func TestFrameAccumulatorTextStream(t *testing.T) {
	a := NewFrameAccumulator()
	a.Add(StreamFrame{Kind: FrameStart, ID: "msg_1", Model: "claude-3-7", Created: 1700000000})
	a.Add(StreamFrame{Kind: FramePartStart, PartIndex: 0, PartKind: PartText})
	a.Add(StreamFrame{Kind: FramePartDelta, PartIndex: 0, Text: "Hello"})
	a.Add(StreamFrame{Kind: FramePartDelta, PartIndex: 0, Text: ", world"})
	a.Add(StreamFrame{Kind: FramePartStop, PartIndex: 0})
	a.Add(StreamFrame{Kind: FrameUsage, Usage: &Usage{InputTokens: 3, OutputTokens: 2}})
	stop := StopEndTurn
	a.Add(StreamFrame{Kind: FrameFinish, Finish: &stop})

	r := a.Result()
	if r.ID != "msg_1" || r.Model != "claude-3-7" || r.Created != 1700000000 {
		t.Fatalf("bad start fields: %+v", r)
	}
	if len(r.Choices) != 1 || len(r.Choices[0].Parts) != 1 {
		t.Fatalf("bad parts: %+v", r.Choices)
	}
	if r.Choices[0].Parts[0].Text != "Hello, world" {
		t.Fatalf("text = %q", r.Choices[0].Parts[0].Text)
	}
	if r.Usage.InputTokens != 3 || r.Usage.OutputTokens != 2 {
		t.Fatalf("usage = %+v", r.Usage)
	}
	if r.Choices[0].StopReason != StopEndTurn {
		t.Fatalf("stop = %v", r.Choices[0].StopReason)
	}
}

// TestFrameAccumulatorInterleavedTools proves interleaved text + tool_use with
// correct PartIndex rebuilds the right structure (this is the bug class that
// hardcoded index 0 used to corrupt).
func TestFrameAccumulatorInterleavedTools(t *testing.T) {
	a := NewFrameAccumulator()
	a.Add(StreamFrame{Kind: FrameStart, ID: "m", Model: "m"})
	// text part 0
	a.Add(StreamFrame{Kind: FramePartStart, PartIndex: 0, PartKind: PartText})
	a.Add(StreamFrame{Kind: FramePartDelta, PartIndex: 0, Text: "Let me "})
	// tool_use part 1
	a.Add(StreamFrame{Kind: FramePartStart, PartIndex: 1, PartKind: PartToolUse, ToolUse: &ToolUse{ID: "call_1", Name: "get_weather"}})
	a.Add(StreamFrame{Kind: FramePartDelta, PartIndex: 1, ToolArgDelta: `{"city":`})
	a.Add(StreamFrame{Kind: FramePartDelta, PartIndex: 1, ToolArgDelta: `"NYC"}`})
	a.Add(StreamFrame{Kind: FramePartStop, PartIndex: 1})
	// tool_use part 2 (parallel)
	a.Add(StreamFrame{Kind: FramePartStart, PartIndex: 2, PartKind: PartToolUse, ToolUse: &ToolUse{ID: "call_2", Name: "get_time"}})
	a.Add(StreamFrame{Kind: FramePartDelta, PartIndex: 2, ToolArgDelta: `{"tz":"EST"}`})
	a.Add(StreamFrame{Kind: FramePartStop, PartIndex: 2})
	stop := StopToolUse
	a.Add(StreamFrame{Kind: FrameFinish, Finish: &stop})

	r := a.Result()
	parts := r.Choices[0].Parts
	if len(parts) != 3 {
		t.Fatalf("want 3 parts, got %d: %+v", len(parts), parts)
	}
	if parts[0].Kind != PartText || parts[0].Text != "Let me " {
		t.Fatalf("part0 = %+v", parts[0])
	}
	if parts[1].Kind != PartToolUse || parts[1].ToolUse.Name != "get_weather" {
		t.Fatalf("part1 = %+v", parts[1])
	}
	if string(parts[1].ToolUse.Arguments) != `{"city":"NYC"}` {
		t.Fatalf("part1 args = %q", parts[1].ToolUse.Arguments)
	}
	if parts[2].Kind != PartToolUse || parts[2].ToolUse.Name != "get_time" {
		t.Fatalf("part2 = %+v", parts[2])
	}
	if string(parts[2].ToolUse.Arguments) != `{"tz":"EST"}` {
		t.Fatalf("part2 args = %q", parts[2].ToolUse.Arguments)
	}
	if r.Choices[0].StopReason != StopToolUse {
		t.Fatalf("stop = %v", r.Choices[0].StopReason)
	}
}

// TestFrameAccumulatorThinking carries thinking text and signature.
func TestFrameAccumulatorThinking(t *testing.T) {
	a := NewFrameAccumulator()
	a.Add(StreamFrame{Kind: FrameStart, ID: "m", Model: "claude-3-7"})
	a.Add(StreamFrame{Kind: FramePartStart, PartIndex: 0, PartKind: PartThinking})
	a.Add(StreamFrame{Kind: FramePartDelta, PartIndex: 0, Text: "thinking...", ThinkingSig: "sig_part1"})
	a.Add(StreamFrame{Kind: FramePartDelta, PartIndex: 0, Text: " more", ThinkingSig: "+sig_part2"})
	a.Add(StreamFrame{Kind: FramePartStop, PartIndex: 0})

	r := a.Result()
	th := r.Choices[0].Parts[0].Thinking
	if th == nil {
		t.Fatal("thinking part missing")
	}
	if th.Text != "thinking... more" {
		t.Fatalf("thinking text = %q", th.Text)
	}
	if th.Signature != "sig_part1+sig_part2" {
		t.Fatalf("signature = %q", th.Signature)
	}
}

// TestFrameAccumulatorMalformed recovers from a delta with no preceding part.
func TestFrameAccumulatorMalformed(t *testing.T) {
	a := NewFrameAccumulator()
	a.Add(StreamFrame{Kind: FramePartDelta, Text: "orphan text"})
	r := a.Result()
	if len(r.Choices) == 0 || len(r.Choices[0].Parts) == 0 {
		t.Fatal("should auto-open a text part")
	}
	if r.Choices[0].Parts[0].Text != "orphan text" {
		t.Fatalf("text = %q", r.Choices[0].Parts[0].Text)
	}
}

// TestFrameAccumulatorError surfaces an error frame.
func TestFrameAccumulatorError(t *testing.T) {
	a := NewFrameAccumulator()
	a.Add(StreamFrame{Kind: FrameStart, ID: "m"})
	a.Add(StreamFrame{Kind: FramePartStart, PartKind: PartText})
	a.Add(StreamFrame{Kind: FrameError, Error: &Error{Type: ErrServer, Message: "boom"}})
	r := a.Result()
	if r.Error == nil || r.Error.Type != ErrServer {
		t.Fatalf("error = %+v", r.Error)
	}
}

// TestFrameString renders debug summaries.
func TestFrameString(t *testing.T) {
	f := StreamFrame{Kind: FramePartDelta, Text: "hi"}
	if f.String() == "" {
		t.Fatal("empty string")
	}
	stop := StopMaxTokens
	f2 := StreamFrame{Kind: FrameFinish, Finish: &stop}
	if f2.String() != "finish(max_tokens)" {
		t.Fatalf("got %q", f2.String())
	}
}
