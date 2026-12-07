package openaichat

import (
	"encoding/json"
	"fmt"

	"github.com/yambrouter/yambrouter/internal/llm/codec"
	"github.com/yambrouter/yambrouter/internal/llm/ir"
)

// stopReasonFromWire maps OpenAI finish_reason to the IR.
var stopReasonFromWire = map[string]ir.StopReason{
	"stop":           ir.StopEndTurn,
	"length":         ir.StopMaxTokens,
	"tool_calls":     ir.StopToolUse,
	"function_call":  ir.StopToolUse,
	"content_filter": ir.StopContentFilter,
}

// stopReasonToWire maps the IR back onto OpenAI's finish_reason.
var stopReasonToWire = map[ir.StopReason]string{
	ir.StopEndTurn:       "stop",
	ir.StopMaxTokens:     "length",
	ir.StopSequence:      "stop",
	ir.StopToolUse:       "tool_calls",
	ir.StopContentFilter: "content_filter",
	ir.StopRefusal:       "stop",
	ir.StopIncomplete:    "length",
	ir.StopOther:         "stop",
}

func decodeStopReason(s string) ir.StopReason {
	if r, ok := stopReasonFromWire[s]; ok {
		return r
	}
	return ir.StopOther
}

func encodeStopReason(r ir.StopReason) string {
	if s, ok := stopReasonToWire[r]; ok {
		return s
	}
	return "stop"
}

// decodeUsage converts wire usage into the IR, including vendor cache fields.
// The raw map must be the "usage" object itself.
func decodeUsage(u *usage, rawUsage map[string]json.RawMessage) ir.Usage {
	if u == nil {
		return ir.Usage{}
	}
	out := ir.Usage{
		InputTokens:  u.PromptTokens,
		OutputTokens: u.CompletionTokens,
		TotalTokens:  u.TotalTokens,
		Extra:        cacheAccountingExtras(rawUsage),
	}
	if u.PromptTokensDetails != nil {
		out.CacheReadTokens = u.PromptTokensDetails.CachedTokens
	}
	// Several vendors report cache hits in a top-level usage field instead.
	if out.CacheReadTokens == 0 {
		out.CacheReadTokens = decodeCachedTokens(rawUsage)
	}
	if u.CompletionTokensDetails != nil {
		out.ReasoningTokens = u.CompletionTokensDetails.ReasoningTokens
	}
	return out
}

// encodeUsage renders IR usage in OpenAI's shape.
func encodeUsage(u ir.Usage) *usage {
	out := &usage{
		PromptTokens:     u.InputTokens,
		CompletionTokens: u.OutputTokens,
		TotalTokens:      u.TotalTokens,
	}
	if out.TotalTokens == 0 {
		out.TotalTokens = out.PromptTokens + out.CompletionTokens
	}
	if u.CacheReadTokens > 0 {
		out.PromptTokensDetails = &struct {
			CachedTokens int `json:"cached_tokens"`
			AudioTokens  int `json:"audio_tokens"`
		}{CachedTokens: u.CacheReadTokens}
	}
	if u.ReasoningTokens > 0 {
		out.CompletionTokensDetails = &struct {
			ReasoningTokens int `json:"reasoning_tokens"`
			AudioTokens     int `json:"audio_tokens"`
		}{ReasoningTokens: u.ReasoningTokens}
	}
	return out
}

// ---- decode: OpenAI response -> IR ----

func decodeResponse(body []byte) (*ir.Response, error) {
	raw, _ := rawObjectFields(body)
	var w response
	if err := json.Unmarshal(body, &w); err != nil {
		return nil, fmt.Errorf("openai: parse response: %w", err)
	}
	w.Extra = takeFields(raw, "id", "object", "created", "model", "choices", "usage", "error")

	out := &ir.Response{
		ID:      w.ID,
		Model:   w.Model,
		Created: w.Created,
		Usage:   decodeUsage(w.Usage, usageFields(body)),
		Extra:   w.Extra,
	}

	if w.Error != nil {
		out.Error = &ir.Error{
			Type:    ir.ErrUnknown,
			Message: w.Error.Message,
			Code:    w.Error.Code,
			Param:   w.Error.Param,
		}
	}

	for _, ch := range w.Choices {
		parts, err := decodeMessageParts(ch.Message)
		if err != nil {
			return nil, err
		}
		sr := ir.StopEndTurn
		if ch.FinishReason != nil {
			sr = decodeStopReason(*ch.FinishReason)
		}
		out.Choices = append(out.Choices, ir.Choice{
			Index:      ch.Index,
			Parts:      parts,
			StopReason: sr,
		})
	}
	if len(out.Choices) == 0 {
		out.Choices = []ir.Choice{{Index: 0, Parts: []ir.Part{}}}
	}
	return out, nil
}

// decodeMessageParts converts an assistant message (response side) into parts.
func decodeMessageParts(m message) ([]ir.Part, error) {
	var parts []ir.Part

	if len(m.Content) > 0 {
		content, err := decodeContent(m.Content)
		if err != nil {
			return nil, err
		}
		parts = append(parts, content...)
	}
	if m.Refusal != "" {
		parts = append(parts, ir.Part{Kind: ir.PartRefusal, Text: m.Refusal})
	}
	for _, tc := range m.ToolCalls {
		args := json.RawMessage(tc.Function.Arguments)
		if len(args) == 0 || !json.Valid(args) {
			args = json.RawMessage(`{}`)
		}
		parts = append(parts, ir.Part{
			Kind: ir.PartToolUse,
			ToolUse: &ir.ToolUse{
				ID:        tc.ID,
				Name:      tc.Function.Name,
				Arguments: args,
			},
		})
	}
	return parts, nil
}

// ---- encode: IR -> OpenAI response ----

func encodeResponse(resp *ir.Response, opt codec.EncodeOptions) ([]byte, error) {
	if resp == nil {
		return nil, fmt.Errorf("openai: nil response")
	}
	if resp.Error != nil {
		return encodeError(resp.Error)
	}

	w := response{
		ID:      orDefault(resp.ID, "chatcmpl-"+fallbackID(opt)),
		Object:  "chat.completion",
		Created: resp.Created,
		Model:   resp.Model,
		Usage:   encodeUsage(resp.Usage),
		Extra:   resp.Extra,
	}
	if w.Created == 0 {
		w.Created = nowUnix()
	}
	if w.Model == "" {
		w.Model = opt.Defaults.Model
	}

	choices := resp.Choices
	if len(choices) == 0 {
		choices = []ir.Choice{{Index: 0}}
	}
	for _, ch := range choices {
		msg, err := encodeAssistantMessage(ch.Parts, opt)
		if err != nil {
			return nil, err
		}
		finish := encodeStopReason(ch.StopReason)
		w.Choices = append(w.Choices, choice{
			Index:        ch.Index,
			Message:      msg,
			FinishReason: &finish,
		})
	}

	return marshalWithExtra(w, nil)
}

// encodeAssistantMessage renders IR parts as an assistant message.
func encodeAssistantMessage(parts []ir.Part, opt codec.EncodeOptions) (message, error) {
	msg := message{Role: "assistant"}
	var (
		text      string
		toolCalls []toolCall
		refusal   string
	)

	for _, p := range parts {
		switch p.Kind {
		case ir.PartText:
			text += p.Text
		case ir.PartRefusal:
			refusal += p.Text
		case ir.PartToolUse:
			if p.ToolUse == nil {
				continue
			}
			var tc toolCall
			tc.ID = p.ToolUse.ID
			tc.Type = "function"
			tc.Function.Name = p.ToolUse.Name
			tc.Function.Arguments = string(p.ToolUse.Arguments)
			if tc.Function.Arguments == "" {
				tc.Function.Arguments = "{}"
			}
			toolCalls = append(toolCalls, tc)
		case ir.PartThinking:
			// No place for it on the OpenAI chat wire format.
			opt.Losses.Addf(ir.LossDropped, "part.thinking", "response.choices[].parts[]",
				"target has no thinking block", ir.FormatAnthropicMessages, ir.FormatOpenAIChat)
		case ir.PartImage:
			opt.Losses.Addf(ir.LossDropped, "part.image", "response.choices[].parts[]",
				"target has no image output", ir.FormatGeminiContents, ir.FormatOpenAIChat)
		case ir.PartUnknown:
			opt.Losses.Addf(ir.LossDropped, "part.unknown", "response.choices[].parts[]",
				"unrecognized part", ir.FormatAnthropicMessages, ir.FormatOpenAIChat)
		}
	}

	if text != "" {
		msg.Content = mustRaw(text)
	}
	if refusal != "" {
		msg.Refusal = refusal
	}
	if len(toolCalls) > 0 {
		msg.ToolCalls = toolCalls
	}
	return msg, nil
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
