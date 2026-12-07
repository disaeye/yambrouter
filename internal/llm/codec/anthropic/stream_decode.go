package anthropic

import (
	"encoding/json"
	"io"

	"github.com/yambrouter/yambrouter/internal/llm/codec"
	"github.com/yambrouter/yambrouter/internal/llm/ir"
)

// ---- decode: Anthropic SSE -> IR frames ----

// streamDecoder turns an upstream Anthropic SSE stream into IR frames.
type streamDecoder struct {
	r       *codec.SSEReader
	losses  *ir.LossSet
	done    bool
	started bool
	// pending buffers the usage reported at message_start so input tokens are
	// not lost when the terminal message_delta only carries output tokens.
	pending *ir.Usage
	// queue holds frames produced by one event that carries more than one
	// piece of information (message_delta conveys both usage and stop reason).
	queue []ir.StreamFrame
}

// decodeStream wraps an upstream SSE body.
func decodeStream(r io.Reader, losses *ir.LossSet) codec.FrameStream {
	return &streamDecoder{r: codec.NewSSEReader(r), losses: losses}
}

// Next returns the next IR frame. It surfaces ErrStreamTruncated when the
// upstream stream breaks, so a truncated response is never mistaken for a
// clean completion.
func (d *streamDecoder) Next() (ir.StreamFrame, error) {
	for {
		if len(d.queue) > 0 {
			f := d.queue[0]
			d.queue = d.queue[1:]
			return f, nil
		}
		if d.done {
			return ir.StreamFrame{}, io.EOF
		}
		ev, err := d.r.Next()
		if err == io.EOF {
			// The stream ended without message_stop.
			d.done = true
			if d.started {
				return ir.StreamFrame{}, codec.ErrStreamTruncated
			}
			return ir.StreamFrame{}, io.EOF
		}
		if err != nil {
			d.done = true
			return ir.StreamFrame{}, err
		}
		if ev.Data == "" {
			continue
		}

		var e streamEvent
		if err := json.Unmarshal([]byte(ev.Data), &e); err != nil {
			// A malformed event is skipped rather than aborting the stream;
			// the payload may be a vendor extension.
			continue
		}

		switch e.Type {
		case "message_start":
			var m streamMessage
			if err := json.Unmarshal(e.Message, &m); err != nil {
				continue
			}
			d.started = true
			u := decodeUsage(m.Usage)
			u.TotalTokens = 0
			d.pending = &u
			return ir.StreamFrame{
				Kind:    ir.FrameStart,
				ID:      m.ID,
				Model:   m.Model,
				Created: 0,
				Usage:   &u,
			}, nil

		case "content_block_start":
			var b block
			if err := json.Unmarshal(e.ContentBlock, &b); err != nil {
				continue
			}
			switch b.Type {
			case "tool_use":
				return ir.StreamFrame{
					Kind:      ir.FramePartStart,
					PartIndex: e.Index,
					PartKind:  ir.PartToolUse,
					ToolUse:   &ir.ToolUse{ID: b.ID, Name: b.Name},
				}, nil
			case "thinking", "redacted_thinking":
				return ir.StreamFrame{
					Kind:      ir.FramePartStart,
					PartIndex: e.Index,
					PartKind:  ir.PartThinking,
					Text:      b.Thinking,
				}, nil
			case "text":
				// Anthropic announces the text block with empty content; the
				// text arrives as deltas.
				return ir.StreamFrame{
					Kind:      ir.FramePartStart,
					PartIndex: e.Index,
					PartKind:  ir.PartText,
				}, nil
			default:
				return ir.StreamFrame{
					Kind:      ir.FramePartStart,
					PartIndex: e.Index,
					PartKind:  ir.PartUnknown,
					Text:      string(mustRaw(b)),
				}, nil
			}

		case "content_block_delta":
			var dl streamDelta
			if err := json.Unmarshal(e.Delta, &dl); err != nil {
				continue
			}
			// Some gateways omit delta.type and rely on which field is
			// populated. Real Anthropic always sends it, but being lenient
			// costs nothing and prevents silently dropping the text.
			if dl.Type == "" {
				switch {
				case dl.Text != "":
					dl.Type = "text_delta"
				case dl.PartialJSON != "":
					dl.Type = "input_json_delta"
				case dl.Thinking != "":
					dl.Type = "thinking_delta"
				case dl.Signature != "":
					dl.Type = "signature_delta"
				}
			}
			switch dl.Type {
			case "text_delta":
				return ir.StreamFrame{
					Kind:      ir.FramePartDelta,
					PartIndex: e.Index,
					Text:      dl.Text,
				}, nil
			case "thinking_delta":
				return ir.StreamFrame{
					Kind:      ir.FramePartDelta,
					PartIndex: e.Index,
					Text:      dl.Thinking,
				}, nil
			case "signature_delta":
				return ir.StreamFrame{
					Kind:        ir.FramePartDelta,
					PartIndex:   e.Index,
					ThinkingSig: dl.Signature,
				}, nil
			case "input_json_delta":
				return ir.StreamFrame{
					Kind:         ir.FramePartDelta,
					PartIndex:    e.Index,
					ToolArgDelta: dl.PartialJSON,
				}, nil
			default:
				continue
			}

		case "content_block_stop":
			return ir.StreamFrame{Kind: ir.FramePartStop, PartIndex: e.Index}, nil

		case "message_delta":
			var dl streamDelta
			_ = json.Unmarshal(e.Delta, &dl)

			// message_delta can carry usage, stop reason, or both. Queue every
			// piece so neither is dropped.
			if e.Usage != nil {
				u := decodeUsage(*e.Usage)
				// Carry input tokens forward from message_start; the terminal
				// usage only reports output tokens.
				if d.pending != nil {
					if u.InputTokens == 0 {
						u.InputTokens = d.pending.InputTokens
					}
					if u.CacheReadTokens == 0 {
						u.CacheReadTokens = d.pending.CacheReadTokens
					}
					if u.CacheWriteTokens == 0 {
						u.CacheWriteTokens = d.pending.CacheWriteTokens
					}
				}
				d.queue = append(d.queue, ir.StreamFrame{Kind: ir.FrameUsage, Usage: &u})
			}
			if dl.StopReason != "" {
				sr := decodeStopReason(dl.StopReason)
				d.queue = append(d.queue, ir.StreamFrame{Kind: ir.FrameFinish, Finish: &sr})
			}
			continue

		case "message_stop":
			d.done = true
			return ir.StreamFrame{}, io.EOF

		case "ping":
			return ir.StreamFrame{Kind: ir.FramePing}, nil

		case "error":
			d.done = true
			return ir.StreamFrame{Kind: ir.FrameError, Error: &ir.Error{
				Type:    ir.ErrServer,
				Message: errorMessage(e),
				Raw:     json.RawMessage(ev.Data),
			}}, nil

		default:
			continue
		}
	}
}

// Close releases the decoder. The underlying reader is owned by the caller.
func (d *streamDecoder) Close() error { return nil }

func errorMessage(e streamEvent) string {
	if e.Error != nil && e.Error.Message != "" {
		return e.Error.Message
	}
	return "upstream stream error"
}
