package anthropic

import (
	"encoding/json"
	"fmt"
	"io"

	"github.com/yambrouter/yambrouter/internal/llm/codec"
	"github.com/yambrouter/yambrouter/internal/llm/ir"
)

// ---- encode: IR frames -> Anthropic SSE ----

// streamEncoder renders IR frames as an Anthropic event stream.
//
// Part indices are tracked so interleaved text/thinking/tool_use blocks map
// onto Anthropic's index-addressed content blocks correctly. PartIndex from
// the IR is authoritative; the encoder translates it into a dense sequence of
// Anthropic indices.
type streamEncoder struct {
	w     *codec.SSEWriter
	opt   codec.EncodeOptions
	msgID string
	model string

	started    bool
	finished   bool
	nextIndex  int
	openIndex  int // currently open block index; -1 when none
	openKind   ir.PartKind
	partToIdx  map[int]int // IR PartIndex -> Anthropic block index
	usage      ir.Usage
	stopReason ir.StopReason
	// usageStartSent records how much usage was already announced in
	// message_start. Anthropic reports input tokens there, but an upstream
	// speaking another protocol reports them at the end, so a supplementary
	// usage event is needed to avoid losing them.
	usageStartSent int
}

func newStreamEncoder(w io.Writer, opt codec.EncodeOptions) *streamEncoder {
	return &streamEncoder{
		w:         codec.NewSSEWriter(w),
		opt:       opt,
		openIndex: -1,
		partToIdx: map[int]int{},
	}
}

// EncodeStream pumps frames from src into the writer.
func encodeStream(w io.Writer, src codec.FrameStream, opt codec.EncodeOptions) error {
	enc := newStreamEncoder(w, opt)
	for {
		f, err := src.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			// The upstream stream broke. Emit an error event so the client
			// does not treat the truncated response as complete.
			return enc.emitError(&ir.Error{Type: ir.ErrServer, Message: err.Error()})
		}
		if err := enc.handle(f); err != nil {
			return err
		}
	}
	return enc.finish()
}

// handle processes one frame.
func (e *streamEncoder) handle(f ir.StreamFrame) error {
	if e.finished {
		return nil
	}
	switch f.Kind {
	case ir.FrameStart:
		return e.start(f)

	case ir.FramePartStart:
		return e.partStart(f)

	case ir.FramePartDelta:
		return e.partDelta(f)

	case ir.FramePartStop:
		return e.partStop(f)

	case ir.FrameUsage:
		if f.Usage != nil {
			e.mergeUsage(*f.Usage)
		}
		return nil

	case ir.FrameFinish:
		if f.Finish != nil {
			e.stopReason = *f.Finish
		}
		return nil

	case ir.FrameError:
		return e.emitError(f.Error)

	case ir.FramePing:
		return nil
	}
	return nil
}

// start emits message_start.
func (e *streamEncoder) start(f ir.StreamFrame) error {
	if e.started {
		return nil
	}
	e.started = true
	e.msgID = orDefault(f.ID, "msg_"+fallbackID(e.opt))
	e.model = f.Model
	if e.model == "" {
		e.model = e.opt.Defaults.Model
	}
	if f.Usage != nil {
		e.mergeUsage(*f.Usage)
	}

	// Anthropic announces input tokens up front. When the upstream protocol
	// reports them later, seed them from the estimate so the initial event is
	// well-formed.
	inputTokens := e.usage.InputTokens
	if inputTokens == 0 && e.opt.Defaults.InputTokensEstimate > 0 {
		inputTokens = e.opt.Defaults.InputTokensEstimate
	}
	e.usageStartSent = inputTokens

	payload := map[string]any{
		"type": "message_start",
		"message": map[string]any{
			"id":            e.msgID,
			"type":          "message",
			"role":          "assistant",
			"model":         e.model,
			"content":       []any{},
			"stop_reason":   nil,
			"stop_sequence": nil,
			"usage": map[string]any{
				"input_tokens":                inputTokens,
				"output_tokens":               0,
				"cache_creation_input_tokens": e.usage.CacheWriteTokens,
				"cache_read_input_tokens":     e.usage.CacheReadTokens,
			},
		},
	}
	return e.writeEvent("message_start", payload)
}

// partStart opens a content block.
func (e *streamEncoder) partStart(f ir.StreamFrame) error {
	if err := e.ensureStarted(); err != nil {
		return err
	}
	// Close any block still open so blocks do not overlap.
	if err := e.partStop(ir.StreamFrame{PartIndex: e.openIndex}); err != nil {
		return err
	}

	idx := e.nextIndex
	e.nextIndex++
	e.partToIdx[f.PartIndex] = idx
	e.openIndex = idx
	e.openKind = f.PartKind

	block := map[string]any{"type": "text", "text": ""}
	switch f.PartKind {
	case ir.PartToolUse:
		name := ""
		id := ""
		if f.ToolUse != nil {
			id = f.ToolUse.ID
			name = f.ToolUse.Name
		}
		block = map[string]any{"type": "tool_use", "id": id, "name": name, "input": map[string]any{}}
	case ir.PartThinking:
		block = map[string]any{"type": "thinking", "thinking": ""}
	case ir.PartText:
		block = map[string]any{"type": "text", "text": ""}
	case ir.PartUnknown:
		// Preserve unknown parts verbatim when they parse as a block.
		var raw map[string]any
		if len(f.Text) > 0 && json.Unmarshal([]byte(f.Text), &raw) == nil {
			block = raw
		}
	}

	return e.writeEvent("content_block_start", map[string]any{
		"type":          "content_block_start",
		"index":         idx,
		"content_block": block,
	})
}

// partDelta emits a delta for the open block.
func (e *streamEncoder) partDelta(f ir.StreamFrame) error {
	if err := e.ensureStarted(); err != nil {
		return err
	}
	idx, ok := e.partToIdx[f.PartIndex]
	if !ok {
		// A delta arrived for a part that was never announced. Anthropic's
		// text deltas would otherwise be lost on lenient upstreams, so open a
		// text block on the fly.
		if err := e.partStart(ir.StreamFrame{PartIndex: f.PartIndex, PartKind: ir.PartText}); err != nil {
			return err
		}
		idx = e.partToIdx[f.PartIndex]
	}

	var delta map[string]any
	switch {
	case f.ToolArgDelta != "":
		delta = map[string]any{"type": "input_json_delta", "partial_json": f.ToolArgDelta}
	case f.ThinkingSig != "" && f.Text == "":
		delta = map[string]any{"type": "signature_delta", "signature": f.ThinkingSig}
	case e.openKind == ir.PartThinking:
		delta = map[string]any{"type": "thinking_delta", "thinking": f.Text}
	default:
		delta = map[string]any{"type": "text_delta", "text": f.Text}
	}

	return e.writeEvent("content_block_delta", map[string]any{
		"type":  "content_block_delta",
		"index": idx,
		"delta": delta,
	})
}

// partStop closes the open block.
func (e *streamEncoder) partStop(f ir.StreamFrame) error {
	if e.openIndex < 0 {
		return nil
	}
	idx := e.openIndex
	e.openIndex = -1
	return e.writeEvent("content_block_stop", map[string]any{
		"type":  "content_block_stop",
		"index": idx,
	})
}

// finish closes any open block and emits message_delta plus message_stop.
func (e *streamEncoder) finish() error {
	if e.finished {
		return nil
	}
	if err := e.ensureStarted(); err != nil {
		return err
	}
	if err := e.partStop(ir.StreamFrame{}); err != nil {
		return err
	}
	e.finished = true

	stop := e.stopReason
	if stop == "" {
		stop = ir.StopEndTurn
	}
	if err := e.writeEvent("message_delta", map[string]any{
		"type":  "message_delta",
		"delta": map[string]any{"stop_reason": encodeStopReason(stop), "stop_sequence": nil},
		"usage": map[string]any{"output_tokens": e.usage.OutputTokens},
	}); err != nil {
		return err
	}

	// If input tokens arrived after message_start was already emitted (which
	// happens whenever the upstream speaks another protocol and reports usage
	// at the end), the client would otherwise never see them. Emit a final
	// usage event carrying the full accounting so nothing is lost.
	if e.usage.InputTokens > e.usageStartSent || e.usageStartSent == 0 ||
		e.usage.CacheReadTokens > 0 || e.usage.CacheWriteTokens > 0 {
		if e.usage.InputTokens > 0 {
			if err := e.writeEvent("message_delta", map[string]any{
				"type":  "message_delta",
				"delta": map[string]any{"stop_reason": nil, "stop_sequence": nil},
				"usage": map[string]any{
					"input_tokens":                e.usage.InputTokens,
					"output_tokens":               e.usage.OutputTokens,
					"cache_read_input_tokens":     e.usage.CacheReadTokens,
					"cache_creation_input_tokens": e.usage.CacheWriteTokens,
				},
			}); err != nil {
				return err
			}
		}
	}
	return e.writeEvent("message_stop", map[string]any{"type": "message_stop"})
}

// emitError writes an error event and terminates the stream.
func (e *streamEncoder) emitError(err *ir.Error) error {
	if e.finished {
		return nil
	}
	e.finished = true
	if err == nil {
		err = &ir.Error{Type: ir.ErrServer, Message: "upstream error"}
	}
	return e.writeEvent("error", map[string]any{
		"type":  "error",
		"error": map[string]any{"type": anthropicVendorType(err.Type), "message": err.Message},
	})
}

// ensureStarted emits message_start when the upstream skipped it.
func (e *streamEncoder) ensureStarted() error {
	if e.started {
		return nil
	}
	return e.start(ir.StreamFrame{})
}

func (e *streamEncoder) mergeUsage(u ir.Usage) {
	if u.InputTokens != 0 {
		e.usage.InputTokens = u.InputTokens
	}
	if u.OutputTokens != 0 {
		e.usage.OutputTokens = u.OutputTokens
	}
	if u.CacheReadTokens != 0 {
		e.usage.CacheReadTokens = u.CacheReadTokens
	}
	if u.CacheWriteTokens != 0 {
		e.usage.CacheWriteTokens = u.CacheWriteTokens
	}
}

func (e *streamEncoder) writeEvent(name string, payload any) error {
	b, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("anthropic: marshal %s: %w", name, err)
	}
	return e.w.WriteEvent(name, string(b))
}
