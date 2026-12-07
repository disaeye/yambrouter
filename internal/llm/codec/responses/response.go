package responses

import (
	"encoding/json"
	"fmt"

	"github.com/yambrouter/yambrouter/internal/llm/codec"
	"github.com/yambrouter/yambrouter/internal/llm/ir"
)

// stopReasonFromStatus maps the Responses status onto the IR.
func stopReasonFromStatus(status, incompleteReason string) ir.StopReason {
	switch status {
	case "completed":
		return ir.StopEndTurn
	case "incomplete":
		switch incompleteReason {
		case "max_output_tokens":
			return ir.StopMaxTokens
		case "content_filter":
			return ir.StopContentFilter
		default:
			return ir.StopIncomplete
		}
	case "failed":
		return ir.StopOther
	default:
		return ir.StopEndTurn
	}
}

// encodeStatus maps the IR stop reason onto a Responses status pair.
func encodeStatus(r ir.StopReason) (status, incompleteReason string) {
	switch r {
	case ir.StopMaxTokens:
		return "incomplete", "max_output_tokens"
	case ir.StopContentFilter, ir.StopRefusal:
		return "incomplete", "content_filter"
	case ir.StopIncomplete:
		return "incomplete", ""
	default:
		return "completed", ""
	}
}

// decodeUsage converts Responses usage into the IR.
func decodeUsage(u *usage) ir.Usage {
	if u == nil {
		return ir.Usage{}
	}
	out := ir.Usage{
		InputTokens:  u.InputTokens,
		OutputTokens: u.OutputTokens,
		TotalTokens:  u.TotalTokens,
	}
	if u.InputTokensDetails != nil {
		out.CacheReadTokens = u.InputTokensDetails.CachedTokens
	}
	if u.OutputTokensDetails != nil {
		out.ReasoningTokens = u.OutputTokensDetails.ReasoningTokens
	}
	return out
}

// encodeUsage renders IR usage in the Responses shape.
func encodeUsage(u ir.Usage) *usage {
	out := &usage{
		InputTokens:  u.InputTokens,
		OutputTokens: u.OutputTokens,
		TotalTokens:  u.TotalTokens,
	}
	if out.TotalTokens == 0 {
		out.TotalTokens = out.InputTokens + out.OutputTokens
	}
	if u.CacheReadTokens > 0 {
		out.InputTokensDetails = &struct {
			CachedTokens int `json:"cached_tokens"`
		}{CachedTokens: u.CacheReadTokens}
	}
	if u.ReasoningTokens > 0 {
		out.OutputTokensDetails = &struct {
			ReasoningTokens int `json:"reasoning_tokens"`
		}{ReasoningTokens: u.ReasoningTokens}
	}
	return out
}

// ---- decode: Responses response -> IR ----

func decodeResponse(body []byte) (*ir.Response, error) {
	fields, _ := rawObjectFields(body)
	var w response
	if err := json.Unmarshal(body, &w); err != nil {
		return nil, fmt.Errorf("responses: parse response: %w", err)
	}

	out := &ir.Response{
		ID:      w.ID,
		Model:   w.Model,
		Created: w.CreatedAt,
		Usage:   decodeUsage(w.Usage),
		Extra: takeFields(fields, "id", "object", "created_at", "model", "status",
			"output", "output_text", "usage", "error", "incomplete_details"),
	}

	if w.Error != nil {
		out.Error = &ir.Error{
			Type:    ir.ErrUnknown,
			Message: w.Error.Message,
			Code:    w.Error.Code,
			Param:   w.Error.Param,
		}
	}

	parts, err := decodeOutputItems(w.Output)
	if err != nil {
		return nil, err
	}

	reason := ""
	if w.IncompleteDetails != nil {
		reason = w.IncompleteDetails.Reason
	}
	out.Choices = []ir.Choice{{
		Index:      0,
		Parts:      parts,
		StopReason: stopReasonFromStatus(w.Status, reason),
	}}
	return out, nil
}

// decodeOutputItems converts the output array into IR parts, preserving order.
func decodeOutputItems(items []item) ([]ir.Part, error) {
	var parts []ir.Part
	for _, it := range items {
		switch it.Type {
		case "message", "":
			content, err := decodeContent(it.Content)
			if err != nil {
				return nil, err
			}
			parts = append(parts, content...)
		case "function_call":
			args := json.RawMessage(it.Arguments)
			if len(args) == 0 || !json.Valid(args) {
				args = json.RawMessage(`{}`)
			}
			parts = append(parts, ir.Part{
				Kind: ir.PartToolUse,
				ToolUse: &ir.ToolUse{
					ID:        it.CallID,
					Name:      it.Name,
					Arguments: args,
				},
			})
		case "reasoning":
			var text string
			for _, s := range it.Summary {
				text += s.Text
			}
			parts = append(parts, ir.Part{
				Kind:     ir.PartThinking,
				Thinking: &ir.Thinking{Text: text, Signature: it.EncryptedContent},
			})
		default:
			parts = append(parts, ir.Part{Kind: ir.PartUnknown, Raw: mustRaw(it)})
		}
	}
	return parts, nil
}

// ---- encode: IR -> Responses response ----

func encodeResponse(resp *ir.Response, opt codec.EncodeOptions) ([]byte, error) {
	if resp == nil {
		return nil, fmt.Errorf("responses: nil response")
	}
	if resp.Error != nil {
		return encodeError(resp.Error)
	}

	w := response{
		ID:        orDefault(resp.ID, "resp_"+fallbackID(opt)),
		Object:    "response",
		CreatedAt: resp.Created,
		Model:     resp.Model,
		Status:    "completed",
		Usage:     encodeUsage(resp.Usage),
		Extra:     resp.Extra,
	}
	if w.CreatedAt == 0 {
		w.CreatedAt = nowUnix()
	}
	if w.Model == "" {
		w.Model = opt.Defaults.Model
	}

	choice := firstChoice(resp)
	if choice != nil {
		items, text, err := encodeOutputItems(choice.Parts, opt)
		if err != nil {
			return nil, err
		}
		w.Output = items
		w.OutputText = text
		status, reason := encodeStatus(choice.StopReason)
		w.Status = status
		if reason != "" {
			w.IncompleteDetails = &struct {
				Reason string `json:"reason,omitempty"`
			}{Reason: reason}
		}
	}

	return marshalWithExtra(w, nil)
}

// encodeOutputItems renders IR parts as output items.
func encodeOutputItems(parts []ir.Part, opt codec.EncodeOptions) ([]item, string, error) {
	var (
		items    []item
		content  []contentPart
		textOnly string
	)

	flushContent := func() {
		if len(content) > 0 {
			items = append(items, item{
				Type:    "message",
				Role:    "assistant",
				Status:  "completed",
				Content: mustRaw(content),
			})
			content = nil
		}
	}

	for _, p := range parts {
		switch p.Kind {
		case ir.PartText:
			content = append(content, contentPart{Type: "output_text", Text: p.Text})
			textOnly += p.Text
		case ir.PartRefusal:
			content = append(content, contentPart{Type: "refusal", Refusal: p.Text})
		case ir.PartToolUse:
			flushContent()
			if p.ToolUse == nil {
				continue
			}
			args := string(p.ToolUse.Arguments)
			if args == "" {
				args = "{}"
			}
			it := item{Type: "function_call", CallID: p.ToolUse.ID, Name: p.ToolUse.Name, Arguments: args}
			it.Status = "completed"
			items = append(items, it)
		case ir.PartThinking:
			flushContent()
			if p.Thinking == nil {
				continue
			}
			var summary []summaryPart
			if p.Thinking.Text != "" {
				summary = []summaryPart{{Type: "summary_text", Text: p.Thinking.Text}}
			}
			items = append(items, item{
				Type:             "reasoning",
				Summary:          summary,
				EncryptedContent: p.Thinking.Signature,
			})
		case ir.PartImage:
			opt.Losses.Addf(ir.LossDropped, "part.image", "response.output",
				"target has no image output", ir.FormatGeminiContents, ir.FormatOpenAIResponses)
		case ir.PartUnknown:
			opt.Losses.Addf(ir.LossDropped, "part.unknown", "response.output",
				"unrecognized part", ir.FormatAnthropicMessages, ir.FormatOpenAIResponses)
		}
	}
	flushContent()
	return items, textOnly, nil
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
