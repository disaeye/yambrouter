// Package anthropic implements the Anthropic Messages wire protocol
// (/v1/messages) as a bidirectional codec.
package anthropic

import (
	"encoding/json"

	"github.com/yambrouter/yambrouter/internal/llm/codec"
)

// DefaultVersion is the Anthropic API version sent when the client does not
// specify one.
const DefaultVersion = "2023-06-01"

const (
	// DefaultMaxTokens satisfies Anthropic's required max_tokens field when
	// the request does not specify one.
	DefaultMaxTokens = 8192
	// DefaultThinkingBudget satisfies the required budget_tokens when thinking
	// is enabled without an explicit budget.
	DefaultThinkingBudget = 4096
)

// request is the wire shape of a /v1/messages request.
type request struct {
	Model         string          `json:"model"`
	MaxTokens     *int            `json:"max_tokens,omitempty"`
	System        json.RawMessage `json:"system,omitempty"` // string or []block
	Messages      []message       `json:"messages"`
	Stream        bool            `json:"stream,omitempty"`
	Temperature   *float64        `json:"temperature,omitempty"`
	TopP          *float64        `json:"top_p,omitempty"`
	TopK          *int            `json:"top_k,omitempty"`
	StopSequences []string        `json:"stop_sequences,omitempty"`
	Tools         []tool          `json:"tools,omitempty"`
	ToolChoice    *toolChoice     `json:"tool_choice,omitempty"`
	Thinking      *thinking       `json:"thinking,omitempty"`
	Metadata      map[string]any  `json:"metadata,omitempty"`
	ServiceTier   string          `json:"service_tier,omitempty"`

	// Unmodeled fields are preserved here so nothing is silently lost.
	Extra map[string]json.RawMessage `json:"-"`
}

// message is one conversational turn.
type message struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"` // string or []block

	Extra map[string]json.RawMessage `json:"-"`
}

// MarshalJSON preserves unknown message-level fields.
func (m message) MarshalJSON() ([]byte, error) {
	type alias message
	return codec.MarshalWithExtra(alias(m), m.Extra)
}

// block is one Anthropic content block. A single shape covers text, image,
// tool_use, tool_result, thinking, and server-tool blocks; unused fields stay
// empty and are omitted on the way out.
type block struct {
	Type string `json:"type"`

	// text
	Text string `json:"text,omitempty"`

	// thinking
	Thinking  string `json:"thinking,omitempty"`
	Signature string `json:"signature,omitempty"`

	// image
	Source *imageSource `json:"source,omitempty"`

	// tool_use
	ID    string          `json:"id,omitempty"`
	Name  string          `json:"name,omitempty"`
	Input json.RawMessage `json:"input,omitempty"`

	// tool_result
	ToolUseID string          `json:"tool_use_id,omitempty"`
	Content   json.RawMessage `json:"content,omitempty"` // string or []block
	IsError   bool            `json:"is_error,omitempty"`

	// server tool results (web_search_tool_result and friends) are carried in
	// RawAll when the block type is unrecognized.

	// prompt caching
	CacheControl *cacheControl `json:"cache_control,omitempty"`

	Extra map[string]json.RawMessage `json:"-"`
}

// MarshalJSON re-emits unknown fields captured during decoding so a block
// round-trips without losing vendor extensions.
func (b block) MarshalJSON() ([]byte, error) {
	type alias block
	return codec.MarshalWithExtra(alias(b), b.Extra)
}

// imageSource is an image payload.
type imageSource struct {
	Type      string `json:"type"` // "base64" | "url"
	MediaType string `json:"media_type,omitempty"`
	Data      string `json:"data,omitempty"`
	URL       string `json:"url,omitempty"`
}

// cacheControl marks a prompt-cache breakpoint.
type cacheControl struct {
	Type string `json:"type"`
	TTL  string `json:"ttl,omitempty"`
}

// tool is a tool definition.
type tool struct {
	Type        string          `json:"type,omitempty"` // "custom" for server tools
	Name        string          `json:"name,omitempty"`
	Description string          `json:"description,omitempty"`
	InputSchema json.RawMessage `json:"input_schema,omitempty"`

	Extra map[string]json.RawMessage `json:"-"`
}

// MarshalJSON preserves unknown tool fields.
func (t tool) MarshalJSON() ([]byte, error) {
	type alias tool
	return codec.MarshalWithExtra(alias(t), t.Extra)
}

// toolChoice constrains tool selection.
type toolChoice struct {
	Type                   string `json:"type"` // "auto" | "any" | "tool" | "none"
	Name                   string `json:"name,omitempty"`
	DisableParallelToolUse *bool  `json:"disable_parallel_tool_use,omitempty"`
}

// thinking enables extended thinking.
type thinking struct {
	Type         string `json:"type"` // "enabled" | "disabled"
	BudgetTokens *int   `json:"budget_tokens,omitempty"`
}

// response is the wire shape of a /v1/messages response.
type response struct {
	ID           string          `json:"id"`
	Type         string          `json:"type"`
	Role         string          `json:"role"`
	Model        string          `json:"model"`
	Content      []block         `json:"content"`
	StopReason   string          `json:"stop_reason"`
	StopSequence *string         `json:"stop_sequence"`
	Usage        usage           `json:"usage"`
	Error        *wireError      `json:"error,omitempty"`
	Extra        json.RawMessage `json:"-"`
}

// usage is Anthropic's token accounting.
type usage struct {
	InputTokens              int `json:"input_tokens"`
	OutputTokens             int `json:"output_tokens"`
	CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
	CacheReadInputTokens     int `json:"cache_read_input_tokens"`
}

// wireError is Anthropic's error envelope.
type wireError struct {
	Type    string `json:"type"`
	Message string `json:"message"`
}

// ---- streaming events ----

// streamEvent is the union of all Anthropic SSE event payloads.
type streamEvent struct {
	Type         string          `json:"type"`
	Message      json.RawMessage `json:"message,omitempty"`
	Index        int             `json:"index,omitempty"`
	ContentBlock json.RawMessage `json:"content_block,omitempty"`
	Delta        json.RawMessage `json:"delta,omitempty"`
	Usage        *usage          `json:"usage,omitempty"`
	Error        *wireError      `json:"error,omitempty"`
}

// streamMessage is the payload of message_start.
type streamMessage struct {
	ID      string  `json:"id"`
	Model   string  `json:"model"`
	Role    string  `json:"role"`
	Usage   usage   `json:"usage"`
	Content []block `json:"content"`
}

// streamDelta is the payload of content_block_delta / message_delta.
type streamDelta struct {
	Type        string `json:"type"` // text_delta | input_json_delta | thinking_delta | signature_delta
	Text        string `json:"text,omitempty"`
	PartialJSON string `json:"partial_json,omitempty"`
	Thinking    string `json:"thinking,omitempty"`
	Signature   string `json:"signature,omitempty"`

	// message_delta fields
	StopReason   string  `json:"stop_reason,omitempty"`
	StopSequence *string `json:"stop_sequence,omitempty"`
}
