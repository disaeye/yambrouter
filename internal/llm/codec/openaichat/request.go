package openaichat

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/yambrouter/yambrouter/internal/llm/codec"
	"github.com/yambrouter/yambrouter/internal/llm/ir"
)

// requestKnownFields lists the request fields the codec models. Everything
// else is preserved verbatim in Extra, which is what prevents the silent field
// loss the previous round-trip converter caused.
var requestKnownFields = []string{
	"model", "messages", "max_tokens", "max_completion_tokens", "temperature",
	"top_p", "frequency_penalty", "presence_penalty", "seed", "stop", "n",
	"logprobs", "top_logprobs", "logit_bias", "parallel_tool_calls",
	"service_tier", "verbosity", "reasoning_effort", "stream",
	"stream_options", "tools", "tool_choice", "response_format",
	"prompt_cache_key", "user", "metadata", "store",
}

var messageKnownFields = []string{
	"role", "content", "name", "tool_calls", "tool_call_id", "refusal",
	"function_call",
}

var partKnownFields = []string{"type", "text", "image_url", "input_audio"}

// ---- decode: OpenAI request -> IR ----

func decodeRequest(body []byte) (*ir.Request, error) {
	fields, err := rawObjectFields(body)
	if err != nil {
		return nil, fmt.Errorf("openai: parse request: %w", err)
	}

	var w request
	if err := json.Unmarshal(body, &w); err != nil {
		return nil, fmt.Errorf("openai: parse request: %w", err)
	}

	out := &ir.Request{
		Model:  w.Model,
		Stream: w.Stream,
	}

	// Generation. The parameter spelling is remembered so a round trip does not
	// silently switch forms: reasoning models reject max_tokens.
	out.Generation.MaxOutputTokens = firstNonNil(w.MaxCompletionTokens, w.MaxTokens)
	switch {
	case w.MaxCompletionTokens != nil:
		out.Generation.MaxOutputTokensForm = "max_completion_tokens"
	case w.MaxTokens != nil:
		out.Generation.MaxOutputTokensForm = "max_tokens"
	}
	out.Generation.Temperature = w.Temperature
	out.Generation.TopP = w.TopP
	out.Generation.FrequencyPenalty = w.FrequencyPenalty
	out.Generation.PresencePenalty = w.PresencePenalty
	out.Generation.Seed = w.Seed
	out.Generation.N = w.N
	out.Generation.Logprobs = w.Logprobs
	out.Generation.TopLogprobs = w.TopLogprobs
	out.Generation.LogitBias = w.LogitBias
	out.Generation.ParallelToolCalls = w.ParallelToolCalls
	out.Generation.ServiceTier = w.ServiceTier
	out.Generation.Verbosity = w.Verbosity
	out.Generation.Stop = decodeStop(w.Stop)

	// Reasoning effort maps onto the normalized reasoning block.
	if w.ReasoningEffort != "" {
		out.Reasoning = &ir.Reasoning{Enabled: true, Effort: w.ReasoningEffort}
	}

	// Stream options: this is the flag OpenAI needs before it will report
	// usage in a stream. Preserving it here is what keeps streaming token
	// accounting correct.
	if w.StreamOptions != nil {
		out.StreamOptions.IncludeUsage = w.StreamOptions.IncludeUsage
	}

	// Tools and tool choice
	for _, t := range w.Tools {
		out.Tools = append(out.Tools, decodeTool(t))
	}
	out.ToolChoice = decodeToolChoice(w.ToolChoice)

	// Response format
	if w.ResponseFormat != nil {
		out.ResponseFormat = decodeResponseFormat(w.ResponseFormat)
	}

	// Prompt cache key
	if w.PromptCacheKey != nil {
		out.PromptCacheKey = *w.PromptCacheKey
	}
	out.User = w.User

	// metadata is string->any on the wire; the IR narrows it to string->string
	// and records anything else as a loss.
	if len(w.Metadata) > 0 {
		out.Metadata = map[string]string{}
		for k, v := range w.Metadata {
			if s, ok := v.(string); ok {
				out.Metadata[k] = s
			}
		}
		if len(out.Metadata) == 0 {
			out.Metadata = nil
		}
	}

	// Messages: system/developer messages become the IR System block; the rest
	// stay as messages.
	for i, m := range w.Messages {
		switch m.Role {
		case string(ir.RoleSystem), string(ir.RoleDeveloper):
			parts, err := decodeContent(m.Content)
			if err != nil {
				return nil, fmt.Errorf("openai: message[%d]: %w", i, err)
			}
			out.System = append(out.System, parts...)
		default:
			msg, err := decodeMessage(m)
			if err != nil {
				return nil, fmt.Errorf("openai: message[%d]: %w", i, err)
			}
			out.Messages = append(out.Messages, msg)
		}
	}

	out.Extra = takeFields(fields, requestKnownFields...)
	return out, nil
}

// decodeMessage converts one non-system message.
func decodeMessage(m message) (ir.Message, error) {
	out := ir.Message{Role: normalizeRole(m.Role), Name: m.Name}

	// Assistant tool calls become tool_use parts, appended after content so
	// ordering matches how models emit them.
	parts, err := decodeContent(m.Content)
	if err != nil {
		return out, err
	}
	out.Parts = parts

	if m.Refusal != "" {
		out.Parts = append(out.Parts, ir.Part{Kind: ir.PartRefusal, Text: m.Refusal})
	}

	for _, tc := range m.ToolCalls {
		args := json.RawMessage(tc.Function.Arguments)
		if len(args) == 0 || !json.Valid(args) {
			args = json.RawMessage(`{}`)
		}
		out.Parts = append(out.Parts, ir.Part{
			Kind: ir.PartToolUse,
			ToolUse: &ir.ToolUse{
				ID:        tc.ID,
				Name:      tc.Function.Name,
				Arguments: args,
			},
		})
	}

	// A tool-role message carries the tool result; the id identifies which
	// call it answers.
	if m.Role == "tool" {
		out.Parts = []ir.Part{{
			Kind: ir.PartToolResult,
			ToolResult: &ir.ToolResult{
				ToolUseID: m.ToolCallID,
				Parts:     parts,
			},
		}}
	}

	return out, nil
}

// normalizeRole maps OpenAI roles onto IR roles.
func normalizeRole(r string) ir.Role {
	switch r {
	case "user":
		return ir.RoleUser
	case "assistant":
		return ir.RoleAssistant
	case "tool":
		return ir.RoleTool
	case "system":
		return ir.RoleSystem
	case "developer":
		return ir.RoleDeveloper
	default:
		return ir.Role(r)
	}
}

// decodeContent parses a content field that is either a plain string or an
// array of parts.
func decodeContent(raw json.RawMessage) ([]ir.Part, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil, nil
	}
	if strings.HasPrefix(trimmed, "\"") {
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return nil, fmt.Errorf("content string: %w", err)
		}
		if s == "" {
			return nil, nil
		}
		return []ir.Part{{Kind: ir.PartText, Text: s}}, nil
	}

	var fields []map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, fmt.Errorf("content parts: %w", err)
	}

	parts := make([]ir.Part, 0, len(fields))
	for _, pf := range fields {
		var p part
		raw, _ := json.Marshal(pf)
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		p.Extra = takeFields(pf, partKnownFields...)

		switch p.Type {
		case "text":
			parts = append(parts, ir.Part{Kind: ir.PartText, Text: p.Text})
		case "image_url":
			parts = append(parts, ir.Part{Kind: ir.PartImage, Image: decodeImageURL(p.ImageURL)})
		case "input_audio":
			parts = append(parts, ir.Part{Kind: ir.PartUnknown, Raw: raw})
		case "refusal":
			parts = append(parts, ir.Part{Kind: ir.PartRefusal, Text: p.Text})
		default:
			parts = append(parts, ir.Part{Kind: ir.PartUnknown, Raw: raw})
		}
	}
	return parts, nil
}

// decodeImageURL normalizes the two image_url shapes: a bare URL string and
// the {"url":...,"detail":...} object. Data URLs are split into media type and
// payload so the IR always carries decoded bytes.
func decodeImageURL(raw json.RawMessage) *ir.Image {
	if len(raw) == 0 {
		return nil
	}

	var url string
	var detail string
	if err := json.Unmarshal(raw, &url); err != nil {
		var obj struct {
			URL    string `json:"url"`
			Detail string `json:"detail"`
		}
		if err := json.Unmarshal(raw, &obj); err != nil {
			return nil
		}
		url = obj.URL
		detail = obj.Detail
	}
	_ = detail

	img := &ir.Image{}
	if strings.HasPrefix(url, "data:") {
		media, data, ok := parseDataURL(url)
		if ok {
			img.Source = "base64"
			img.MediaType = media
			img.Data = []byte(data)
			return img
		}
	}
	img.Source = "url"
	img.URL = url
	return img
}

// parseDataURL splits "data:<media>;base64,<payload>".
func parseDataURL(u string) (media, data string, ok bool) {
	rest := strings.TrimPrefix(u, "data:")
	semi := strings.IndexByte(rest, ';')
	if semi < 0 {
		return "", "", false
	}
	media = rest[:semi]
	after := rest[semi+1:]
	if !strings.HasPrefix(after, "base64,") {
		return "", "", false
	}
	return media, after[len("base64,"):], true
}

// decodeStop parses the stop field, which is a string or an array of strings.
func decodeStop(raw json.RawMessage) []string {
	if len(raw) == 0 {
		return nil
	}
	var single string
	if err := json.Unmarshal(raw, &single); err == nil {
		if single == "" {
			return nil
		}
		return []string{single}
	}
	var many []string
	if err := json.Unmarshal(raw, &many); err != nil {
		return nil
	}
	return many
}

// decodeTool converts a tool definition, keeping non-function tools raw.
func decodeTool(t tool) ir.Tool {
	if t.Type != "" && t.Type != "function" {
		return ir.Tool{Type: t.Type, Raw: mustRaw(t)}
	}
	return ir.Tool{
		Type:        "function",
		Name:        t.Function.Name,
		Description: t.Function.Description,
		Parameters:  t.Function.Parameters,
		Strict:      t.Function.Strict,
	}
}

// decodeToolChoice normalizes OpenAI's three tool_choice shapes.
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
		Type     string `json:"type"`
		Function struct {
			Name string `json:"name"`
		} `json:"function"`
		Name string `json:"name"`
	}
	if err := json.Unmarshal(raw, &obj); err == nil {
		name := obj.Function.Name
		if name == "" {
			name = obj.Name
		}
		if obj.Type == "function" || name != "" {
			return &ir.ToolChoice{Mode: "specific", Name: name}
		}
	}
	return nil
}

// decodeResponseFormat normalizes the response_format field.
func decodeResponseFormat(rf *responseFormat) *ir.ResponseFormat {
	out := &ir.ResponseFormat{}
	switch rf.Type {
	case "json_object":
		out.Kind = "json"
	case "json_schema":
		out.Kind = "json_schema"
		if rf.JSONSchema != nil {
			out.Name = rf.JSONSchema.Name
			out.Schema = rf.JSONSchema.Schema
			out.Strict = rf.JSONSchema.Strict
		}
	case "text":
		out.Kind = "text"
	default:
		out.Kind = rf.Type
	}
	return out
}

func firstNonNil(a, b *int) *int {
	if a != nil {
		return a
	}
	return b
}

func rawObjectFields(body []byte) (map[string]json.RawMessage, error) {
	if len(body) == 0 {
		return nil, nil
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(body, &m); err != nil {
		return nil, err
	}
	return m, nil
}

var _ = codec.EncodeOptions{}
