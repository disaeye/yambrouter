package openaichat

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/yambrouter/yambrouter/internal/llm/codec"
	"github.com/yambrouter/yambrouter/internal/llm/ir"
)

// DefaultMaxTokens is a conservative fallback when a request omits any output
// limit and the target requires one. Zero means "omit", which is correct for
// OpenAI-compatible upstreams.
const DefaultMaxTokens = 0

// ---- encode: IR -> OpenAI request ----

func encodeRequest(req *ir.Request, opt codec.EncodeOptions) ([]byte, error) {
	w := request{
		Model:             req.Model,
		Stream:            req.Stream,
		Temperature:       req.Generation.Temperature,
		TopP:              req.Generation.TopP,
		FrequencyPenalty:  req.Generation.FrequencyPenalty,
		PresencePenalty:   req.Generation.PresencePenalty,
		Seed:              req.Generation.Seed,
		N:                 req.Generation.N,
		Logprobs:          req.Generation.Logprobs,
		TopLogprobs:       req.Generation.TopLogprobs,
		LogitBias:         req.Generation.LogitBias,
		ParallelToolCalls: req.Generation.ParallelToolCalls,
		ServiceTier:       req.Generation.ServiceTier,
		Verbosity:         req.Generation.Verbosity,
		User:              req.User,
	}
	if w.Model == "" {
		w.Model = opt.Defaults.Model
	}

	// Max output tokens. Modern OpenAI uses max_completion_tokens and reasoning
	// models reject max_tokens, so the client's original spelling is preserved
	// and only overridden when the target model requires the newer form.
	if req.Generation.MaxOutputTokens != nil {
		useCompletionTokens := isReasoningRequest(req)
		if !useCompletionTokens && req.Generation.MaxOutputTokensForm == "max_completion_tokens" {
			useCompletionTokens = true
		}
		if useCompletionTokens {
			w.MaxCompletionTokens = req.Generation.MaxOutputTokens
		} else {
			w.MaxTokens = req.Generation.MaxOutputTokens
		}
	}

	if len(req.Generation.Stop) > 0 {
		if len(req.Generation.Stop) == 1 {
			w.Stop = mustRaw(req.Generation.Stop[0])
		} else {
			w.Stop = mustRaw(req.Generation.Stop)
		}
	}

	// Reasoning effort passes through on the wire.
	if req.Reasoning != nil && req.Reasoning.Enabled {
		if req.Reasoning.Effort != "" {
			w.ReasoningEffort = req.Reasoning.Effort
		} else {
			// A budget without an effort level has no direct OpenAI analog;
			// pick a level that approximates it.
			w.ReasoningEffort = effortForBudget(req.Reasoning.Budget)
			opt.Losses.Addf(ir.LossDowngraded, "reasoning.budget", "request.reasoning.budget",
				"mapped to reasoning_effort", ir.FormatAnthropicMessages, ir.FormatOpenAIChat)
		}
	}

	// Streaming: always ask the upstream for usage so gateway-side accounting
	// works. Whether the client sees a usage chunk is decided by the encoder,
	// not by this flag.
	//
	// A client may also send stream_options on its own; that intent is
	// preserved rather than being dropped when stream is false.
	if req.Stream || req.StreamOptions.IncludeUsage {
		w.StreamOptions = &streamOptions{IncludeUsage: true}
		if req.Stream && !req.StreamOptions.IncludeUsage {
			opt.Losses.Addf(ir.LossDowngraded, "stream_options.include_usage", "request.stream_options",
				"upstream usage requested for accounting", ir.FormatAnthropicMessages, ir.FormatOpenAIChat)
		}
	}

	// Messages: the IR system block becomes system messages at the front.
	var msgs []message
	if len(req.System) > 0 {
		text := concatText(req.System)
		if text != "" {
			msgs = append(msgs, message{
				Role:    string(ir.RoleSystem),
				Content: mustRaw(text),
			})
		}
	}
	for _, m := range req.Messages {
		encoded, err := encodeMessage(m, opt)
		if err != nil {
			return nil, err
		}
		msgs = append(msgs, encoded...)
	}
	w.Messages = msgs

	// Tools
	for _, t := range req.Tools {
		w.Tools = append(w.Tools, encodeTool(t))
	}
	w.ToolChoice = encodeToolChoice(req.ToolChoice)

	// Response format
	if req.ResponseFormat != nil {
		w.ResponseFormat = encodeResponseFormat(req.ResponseFormat)
	}

	if req.PromptCacheKey != "" {
		key := req.PromptCacheKey
		w.PromptCacheKey = &key
	}

	if len(req.Metadata) > 0 {
		w.Metadata = map[string]any{}
		for k, v := range req.Metadata {
			w.Metadata[k] = v
		}
	}

	// Cache hints and fields OpenAI cannot express.
	if err := recordUnsupported(req, opt); err != nil {
		return nil, err
	}

	return marshalWithExtra(w, req.Extra)
}

// recordUnsupported marks IR features that the OpenAI chat wire format cannot
// carry. Anthropic-style per-block cache breakpoints in particular degrade to a
// request-level prompt_cache_key.
func recordUnsupported(req *ir.Request, opt codec.EncodeOptions) error {
	g := req.Generation

	// Sampling controls with no OpenAI chat equivalent.
	if g.TopK != nil {
		opt.Losses.Addf(ir.LossDropped, "generation.top_k", "request.generation.top_k",
			"target has no top_k", ir.FormatAnthropicMessages, ir.FormatOpenAIChat)
	}

	if req.PromptCacheKey == "" && hasCacheControl(req) {
		// OpenAI's chat protocol caches implicitly; the explicit breakpoint
		// positions are lost.
		opt.Losses.Addf(ir.LossDowngraded, "cache_control", "request.messages[].parts[].cache_control",
			"target caches implicitly", ir.FormatAnthropicMessages, ir.FormatOpenAIChat)
	}
	if req.SafetySettings != nil {
		opt.Losses.Addf(ir.LossDropped, "safety_settings", "request.safety_settings",
			"target has no safety settings", ir.FormatGeminiContents, ir.FormatOpenAIChat)
	}
	if len(req.BetaFeatures) > 0 {
		opt.Losses.Addf(ir.LossDropped, "beta_features", "request.beta_features",
			"target has no beta header", ir.FormatAnthropicMessages, ir.FormatOpenAIChat)
	}
	if req.Reasoning != nil && req.Reasoning.Summary != "" {
		opt.Losses.Addf(ir.LossDropped, "reasoning.summary", "request.reasoning.summary",
			"target has no reasoning summary", ir.FormatOpenAIResponses, ir.FormatOpenAIChat)
	}
	return nil
}

func hasCacheControl(req *ir.Request) bool {
	for _, p := range req.System {
		if p.CacheControl != nil {
			return true
		}
	}
	for _, m := range req.Messages {
		for _, p := range m.Parts {
			if p.CacheControl != nil {
				return true
			}
		}
	}
	return false
}

// isReasoningRequest reports whether the request targets a reasoning model.
func isReasoningRequest(req *ir.Request) bool {
	if req.Reasoning != nil && req.Reasoning.Enabled {
		return true
	}
	name := strings.ToLower(req.Model)
	for _, prefix := range []string{"o1", "o3", "o4", "gpt-5", "gpt-6"} {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	return false
}

// effortForBudget approximates a reasoning budget with an effort level.
func effortForBudget(budget *int) string {
	if budget == nil {
		return "medium"
	}
	switch b := *budget; {
	case b <= 1024:
		return "low"
	case b <= 8192:
		return "medium"
	default:
		return "high"
	}
}

// concatText joins text parts, recording non-text parts as losses.
func concatText(parts []ir.Part) string {
	var sb strings.Builder
	for _, p := range parts {
		if p.Kind == ir.PartText {
			sb.WriteString(p.Text)
		}
	}
	return sb.String()
}

// encodeMessage renders one IR message, possibly into several wire messages.
//
// The IR keeps a tool result wherever the source protocol put it (Anthropic
// nests tool_result blocks inside a user turn), while OpenAI requires a
// dedicated "tool" role message carrying tool_call_id. Tool result parts are
// therefore split out into their own messages regardless of the enclosing
// role.
func encodeMessage(m ir.Message, opt codec.EncodeOptions) ([]message, error) {
	targetRole := string(m.Role)
	if targetRole == string(ir.RoleModel) {
		targetRole = "assistant"
	}

	var out []message
	var remaining []ir.Part

	// Tool results become standalone tool messages.
	for _, p := range m.Parts {
		if p.Kind != ir.PartToolResult || p.ToolResult == nil {
			remaining = append(remaining, p)
			continue
		}
		out = append(out, message{
			Role:       "tool",
			ToolCallID: p.ToolResult.ToolUseID,
			Content:    mustRaw(toolResultText(p.ToolResult)),
		})
	}

	// If the message carried nothing but tool results, we are done.
	if len(remaining) == 0 {
		return out, nil
	}

	// A message whose remaining parts are all non-content markers (e.g. an
	// assistant turn that only called tools) still needs to be emitted when it
	// has tool calls, so fall through to the normal path.
	encoded, err := encodeContentMessage(m, targetRole, remaining, opt)
	if err != nil {
		return nil, err
	}
	if encoded != nil {
		out = append(out, *encoded)
	}
	return out, nil
}

// encodeContentMessage renders the non-tool-result parts of a message.
func encodeContentMessage(m ir.Message, role string, parts []ir.Part, opt codec.EncodeOptions) (*message, error) {
	out := message{Role: role, Name: m.Name}

	var (
		contentParts []part
		textOnly     strings.Builder
		hasNonText   bool
		toolCalls    []toolCall
		refusal      string
	)

	for i, p := range parts {
		path := fmt.Sprintf("messages[].parts[%d]", i)
		switch p.Kind {
		case ir.PartText:
			textOnly.WriteString(p.Text)
			contentParts = append(contentParts, part{Type: "text", Text: p.Text})

		case ir.PartRefusal:
			refusal = p.Text
			if p.Text != "" {
				hasNonText = true
				contentParts = append(contentParts, part{Type: "refusal", Text: p.Text})
			}

		case ir.PartImage:
			if p.Image == nil {
				continue
			}
			hasNonText = true
			contentParts = append(contentParts, part{
				Type:     "image_url",
				ImageURL: mustRaw(encodeImageURL(p.Image)),
			})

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
			// The OpenAI chat wire format has no thinking block.
			opt.Losses.Addf(ir.LossDropped, "part.thinking", path,
				"target has no thinking block", ir.FormatAnthropicMessages, ir.FormatOpenAIChat)

		case ir.PartToolResult:
			// Only reachable if the caller bypassed encodeMessage.
			if p.ToolResult != nil {
				opt.Losses.Addf(ir.LossDowngraded, "part.tool_result", path,
					"rendered as text", ir.FormatAnthropicMessages, ir.FormatOpenAIChat)
				textOnly.WriteString(toolResultText(p.ToolResult))
			}

		case ir.PartUnknown:
			if len(p.Raw) > 0 {
				var pp part
				if err := json.Unmarshal(p.Raw, &pp); err == nil && pp.Type != "" {
					hasNonText = true
					contentParts = append(contentParts, pp)
					continue
				}
			}
			opt.Losses.Addf(ir.LossDropped, "part.unknown", path,
				"unrecognized part", ir.FormatAnthropicMessages, ir.FormatOpenAIChat)
		}
	}

	// Content shape: a plain string when everything is text, otherwise the
	// parts array. An assistant message with only tool calls has no content.
	switch {
	case hasNonText:
		out.Content = mustRaw(contentParts)
	case textOnly.Len() > 0:
		out.Content = mustRaw(textOnly.String())
	}

	if refusal != "" {
		out.Refusal = refusal
	}
	if len(toolCalls) > 0 {
		out.ToolCalls = toolCalls
	}

	// Skip a message that would carry nothing at all.
	if len(out.Content) == 0 && len(out.ToolCalls) == 0 && out.Refusal == "" {
		return nil, nil
	}
	return &out, nil
}

// toolResultText flattens a tool result into text.
func toolResultText(tr *ir.ToolResult) string {
	if tr == nil {
		return ""
	}
	var sb strings.Builder
	for _, p := range tr.Parts {
		switch p.Kind {
		case ir.PartText:
			sb.WriteString(p.Text)
		case ir.PartImage:
			// OpenAI tool messages cannot carry images.
			sb.WriteString("[image]")
		default:
			if len(p.Raw) > 0 {
				sb.Write(p.Raw)
			}
		}
	}
	return sb.String()
}

// encodeImageURL renders an IR image in OpenAI's image_url shape.
func encodeImageURL(img *ir.Image) any {
	if img == nil {
		return nil
	}
	var url string
	switch img.Source {
	case "base64":
		media := img.MediaType
		if media == "" {
			media = "image/png"
		}
		url = "data:" + media + ";base64," + string(img.Data)
	default:
		url = img.URL
	}
	return map[string]any{"url": url}
}

// encodeTool renders a tool definition.
func encodeTool(t ir.Tool) tool {
	if (t.Type == "server" || t.Type == "web_search" || t.Type == "file_search") && len(t.Raw) > 0 {
		var w tool
		if err := json.Unmarshal(t.Raw, &w); err == nil {
			return w
		}
	}
	var out tool
	out.Type = "function"
	out.Function.Name = t.Name
	out.Function.Description = t.Description
	out.Function.Parameters = t.Parameters
	if len(out.Function.Parameters) == 0 {
		out.Function.Parameters = json.RawMessage(`{"type":"object","properties":{}}`)
	}
	out.Function.Strict = t.Strict
	return out
}

// encodeToolChoice renders the normalized tool choice.
func encodeToolChoice(tc *ir.ToolChoice) json.RawMessage {
	if tc == nil {
		return nil
	}
	switch tc.Mode {
	case "auto":
		return mustRaw("auto")
	case "none":
		return mustRaw("none")
	case "required":
		return mustRaw("required")
	case "specific":
		return mustRaw(map[string]any{
			"type":     "function",
			"function": map[string]any{"name": tc.Name},
		})
	default:
		return mustRaw(tc.Mode)
	}
}

// encodeResponseFormat renders the normalized output constraint.
func encodeResponseFormat(rf *ir.ResponseFormat) *responseFormat {
	switch rf.Kind {
	case "json":
		return &responseFormat{Type: "json_object"}
	case "json_schema":
		out := &responseFormat{Type: "json_schema"}
		out.JSONSchema = &struct {
			Name        string          `json:"name,omitempty"`
			Description string          `json:"description,omitempty"`
			Schema      json.RawMessage `json:"schema,omitempty"`
			Strict      *bool           `json:"strict,omitempty"`
		}{
			Name:   rf.Name,
			Schema: rf.Schema,
			Strict: rf.Strict,
		}
		return out
	case "text":
		return &responseFormat{Type: "text"}
	default:
		return nil
	}
}
