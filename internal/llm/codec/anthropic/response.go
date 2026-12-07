package anthropic

import (
	"encoding/json"
	"fmt"

	"github.com/yambrouter/yambrouter/internal/llm/codec"
	"github.com/yambrouter/yambrouter/internal/llm/ir"
)

// ---- stop reasons ----

var stopReasonFromWire = map[string]ir.StopReason{
	"end_turn":      ir.StopEndTurn,
	"max_tokens":    ir.StopMaxTokens,
	"stop_sequence": ir.StopSequence,
	"tool_use":      ir.StopToolUse,
	"refusal":       ir.StopRefusal,
	"pause_turn":    ir.StopOther,
}

var stopReasonToWire = map[ir.StopReason]string{
	ir.StopEndTurn:       "end_turn",
	ir.StopMaxTokens:     "max_tokens",
	ir.StopSequence:      "stop_sequence",
	ir.StopToolUse:       "tool_use",
	ir.StopContentFilter: "end_turn", // Anthropic reports filtering out of band
	ir.StopRefusal:       "refusal",
	ir.StopIncomplete:    "max_tokens",
	ir.StopOther:         "end_turn",
}

// decodeStopReason maps the wire stop reason into the IR.
func decodeStopReason(s string) ir.StopReason {
	if r, ok := stopReasonFromWire[s]; ok {
		return r
	}
	return ir.StopOther
}

// encodeStopReason maps an IR stop reason onto the wire.
func encodeStopReason(r ir.StopReason) string {
	if s, ok := stopReasonToWire[r]; ok {
		return s
	}
	return "end_turn"
}

// ---- usage ----

func decodeUsage(u usage) ir.Usage {
	return ir.Usage{
		InputTokens:      u.InputTokens,
		OutputTokens:     u.OutputTokens,
		CacheReadTokens:  u.CacheReadInputTokens,
		CacheWriteTokens: u.CacheCreationInputTokens,
	}
}

// ---- decode: Anthropic response -> IR ----

func decodeResponse(body []byte) (*ir.Response, error) {
	var w response
	if err := json.Unmarshal(body, &w); err != nil {
		return nil, fmt.Errorf("anthropic: parse response: %w", err)
	}

	out := &ir.Response{
		ID:      w.ID,
		Model:   w.Model,
		Created: 0, // Anthropic responses carry no timestamp
		Usage:   decodeUsage(w.Usage),
	}

	if w.Error != nil {
		out.Error = &ir.Error{
			Type:    ir.ErrUnknown,
			Message: w.Error.Message,
			Code:    w.Error.Type,
		}
	}

	parts, err := decodeBlocks(mustRaw(w.Content), "assistant")
	if err != nil {
		return nil, fmt.Errorf("anthropic: response content: %w", err)
	}

	out.Choices = []ir.Choice{{
		Index:      0,
		Parts:      parts,
		StopReason: decodeStopReason(w.StopReason),
	}}
	return out, nil
}

// ---- encode: IR -> Anthropic response ----

func encodeResponse(resp *ir.Response, opt codec.EncodeOptions) ([]byte, error) {
	if resp == nil {
		return nil, fmt.Errorf("anthropic: nil response")
	}
	if resp.Error != nil {
		return encodeError(resp.Error)
	}

	choice := firstChoice(resp)

	w := response{
		ID:      orDefault(resp.ID, "msg_"+fallbackID(opt)),
		Type:    "message",
		Role:    "assistant",
		Model:   resp.Model,
		Usage:   encodeUsage(resp.Usage),
		Content: []block{},
	}
	if w.Model == "" {
		w.Model = opt.Defaults.Model
	}
	if choice != nil {
		blocks, err := encodeBlocks(choice.Parts, opt)
		if err != nil {
			return nil, err
		}
		if blocks == nil {
			blocks = []block{}
		}
		w.Content = blocks
		w.StopReason = encodeStopReason(choice.StopReason)
	} else {
		w.StopReason = "end_turn"
	}
	if w.StopReason == "" {
		w.StopReason = "end_turn"
	}

	return codec.MarshalWithExtra(w, resp.Extra)
}

// encodeUsage renders IR usage in Anthropic's shape.
func encodeUsage(u ir.Usage) usage {
	return usage{
		InputTokens:              u.InputTokens,
		OutputTokens:             u.OutputTokens,
		CacheCreationInputTokens: u.CacheWriteTokens,
		CacheReadInputTokens:     u.CacheReadTokens,
	}
}

func firstChoice(resp *ir.Response) *ir.Choice {
	if resp == nil || len(resp.Choices) == 0 {
		return nil
	}
	return &resp.Choices[0]
}

func orDefault(s, def string) string {
	if s != "" {
		return s
	}
	return def
}

func fallbackID(opt codec.EncodeOptions) string {
	if opt.Defaults.RequestID != "" {
		return opt.Defaults.RequestID
	}
	return "yamb"
}
