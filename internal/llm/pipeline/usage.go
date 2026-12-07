package pipeline

import (
	"io"

	"github.com/yambrouter/yambrouter/internal/llm/codec"
	"github.com/yambrouter/yambrouter/internal/llm/ir"
)

// UsageTap observes a frame stream without consuming it, capturing token usage
// and terminal state for accounting.
//
// This is the mechanism that makes streaming accounting correct for every
// protocol combination. The frames flowing to the client are the same frames
// being measured, so accounting cannot drift from what was delivered, and it is
// independent of whether the client asked to see usage.
type UsageTap struct {
	src codec.FrameStream

	usage     ir.Usage
	stop      ir.StopReason
	sawFinish bool
	sawError  bool
	lastError *ir.Error
	// frames counts delivered frames, used for empty-response detection.
	frames int
	// contentFrames counts frames that carried actual content.
	contentFrames int
}

// NewUsageTap wraps a frame stream.
func NewUsageTap(src codec.FrameStream) *UsageTap {
	return &UsageTap{src: src}
}

// Next returns the next frame, recording usage and terminal state on the way.
func (t *UsageTap) Next() (ir.StreamFrame, error) {
	f, err := t.src.Next()
	if err != nil {
		return f, err
	}
	t.frames++

	switch f.Kind {
	case ir.FrameUsage:
		if f.Usage != nil {
			mergeUsage(&t.usage, f.Usage)
		}
	case ir.FrameFinish:
		t.sawFinish = true
		if f.Finish != nil {
			t.stop = *f.Finish
		}
		if f.Usage != nil {
			mergeUsage(&t.usage, f.Usage)
		}
	case ir.FrameError:
		t.sawError = true
		t.lastError = f.Error
	case ir.FramePartDelta:
		if f.Text != "" || f.ToolArgDelta != "" || f.ThinkingSig != "" {
			t.contentFrames++
		}
	case ir.FramePartStart:
		if f.PartKind != "" {
			t.contentFrames++
		}
	}
	return f, nil
}

// Close releases the underlying stream.
func (t *UsageTap) Close() error { return t.src.Close() }

// Usage returns the accumulated token usage.
func (t *UsageTap) Usage() ir.Usage { return t.usage }

// StopReason returns the observed stop reason.
func (t *UsageTap) StopReason() ir.StopReason { return t.stop }

// Err returns the error observed inside the stream, if any. A stream that
// reports an error frame has failed even though reading returned no Go error.
func (t *UsageTap) Err() *ir.Error {
	if t.sawError {
		return t.lastError
	}
	return nil
}

// SawFinish reports whether a terminal frame was observed. Its absence means
// the upstream stopped mid-generation.
func (t *UsageTap) SawFinish() bool { return t.sawFinish }

// Empty reports whether the stream produced no meaningful content. An upstream
// that returns a well-formed but empty stream is a failure the caller should
// retry, not a valid empty answer.
func (t *UsageTap) Empty() bool { return t.contentFrames == 0 }

// Frames returns the number of frames delivered.
func (t *UsageTap) Frames() int { return t.frames }

// mergeUsage folds a partial usage report into dst, only overwriting with
// non-zero values. Protocols split usage across events (Anthropic reports input
// tokens at the start and output tokens at the end), so a naive assignment
// would lose half the accounting.
func mergeUsage(dst *ir.Usage, src *ir.Usage) {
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

// teeStream duplicates a frame stream into two consumers is intentionally not
// provided: the client consumes frames synchronously, and the tap observes them
// in the same pass. Buffering a second copy would defeat the streaming model.

// DrainTo consumes a stream, writing each frame through the given callback.
// It is used when the caller needs the frames but not the codec's encoder.
func DrainTo(src codec.FrameStream, fn func(ir.StreamFrame) error) error {
	for {
		f, err := src.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if fn != nil {
			if err := fn(f); err != nil {
				return err
			}
		}
	}
}

// Accumulate reduces a complete frame stream into a response. It is used for
// non-streaming fallbacks and for tests.
func Accumulate(src codec.FrameStream) (*ir.Response, *UsageTap, error) {
	tap := NewUsageTap(src)
	acc := ir.NewFrameAccumulator()
	err := DrainTo(tap, func(f ir.StreamFrame) error {
		acc.Add(f)
		return nil
	})
	resp := acc.Result()
	// The tap observes usage the accumulator may not have seen if the stream
	// ended without a finish frame.
	mergeUsage(&resp.Usage, &tap.usage)
	return resp, tap, err
}
