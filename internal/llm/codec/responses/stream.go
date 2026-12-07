package responses

import (
	"encoding/json"
	"fmt"
	"io"
	"time"

	"github.com/yambrouter/yambrouter/internal/llm/codec"
	"github.com/yambrouter/yambrouter/internal/llm/ir"
)

func nowUnix() int64 { return time.Now().Unix() }

// ---- decode: Responses SSE -> IR frames ----

// streamDecoder converts a Responses event stream into IR frames.
type streamDecoder struct {
	r      *codec.SSEReader
	losses *ir.LossSet
	done   bool
	// started tracks whether the start frame was emitted.
	started bool
	// sawCompleted marks the terminal event. A stream that ends without it was
	// cut short.
	sawCompleted bool
	// outputIndexToPart maps an output item index onto a dense IR part index.
	outputIndexToPart map[int]int
	nextPart          int
	// queue holds frames produced alongside the returned one.
	queue []ir.StreamFrame
	// itemNames tracks function call names per output index, since the name
	// arrives in item.added while the arguments arrive later.
	itemNames map[int]string
	itemIDs   map[int]string
}

func decodeStream(r io.Reader, losses *ir.LossSet) codec.FrameStream {
	return &streamDecoder{
		r:                 codec.NewSSEReader(r),
		losses:            losses,
		outputIndexToPart: map[int]int{},
		itemNames:         map[int]string{},
		itemIDs:           map[int]string{},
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

		ev, err := d.r.Next()
		if err == io.EOF {
			d.done = true
			if d.started && !d.sawCompleted {
				return ir.StreamFrame{}, codec.ErrStreamTruncated
			}
			return ir.StreamFrame{}, io.EOF
		}
		if err != nil {
			d.done = true
			return ir.StreamFrame{}, err
		}
		if ev.Data == "" || ev.Data == codec.DoneData {
			continue
		}

		var e streamEvent
		if err := json.Unmarshal([]byte(ev.Data), &e); err != nil {
			continue
		}

		switch e.Type {
		case "response.created", "response.in_progress":
			if e.Response != nil {
				if !d.started {
					d.started = true
					return ir.StreamFrame{
						Kind:    ir.FrameStart,
						ID:      e.Response.ID,
						Model:   e.Response.Model,
						Created: e.Response.CreatedAt,
					}, nil
				}
				d.queue = append(d.queue, ir.StreamFrame{
					Kind:   ir.FrameUsage,
					Usage:  usagePtr(decodeUsage(e.Response.Usage)),
					Choice: 0,
				})
				continue
			}
			continue

		case "response.output_item.added":
			// A new output item begins. Function calls and reasoning items get
			// their own part; messages contribute content parts.
			idx := e.OutputIndex
			if e.Item != nil && e.Item.Type == "function_call" {
				partIdx := d.nextPart
				d.nextPart++
				d.outputIndexToPart[idx] = partIdx
				d.itemNames[idx] = e.Item.Name
				d.itemIDs[idx] = e.Item.CallID
				return ir.StreamFrame{
					Kind:      ir.FramePartStart,
					PartIndex: partIdx,
					PartKind:  ir.PartToolUse,
					ToolUse:   &ir.ToolUse{ID: e.Item.CallID, Name: e.Item.Name},
				}, nil
			}
			if e.Item != nil && e.Item.Type == "reasoning" {
				partIdx := d.nextPart
				d.nextPart++
				d.outputIndexToPart[idx] = partIdx
				return ir.StreamFrame{
					Kind:      ir.FramePartStart,
					PartIndex: partIdx,
					PartKind:  ir.PartThinking,
				}, nil
			}
			continue

		case "response.output_item.done":
			if partIdx, ok := d.outputIndexToPart[e.OutputIndex]; ok {
				return ir.StreamFrame{Kind: ir.FramePartStop, PartIndex: partIdx}, nil
			}
			continue

		case "response.content_part.added":
			// The first content part of a message opens the text part.
			if partIdx, ok := d.outputIndexToPart[e.OutputIndex]; ok {
				_ = partIdx
				continue
			}
			partIdx := d.nextPart
			d.nextPart++
			d.outputIndexToPart[e.OutputIndex] = partIdx
			kind := ir.PartText
			if e.Part != nil && e.Part.Type == "refusal" {
				kind = ir.PartRefusal
			}
			return ir.StreamFrame{
				Kind:      ir.FramePartStart,
				PartIndex: partIdx,
				PartKind:  kind,
			}, nil

		case "response.output_text.delta":
			partIdx := d.partIndexFor(e.OutputIndex)
			return ir.StreamFrame{
				Kind:      ir.FramePartDelta,
				PartIndex: partIdx,
				Text:      e.Delta,
			}, nil

		case "response.refusal.delta":
			partIdx := d.partIndexFor(e.OutputIndex)
			return ir.StreamFrame{
				Kind:      ir.FramePartDelta,
				PartIndex: partIdx,
				Text:      e.Delta,
			}, nil

		case "response.reasoning_summary_text.delta":
			partIdx := d.partIndexFor(e.OutputIndex)
			return ir.StreamFrame{
				Kind:      ir.FramePartDelta,
				PartIndex: partIdx,
				Text:      e.Delta,
			}, nil

		case "response.function_call_arguments.delta":
			partIdx := d.partIndexFor(e.OutputIndex)
			return ir.StreamFrame{
				Kind:         ir.FramePartDelta,
				PartIndex:    partIdx,
				ToolArgDelta: e.Delta,
			}, nil

		case "response.completed", "response.incomplete", "response.failed":
			d.sawCompleted = true
			d.done = true
			if e.Response != nil {
				u := decodeUsage(e.Response.Usage)
				d.queue = append(d.queue, ir.StreamFrame{Kind: ir.FrameUsage, Usage: &u})
				reason := ""
				if e.Response.IncompleteDetails != nil {
					reason = e.Response.IncompleteDetails.Reason
				}
				sr := stopReasonFromStatus(e.Response.Status, reason)
				if e.Type == "response.failed" {
					sr = ir.StopOther
				}
				d.queue = append(d.queue, ir.StreamFrame{Kind: ir.FrameFinish, Finish: &sr})
			} else {
				sr := ir.StopEndTurn
				d.queue = append(d.queue, ir.StreamFrame{Kind: ir.FrameFinish, Finish: &sr})
			}
			if len(d.queue) > 0 {
				continue
			}
			return ir.StreamFrame{}, io.EOF

		case "error", "response.error":
			d.done = true
			msg := "upstream stream error"
			code := ""
			if e.Error != nil {
				msg = e.Error.Message
				code = e.Error.Code
			}
			return ir.StreamFrame{
				Kind:  ir.FrameError,
				Error: &ir.Error{Type: ir.ErrServer, Message: msg, Code: code},
			}, nil

		default:
			// Sequence bookkeeping and unknown events are ignored.
			continue
		}
	}
}

// partIndexFor returns the IR part index for an output item, opening one when
// the item was never announced.
func (d *streamDecoder) partIndexFor(outputIndex int) int {
	if idx, ok := d.outputIndexToPart[outputIndex]; ok {
		return idx
	}
	idx := d.nextPart
	d.nextPart++
	d.outputIndexToPart[outputIndex] = idx
	return idx
}

func (d *streamDecoder) Close() error { return nil }

func usagePtr(u ir.Usage) *ir.Usage { return &u }

// ---- encode: IR frames -> Responses SSE ----

// streamEncoder renders IR frames as a Responses event stream.
type streamEncoder struct {
	w   *codec.SSEWriter
	opt codec.EncodeOptions

	msgID   string
	model   string
	created int64

	seq      int
	started  bool
	finished bool

	usage ir.Usage
	// stopReason is captured from the finish frame.
	stopReason ir.StopReason
	// openItems tracks what has been opened so item events are emitted in the
	// right order.
	openItems map[int]string
}

func newStreamEncoder(w io.Writer, opt codec.EncodeOptions) *streamEncoder {
	return &streamEncoder{
		w:         codec.NewSSEWriter(w),
		opt:       opt,
		openItems: map[int]string{},
	}
}

func encodeStream(w io.Writer, src codec.FrameStream, opt codec.EncodeOptions) error {
	enc := newStreamEncoder(w, opt)
	for {
		f, err := src.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			_ = enc.emitError(&ir.Error{Type: ir.ErrServer, Message: err.Error()})
			return err
		}
		if err := enc.handle(f); err != nil {
			return err
		}
	}
	return enc.finish()
}

func (e *streamEncoder) nextSeq() int {
	e.seq++
	return e.seq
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

func (e *streamEncoder) start(f ir.StreamFrame) error {
	if e.started {
		return nil
	}
	e.started = true
	e.msgID = orDefault(f.ID, "resp_"+fallbackID(e.opt))
	e.model = f.Model
	if e.model == "" {
		e.model = e.opt.Defaults.Model
	}
	e.created = f.Created
	if e.created == 0 {
		e.created = nowUnix()
	}

	return e.writeEvent("response.created", map[string]any{
		"type":            "response.created",
		"sequence_number": e.nextSeq(),
		"response":        e.envelope("in_progress", nil),
	})
}

// envelope builds the response object carried by the stream events.
func (e *streamEncoder) envelope(status string, output []item) map[string]any {
	usage := map[string]any{
		"input_tokens":  e.usage.InputTokens,
		"output_tokens": e.usage.OutputTokens,
		"total_tokens":  e.usage.Total(),
	}
	if e.usage.CacheReadTokens > 0 {
		usage["input_tokens_details"] = map[string]any{"cached_tokens": e.usage.CacheReadTokens}
	}
	if e.usage.ReasoningTokens > 0 {
		usage["output_tokens_details"] = map[string]any{"reasoning_tokens": e.usage.ReasoningTokens}
	}
	out := map[string]any{
		"id":         e.msgID,
		"object":     "response",
		"created_at": e.created,
		"model":      e.model,
		"status":     status,
		"usage":      usage,
	}
	if output != nil {
		out["output"] = output
	} else {
		out["output"] = []item{}
	}
	return out
}

func (e *streamEncoder) partStart(f ir.StreamFrame) error {
	if err := e.ensureStarted(); err != nil {
		return err
	}
	switch f.PartKind {
	case ir.PartToolUse:
		id := ""
		name := ""
		if f.ToolUse != nil {
			id = f.ToolUse.ID
			name = f.ToolUse.Name
		}
		e.openItems[f.PartIndex] = "function_call"
		return e.writeEvent("response.output_item.added", map[string]any{
			"type":            "response.output_item.added",
			"sequence_number": e.nextSeq(),
			"output_index":    f.PartIndex,
			"item": map[string]any{
				"type":      "function_call",
				"id":        id,
				"call_id":   id,
				"name":      name,
				"arguments": "",
				"status":    "in_progress",
			},
		})
	case ir.PartThinking:
		e.openItems[f.PartIndex] = "reasoning"
		return e.writeEvent("response.output_item.added", map[string]any{
			"type":            "response.output_item.added",
			"sequence_number": e.nextSeq(),
			"output_index":    f.PartIndex,
			"item": map[string]any{
				"type":    "reasoning",
				"summary": []any{},
			},
		})
	case ir.PartRefusal:
		e.openItems[f.PartIndex] = "refusal"
		return e.writeEvent("response.content_part.added", map[string]any{
			"type":            "response.content_part.added",
			"sequence_number": e.nextSeq(),
			"output_index":    f.PartIndex,
			"content_index":   0,
			"part":            map[string]any{"type": "refusal", "refusal": ""},
		})
	default:
		e.openItems[f.PartIndex] = "text"
		return e.writeEvent("response.content_part.added", map[string]any{
			"type":            "response.content_part.added",
			"sequence_number": e.nextSeq(),
			"output_index":    f.PartIndex,
			"content_index":   0,
			"part":            map[string]any{"type": "output_text", "text": "", "annotations": []any{}},
		})
	}
}

func (e *streamEncoder) partDelta(f ir.StreamFrame) error {
	if err := e.ensureStarted(); err != nil {
		return err
	}
	kind, known := e.openItems[f.PartIndex]
	if !known {
		// A delta without a start: open a text item so the content is not lost.
		if err := e.partStart(ir.StreamFrame{PartIndex: f.PartIndex, PartKind: ir.PartText}); err != nil {
			return err
		}
		kind = "text"
	}

	switch {
	case f.ToolArgDelta != "":
		return e.writeEvent("response.function_call_arguments.delta", map[string]any{
			"type":            "response.function_call_arguments.delta",
			"sequence_number": e.nextSeq(),
			"output_index":    f.PartIndex,
			"item_id":         e.msgID,
			"delta":           f.ToolArgDelta,
		})
	case kind == "reasoning":
		return e.writeEvent("response.reasoning_summary_text.delta", map[string]any{
			"type":            "response.reasoning_summary_text.delta",
			"sequence_number": e.nextSeq(),
			"output_index":    f.PartIndex,
			"summary_index":   0,
			"delta":           f.Text,
		})
	case kind == "refusal":
		return e.writeEvent("response.refusal.delta", map[string]any{
			"type":            "response.refusal.delta",
			"sequence_number": e.nextSeq(),
			"output_index":    f.PartIndex,
			"content_index":   0,
			"delta":           f.Text,
		})
	default:
		return e.writeEvent("response.output_text.delta", map[string]any{
			"type":            "response.output_text.delta",
			"sequence_number": e.nextSeq(),
			"output_index":    f.PartIndex,
			"content_index":   0,
			"delta":           f.Text,
		})
	}
}

func (e *streamEncoder) partStop(f ir.StreamFrame) error {
	kind, ok := e.openItems[f.PartIndex]
	if !ok {
		return nil
	}
	delete(e.openItems, f.PartIndex)

	eventType := "response.output_item.done"
	var item map[string]any
	switch kind {
	case "text":
		eventType = "response.output_text.done"
		item = nil
	case "refusal":
		eventType = "response.refusal.done"
	case "function_call":
		item = map[string]any{"type": "function_call", "status": "completed"}
	case "reasoning":
		item = map[string]any{"type": "reasoning"}
	}

	payload := map[string]any{
		"type":            eventType,
		"sequence_number": e.nextSeq(),
		"output_index":    f.PartIndex,
	}
	if item != nil {
		payload["item"] = item
	}
	return e.writeEvent(eventType, payload)
}

// finish emits the terminal event.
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
	status, reason := encodeStatus(stop)
	env := e.envelope(status, []item{})
	if reason != "" {
		env["incomplete_details"] = map[string]any{"reason": reason}
	}

	eventType := "response.completed"
	if status == "incomplete" {
		eventType = "response.incomplete"
	}
	if err := e.writeEvent(eventType, map[string]any{
		"type":            eventType,
		"sequence_number": e.nextSeq(),
		"response":        env,
	}); err != nil {
		return err
	}
	return e.w.WriteData(codec.DoneData)
}

func (e *streamEncoder) emitError(err *ir.Error) error {
	if e.finished {
		return nil
	}
	e.finished = true
	if err == nil {
		err = &ir.Error{Type: ir.ErrServer, Message: "upstream error"}
	}
	if wErr := e.writeEvent("error", map[string]any{
		"type":            "error",
		"sequence_number": e.nextSeq(),
		"code":            orDefault(err.Code, string(err.Type)),
		"message":         err.Message,
	}); wErr != nil {
		return wErr
	}
	return e.w.WriteData(codec.DoneData)
}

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
	if u.ReasoningTokens != 0 {
		e.usage.ReasoningTokens = u.ReasoningTokens
	}
	if u.TotalTokens != 0 {
		e.usage.TotalTokens = u.TotalTokens
	}
}

func (e *streamEncoder) writeEvent(name string, payload any) error {
	b, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("responses: marshal %s: %w", name, err)
	}
	return e.w.WriteEvent(name, string(b))
}
