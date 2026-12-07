package responses

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/yambrouter/yambrouter/internal/llm/codec"
	"github.com/yambrouter/yambrouter/internal/llm/ir"
)

var requestKnownFields = []string{
	"model", "input", "instructions", "max_output_tokens", "temperature",
	"top_p", "parallel_tool_calls", "service_tier", "verbosity", "tools",
	"tool_choice", "reasoning", "text", "stream", "store", "metadata",
	"previous_response_id", "prompt_cache_key", "safety_identifier",
	"truncation", "include",
}

var itemKnownFields = []string{
	"type", "id", "role", "status", "content", "call_id", "name",
	"arguments", "output", "summary", "encrypted_content",
}

var contentPartKnownFields = []string{
	"type", "text", "image_url", "detail", "filename", "file_data",
	"file_id", "refusal", "annotations",
}

var toolKnownFields = []string{"type", "name", "description", "parameters", "strict"}

// ---- decode: Responses request -> IR ----

func decodeRequest(body []byte) (*ir.Request, error) {
	fields, err := rawObjectFields(body)
	if err != nil {
		return nil, fmt.Errorf("responses: parse request: %w", err)
	}

	var w request
	if err := json.Unmarshal(body, &w); err != nil {
		return nil, fmt.Errorf("responses: parse request: %w", err)
	}

	out := &ir.Request{Model: w.Model}
	if w.Stream != nil {
		out.Stream = *w.Stream
	}

	// instructions map onto the IR system block.
	if w.Instructions != "" {
		out.System = []ir.Part{{Kind: ir.PartText, Text: w.Instructions}}
	}

	// generation
	out.Generation.MaxOutputTokens = w.MaxOutputTokens
	out.Generation.Temperature = w.Temperature
	out.Generation.TopP = w.TopP
	out.Generation.ParallelToolCalls = w.ParallelToolCalls
	out.Generation.ServiceTier = w.ServiceTier
	out.Generation.Verbosity = w.Verbosity

	// reasoning
	if w.Reasoning != nil {
		r := &ir.Reasoning{}
		if w.Reasoning.Effort != "" {
			r.Enabled = true
			r.Effort = w.Reasoning.Effort
		}
		if w.Reasoning.Summary != "" {
			r.Enabled = true
			r.Summary = w.Reasoning.Summary
		}
		if r.Enabled {
			out.Reasoning = r
		}
	}

	// text format -> response format
	if w.Text != nil && w.Text.Format != nil {
		out.ResponseFormat = decodeTextFormat(w.Text.Format)
	}

	// tools
	for _, t := range w.Tools {
		out.Tools = append(out.Tools, decodeTool(t))
	}
	out.ToolChoice = decodeToolChoice(w.ToolChoice)

	// input: a plain string or an array of items
	if len(w.Input) > 0 {
		if err := decodeInput(w.Input, out); err != nil {
			return nil, err
		}
	}

	if w.Metadata != nil {
		out.Metadata = w.Metadata
	}
	if w.PromptCacheKey != nil {
		out.PromptCacheKey = *w.PromptCacheKey
	}
	if w.SafetyIdentifier != nil {
		out.User = *w.SafetyIdentifier
	}
	if w.PreviousResponseID != "" {
		// The IR has no multi-turn chaining slot; preserve it so the return
		// trip to Responses keeps working.
		out.Extra = map[string]json.RawMessage{
			"previous_response_id": mustRaw(w.PreviousResponseID),
		}
	}

	extra := takeFields(fields, requestKnownFields...)
	if len(extra) > 0 {
		if out.Extra == nil {
			out.Extra = map[string]json.RawMessage{}
		}
		for k, v := range extra {
			out.Extra[k] = v
		}
	}
	return out, nil
}

// decodeInput parses the input field into messages.
func decodeInput(raw json.RawMessage, out *ir.Request) error {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil
	}
	// A bare string is a single user message.
	if strings.HasPrefix(trimmed, "\"") {
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return fmt.Errorf("responses: input string: %w", err)
		}
		if s != "" {
			out.Messages = append(out.Messages, ir.Message{
				Role:  ir.RoleUser,
				Parts: []ir.Part{{Kind: ir.PartText, Text: s}},
			})
		}
		return nil
	}

	var rawItems []map[string]json.RawMessage
	if err := json.Unmarshal(raw, &rawItems); err != nil {
		return fmt.Errorf("responses: input items: %w", err)
	}

	// Tool results are collected so they can be grouped into a single turn,
	// matching how the other protocols express them.
	var pendingToolResults []ir.Part

	flushToolResults := func() {
		if len(pendingToolResults) > 0 {
			out.Messages = append(out.Messages, ir.Message{
				Role:  ir.RoleTool,
				Parts: pendingToolResults,
			})
			pendingToolResults = nil
		}
	}

	for _, rawItem := range rawItems {
		var it item
		b, _ := json.Marshal(rawItem)
		if err := json.Unmarshal(b, &it); err != nil {
			return err
		}
		it.Extra = takeFields(rawItem, itemKnownFields...)

		switch it.Type {
		case "function_call":
			flushToolResults()
			args := json.RawMessage(it.Arguments)
			if len(args) == 0 || !json.Valid(args) {
				args = json.RawMessage(`{}`)
			}
			out.Messages = append(out.Messages, ir.Message{
				Role: ir.RoleAssistant,
				Parts: []ir.Part{{
					Kind: ir.PartToolUse,
					ToolUse: &ir.ToolUse{
						ID:        it.CallID,
						Name:      it.Name,
						Arguments: args,
					},
				}},
			})

		case "function_call_output":
			var text string
			if len(it.Output) > 0 {
				// Output is a string or a structured object.
				if json.Unmarshal(it.Output, &text) != nil {
					text = string(it.Output)
				}
			}
			pendingToolResults = append(pendingToolResults, ir.Part{
				Kind: ir.PartToolResult,
				ToolResult: &ir.ToolResult{
					ToolUseID: it.CallID,
					Parts:     []ir.Part{{Kind: ir.PartText, Text: text}},
				},
			})

		case "reasoning":
			flushToolResults()
			var text strings.Builder
			for _, s := range it.Summary {
				text.WriteString(s.Text)
			}
			out.Messages = append(out.Messages, ir.Message{
				Role: ir.RoleAssistant,
				Parts: []ir.Part{{
					Kind:     ir.PartThinking,
					Thinking: &ir.Thinking{Text: text.String(), Signature: it.EncryptedContent},
				}},
			})

		case "message", "":
			flushToolResults()
			parts, err := decodeContent(it.Content)
			if err != nil {
				return err
			}
			role := decodeRole(it.Role)
			// A system/developer message becomes the system block.
			if role == ir.RoleSystem || role == ir.RoleDeveloper {
				out.System = append(out.System, parts...)
				continue
			}
			out.Messages = append(out.Messages, ir.Message{Role: role, Parts: parts})

		default:
			// Unknown item types are preserved verbatim as a message part so
			// they survive the round trip.
			flushToolResults()
			out.Messages = append(out.Messages, ir.Message{
				Role:  ir.RoleUser,
				Parts: []ir.Part{{Kind: ir.PartUnknown, Raw: mustRaw(it)}},
			})
		}
	}
	flushToolResults()
	return nil
}

func decodeRole(r string) ir.Role {
	switch r {
	case "assistant":
		return ir.RoleAssistant
	case "system":
		return ir.RoleSystem
	case "developer":
		return ir.RoleDeveloper
	case "tool":
		return ir.RoleTool
	default:
		return ir.RoleUser
	}
}

// decodeContent parses a message content field.
func decodeContent(raw json.RawMessage) ([]ir.Part, error) {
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

	var rawParts []map[string]json.RawMessage
	if err := json.Unmarshal(raw, &rawParts); err != nil {
		return nil, fmt.Errorf("responses: content parts: %w", err)
	}

	parts := make([]ir.Part, 0, len(rawParts))
	for _, rp := range rawParts {
		var cp contentPart
		b, _ := json.Marshal(rp)
		if err := json.Unmarshal(b, &cp); err != nil {
			return nil, err
		}
		cp.Extra = takeFields(rp, contentPartKnownFields...)

		switch cp.Type {
		case "input_text", "output_text", "text":
			parts = append(parts, ir.Part{Kind: ir.PartText, Text: cp.Text})
		case "input_image":
			parts = append(parts, ir.Part{Kind: ir.PartImage, Image: decodeImage(cp)})
		case "input_file":
			parts = append(parts, ir.Part{Kind: ir.PartUnknown, Raw: mustRaw(cp)})
		case "refusal":
			text := cp.Refusal
			if text == "" {
				text = cp.Text
			}
			parts = append(parts, ir.Part{Kind: ir.PartRefusal, Text: text})
		default:
			parts = append(parts, ir.Part{Kind: ir.PartUnknown, Raw: mustRaw(cp)})
		}
	}
	return parts, nil
}

// decodeImage normalizes the input_image shape.
func decodeImage(cp contentPart) *ir.Image {
	img := &ir.Image{}
	if media, data, ok := splitDataURL(cp.ImageURL); ok {
		img.Source = "base64"
		img.MediaType = media
		img.Data = []byte(data)
		return img
	}
	img.Source = "url"
	img.URL = cp.ImageURL
	return img
}

// decodeTextFormat maps the text.format constraint onto the IR.
func decodeTextFormat(f *textFormat) *ir.ResponseFormat {
	switch f.Type {
	case "json_object":
		return &ir.ResponseFormat{Kind: "json"}
	case "json_schema":
		return &ir.ResponseFormat{
			Kind:   "json_schema",
			Name:   f.Name,
			Schema: f.Schema,
			Strict: f.Strict,
		}
	case "text":
		return &ir.ResponseFormat{Kind: "text"}
	default:
		return &ir.ResponseFormat{Kind: f.Type}
	}
}

func decodeTool(t tool) ir.Tool {
	if t.Type != "" && t.Type != "function" {
		return ir.Tool{Type: t.Type, Raw: mustRaw(t)}
	}
	return ir.Tool{
		Type:        "function",
		Name:        t.Name,
		Description: t.Description,
		Parameters:  t.Parameters,
		Strict:      t.Strict,
	}
}

func decodeToolChoice(raw json.RawMessage) *ir.ToolChoice {
	if len(raw) == 0 {
		return nil
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		switch s {
		case "auto":
			return &ir.ToolChoice{Mode: "auto"}
		case "none":
			return &ir.ToolChoice{Mode: "none"}
		case "required":
			return &ir.ToolChoice{Mode: "required"}
		default:
			return &ir.ToolChoice{Mode: s}
		}
	}
	var obj struct {
		Type string `json:"type"`
		Name string `json:"name"`
	}
	if err := json.Unmarshal(raw, &obj); err == nil && obj.Name != "" {
		return &ir.ToolChoice{Mode: "specific", Name: obj.Name}
	}
	return nil
}

// ---- encode: IR -> Responses request ----

func encodeRequest(req *ir.Request, opt codec.EncodeOptions) ([]byte, error) {
	w := request{
		Model:             req.Model,
		MaxOutputTokens:   req.Generation.MaxOutputTokens,
		Temperature:       req.Generation.Temperature,
		TopP:              req.Generation.TopP,
		ParallelToolCalls: req.Generation.ParallelToolCalls,
		ServiceTier:       req.Generation.ServiceTier,
		Verbosity:         req.Generation.Verbosity,
		Stream:            boolPtr(req.Stream),
	}
	if w.Model == "" {
		w.Model = opt.Defaults.Model
	}

	// system -> instructions (the native slot).
	if len(req.System) > 0 {
		var sb strings.Builder
		for _, p := range req.System {
			if p.Kind == ir.PartText {
				sb.WriteString(p.Text)
			}
		}
		w.Instructions = sb.String()
		if hasCacheControl(req.System) {
			opt.Losses.Addf(ir.LossDowngraded, "cache_control", "request.system",
				"target caches implicitly", ir.FormatAnthropicMessages, ir.FormatOpenAIResponses)
		}
	}

	// reasoning
	if req.Reasoning != nil && req.Reasoning.Enabled {
		w.Reasoning = &reasoning{Effort: req.Reasoning.Effort, Summary: req.Reasoning.Summary}
		if req.Reasoning.Budget != nil && req.Reasoning.Effort == "" {
			w.Reasoning.Effort = effortForBudget(req.Reasoning.Budget)
			opt.Losses.Addf(ir.LossDowngraded, "reasoning.budget", "request.reasoning.budget",
				"mapped to reasoning.effort", ir.FormatAnthropicMessages, ir.FormatOpenAIResponses)
		}
	}

	// response format
	if req.ResponseFormat != nil {
		w.Text = &textConfig{Format: encodeTextFormat(req.ResponseFormat)}
	}

	// tools
	for _, t := range req.Tools {
		w.Tools = append(w.Tools, encodeTool(t))
	}
	w.ToolChoice = encodeToolChoice(req.ToolChoice)

	// input items, built from messages
	items, err := encodeInput(req, opt)
	if err != nil {
		return nil, err
	}
	w.Input = mustRaw(items)

	if len(req.Metadata) > 0 {
		w.Metadata = req.Metadata
	}
	if req.PromptCacheKey != "" {
		w.PromptCacheKey = &req.PromptCacheKey
	}
	if req.User != "" {
		w.SafetyIdentifier = &req.User
	}
	recordUnsupportedGeneration(req, opt)

	return marshalWithExtra(w, req.Extra)
}

func boolPtr(b bool) *bool { return &b }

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

func hasCacheControl(parts []ir.Part) bool {
	for _, p := range parts {
		if p.CacheControl != nil {
			return true
		}
	}
	return false
}

// encodeInput renders the IR messages as Responses input items.
func encodeInput(req *ir.Request, opt codec.EncodeOptions) ([]item, error) {
	var items []item

	for _, m := range req.Messages {
		switch m.Role {
		case ir.RoleTool:
			for _, p := range m.Parts {
				if p.Kind != ir.PartToolResult || p.ToolResult == nil {
					continue
				}
				items = append(items, item{
					Type:   "function_call_output",
					CallID: p.ToolResult.ToolUseID,
					Output: mustRaw(flattenText(p.ToolResult.Parts)),
				})
			}

		case ir.RoleAssistant:
			// Assistant turns become message items, function_call items and
			// reasoning items depending on the part kind.
			var content []contentPart
			for _, p := range m.Parts {
				switch p.Kind {
				case ir.PartText:
					content = append(content, contentPart{Type: "output_text", Text: p.Text})
				case ir.PartRefusal:
					content = append(content, contentPart{Type: "refusal", Refusal: p.Text})
				case ir.PartToolUse:
					if p.ToolUse == nil {
						continue
					}
					args := string(p.ToolUse.Arguments)
					if args == "" {
						args = "{}"
					}
					items = append(items, item{
						Type:      "function_call",
						CallID:    p.ToolUse.ID,
						Name:      p.ToolUse.Name,
						Arguments: args,
					})
				case ir.PartThinking:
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
					opt.Losses.Addf(ir.LossDropped, "part.image", "response input",
						"target has no assistant image input", ir.FormatGeminiContents, ir.FormatOpenAIResponses)
				}
			}
			if len(content) > 0 {
				// Message items must precede the calls they accompany.
				msgItem := item{Type: "message", Role: "assistant", Content: mustRaw(content)}
				items = append([]item{msgItem}, items...)
			}

		default:
			content, err := encodeContent(m.Parts, opt)
			if err != nil {
				return nil, err
			}
			if len(content) == 0 {
				continue
			}
			items = append(items, item{
				Type:    "message",
				Role:    string(m.Role),
				Content: mustRaw(content),
			})
		}
	}
	return items, nil
}

// encodeContent renders IR parts as content parts.
func encodeContent(parts []ir.Part, opt codec.EncodeOptions) ([]contentPart, error) {
	var out []contentPart
	for _, p := range parts {
		switch p.Kind {
		case ir.PartText:
			out = append(out, contentPart{Type: "input_text", Text: p.Text})
		case ir.PartImage:
			if p.Image == nil {
				continue
			}
			cp := contentPart{Type: "input_image"}
			if p.Image.Source == "base64" {
				cp.ImageURL = joinDataURL(p.Image.MediaType, string(p.Image.Data))
			} else {
				cp.ImageURL = p.Image.URL
			}
			out = append(out, cp)
		case ir.PartRefusal:
			out = append(out, contentPart{Type: "refusal", Refusal: p.Text})
		case ir.PartUnknown:
			if len(p.Raw) > 0 {
				var cp contentPart
				if err := json.Unmarshal(p.Raw, &cp); err == nil && cp.Type != "" {
					out = append(out, cp)
					continue
				}
			}
			opt.Losses.Addf(ir.LossDropped, "part.unknown", "request input",
				"unrecognized part", ir.FormatAnthropicMessages, ir.FormatOpenAIResponses)
		case ir.PartThinking:
			// Thinking belongs to a reasoning item, handled by encodeInput.
			opt.Losses.Addf(ir.LossDropped, "part.thinking", "request input",
				"thinking requires a reasoning item", ir.FormatAnthropicMessages, ir.FormatOpenAIResponses)
		}
	}
	return out, nil
}

// flattenText joins the text of a part list.
func flattenText(parts []ir.Part) string {
	var sb strings.Builder
	for _, p := range parts {
		if p.Kind == ir.PartText {
			sb.WriteString(p.Text)
		}
	}
	return sb.String()
}

func encodeTextFormat(rf *ir.ResponseFormat) *textFormat {
	switch rf.Kind {
	case "json":
		return &textFormat{Type: "json_object"}
	case "json_schema":
		return &textFormat{Type: "json_schema", Name: rf.Name, Schema: rf.Schema, Strict: rf.Strict}
	case "text":
		return &textFormat{Type: "text"}
	default:
		return &textFormat{Type: rf.Kind}
	}
}

func encodeTool(t ir.Tool) tool {
	if t.Type != "" && t.Type != "function" {
		if len(t.Raw) > 0 {
			var w tool
			if err := json.Unmarshal(t.Raw, &w); err == nil {
				return w
			}
		}
		return tool{Type: t.Type}
	}
	params := t.Parameters
	if len(params) == 0 {
		params = json.RawMessage(`{"type":"object","properties":{}}`)
	}
	return tool{
		Type:        "function",
		Name:        t.Name,
		Description: t.Description,
		Parameters:  params,
		Strict:      t.Strict,
	}
}

func encodeToolChoice(tc *ir.ToolChoice) json.RawMessage {
	if tc == nil {
		return nil
	}
	switch tc.Mode {
	case "auto", "none", "required":
		return mustRaw(tc.Mode)
	case "specific":
		return mustRaw(map[string]any{"type": "function", "name": tc.Name})
	default:
		return mustRaw(tc.Mode)
	}
}

// recordUnsupportedGeneration records losses for fields the Responses API
// cannot carry.
func recordUnsupportedGeneration(req *ir.Request, opt codec.EncodeOptions) {
	g := req.Generation
	add := func(field, note string) {
		opt.Losses.Addf(ir.LossDropped, field, "request."+field, note,
			ir.FormatOpenAIChat, ir.FormatOpenAIResponses)
	}
	if g.TopK != nil {
		add("generation.top_k", "target has no top_k")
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
	if len(g.Stop) > 0 {
		add("generation.stop", "target has no stop sequences")
	}
	if g.N != nil && *g.N > 1 {
		add("generation.n", "target returns a single candidate")
	}
	if g.LogitBias != nil {
		add("generation.logit_bias", "target has no logit bias")
	}
	if g.Logprobs != nil && *g.Logprobs {
		add("generation.logprobs", "target has no logprobs")
	}
	if len(req.BetaFeatures) > 0 {
		opt.Losses.Addf(ir.LossDropped, "beta_features", "request.beta_features",
			"target has no beta header", ir.FormatAnthropicMessages, ir.FormatOpenAIResponses)
	}
}
