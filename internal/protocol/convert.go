// Package protocol converts between OpenAI Chat Completions and Anthropic
// Messages request/response formats, including SSE event mapping.
package protocol

import (
	"encoding/json"
	"fmt"
	"strings"
)

// ---------------- Anthropic request types ----------------

// AnthropicRequest is the subset of /v1/messages the gateway needs.
type AnthropicRequest struct {
	Model         string                   `json:"model"`
	MaxTokens     int                      `json:"max_tokens,omitempty"`
	System        json.RawMessage          `json:"system,omitempty"` // string or []blocks
	Messages      []AnthropicMessage       `json:"messages"`
	Stream        bool                     `json:"stream,omitempty"`
	Temperature   *float64                 `json:"temperature,omitempty"`
	TopP          *float64                 `json:"top_p,omitempty"`
	StopSequences []string                 `json:"stop_sequences,omitempty"`
	Tools         []map[string]interface{} `json:"tools,omitempty"`
	ToolChoice    json.RawMessage          `json:"tool_choice,omitempty"`
	Metadata      map[string]interface{}   `json:"metadata,omitempty"`
}

// AnthropicMessage is one message with content blocks.
type AnthropicMessage struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"` // string or []blocks
}

// ---------------- OpenAI request types ----------------

// OpenAIChatRequest is the subset of /v1/chat/completions we accept.
type OpenAIChatRequest struct {
	Model               string                   `json:"model"`
	Messages            []OpenAIChatMessage      `json:"messages"`
	MaxTokens           *int                     `json:"max_tokens,omitempty"`
	MaxCompletionTokens *int                     `json:"max_completion_tokens,omitempty"`
	Temperature         *float64                 `json:"temperature,omitempty"`
	TopP                *float64                 `json:"top_p,omitempty"`
	Stream              bool                     `json:"stream,omitempty"`
	Stop                json.RawMessage          `json:"stop,omitempty"` // string or []string
	Tools               []map[string]interface{} `json:"tools,omitempty"`
	ToolChoice          json.RawMessage          `json:"tool_choice,omitempty"`
	Metadata            map[string]interface{}   `json:"metadata,omitempty"`
}

// OpenAIChatMessage carries OpenAI-style content parts.
type OpenAIChatMessage struct {
	Role       string           `json:"role"`
	Content    json.RawMessage  `json:"content,omitempty"` // string or []parts
	Name       string           `json:"name,omitempty"`
	ToolCalls  []OpenAIToolCall `json:"tool_calls,omitempty"`
	ToolCallID string           `json:"tool_call_id,omitempty"`
}

// OpenAIToolCall is one assistant tool invocation.
type OpenAIToolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

// ---------------- content blocks ----------------

type contentBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text,omitempty"`
	ID        string          `json:"id,omitempty"`
	Name      string          `json:"name,omitempty"`
	Input     json.RawMessage `json:"input,omitempty"`
	ToolUseID string          `json:"tool_use_id,omitempty"`
	Content   json.RawMessage `json:"content,omitempty"` // tool_result content
	Thinking  string          `json:"thinking,omitempty"`
	Signature string          `json:"signature,omitempty"`
	Citations json.RawMessage `json:"citations,omitempty"`
}

type imageBlock struct {
	Type   string          `json:"type"`
	Source json.RawMessage `json:"source,omitempty"`
}

// OpenAI content part
type oaiPart struct {
	Type     string          `json:"type"`
	Text     string          `json:"text,omitempty"`
	ImageURL json.RawMessage `json:"image_url,omitempty"`
}

// NormalizeOpenAIOutputTokens returns a request with a safe output-token
// parameter for a specific upstream model. OpenAI-compatible gateways often
// expose Gemini models but enforce the model's native output limit. A request
// that asks for more than that limit is rejected before generation starts.
// The helper preserves the caller's requested value for other models.
func NormalizeOpenAIOutputTokens(req *OpenAIChatRequest, modelName string) {
	if req == nil {
		return
	}
	max := req.MaxCompletionTokens
	if max == nil {
		max = req.MaxTokens
	}
	if max == nil {
		return
	}
	limit, ok := knownOutputTokenLimit(modelName)
	if !ok || *max <= limit {
		return
	}
	clamped := limit
	if req.MaxCompletionTokens != nil {
		req.MaxCompletionTokens = &clamped
	}
	if req.MaxTokens != nil {
		req.MaxTokens = &clamped
	}
}

func knownOutputTokenLimit(modelName string) (int, bool) {
	name := strings.ToLower(strings.TrimSpace(modelName))
	// Gemini 3.8 Flash's native model id is gemini-3.8-flash. Some
	// OpenAI-compatible gateways expose quality variants such as
	// gemini-3.8-flash-high, so match the family rather than one exact id.
	if strings.HasPrefix(name, "gemini-3.8-flash") {
		return 65536, true
	}
	return 0, false
}

// OpenAIToAnthropic converts an OpenAI chat request into an Anthropic
// /v1/messages request body.
func OpenAIToAnthropic(req *OpenAIChatRequest) (*AnthropicRequest, error) {
	out := &AnthropicRequest{
		Model:      req.Model,
		Stream:     req.Stream,
		Tools:      nil,
		ToolChoice: req.ToolChoice,
		Metadata:   req.Metadata,
	}

	// max_tokens (Anthropic requires it; default generously)
	if req.MaxTokens != nil {
		out.MaxTokens = *req.MaxTokens
	} else if req.MaxCompletionTokens != nil {
		out.MaxTokens = *req.MaxCompletionTokens
	} else {
		out.MaxTokens = 8192
	}
	if out.MaxTokens <= 0 {
		out.MaxTokens = 8192
	}

	if req.Temperature != nil {
		temp := *req.Temperature
		out.Temperature = &temp
	}
	if req.TopP != nil {
		out.TopP = req.TopP
	}

	// stop sequences
	var stopList []string
	if len(req.Stop) > 0 {
		var single string
		if err := json.Unmarshal(req.Stop, &single); err == nil {
			if single != "" {
				stopList = append(stopList, single)
			}
		} else if err := json.Unmarshal(req.Stop, &stopList); err != nil {
			return nil, fmt.Errorf("invalid stop: %w", err)
		}
	}
	out.StopSequences = stopList

	// messages: extract system prompt, map roles
	var systemParts []string
	var toolResults []OpenAIChatMessage
	for _, m := range req.Messages {
		if m.Role == "system" || m.Role == "developer" {
			if text := plainText(m.Content); text != "" {
				systemParts = append(systemParts, text)
			}
		}
	}

	msgs := make([]AnthropicMessage, 0, len(req.Messages))
	var pendingToolResults []json.RawMessage
	flushToolResults := func() {
		if len(pendingToolResults) > 0 {
			msgs = append(msgs, AnthropicMessage{
				Role:    "user",
				Content: json.RawMessage(concatRaw(pendingToolResults)),
			})
			pendingToolResults = nil
		}
	}

	for _, m := range req.Messages {
		switch m.Role {
		case "system", "developer":
			// handled in the pre-pass above
		case "tool":
			blk := contentBlock{
				Type:      "tool_result",
				ToolUseID: m.ToolCallID,
				Content:   m.Content,
			}
			b, _ := json.Marshal(blk)
			pendingToolResults = append(pendingToolResults, b)
		case "user":
			flushToolResults()
			blocks, err := oaiContentToBlocks(m.Content)
			if err != nil {
				return nil, err
			}
			msgs = append(msgs, AnthropicMessage{Role: "user", Content: mustMarshalBlocks(blocks)})
		case "assistant":
			flushToolResults()
			blocks, err := oaiAssistantToBlocks(m)
			if err != nil {
				return nil, err
			}
			msgs = append(msgs, AnthropicMessage{Role: "assistant", Content: mustMarshalBlocks(blocks)})
		default:
			return nil, fmt.Errorf("unsupported role %q", m.Role)
		}
	}
	flushToolResults()
	_ = toolResults

	if len(systemParts) > 0 {
		out.System = json.RawMessage(mustMarshalString(strings.Join(systemParts, "\n\n")))
	}
	out.Messages = msgs

	// tools
	if len(req.Tools) > 0 {
		tools := make([]map[string]interface{}, 0, len(req.Tools))
		for _, t := range req.Tools {
			conv, err := openAIToolToAnthropic(t)
			if err != nil {
				return nil, err
			}
			tools = append(tools, conv)
		}
		out.Tools = tools
	}

	return out, nil
}

// AnthropicToOpenAI converts an Anthropic /v1/messages request into an OpenAI
// chat request body.
func AnthropicToOpenAI(req *AnthropicRequest) (*OpenAIChatRequest, error) {
	out := &OpenAIChatRequest{
		Model:    req.Model,
		Stream:   req.Stream,
		Metadata: req.Metadata,
	}
	maxTokens := req.MaxTokens
	if maxTokens <= 0 {
		maxTokens = 8192
	}
	out.MaxTokens = &maxTokens
	if req.Temperature != nil {
		out.Temperature = req.Temperature
	}
	if req.TopP != nil {
		out.TopP = req.TopP
	}
	if len(req.StopSequences) > 0 {
		out.Stop = mustMarshalStringSlice(req.StopSequences)
	}

	// system
	if len(req.System) > 0 {
		if sys := plainText(req.System); sys != "" {
			out.Messages = append(out.Messages, OpenAIChatMessage{
				Role:    "system",
				Content: json.RawMessage(mustMarshalString(sys)),
			})
		}
	}

	for _, m := range req.Messages {
		blocks, err := parseBlocks(m.Content)
		if err != nil {
			return nil, fmt.Errorf("message content: %w", err)
		}
		switch m.Role {
		case "user":
			parts := make([]oaiPart, 0, len(blocks))
			var toolResultParts []OpenAIChatMessage
			for _, b := range blocks {
				switch b.Type {
				case "text":
					parts = append(parts, oaiPart{Type: "text", Text: b.Text})
				case "tool_result":
					content := b.Content
					toolMsg := OpenAIChatMessage{
						Role:       "tool",
						ToolCallID: b.ToolUseID,
						Content:    content,
					}
					toolResultParts = append(toolResultParts, toolMsg)
				case "image":
					pb, _ := json.Marshal(b)
					var ib imageBlock
					_ = json.Unmarshal(pb, &ib)
					parts = append(parts, oaiPart{Type: "image_url", ImageURL: ib.Source})
				}
			}
			// tool_results become separate OpenAI "tool" messages
			for _, tr := range toolResultParts {
				out.Messages = append(out.Messages, tr)
			}
			if len(parts) > 0 {
				out.Messages = append(out.Messages, OpenAIChatMessage{
					Role:    "user",
					Content: json.RawMessage(mustMarshalParts(parts)),
				})
			}
		case "assistant":
			var textParts []string
			var toolCalls []OpenAIToolCall
			for _, b := range blocks {
				switch b.Type {
				case "text":
					textParts = append(textParts, b.Text)
				case "tool_use":
					tc := OpenAIToolCall{
						ID:   b.ID,
						Type: "function",
					}
					tc.Function.Name = b.Name
					tc.Function.Arguments = string(b.Input)
					toolCalls = append(toolCalls, tc)
				}
			}
			msg := OpenAIChatMessage{Role: "assistant"}
			if len(textParts) > 0 {
				msg.Content = json.RawMessage(mustMarshalString(strings.Join(textParts, "\n")))
			}
			if len(toolCalls) > 0 {
				msg.ToolCalls = toolCalls
			}
			out.Messages = append(out.Messages, msg)
		default:
			return nil, fmt.Errorf("unsupported role %q", m.Role)
		}
	}

	// tools
	if len(req.Tools) > 0 {
		tools := make([]map[string]interface{}, 0, len(req.Tools))
		for _, t := range req.Tools {
			conv, err := anthropicToolToOpenAI(t)
			if err != nil {
				return nil, err
			}
			tools = append(tools, conv)
			_ = conv
		}
		out.Tools = tools
	}

	return out, nil
}

// ---------------- helpers ----------------

// plainText extracts text from "string" or [{"type":"text",...}] content.
func plainText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}
	var blocks []contentBlock
	if err := json.Unmarshal(raw, &blocks); err == nil {
		var sb strings.Builder
		for _, b := range blocks {
			if b.Type == "text" {
				if sb.Len() > 0 {
					sb.WriteString("\n\n")
				}
				sb.WriteString(b.Text)
			}
		}
		return sb.String()
	}
	return ""
}

func parseBlocks(raw json.RawMessage) ([]contentBlock, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		if s == "" {
			return nil, nil
		}
		return []contentBlock{{Type: "text", Text: s}}, nil
	}
	var blocks []contentBlock
	if err := json.Unmarshal(raw, &blocks); err != nil {
		return nil, fmt.Errorf("invalid content blocks: %w", err)
	}
	return blocks, nil
}

func oaiContentToBlocks(raw json.RawMessage) ([]contentBlock, error) {
	if len(raw) == 0 {
		return []contentBlock{{Type: "text", Text: ""}}, nil
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return []contentBlock{{Type: "text", Text: s}}, nil
	}
	var parts []oaiPart
	if err := json.Unmarshal(raw, &parts); err != nil {
		return nil, fmt.Errorf("invalid content parts: %w", err)
	}
	blocks := make([]contentBlock, 0, len(parts))
	for _, p := range parts {
		switch p.Type {
		case "text":
			blocks = append(blocks, contentBlock{Type: "text", Text: p.Text})
		case "image_url":
			src := p.ImageURL
			blocks = append(blocks, contentBlock{Type: "image", Content: src})
		default:
			// pass through unknown parts as text if they carry text
			if p.Text != "" {
				blocks = append(blocks, contentBlock{Type: "text", Text: p.Text})
			}
		}
	}
	return blocks, nil
}

func oaiAssistantToBlocks(m OpenAIChatMessage) ([]contentBlock, error) {
	var blocks []contentBlock
	if text := plainText(m.Content); text != "" {
		blocks = append(blocks, contentBlock{Type: "text", Text: text})
	}
	for _, tc := range m.ToolCalls {
		blocks = append(blocks, contentBlock{
			Type:  "tool_use",
			ID:    tc.ID,
			Name:  tc.Function.Name,
			Input: json.RawMessage(tc.Function.Arguments),
		})
	}
	return blocks, nil
}

func concatRaw(items []json.RawMessage) []byte {
	var sb strings.Builder
	sb.WriteByte('[')
	for i, item := range items {
		if i > 0 {
			sb.WriteByte(',')
		}
		sb.Write(item)
	}
	sb.WriteByte(']')
	return []byte(sb.String())
}

func mustMarshalBlocks(blocks []contentBlock) []byte {
	b, _ := json.Marshal(blocks)
	return b
}

func mustMarshalString(s string) []byte {
	b, _ := json.Marshal(s)
	return b
}

func mustMarshalStringSlice(ss []string) []byte {
	b, _ := json.Marshal(ss)
	return b
}

func mustMarshalParts(parts []oaiPart) []byte {
	b, _ := json.Marshal(parts)
	return b
}

func openAIToolToAnthropic(t map[string]interface{}) (map[string]interface{}, error) {
	fn, _ := t["function"].(map[string]interface{})
	if fn == nil {
		return nil, fmt.Errorf("tool missing function")
	}
	name, _ := fn["name"].(string)
	if name == "" {
		return nil, fmt.Errorf("tool missing function.name")
	}
	var params interface{}
	if raw, ok := fn["parameters"]; ok {
		params = raw
	} else {
		params = map[string]interface{}{"type": "object", "properties": map[string]interface{}{}}
	}
	return map[string]interface{}{
		"name":         name,
		"description":  fn["description"],
		"input_schema": params,
	}, nil
}

func anthropicToolToOpenAI(t map[string]interface{}) (map[string]interface{}, error) {
	name, _ := t["name"].(string)
	if name == "" {
		return nil, fmt.Errorf("tool missing name")
	}
	fn := map[string]interface{}{
		"name": name,
	}
	if desc, ok := t["description"]; ok {
		fn["description"] = desc
	}
	if schema, ok := t["input_schema"]; ok {
		fn["parameters"] = schema
	}
	return map[string]interface{}{
		"type":     "function",
		"function": fn,
	}, nil
}
