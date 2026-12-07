package gemini

import (
	"encoding/json"
	"fmt"

	"github.com/yambrouter/yambrouter/internal/llm/codec"
	"github.com/yambrouter/yambrouter/internal/llm/ir"
)

// stopReasonFromWire maps Gemini finishReason onto the IR.
var stopReasonFromWire = map[string]ir.StopReason{
	"STOP":                      ir.StopEndTurn,
	"MAX_TOKENS":                ir.StopMaxTokens,
	"SAFETY":                    ir.StopContentFilter,
	"RECITATION":                ir.StopContentFilter,
	"BLOCKLIST":                 ir.StopContentFilter,
	"PROHIBITED_CONTENT":        ir.StopContentFilter,
	"SPII":                      ir.StopContentFilter,
	"IMAGE_SAFETY":              ir.StopContentFilter,
	"MALFORMED_FUNCTION_CALL":   ir.StopOther,
	"UNEXPECTED_TOOL_CALL":      ir.StopOther,
	"OTHER":                     ir.StopOther,
	"FINISH_REASON_UNSPECIFIED": ir.StopOther,
}

// stopReasonToWire maps the IR back onto Gemini's finishReason.
var stopReasonToWire = map[ir.StopReason]string{
	ir.StopEndTurn:       "STOP",
	ir.StopMaxTokens:     "MAX_TOKENS",
	ir.StopSequence:      "STOP",
	ir.StopToolUse:       "STOP",
	ir.StopContentFilter: "SAFETY",
	ir.StopRefusal:       "SAFETY",
	ir.StopIncomplete:    "MAX_TOKENS",
	ir.StopOther:         "OTHER",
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
	return "STOP"
}

// decodeUsage converts Gemini's usageMetadata into the IR, retaining every
// counter. The previous implementation dropped cached and thought tokens.
func decodeUsage(u *usageMetadata) ir.Usage {
	if u == nil {
		return ir.Usage{}
	}
	out := ir.Usage{
		InputTokens:     u.PromptTokenCount,
		OutputTokens:    u.CandidatesTokenCount,
		CacheReadTokens: u.CachedContentTokenCount,
		ReasoningTokens: u.ThoughtsTokenCount,
		TotalTokens:     u.TotalTokenCount,
	}
	extra := map[string]int64{}
	if u.ToolUsePromptTokenCount > 0 {
		extra["tool_use_prompt_tokens"] = int64(u.ToolUsePromptTokenCount)
	}
	if len(extra) > 0 {
		out.Extra = extra
	}
	return out
}

// encodeUsage renders IR usage in Gemini's shape.
func encodeUsage(u ir.Usage) *usageMetadata {
	out := &usageMetadata{
		PromptTokenCount:        u.InputTokens,
		CandidatesTokenCount:    u.OutputTokens,
		TotalTokenCount:         u.TotalTokens,
		CachedContentTokenCount: u.CacheReadTokens,
		ThoughtsTokenCount:      u.ReasoningTokens,
	}
	if out.TotalTokenCount == 0 {
		out.TotalTokenCount = out.PromptTokenCount + out.CandidatesTokenCount
	}
	if v, ok := u.Extra["tool_use_prompt_tokens"]; ok {
		out.ToolUsePromptTokenCount = int(v)
	}
	return out
}

// ---- decode: Gemini response -> IR ----

func decodeResponse(body []byte) (*ir.Response, error) {
	fields, _ := rawObjectFields(body)
	var w generateContentResponse
	if err := json.Unmarshal(body, &w); err != nil {
		return nil, fmt.Errorf("gemini: parse response: %w", err)
	}

	out := &ir.Response{
		Model: w.ModelVersion,
		Usage: decodeUsage(w.UsageMetadata),
		Extra: takeFields(fields, "candidates", "usageMetadata", "promptFeedback", "modelVersion"),
	}

	// Request-level blocking surfaces as an error rather than an empty result.
	if w.PromptFeedback != nil && w.PromptFeedback.BlockReason != "" {
		out.Error = &ir.Error{
			Type:    ir.ErrContentFilter,
			Message: "request blocked: " + w.PromptFeedback.BlockReason,
			Code:    w.PromptFeedback.BlockReason,
		}
	}

	for _, c := range w.Candidates {
		parts, err := decodeParts(c.Content.Parts)
		if err != nil {
			return nil, fmt.Errorf("gemini: candidate %d: %w", c.Index, err)
		}
		out.Choices = append(out.Choices, ir.Choice{
			Index:      c.Index,
			Parts:      parts,
			StopReason: decodeStopReason(c.FinishReason),
		})
	}

	if len(out.Choices) == 0 && out.Error == nil {
		out.Choices = []ir.Choice{{Index: 0, Parts: []ir.Part{}}}
	}
	return out, nil
}

// ---- encode: IR -> Gemini response ----

func encodeResponse(resp *ir.Response, opt codec.EncodeOptions) ([]byte, error) {
	if resp == nil {
		return nil, fmt.Errorf("gemini: nil response")
	}
	if resp.Error != nil {
		return encodeError(resp.Error)
	}

	w := generateContentResponse{
		ModelVersion:  resp.Model,
		UsageMetadata: encodeUsage(resp.Usage),
		Extra:         resp.Extra,
	}
	if w.ModelVersion == "" {
		w.ModelVersion = opt.Defaults.Model
	}

	choices := resp.Choices
	if len(choices) == 0 {
		choices = []ir.Choice{{Index: 0}}
	}
	for _, ch := range choices {
		var parts []part
		for _, p := range ch.Parts {
			converted, dropped := encodeParts([]ir.Part{p}, opt, ir.FormatGeminiContents)
			for _, d := range dropped {
				opt.Losses.Addf(ir.LossDropped, "response.part."+d, "response.choices[].parts[]",
					"unsupported part", ir.FormatAnthropicMessages, ir.FormatGeminiContents)
			}
			parts = append(parts, converted...)
		}
		if parts == nil {
			parts = []part{}
		}
		w.Candidates = append(w.Candidates, candidate{
			Content:      content{Role: "model", Parts: parts},
			FinishReason: encodeStopReason(ch.StopReason),
			Index:        ch.Index,
		})
	}

	return marshalWithExtra(w, nil)
}
