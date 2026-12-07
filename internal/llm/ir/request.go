package ir

import "encoding/json"

// Role is the author of a message.
type Role string

const (
	RoleSystem    Role = "system"
	RoleDeveloper Role = "developer" // OpenAI developer role
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
	RoleTool      Role = "tool"
	RoleModel     Role = "model" // Gemini's assistant role
)

// PartKind identifies the type of a content part. Every protocol's content
// blocks normalize into one of these.
type PartKind string

const (
	PartText       PartKind = "text"
	PartImage      PartKind = "image"
	PartToolUse    PartKind = "tool_use"    // model asks to call a tool
	PartToolResult PartKind = "tool_result" // tool returns a result
	PartThinking   PartKind = "thinking"    // reasoning content
	PartRefusal    PartKind = "refusal"     // model refusal
	PartUnknown    PartKind = "unknown"     // unrecognized part; Raw preserved
)

// Part is the smallest unit of message content.
//
// Use Kind to discriminate, then read the matching pointer field. PartUnknown
// content is preserved verbatim in Raw. Extra captures any additional fields
// that do not map into the normalized model so nothing is silently lost.
type Part struct {
	Kind       PartKind    `json:"kind"`
	Text       string      `json:"text,omitempty"`
	Image      *Image      `json:"image,omitempty"`
	ToolUse    *ToolUse    `json:"tool_use,omitempty"`
	ToolResult *ToolResult `json:"tool_result,omitempty"`
	Thinking   *Thinking   `json:"thinking,omitempty"`
	// PartRefusal content goes in Text.
	// PartUnknown content goes in Raw.
	Raw json.RawMessage `json:"raw,omitempty"`

	// CacheControl is a prompt-cache breakpoint attached to this part
	// (Anthropic cache_control).
	CacheControl *CacheHint `json:"cache_control,omitempty"`

	Extra map[string]json.RawMessage `json:"extra,omitempty"`
}

// Image is an image input, normalized to raw bytes plus media type, or a
// remote URL. Data always holds the base64-DECODED bytes; each codec
// re-encodes as needed.
type Image struct {
	Source    string `json:"source"` // "base64" | "url"
	MediaType string `json:"media_type,omitempty"`
	Data      []byte `json:"data,omitempty"`
	URL       string `json:"url,omitempty"`
}

// ToolUse is a model-initiated tool invocation.
type ToolUse struct {
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments,omitempty"` // may be a JSON fragment when streaming
}

// ToolResult is the content returned by a tool.
type ToolResult struct {
	ToolUseID string `json:"tool_use_id"`
	Parts     []Part `json:"parts"`
	IsError   bool   `json:"is_error,omitempty"`
}

// Thinking is reasoning content. Signature must round-trip verbatim for
// Anthropic extended-thinking continuity.
type Thinking struct {
	Text      string `json:"text"`
	Signature string `json:"signature,omitempty"`
}

// CacheHint is a prompt-cache breakpoint.
type CacheHint struct {
	Type string `json:"type"` // "ephemeral", etc.
	TTL  string `json:"ttl,omitempty"`
}

// Message is one conversational turn.
type Message struct {
	Role  Role   `json:"role"`
	Parts []Part `json:"parts"`
	Name  string `json:"name,omitempty"`

	Extra map[string]json.RawMessage `json:"extra,omitempty"`
}

// Generation carries sampling and generation controls, normalized across
// protocols.
type Generation struct {
	MaxOutputTokens *int `json:"max_output_tokens,omitempty"`
	// MaxOutputTokensForm records which parameter spelling carried the value,
	// because OpenAI has two ("max_tokens" and the newer
	// "max_completion_tokens") and reasoning models reject the older one.
	// Preserving the client's choice keeps round trips faithful.
	MaxOutputTokensForm string                     `json:"max_output_tokens_form,omitempty"`
	Temperature         *float64                   `json:"temperature,omitempty"`
	TopP                *float64                   `json:"top_p,omitempty"`
	TopK                *int                       `json:"top_k,omitempty"`
	Seed                *int64                     `json:"seed,omitempty"`
	FrequencyPenalty    *float64                   `json:"frequency_penalty,omitempty"`
	PresencePenalty     *float64                   `json:"presence_penalty,omitempty"`
	Stop                []string                   `json:"stop,omitempty"`
	N                   *int                       `json:"n,omitempty"`
	Logprobs            *bool                      `json:"logprobs,omitempty"`
	TopLogprobs         *int                       `json:"top_logprobs,omitempty"`
	LogitBias           map[string]int             `json:"logit_bias,omitempty"`
	ParallelToolCalls   *bool                      `json:"parallel_tool_calls,omitempty"`
	ServiceTier         string                     `json:"service_tier,omitempty"`
	Verbosity           string                     `json:"verbosity,omitempty"`
	Extra               map[string]json.RawMessage `json:"extra,omitempty"`
}

// Reasoning carries thinking/reasoning controls, normalized across protocols.
type Reasoning struct {
	Enabled bool   `json:"enabled"`
	Effort  string `json:"effort,omitempty"`  // "none"|"minimal"|"low"|"medium"|"high"|"xhigh"|"max"
	Budget  *int   `json:"budget,omitempty"`  // thinking token budget
	Summary string `json:"summary,omitempty"` // "auto"|"concise"|"detailed"
}

// Tool is a tool definition. Non-function tools keep their raw definition.
type Tool struct {
	Type        string          `json:"type"` // "function" | "google_search" | "code_execution" | "web_search" | ...
	Name        string          `json:"name,omitempty"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters,omitempty"` // JSON Schema
	Strict      *bool           `json:"strict,omitempty"`
	Raw         json.RawMessage `json:"raw,omitempty"`
}

// ToolChoice constrains tool selection.
type ToolChoice struct {
	Mode            string `json:"mode"`           // "auto" | "none" | "required" | "specific"
	Name            string `json:"name,omitempty"` // when Mode == "specific"
	DisableParallel *bool  `json:"disable_parallel,omitempty"`
}

// ResponseFormat constrains the output format.
type ResponseFormat struct {
	Kind   string          `json:"kind"` // "text" | "json" | "json_schema"
	Name   string          `json:"name,omitempty"`
	Schema json.RawMessage `json:"schema,omitempty"`
	Strict *bool           `json:"strict,omitempty"`
}

// StreamOptions controls streaming behavior.
type StreamOptions struct {
	IncludeUsage bool `json:"include_usage"`
}

// Request is the normalized request.
type Request struct {
	Model    string    `json:"model"`
	System   []Part    `json:"system,omitempty"`
	Messages []Message `json:"messages"`

	Generation     Generation      `json:"generation"`
	Tools          []Tool          `json:"tools,omitempty"`
	ToolChoice     *ToolChoice     `json:"tool_choice,omitempty"`
	Reasoning      *Reasoning      `json:"reasoning,omitempty"`
	ResponseFormat *ResponseFormat `json:"response_format,omitempty"`

	Stream        bool          `json:"stream"`
	StreamOptions StreamOptions `json:"stream_options"`

	PromptCacheKey string            `json:"prompt_cache_key,omitempty"`
	Metadata       map[string]string `json:"metadata,omitempty"`
	User           string            `json:"user,omitempty"`

	// BetaFeatures carries protocol-specific opt-in flags that must be
	// forwarded to the same protocol family. For Anthropic these are the
	// values of the anthropic-beta header (e.g. "context-1m-2025-08-07").
	// They are first-class because they change request semantics; when the
	// target protocol cannot honor them the conversion records a loss.
	BetaFeatures []string `json:"beta_features,omitempty"`

	// SafetySettings carries Gemini safety settings with no normalized
	// semantic; passed through as needed.
	SafetySettings json.RawMessage `json:"safety_settings,omitempty"`

	// Embedding is set when the request is an embedding call. Exactly one of
	// the request-type payloads is populated; Messages stays empty for
	// embeddings because the shape does not apply.
	Embedding *EmbeddingRequest `json:"embedding,omitempty"`

	Extra map[string]json.RawMessage `json:"extra,omitempty"`
}
