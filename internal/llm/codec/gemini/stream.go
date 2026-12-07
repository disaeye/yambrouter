package gemini

import (
	"encoding/json"
	"fmt"
	"io"

	"github.com/yambrouter/yambrouter/internal/llm/codec"
	"github.com/yambrouter/yambrouter/internal/llm/ir"
)

// ---- decode: Gemini SSE -> IR frames ----

// streamDecoder converts a Gemini streamGenerateContent SSE stream into IR
// frames. Gemini streams whole generateContentResponse objects, each carrying
// the accumulated candidate content rather than true deltas, so text is
// diffed against what was already emitted.
type streamDecoder struct {
	r      *codec.SSEReader
	losses *ir.LossSet
	done   bool
	// started tracks whether the start frame has been emitted.
	started bool
	// emittedText records how many bytes of each candidate's text have already
	// been forwarded, so the accumulated payload can be turned into deltas.
	emittedText map[int]int
	// queue holds frames produced alongside the returned one.
	queue []ir.StreamFrame
	// sawFinish marks that a finishReason was observed, which is how a
	// complete Gemini stream ends.
	sawFinish bool
}

func decodeStream(r io.Reader, losses *ir.LossSet) codec.FrameStream {
	return &streamDecoder{
		r:           codec.NewSSEReader(r),
		losses:      losses,
		emittedText: map[int]int{},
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
			// A Gemini stream ends with a finishReason. Its absence means the
			// connection dropped mid-generation.
			if d.started && !d.sawFinish {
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

		var resp generateContentResponse
		if err := json.Unmarshal([]byte(ev.Data), &resp); err != nil {
			// Gemini occasionally emits bare keepalives; skip them.
			continue
		}

		if resp.PromptFeedback != nil && resp.PromptFeedback.BlockReason != "" {
			d.done = true
			return ir.StreamFrame{
				Kind: ir.FrameError,
				Error: &ir.Error{
					Type:    ir.ErrContentFilter,
					Message: "request blocked: " + resp.PromptFeedback.BlockReason,
					Code:    resp.PromptFeedback.BlockReason,
				},
			}, nil
		}

		if !d.started {
			d.started = true
			d.queue = append(d.queue, d.candidateFrames(resp)...)
			return ir.StreamFrame{
				Kind:  ir.FrameStart,
				Model: resp.ModelVersion,
				Usage: usagePtr(decodeUsage(resp.UsageMetadata)),
			}, nil
		}

		// Emit usage when present.
		if resp.UsageMetadata != nil {
			u := decodeUsage(resp.UsageMetadata)
			d.queue = append(d.queue, ir.StreamFrame{Kind: ir.FrameUsage, Usage: &u})
		}

		d.queue = append(d.queue, d.candidateFrames(resp)...)
		if len(d.queue) > 0 {
			continue
		}
	}
}

// candidateFrames converts the accumulated candidate content into deltas.
func (d *streamDecoder) candidateFrames(resp generateContentResponse) []ir.StreamFrame {
	var frames []ir.StreamFrame
	for _, c := range resp.Candidates {
		// Part index offset keeps candidates from colliding.
		base := c.Index * 1000
		for i, p := range c.Content.Parts {
			partIdx := base + i
			switch {
			case p.FunctionCall != nil:
				// Function calls arrive whole in Gemini, so the start frame
				// carries the complete call.
				args := p.FunctionCall.Args
				if len(args) == 0 {
					args = json.RawMessage(`{}`)
				}
				frames = append(frames, ir.StreamFrame{
					Kind:      ir.FramePartStart,
					Choice:    c.Index,
					PartIndex: partIdx,
					PartKind:  ir.PartToolUse,
					ToolUse: &ir.ToolUse{
						ID:        p.FunctionCall.ID,
						Name:      p.FunctionCall.Name,
						Arguments: args,
					},
				})
			case p.Thought:
				frames = append(frames, d.textDelta(c.Index, partIdx, ir.PartThinking, p.Text, p.ThoughtSignature))
			default:
				frames = append(frames, d.textDelta(c.Index, partIdx, ir.PartText, p.Text, p.ThoughtSignature))
			}
		}

		if c.FinishReason != "" {
			d.sawFinish = true
			sr := decodeStopReason(c.FinishReason)
			frames = append(frames, ir.StreamFrame{Kind: ir.FrameFinish, Choice: c.Index, Finish: &sr})
		}
	}
	return frames
}

// textDelta emits a part-start on first sight of a part and a delta carrying
// only the new suffix afterwards.
func (d *streamDecoder) textDelta(choice, partIdx int, kind ir.PartKind, full, sig string) ir.StreamFrame {
	key := choice*1000 + partIdx
	already := d.emittedText[key]
	if len(full) <= already {
		if already == 0 && full == "" {
			// Announce an empty part so the client sees the block.
			return ir.StreamFrame{
				Kind:      ir.FramePartStart,
				Choice:    choice,
				PartIndex: partIdx,
				PartKind:  kind,
			}
		}
		return ir.StreamFrame{Kind: ir.FramePing}
	}
	d.emittedText[key] = len(full)
	return ir.StreamFrame{
		Kind:      ir.FramePartDelta,
		Choice:    choice,
		PartIndex: partIdx,
		Text:      full[already:],
	}
}

func (d *streamDecoder) Close() error { return nil }

func usagePtr(u ir.Usage) *ir.Usage { return &u }

// ---- encode: IR frames -> Gemini SSE ----

// streamEncoder renders IR frames as a Gemini SSE stream.
type streamEncoder struct {
	w   *codec.SSEWriter
	opt codec.EncodeOptions

	model string
	// parts accumulates the current content per choice so each SSE event can
	// carry the full generateContentResponse shape Gemini clients expect.
	parts    map[int][]part
	usage    ir.Usage
	finished bool
	started  bool
}

func encodeStream(w io.Writer, src codec.FrameStream, opt codec.EncodeOptions) error {
	enc := &streamEncoder{
		w:     codec.NewSSEWriter(w),
		opt:   opt,
		parts: map[int][]part{},
	}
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

func (e *streamEncoder) handle(f ir.StreamFrame) error {
	if e.finished {
		return nil
	}
	switch f.Kind {
	case ir.FrameStart:
		e.started = true
		e.model = f.Model
		if f.Usage != nil {
			e.mergeUsage(*f.Usage)
		}
		return nil

	case ir.FramePartStart:
		e.started = true
		return e.openPart(f)

	case ir.FramePartDelta:
		e.started = true
		return e.applyDelta(f)

	case ir.FrameUsage:
		if f.Usage != nil {
			e.mergeUsage(*f.Usage)
		}
		return nil

	case ir.FrameFinish:
		sr := ir.StopEndTurn
		if f.Finish != nil {
			sr = *f.Finish
		}
		e.finished = true
		return e.writeCandidate(f.Choice, encodeStopReason(sr))

	case ir.FrameError:
		return e.emitError(f.Error)

	case ir.FramePing:
		return nil
	}
	return nil
}

// openPart records a new part and emits a partial response containing it.
func (e *streamEncoder) openPart(f ir.StreamFrame) error {
	p := part{}
	switch f.PartKind {
	case ir.PartToolUse:
		if f.ToolUse != nil {
			args := f.ToolUse.Arguments
			if len(args) == 0 {
				args = json.RawMessage(`{}`)
			}
			p.FunctionCall = &functionCall{Name: f.ToolUse.Name, Args: args, ID: f.ToolUse.ID}
		}
	case ir.PartThinking:
		p.Thought = true
	default:
	}
	e.parts[f.Choice] = append(e.parts[f.Choice], p)
	return e.writeCandidate(f.Choice, "")
}

// applyDelta appends to the most recent part of the choice.
func (e *streamEncoder) applyDelta(f ir.StreamFrame) error {
	idx := len(e.parts[f.Choice]) - 1
	if idx < 0 {
		e.parts[f.Choice] = append(e.parts[f.Choice], part{})
		idx = 0
	}
	p := &e.parts[f.Choice][idx]

	switch {
	case f.ToolArgDelta != "":
		if p.FunctionCall == nil {
			p.FunctionCall = &functionCall{Args: json.RawMessage(`{}`)}
		}
		// Gemini carries whole arguments, so accumulate then re-emit.
		merged := append([]byte(p.FunctionCall.Args), []byte(f.ToolArgDelta)...)
		if json.Valid(merged) {
			p.FunctionCall.Args = merged
		} else {
			// Keep the fragment visible rather than dropping it.
			p.FunctionCall.Args = mustRaw(map[string]any{"partial": string(merged)})
		}
	case p.Thought:
		p.Text += f.Text
		if f.ThinkingSig != "" {
			p.ThoughtSignature += f.ThinkingSig
		}
	default:
		p.Text += f.Text
	}
	return e.writeCandidate(f.Choice, "")
}

// writeCandidate emits one partial generateContentResponse.
func (e *streamEncoder) writeCandidate(choice int, finishReason string) error {
	parts := e.parts[choice]
	if parts == nil {
		parts = []part{}
	}
	resp := generateContentResponse{
		ModelVersion:  e.model,
		UsageMetadata: encodeUsage(e.usage),
		Candidates: []candidate{{
			Content:      content{Role: "model", Parts: parts},
			FinishReason: finishReason,
			Index:        choice,
		}},
	}
	b, err := json.Marshal(resp)
	if err != nil {
		return fmt.Errorf("gemini: marshal chunk: %w", err)
	}
	return e.w.WriteData(string(b))
}

func (e *streamEncoder) finish() error {
	if e.finished {
		return nil
	}
	e.finished = true
	return e.writeCandidate(0, "STOP")
}

func (e *streamEncoder) emitError(err *ir.Error) error {
	if e.finished {
		return nil
	}
	e.finished = true
	if err == nil {
		err = &ir.Error{Type: ir.ErrServer, Message: "upstream error"}
	}
	b, mErr := json.Marshal(map[string]any{
		"error": map[string]any{
			"code":    err.HTTPStatus,
			"message": err.Message,
			"status":  geminiVendorStatus(err.Type),
		},
	})
	if mErr != nil {
		return mErr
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
