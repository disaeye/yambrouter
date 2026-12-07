package ir

import (
	"encoding/json"
	"fmt"
)

// FrameKind identifies the kind of a stream frame. Streaming is first-class:
// a uniform frame model lets an inbound stream pass frames through to an
// outbound stream without a full round-trip.
type FrameKind string

const (
	FrameStart     FrameKind = "start"      // message begins (carries ID/Model/Created)
	FramePartStart FrameKind = "part_start" // a Part begins (carries PartKind + PartIndex)
	FramePartDelta FrameKind = "part_delta" // content delta for the currently-open Part
	FramePartStop  FrameKind = "part_stop"  // Part ends
	FrameUsage     FrameKind = "usage"      // token usage
	FrameFinish    FrameKind = "finish"     // stop reason
	FrameError     FrameKind = "error"
	FramePing      FrameKind = "ping" // keepalive / no-op
)

// StreamFrame is the smallest unit of the streaming IR.
type StreamFrame struct {
	Kind      FrameKind `json:"kind"`
	Choice    int       `json:"choice,omitempty"`     // candidate index (usually 0)
	PartIndex int       `json:"part_index,omitempty"` // Part position within the message
	PartKind  PartKind  `json:"part_kind,omitempty"`  // valid on FramePartStart

	// Payloads (taken per Kind)
	ID           string      `json:"id,omitempty"`
	Model        string      `json:"model,omitempty"`
	Created      int64       `json:"created,omitempty"`
	Text         string      `json:"text,omitempty"`           // FramePartDelta (text/thinking)
	ToolUse      *ToolUse    `json:"tool_use,omitempty"`       // FramePartStart (tool_use)
	ToolArgDelta string      `json:"tool_arg_delta,omitempty"` // FramePartDelta (tool argument JSON fragment)
	ThinkingSig  string      `json:"thinking_sig,omitempty"`   // FramePartDelta (thinking signature delta)
	Usage        *Usage      `json:"usage,omitempty"`          // FrameUsage
	Finish       *StopReason `json:"finish,omitempty"`         // FrameFinish
	Error        *Error      `json:"error,omitempty"`          // FrameError

	Extra map[string]json.RawMessage `json:"extra,omitempty"`
}

// FrameAccumulator reduces a sequence of frames into a complete Response.
// It is used for non-stream fallbacks and stream aggregation.
type FrameAccumulator struct {
	resp     *Response
	started  bool
	openPart map[int]struct{}
}

// NewFrameAccumulator creates an accumulator seeded with an empty response.
func NewFrameAccumulator() *FrameAccumulator {
	return &FrameAccumulator{
		resp:     &Response{Choices: []Choice{}},
		openPart: map[int]struct{}{},
	}
}

// Add folds one frame into the accumulator. It is tolerant of malformed or
// partial streams: out-of-order or missing part markers are recovered by
// auto-opening parts, so a truncated stream still yields a best-effort
// response.
func (a *FrameAccumulator) Add(f StreamFrame) {
	if a.resp == nil {
		a.resp = &Response{Choices: []Choice{}}
	}
	if f.Kind == FrameError {
		a.resp.Error = f.Error
		return
	}

	switch f.Kind {
	case FrameStart:
		a.started = true
		a.resp.ID = f.ID
		a.resp.Model = f.Model
		a.resp.Created = f.Created
		a.ensureChoice(f.Choice)

	case FramePartStart:
		a.ensureChoice(f.Choice)
		a.openPart[f.PartIndex] = struct{}{}
		a.appendPart(f.Choice, f)

	case FramePartDelta:
		a.ensureChoice(f.Choice)
		a.applyDelta(f.Choice, f)

	case FramePartStop:
		delete(a.openPart, f.PartIndex)

	case FrameUsage:
		if f.Usage != nil {
			mergeUsage(&a.resp.Usage, f.Usage)
		}

	case FrameFinish:
		a.ensureChoice(f.Choice)
		if f.Finish != nil {
			c := a.choicePtr(f.Choice)
			if c != nil {
				c.StopReason = *f.Finish
			}
		}
		if f.Usage != nil {
			mergeUsage(&a.resp.Usage, f.Usage)
		}
		// Some protocols deliver usage in a trailing chunk after the finish
		// frame (OpenAI sends finish_reason first, then a usage-only chunk), so
		// the accumulator keeps accepting frames until the stream ends.

	case FramePing:
		// no-op
	}
}

// Result returns the accumulated response. It is safe to call at any time;
// a partial stream yields a partial response.
func (a *FrameAccumulator) Result() *Response {
	if a.resp == nil {
		return &Response{Choices: []Choice{}}
	}
	return a.resp
}

// mergeUsage folds a partial usage report into dst. Protocols commonly split
// usage across several events (Anthropic sends input tokens at message start
// and output tokens at message delta), so only non-zero incoming fields
// overwrite the accumulated values.
func mergeUsage(dst *Usage, src *Usage) {
	if dst == nil || src == nil {
		return
	}
	if src.InputTokens != 0 {
		dst.InputTokens = src.InputTokens
	}
	if src.OutputTokens != 0 {
		dst.OutputTokens = src.OutputTokens
	}
	if src.CacheReadTokens != 0 {
		dst.CacheReadTokens = src.CacheReadTokens
	}
	if src.CacheWriteTokens != 0 {
		dst.CacheWriteTokens = src.CacheWriteTokens
	}
	if src.ReasoningTokens != 0 {
		dst.ReasoningTokens = src.ReasoningTokens
	}
	if src.TotalTokens != 0 {
		dst.TotalTokens = src.TotalTokens
	}
	if len(src.Extra) > 0 {
		if dst.Extra == nil {
			dst.Extra = map[string]int64{}
		}
		for k, v := range src.Extra {
			if v != 0 {
				dst.Extra[k] = v
			}
		}
	}
}

// FrameAccumulator methods continue below.

func (a *FrameAccumulator) ensureChoice(idx int) {
	for len(a.resp.Choices) <= idx {
		a.resp.Choices = append(a.resp.Choices, Choice{Index: len(a.resp.Choices)})
	}
}

func (a *FrameAccumulator) choicePtr(idx int) *Choice {
	if idx < 0 || idx >= len(a.resp.Choices) {
		return nil
	}
	return &a.resp.Choices[idx]
}

func (a *FrameAccumulator) appendPart(choice int, f StreamFrame) {
	c := a.choicePtr(choice)
	if c == nil {
		return
	}
	p := Part{Kind: f.PartKind}
	switch f.PartKind {
	case PartToolUse:
		if f.ToolUse != nil {
			cp := *f.ToolUse
			p.ToolUse = &cp
		}
	case PartThinking:
		p.Thinking = &Thinking{}
	case PartText:
		// empty text part
	}
	c.Parts = append(c.Parts, p)
}

func (a *FrameAccumulator) applyDelta(choice int, f StreamFrame) {
	c := a.choicePtr(choice)
	if c == nil {
		return
	}
	if len(c.Parts) == 0 {
		// auto-open a text part for malformed streams
		c.Parts = append(c.Parts, Part{Kind: PartText})
	}
	// Apply the delta to the last open part, or the last part.
	p := &c.Parts[len(c.Parts)-1]
	switch p.Kind {
	case PartText:
		p.Text += f.Text
	case PartThinking:
		if p.Thinking == nil {
			p.Thinking = &Thinking{}
		}
		p.Thinking.Text += f.Text
		p.Thinking.Signature += f.ThinkingSig
	case PartToolUse:
		if p.ToolUse == nil {
			p.ToolUse = &ToolUse{}
		}
		p.ToolUse.Arguments = append(p.ToolUse.Arguments, []byte(f.ToolArgDelta)...)
	}
}

// String renders a compact debug summary of a frame.
func (f StreamFrame) String() string {
	switch f.Kind {
	case FrameStart:
		return fmt.Sprintf("start(id=%s,model=%s)", f.ID, f.Model)
	case FramePartStart:
		return fmt.Sprintf("part_start(kind=%s,idx=%d)", f.PartKind, f.PartIndex)
	case FramePartDelta:
		if f.ToolArgDelta != "" {
			return fmt.Sprintf("part_delta(toolarg=%q)", f.ToolArgDelta)
		}
		return fmt.Sprintf("part_delta(text=%q)", f.Text)
	case FrameUsage:
		return "usage"
	case FrameFinish:
		if f.Finish != nil {
			return fmt.Sprintf("finish(%s)", *f.Finish)
		}
		return "finish"
	case FrameError:
		if f.Error != nil {
			return fmt.Sprintf("error(%s)", f.Error.Message)
		}
		return "error"
	default:
		return string(f.Kind)
	}
}
