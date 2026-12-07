package openaichat

import (
	"encoding/json"
	"fmt"
	"io"
	"time"

	"github.com/yambrouter/yambrouter/internal/llm/codec"
	"github.com/yambrouter/yambrouter/internal/llm/ir"
)

func nowUnix() int64 { return time.Now().Unix() }

// ---- decode: OpenAI SSE -> IR frames ----

// streamDecoder converts an OpenAI chat SSE stream into IR frames.
type streamDecoder struct {
	r      *codec.SSEReader
	losses *ir.LossSet
	done   bool
	// sawDone tracks the [DONE] sentinel so a stream that ends without it can
	// be reported as truncated rather than complete.
	sawDone bool
	started bool
	// toolIndexes maps the vendor's tool_call index onto a dense IR part
	// index. Vendors reuse index 0 for every parallel call, so the vendor
	// index alone is not enough to keep parts apart.
	toolIndexes map[int]int
	nextPart    int
	// contentPart is the IR part index currently receiving text.
	contentPart int
	contentOpen bool
	// thinkingPart is the IR part index receiving chain-of-thought text.
	thinkingPart int
	// queue holds frames produced alongside the returned one.
	queue []ir.StreamFrame
	// pending is a chunk whose start frame has been returned but whose payload
	// has not been decoded yet.
	pending *chunk
}

func decodeStream(r io.Reader, losses *ir.LossSet) codec.FrameStream {
	return &streamDecoder{
		r:            codec.NewSSEReader(r),
		losses:       losses,
		toolIndexes:  map[int]int{},
		thinkingPart: -1,
	}
}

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
		if d.pending != nil {
			ck := *d.pending
			d.pending = nil
			if f, err := d.decodeChunk(ck); err != nil {
				return ir.StreamFrame{}, err
			} else if f != nil {
				return *f, nil
			}
			continue
		}

		ev, err := d.r.Next()
		if err == io.EOF {
			d.done = true
			// Without [DONE] the stream was cut short.
			if d.started && !d.sawDone {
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
		if ev.Data == codec.DoneData {
			d.sawDone = true
			d.done = true
			return ir.StreamFrame{}, io.EOF
		}

		var ck chunk
		if err := json.Unmarshal([]byte(ev.Data), &ck); err != nil {
			// Skip unparseable payloads (vendor keepalives).
			continue
		}

		if ck.Error != nil {
			d.done = true
			return ir.StreamFrame{
				Kind: ir.FrameError,
				Error: &ir.Error{
					Type:    ir.ErrServer,
					Message: ck.Error.Message,
					Code:    ck.Error.Code,
				},
			}, nil
		}

		// The usage-only chunk arrives last with an empty choices array.
		if ck.Usage != nil {
			u := decodeUsage(ck.Usage, usageFields([]byte(ev.Data)))
			return ir.StreamFrame{Kind: ir.FrameUsage, Usage: &u}, nil
		}

		if len(ck.Choices) == 0 {
			continue
		}

		if !d.started {
			d.started = true
			// The opening chunk is not guaranteed to be a bare role marker:
			// plenty of upstreams put text, chain-of-thought or the whole first
			// tool call in it. It is held back so the start frame can be
			// returned first and the chunk decoded on the next pull, rather
			// than dropping whatever the first chunk carried.
			held := ck
			d.pending = &held
			return ir.StreamFrame{
				Kind:    ir.FrameStart,
				ID:      ck.ID,
				Model:   ck.Model,
				Created: ck.Created,
			}, nil
		}

		if f, err := d.decodeChunk(ck); err != nil {
			return ir.StreamFrame{}, err
		} else if f != nil {
			return *f, nil
		}
	}
}

// decodeChunk turns one upstream chunk into the next IR frame. A nil frame
// with a nil error means the chunk carried nothing to emit, and the caller
// should read the next event.
func (d *streamDecoder) decodeChunk(ck chunk) (*ir.StreamFrame, error) {
	ch := ck.Choices[0]

	// Text delta, including vendor chain-of-thought fields.
	if ch.Delta.ReasoningContent != nil && *ch.Delta.ReasoningContent != "" {
		f := d.thinkingFrame(*ch.Delta.ReasoningContent)
		return &f, nil
	}
	if ch.Delta.Reasoning != nil && *ch.Delta.Reasoning != "" {
		f := d.thinkingFrame(*ch.Delta.Reasoning)
		return &f, nil
	}
	if ch.Delta.Content != nil && *ch.Delta.Content != "" {
		frames := []ir.StreamFrame{}
		if d.contentOpen && d.contentPart != d.nextPart-1 {
			// Text resumed after tools: open a fresh text part.
			d.contentOpen = false
		}
		if !d.contentOpen {
			d.contentOpen = true
			d.contentPart = d.nextPart
			d.nextPart++
			frames = append(frames, ir.StreamFrame{
				Kind:      ir.FramePartStart,
				PartIndex: d.contentPart,
				PartKind:  ir.PartText,
			})
		}
		frames = append(frames, ir.StreamFrame{
			Kind:      ir.FramePartDelta,
			PartIndex: d.contentPart,
			Text:      *ch.Delta.Content,
		})
		// Return the first frame; queue the delta via a small buffer.
		d.queue = append(d.queue, frames[1:]...)
		return &frames[0], nil
	}

	// Tool call deltas.
	for _, tc := range ch.Delta.ToolCalls {
		vendorIdx := 0
		if tc.Index != nil {
			vendorIdx = *tc.Index
		}
		partIdx, known := d.toolIndexes[vendorIdx]
		if !known {
			// Close any open text block first so ordering is preserved.
			var pre []ir.StreamFrame
			if d.contentOpen {
				pre = append(pre, ir.StreamFrame{Kind: ir.FramePartStop, PartIndex: d.contentPart})
				d.contentOpen = false
			}
			partIdx = d.nextPart
			d.nextPart++
			d.toolIndexes[vendorIdx] = partIdx
			pre = append(pre, ir.StreamFrame{
				Kind:      ir.FramePartStart,
				PartIndex: partIdx,
				PartKind:  ir.PartToolUse,
				ToolUse:   &ir.ToolUse{ID: tc.ID, Name: tc.Function.Name},
			})
			// The argument fragment (if any) follows the start frame.
			if tc.Function.Arguments != "" {
				d.queue = append(d.queue, ir.StreamFrame{
					Kind:         ir.FramePartDelta,
					PartIndex:    partIdx,
					ToolArgDelta: tc.Function.Arguments,
				})
			}
			d.queue = append(d.queue, pre[1:]...)
			return &pre[0], nil
		}
		if tc.Function.Arguments != "" {
			return &ir.StreamFrame{
				Kind:         ir.FramePartDelta,
				PartIndex:    partIdx,
				ToolArgDelta: tc.Function.Arguments,
			}, nil
		}
		if tc.ID != "" || tc.Function.Name != "" {
			// Late metadata for an already-open call.
			return &ir.StreamFrame{
				Kind:      ir.FramePartStart,
				PartIndex: partIdx,
				PartKind:  ir.PartToolUse,
				ToolUse:   &ir.ToolUse{ID: tc.ID, Name: tc.Function.Name},
			}, nil
		}
	}

	if ch.Delta.Refusal != nil && *ch.Delta.Refusal != "" {
		f := d.thinkingFrame(*ch.Delta.Refusal)
		return &f, nil
	}

	// Finish reason terminates the candidate.
	if ch.FinishReason != nil && *ch.FinishReason != "" {
		var pre []ir.StreamFrame
		if d.contentOpen {
			pre = append(pre, ir.StreamFrame{Kind: ir.FramePartStop, PartIndex: d.contentPart})
			d.contentOpen = false
		}
		for _, idx := range d.toolIndexes {
			pre = append(pre, ir.StreamFrame{Kind: ir.FramePartStop, PartIndex: idx})
		}
		sr := decodeStopReason(*ch.FinishReason)
		pre = append(pre, ir.StreamFrame{Kind: ir.FrameFinish, Finish: &sr})
		d.queue = append(d.queue, pre[1:]...)
		return &pre[0], nil
	}

	return nil, nil
}

// queue holds frames produced alongside the returned one.
func (d *streamDecoder) pushQueue(frames ...ir.StreamFrame) {
	d.queue = append(d.queue, frames...)
}

// thinkingFrame opens a thinking part lazily and emits a delta.
func (d *streamDecoder) thinkingFrame(text string) ir.StreamFrame {
	if d.thinkingPart < 0 {
		d.thinkingPart = d.nextPart
		d.nextPart++
		d.queue = append(d.queue, ir.StreamFrame{
			Kind:      ir.FramePartDelta,
			PartIndex: d.thinkingPart,
			Text:      text,
		})
		return ir.StreamFrame{
			Kind:      ir.FramePartStart,
			PartIndex: d.thinkingPart,
			PartKind:  ir.PartThinking,
		}
	}
	return ir.StreamFrame{
		Kind:      ir.FramePartDelta,
		PartIndex: d.thinkingPart,
		Text:      text,
	}
}

func (d *streamDecoder) Close() error { return nil }

var _ = func(d *streamDecoder) { d.pushQueue() }

// ---- encode: IR frames -> OpenAI SSE ----

// streamEncoder renders IR frames as an OpenAI chat SSE stream.
type streamEncoder struct {
	w   *codec.SSEWriter
	opt codec.EncodeOptions

	id      string
	model   string
	created int64

	started  bool
	finished bool
	// currentPart tracks the open IR part so tool argument deltas can be
	// attributed to the right tool_calls index.
	currentPart int
	openPart    bool
	openKind    ir.PartKind
	// toolOrdinal maps an IR part index to the tool_calls index in the wire
	// stream.
	toolOrdinal map[int]int
	nextTool    int
	usage       ir.Usage
	stopReason  ir.StopReason
}

func encodeStream(w io.Writer, src codec.FrameStream, opt codec.EncodeOptions) error {
	enc := &streamEncoder{
		w:           codec.NewSSEWriter(w),
		opt:         opt,
		toolOrdinal: map[int]int{},
	}
	for {
		f, err := src.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			// Surface the break to the client instead of ending normally.
			_ = enc.emitError(&ir.Error{Type: ir.ErrServer, Message: err.Error()})
			return err
		}
		if err := enc.handle(f); err != nil {
			return err
		}
	}
	return enc.finish()
}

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
		e.openPart = false
		return nil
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

func (e *streamEncoder) start(f ir.StreamFrame) error {
	if e.started {
		return nil
	}
	e.started = true
	e.id = orDefault(f.ID, "chatcmpl-"+fallbackID(e.opt))
	e.model = f.Model
	if e.model == "" {
		e.model = e.opt.Defaults.Model
	}
	e.created = f.Created
	if e.created == 0 {
		e.created = nowUnix()
	}
	return e.writeChunk(chunkChoice{
		Index: 0,
		Delta: chunkDelta{Role: "assistant"},
	}, false)
}

func (e *streamEncoder) partStart(f ir.StreamFrame) error {
	if err := e.ensureStarted(); err != nil {
		return err
	}
	e.openPart = true
	e.openKind = f.PartKind
	e.currentPart = f.PartIndex

	if f.PartKind == ir.PartToolUse {
		ordinal := e.nextTool
		e.nextTool++
		e.toolOrdinal[f.PartIndex] = ordinal
		id := ""
		name := ""
		if f.ToolUse != nil {
			id = f.ToolUse.ID
			name = f.ToolUse.Name
		}
		idx := ordinal
		tc := deltaToolCall{Index: &idx, ID: id, Type: "function"}
		tc.Function.Name = name
		return e.writeChunk(chunkChoice{
			Index: 0,
			Delta: chunkDelta{ToolCalls: []deltaToolCall{tc}},
		}, false)
	}
	return nil
}

func (e *streamEncoder) partDelta(f ir.StreamFrame) error {
	if err := e.ensureStarted(); err != nil {
		return err
	}
	e.openPart = true
	e.currentPart = f.PartIndex

	switch {
	case f.ToolArgDelta != "":
		ordinal, ok := e.toolOrdinal[f.PartIndex]
		if !ok {
			// Arguments arrived without a start frame; synthesize one.
			ordinal = e.nextTool
			e.nextTool++
			e.toolOrdinal[f.PartIndex] = ordinal
		}
		idx := ordinal
		tc := deltaToolCall{Index: &idx}
		tc.Function.Arguments = f.ToolArgDelta
		return e.writeChunk(chunkChoice{
			Index: 0,
			Delta: chunkDelta{ToolCalls: []deltaToolCall{tc}},
		}, false)

	case f.ThinkingSig != "" && f.Text == "":
		// OpenAI has no signature concept; drop it silently rather than
		// corrupting the text stream.
		return nil

	case e.openKind == ir.PartThinking:
		// Chain-of-thought maps onto the vendor reasoning_content field.
		text := f.Text
		return e.writeChunk(chunkChoice{
			Index: 0,
			Delta: chunkDelta{ReasoningContent: &text},
		}, false)

	default:
		text := f.Text
		return e.writeChunk(chunkChoice{
			Index: 0,
			Delta: chunkDelta{Content: &text},
		}, false)
	}
}

// finish closes the stream, emitting usage when the client asked for it.
func (e *streamEncoder) finish() error {
	if e.finished {
		return nil
	}
	if err := e.ensureStarted(); err != nil {
		return err
	}
	e.finished = true

	stop := e.stopReason
	if stop == "" {
		stop = ir.StopEndTurn
	}
	finishReason := encodeStopReason(stop)
	if err := e.writeChunk(chunkChoice{
		Index:        0,
		Delta:        chunkDelta{},
		FinishReason: &finishReason,
	}, e.opt.Defaults.IncludeUsageToClient); err != nil {
		return err
	}

	if err := e.w.WriteData(codec.DoneData); err != nil {
		return err
	}
	return nil
}

func (e *streamEncoder) emitError(err *ir.Error) error {
	if e.finished {
		return nil
	}
	e.finished = true
	if err == nil {
		err = &ir.Error{Type: ir.ErrServer, Message: "upstream error"}
	}
	payload := map[string]any{
		"error": map[string]any{
			"message": err.Message,
			"type":    openAIVendorType(err.Type),
		},
	}
	b, mErr := json.Marshal(payload)
	if mErr != nil {
		return mErr
	}
	if wErr := e.w.WriteData(string(b)); wErr != nil {
		return wErr
	}
	_ = e.w.WriteData(codec.DoneData)
	return nil
}

func (e *streamEncoder) ensureStarted() error {
	if e.started {
		return nil
	}
	return e.start(ir.StreamFrame{})
}

// writeChunk emits one chunk. When includeUsage is set, the chunk carries the
// accumulated usage, matching what OpenAI sends when the client requested it.
func (e *streamEncoder) writeChunk(choice chunkChoice, includeUsage bool) error {
	ck := chunk{
		ID:      e.id,
		Object:  "chat.completion.chunk",
		Created: e.created,
		Model:   e.model,
		Choices: []chunkChoice{choice},
	}
	if includeUsage {
		ck.Usage = encodeUsage(e.usage)
	}
	b, err := json.Marshal(ck)
	if err != nil {
		return fmt.Errorf("openai: marshal chunk: %w", err)
	}
	return e.w.WriteData(string(b))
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
	if u.ReasoningTokens != 0 {
		e.usage.ReasoningTokens = u.ReasoningTokens
	}
	if u.TotalTokens != 0 {
		e.usage.TotalTokens = u.TotalTokens
	}
}
