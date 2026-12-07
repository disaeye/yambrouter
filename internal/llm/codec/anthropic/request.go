package anthropic

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/yambrouter/yambrouter/internal/llm/codec"
	"github.com/yambrouter/yambrouter/internal/llm/ir"
)

// requestKnownFields lists the request fields the codec models. Everything
// else is preserved in Extra.
var requestKnownFields = []string{
	"model", "max_tokens", "system", "messages", "stream", "temperature",
	"top_p", "top_k", "stop_sequences", "tools", "tool_choice", "thinking",
	"metadata", "service_tier",
}

var messageKnownFields = []string{"role", "content"}

var blockKnownFields = []string{
	"type", "text", "thinking", "signature", "source", "id", "name", "input",
	"tool_use_id", "content", "is_error", "cache_control",
}

var toolKnownFields = []string{"type", "name", "description", "input_schema"}

// ---- decode: Anthropic request -> IR ----

// decodeRequest converts a /v1/messages body into the IR.
func decodeRequest(body []byte, losses *ir.LossSet) (*ir.Request, error) {
	fields, err := codec.RawObjectFields(body)
	if err != nil {
		return nil, fmt.Errorf("anthropic: parse request: %w", err)
	}

	var w request
	if err := json.Unmarshal(body, &w); err != nil {
		return nil, fmt.Errorf("anthropic: parse request: %w", err)
	}
	w.Extra = codec.TakeFields(fields, requestKnownFields...)

	out := &ir.Request{
		Model:  w.Model,
		Stream: w.Stream,
		Extra:  w.Extra,
	}
	out.Generation.Temperature = w.Temperature
	out.Generation.ServiceTier = w.ServiceTier
	out.Generation.TopP = w.TopP
	out.Generation.TopK = w.TopK
	out.Generation.MaxOutputTokens = w.MaxTokens
	out.Generation.Stop = w.StopSequences

	// system: a plain string or an array of blocks carrying cache_control.
	if len(w.System) > 0 {
		parts, err := decodeSystem(w.System)
		if err != nil {
			return nil, err
		}
		out.System = parts
	}

	// thinking -> reasoning
	if w.Thinking != nil {
		switch w.Thinking.Type {
		case "enabled":
			out.Reasoning = &ir.Reasoning{Enabled: true, Budget: w.Thinking.BudgetTokens}
		case "disabled":
			out.Reasoning = &ir.Reasoning{Enabled: false}
		}
	}

	// tool_choice -> normalized
	if w.ToolChoice != nil {
		out.ToolChoice = decodeToolChoice(w.ToolChoice)
	}

	// metadata.user_id -> User
	if w.Metadata != nil {
		out.Metadata = map[string]string{}
		for k, v := range w.Metadata {
			if s, ok := v.(string); ok {
				out.Metadata[k] = s
			}
		}
		if uid, ok := w.Metadata["user_id"].(string); ok {
			out.User = uid
			delete(out.Metadata, "user_id")
		}
		if len(out.Metadata) == 0 {
			out.Metadata = nil
		}
	}

	// tools
	for _, t := range w.Tools {
		out.Tools = append(out.Tools, decodeTool(t))
	}

	// messages
	for i, m := range w.Messages {
		msg, err := decodeMessage(m)
		if err != nil {
			return nil, fmt.Errorf("anthropic: message[%d]: %w", i, err)
		}
		out.Messages = append(out.Messages, msg)
	}

	return out, nil
}

// decodeSystem parses the system field, which is either a string or an array
// of content blocks. Cache breakpoints on system blocks are preserved.
func decodeSystem(raw json.RawMessage) ([]ir.Part, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil, nil
	}
	if strings.HasPrefix(trimmed, "\"") {
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return nil, fmt.Errorf("anthropic: system: %w", err)
		}
		if s == "" {
			return nil, nil
		}
		return []ir.Part{{Kind: ir.PartText, Text: s}}, nil
	}

	var blocks []block
	if err := json.Unmarshal(raw, &blocks); err != nil {
		return nil, fmt.Errorf("anthropic: system blocks: %w", err)
	}
	parts := make([]ir.Part, 0, len(blocks))
	for _, b := range blocks {
		if b.Type != "" && b.Type != "text" {
			// Non-text system blocks (e.g. future types) keep their raw form.
			parts = append(parts, ir.Part{Kind: ir.PartUnknown, Raw: mustRaw(b)})
			continue
		}
		parts = append(parts, ir.Part{
			Kind:         ir.PartText,
			Text:         b.Text,
			CacheControl: decodeCacheControl(b.CacheControl),
		})
	}
	return parts, nil
}

// decodeCacheControl maps the wire cache hint into the IR.
func decodeCacheControl(cc *cacheControl) *ir.CacheHint {
	if cc == nil {
		return nil
	}
	return &ir.CacheHint{Type: cc.Type, TTL: cc.TTL}
}

// encodeCacheControl maps the IR cache hint back to the wire shape.
func encodeCacheControl(h *ir.CacheHint) *cacheControl {
	if h == nil {
		return nil
	}
	return &cacheControl{Type: h.Type, TTL: h.TTL}
}

// decodeToolChoice normalizes Anthropic's tool_choice.
func decodeToolChoice(tc *toolChoice) *ir.ToolChoice {
	out := &ir.ToolChoice{DisableParallel: tc.DisableParallelToolUse}
	switch tc.Type {
	case "auto":
		out.Mode = "auto"
	case "any":
		out.Mode = "required"
	case "tool":
		out.Mode = "specific"
		out.Name = tc.Name
	case "none":
		out.Mode = "none"
	default:
		out.Mode = tc.Type
	}
	return out
}

// encodeToolChoice renders the normalized tool choice in Anthropic's shape.
func encodeToolChoice(tc *ir.ToolChoice) *toolChoice {
	if tc == nil {
		return nil
	}
	out := &toolChoice{DisableParallelToolUse: tc.DisableParallel}
	switch tc.Mode {
	case "auto":
		out.Type = "auto"
	case "none":
		out.Type = "none"
	case "required":
		out.Type = "any"
	case "specific":
		out.Type = "tool"
		out.Name = tc.Name
	default:
		out.Type = tc.Mode
	}
	return out
}

// decodeTool converts a tool definition, keeping server-tool definitions in
// their raw form.
func decodeTool(t tool) ir.Tool {
	out := ir.Tool{
		Name:        t.Name,
		Description: t.Description,
		Parameters:  t.InputSchema,
	}
	if t.Type != "" && t.Type != "custom" {
		// Server tools (web_search_20250305, computer_20250124, ...) have
		// shapes that do not normalize into a function schema.
		out.Type = "server"
		out.Raw = mustRaw(t)
	} else {
		out.Type = "function"
	}
	return out
}

// encodeTool renders a tool definition in Anthropic's shape.
func encodeTool(t ir.Tool) tool {
	if t.Type == "server" && len(t.Raw) > 0 {
		var w tool
		if err := json.Unmarshal(t.Raw, &w); err == nil {
			return w
		}
	}
	out := tool{Name: t.Name, Description: t.Description, InputSchema: t.Parameters}
	if len(t.Parameters) == 0 {
		// Anthropic requires input_schema; an empty object schema is valid.
		out.InputSchema = json.RawMessage(`{"type":"object","properties":{}}`)
	}
	return out
}

// ---- decode: messages and blocks ----

func decodeMessage(m message) (ir.Message, error) {
	out := ir.Message{Role: ir.Role(m.Role)}
	parts, err := decodeBlocks(m.Content, m.Role)
	if err != nil {
		return out, err
	}
	out.Parts = parts
	return out, nil
}

// decodeBlocks parses a content field that is either a plain string or an
// array of blocks.
func decodeBlocks(raw json.RawMessage, role string) ([]ir.Part, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil, nil
	}
	if strings.HasPrefix(trimmed, "\"") {
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return nil, err
		}
		if s == "" {
			return nil, nil
		}
		return []ir.Part{{Kind: ir.PartText, Text: s}}, nil
	}

	var fields []map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, fmt.Errorf("content blocks: %w", err)
	}

	parts := make([]ir.Part, 0, len(fields))
	for _, bf := range fields {
		var b block
		nb, _ := json.Marshal(bf)
		if err := json.Unmarshal(nb, &b); err != nil {
			return nil, err
		}
		b.Extra = codec.TakeFields(bf, blockKnownFields...)
		p, ok := decodeBlock(b, role)
		if !ok {
			continue
		}
		parts = append(parts, p)
	}
	return parts, nil
}

// decodeBlock converts one Anthropic block into an IR part.
func decodeBlock(b block, role string) (ir.Part, bool) {
	switch b.Type {
	case "text":
		return ir.Part{
			Kind:         ir.PartText,
			Text:         b.Text,
			CacheControl: decodeCacheControl(b.CacheControl),
			Extra:        b.Extra,
		}, true

	case "thinking", "redacted_thinking":
		return ir.Part{
			Kind: ir.PartThinking,
			Thinking: &ir.Thinking{
				Text:      b.Thinking,
				Signature: b.Signature,
			},
		}, true

	case "image":
		img := &ir.Image{}
		if b.Source != nil {
			img.Source = b.Source.Type
			img.MediaType = b.Source.MediaType
			img.Data = []byte(b.Source.Data)
			img.URL = b.Source.URL
		}
		return ir.Part{
			Kind:         ir.PartImage,
			Image:        img,
			CacheControl: decodeCacheControl(b.CacheControl),
		}, true

	case "tool_use":
		return ir.Part{
			Kind: ir.PartToolUse,
			ToolUse: &ir.ToolUse{
				ID:        b.ID,
				Name:      b.Name,
				Arguments: b.Input,
			},
			CacheControl: decodeCacheControl(b.CacheControl),
		}, true

	case "tool_result":
		res := &ir.ToolResult{ToolUseID: b.ToolUseID, IsError: b.IsError}
		if len(b.Content) > 0 {
			inner, err := decodeBlocks(b.Content, "user")
			if err == nil {
				res.Parts = inner
			}
		}
		return ir.Part{
			Kind:         ir.PartToolResult,
			ToolResult:   res,
			CacheControl: decodeCacheControl(b.CacheControl),
		}, true

	default:
		// Unknown or server-tool block: preserve verbatim.
		return ir.Part{Kind: ir.PartUnknown, Raw: mustRaw(b)}, true
	}
}

// ---- encode: IR -> Anthropic request ----

// encodeRequest renders the IR as a /v1/messages body.
func encodeRequest(req *ir.Request, opt codec.EncodeOptions) ([]byte, error) {
	w := request{
		Model:       req.Model,
		Stream:      req.Stream,
		Temperature: req.Generation.Temperature,
		TopP:        req.Generation.TopP,
		TopK:        req.Generation.TopK,
		ServiceTier: req.Generation.ServiceTier,
	}

	// Anthropic requires max_tokens.
	if req.Generation.MaxOutputTokens != nil {
		w.MaxTokens = req.Generation.MaxOutputTokens
	} else {
		def := opt.Defaults.MaxOutputTokens
		if def <= 0 {
			def = DefaultMaxTokens
		}
		w.MaxTokens = &def
	}
	if req.Model == "" {
		w.Model = opt.Defaults.Model
	}

	if len(req.Generation.Stop) > 0 {
		w.StopSequences = req.Generation.Stop
	}

	// reasoning -> thinking
	if req.Reasoning != nil && req.Reasoning.Enabled {
		budget := req.Reasoning.Budget
		if budget == nil || *budget <= 0 {
			if req.Reasoning.Effort != "" {
				// Anthropic expresses reasoning depth as a token budget, not a
				// level, so the level is approximated.
				b := budgetForEffort(req.Reasoning.Effort)
				budget = &b
				opt.Losses.Addf(ir.LossDowngraded, "reasoning.effort", "request.reasoning.effort",
					"mapped to thinking.budget_tokens", ir.FormatOpenAIResponses, ir.FormatAnthropicMessages)
			} else {
				def := DefaultThinkingBudget
				budget = &def
			}
		}
		w.Thinking = &thinking{Type: "enabled", BudgetTokens: budget}
		if req.Reasoning.Summary != "" {
			opt.Losses.Addf(ir.LossDropped, "reasoning.summary", "request.reasoning.summary",
				"target has no reasoning summary", ir.FormatOpenAIResponses, ir.FormatAnthropicMessages)
		}
	}

	// system
	if len(req.System) > 0 {
		sys, dropped := encodeSystem(req.System, opt)
		w.System = sys
		for _, d := range dropped {
			opt.Losses.Addf(ir.LossDropped, d, "system", "target caches differently",
				ir.FormatAnthropicMessages, ir.FormatAnthropicMessages)
		}
	}

	// messages
	for _, m := range req.Messages {
		msg, err := encodeMessage(m, opt)
		if err != nil {
			return nil, err
		}
		w.Messages = append(w.Messages, msg)
	}

	// tools
	for _, t := range req.Tools {
		w.Tools = append(w.Tools, encodeTool(t))
	}
	if len(w.Tools) == 0 {
		w.Tools = nil
	}

	w.ToolChoice = encodeToolChoice(req.ToolChoice)

	// metadata
	if req.User != "" {
		w.Metadata = map[string]any{"user_id": req.User}
	}

	// Generation fields Anthropic cannot express.
	recordUnsupportedGeneration(req, opt)

	return codec.MarshalWithExtra(w, req.Extra)
}

// budgetForEffort approximates a reasoning effort level with a token budget.
func budgetForEffort(effort string) int {
	switch effort {
	case "minimal":
		return 512
	case "low":
		return 2048
	case "medium":
		return 8192
	case "high":
		return 24576
	case "xhigh", "max":
		return 32768
	default:
		return DefaultThinkingBudget
	}
}

// encodeSystem renders system parts. Anthropic accepts either a string or an
// array of text blocks; an array is used when any part carries cache control.
func encodeSystem(parts []ir.Part, opt codec.EncodeOptions) (json.RawMessage, []string) {
	needArray := false
	for _, p := range parts {
		if p.CacheControl != nil {
			needArray = true
			break
		}
	}

	var dropped []string
	if !needArray {
		// Plain string form, but only when every part is plain text.
		var sb strings.Builder
		for _, p := range parts {
			if p.Kind != ir.PartText {
				needArray = true
				break
			}
			sb.WriteString(p.Text)
		}
		if !needArray {
			b, _ := json.Marshal(sb.String())
			return b, dropped
		}
	}

	// Block array form preserves cache breakpoints.
	var blocks []block
	for _, p := range parts {
		if p.Kind == ir.PartUnknown && len(p.Raw) > 0 {
			var b block
			if err := json.Unmarshal(p.Raw, &b); err == nil {
				blocks = append(blocks, b)
				continue
			}
		}
		if p.Kind != ir.PartText {
			dropped = append(dropped, "system."+string(p.Kind))
			continue
		}
		blocks = append(blocks, block{
			Type:         "text",
			Text:         p.Text,
			CacheControl: encodeCacheControl(p.CacheControl),
		})
	}
	b, _ := json.Marshal(blocks)
	return b, dropped
}

// encodeMessage renders one IR message.
func encodeMessage(m ir.Message, opt codec.EncodeOptions) (message, error) {
	out := message{Role: string(m.Role)}
	if out.Role == string(ir.RoleModel) {
		out.Role = "assistant"
	}
	if out.Role == string(ir.RoleTool) {
		// Anthropic represents tool output as a user turn with tool_result
		// blocks.
		out.Role = "user"
	}

	blocks, err := encodeBlocks(m.Parts, opt)
	if err != nil {
		return out, err
	}
	b, err := json.Marshal(blocks)
	if err != nil {
		return out, err
	}
	out.Content = b
	return out, nil
}

// encodeBlocks renders IR parts as Anthropic blocks.
func encodeBlocks(parts []ir.Part, opt codec.EncodeOptions) ([]block, error) {
	blocks := make([]block, 0, len(parts))
	for i, p := range parts {
		path := fmt.Sprintf("parts[%d]", i)
		switch p.Kind {
		case ir.PartText:
			blocks = append(blocks, block{
				Type:         "text",
				Text:         p.Text,
				CacheControl: encodeCacheControl(p.CacheControl),
			})

		case ir.PartRefusal:
			// Anthropic has no refusal block; text is the closest carrier.
			opt.Losses.Addf(ir.LossDowngraded, "part.refusal", path,
				"rendered as text", ir.FormatOpenAIChat, ir.FormatAnthropicMessages)
			blocks = append(blocks, block{Type: "text", Text: p.Text})

		case ir.PartThinking:
			if p.Thinking == nil {
				continue
			}
			blocks = append(blocks, block{
				Type:      "thinking",
				Thinking:  p.Thinking.Text,
				Signature: p.Thinking.Signature,
			})

		case ir.PartImage:
			if p.Image == nil {
				continue
			}
			src := &imageSource{Type: p.Image.Source, URL: p.Image.URL}
			if p.Image.Source == "" {
				src.Type = "base64"
			}
			if src.Type == "base64" {
				src.MediaType = p.Image.MediaType
				src.Data = string(p.Image.Data)
			}
			blocks = append(blocks, block{
				Type:         "image",
				Source:       src,
				CacheControl: encodeCacheControl(p.CacheControl),
			})

		case ir.PartToolUse:
			if p.ToolUse == nil {
				continue
			}
			input := p.ToolUse.Arguments
			if len(input) == 0 {
				input = json.RawMessage(`{}`)
			}
			blocks = append(blocks, block{
				Type:         "tool_use",
				ID:           p.ToolUse.ID,
				Name:         p.ToolUse.Name,
				Input:        input,
				CacheControl: encodeCacheControl(p.CacheControl),
			})

		case ir.PartToolResult:
			if p.ToolResult == nil {
				continue
			}
			content := json.RawMessage(`""`)
			if inner, err := encodeBlocks(p.ToolResult.Parts, opt); err == nil && len(inner) > 0 {
				// A single text result is sent as a plain string, matching
				// what clients send.
				if len(inner) == 1 && inner[0].Type == "text" {
					content, _ = json.Marshal(inner[0].Text)
				} else if b, err := json.Marshal(inner); err == nil {
					content = b
				}
			}
			blocks = append(blocks, block{
				Type:         "tool_result",
				ToolUseID:    p.ToolResult.ToolUseID,
				Content:      content,
				IsError:      p.ToolResult.IsError,
				CacheControl: encodeCacheControl(p.CacheControl),
			})

		case ir.PartUnknown:
			if len(p.Raw) > 0 {
				var b block
				if err := json.Unmarshal(p.Raw, &b); err == nil {
					blocks = append(blocks, b)
					continue
				}
			}

		default:
			opt.Losses.Addf(ir.LossDropped, "part."+string(p.Kind), path,
				"unsupported part", ir.FormatOpenAIChat, ir.FormatAnthropicMessages)
		}
	}
	return blocks, nil
}

// recordUnsupportedGeneration records losses for generation controls Anthropic
// cannot express.
func recordUnsupportedGeneration(req *ir.Request, opt codec.EncodeOptions) {
	g := req.Generation
	add := func(field, note string) {
		opt.Losses.Addf(ir.LossDropped, field, "request.generation."+strings.TrimPrefix(field, "generation."),
			note, ir.FormatOpenAIChat, ir.FormatAnthropicMessages)
	}
	if g.Seed != nil {
		add("generation.seed", "target has no seed")
	}
	if g.FrequencyPenalty != nil {
		add("generation.frequency_penalty", "target has no frequency penalty")
	}
	if g.PresencePenalty != nil {
		add("generation.presence_penalty", "target has no presence penalty")
	}
	if g.LogitBias != nil {
		add("generation.logit_bias", "target has no logit bias")
	}
	if g.Logprobs != nil && *g.Logprobs {
		add("generation.logprobs", "target has no logprobs")
	}
	if g.N != nil && *g.N > 1 {
		opt.Losses.Addf(ir.LossDowngraded, "generation.n", "request.generation.n",
			"target returns a single candidate", ir.FormatOpenAIChat, ir.FormatAnthropicMessages)
	}
	if req.ResponseFormat != nil {
		opt.Losses.Addf(ir.LossDowngraded, "response_format", "request.response_format",
			"target has no JSON mode", ir.FormatOpenAIChat, ir.FormatAnthropicMessages)
	}
	if req.PromptCacheKey != "" && !hasAnyCacheControl(req) {
		opt.Losses.Addf(ir.LossDowngraded, "prompt_cache_key", "request.prompt_cache_key",
			"target caches via per-block breakpoints", ir.FormatOpenAIChat, ir.FormatAnthropicMessages)
	}
}

func hasAnyCacheControl(req *ir.Request) bool {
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

func mustRaw(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	return b
}
