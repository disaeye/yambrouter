// Package openaichat implements the OpenAI Chat Completions wire protocol
// (/v1/chat/completions) as a bidirectional codec.
package openaichat

import "encoding/json"

// request is the wire shape of a chat completions request.
type request struct {
	Model    string    `json:"model"`
	Messages []message `json:"messages"`

	MaxTokens           *int            `json:"max_tokens,omitempty"`
	MaxCompletionTokens *int            `json:"max_completion_tokens,omitempty"`
	Temperature         *float64        `json:"temperature,omitempty"`
	TopP                *float64        `json:"top_p,omitempty"`
	FrequencyPenalty    *float64        `json:"frequency_penalty,omitempty"`
	PresencePenalty     *float64        `json:"presence_penalty,omitempty"`
	Seed                *int64          `json:"seed,omitempty"`
	Stop                json.RawMessage `json:"stop,omitempty"`
	N                   *int            `json:"n,omitempty"`
	Logprobs            *bool           `json:"logprobs,omitempty"`
	TopLogprobs         *int            `json:"top_logprobs,omitempty"`
	LogitBias           map[string]int  `json:"logit_bias,omitempty"`
	ParallelToolCalls   *bool           `json:"parallel_tool_calls,omitempty"`
	ServiceTier         string          `json:"service_tier,omitempty"`
	Verbosity           string          `json:"verbosity,omitempty"`
	ReasoningEffort     string          `json:"reasoning_effort,omitempty"`

	Stream        bool           `json:"stream,omitempty"`
	StreamOptions *streamOptions `json:"stream_options,omitempty"`

	Tools          []tool          `json:"tools,omitempty"`
	ToolChoice     json.RawMessage `json:"tool_choice,omitempty"`
	ResponseFormat *responseFormat `json:"response_format,omitempty"`

	PromptCacheKey *string        `json:"prompt_cache_key,omitempty"`
	User           string         `json:"user,omitempty"`
	Metadata       map[string]any `json:"metadata,omitempty"`
	Store          *bool          `json:"store,omitempty"`

	Extra map[string]json.RawMessage `json:"-"`
}

// MarshalJSON preserves unknown request fields.
func (r request) MarshalJSON() ([]byte, error) {
	type alias request
	return marshalWithExtra(alias(r), r.Extra)
}

// message is one conversational turn.
type message struct {
	Role       string          `json:"role"`
	Content    json.RawMessage `json:"content,omitempty"` // string or []part
	Name       string          `json:"name,omitempty"`
	ToolCalls  []toolCall      `json:"tool_calls,omitempty"`
	ToolCallID string          `json:"tool_call_id,omitempty"`
	Refusal    string          `json:"refusal,omitempty"`

	Extra map[string]json.RawMessage `json:"-"`
}

// MarshalJSON preserves unknown message fields.
func (m message) MarshalJSON() ([]byte, error) {
	type alias message
	return marshalWithExtra(alias(m), m.Extra)
}

// part is one content part in the multimodal array form.
type part struct {
	Type       string          `json:"type"`
	Text       string          `json:"text,omitempty"`
	ImageURL   json.RawMessage `json:"image_url,omitempty"` // string or {url, detail}
	InputAudio json.RawMessage `json:"input_audio,omitempty"`

	Extra map[string]json.RawMessage `json:"-"`
}

// MarshalJSON preserves unknown part fields.
func (p part) MarshalJSON() ([]byte, error) {
	type alias part
	return marshalWithExtra(alias(p), p.Extra)
}

// toolCall is an assistant tool invocation.
type toolCall struct {
	Index    *int   `json:"index,omitempty"`
	ID       string `json:"id,omitempty"`
	Type     string `json:"type,omitempty"`
	Function struct {
		Name      string `json:"name,omitempty"`
		Arguments string `json:"arguments,omitempty"`
	} `json:"function"`
}

// tool is a tool definition.
type tool struct {
	Type     string `json:"type"`
	Function struct {
		Name        string          `json:"name"`
		Description string          `json:"description,omitempty"`
		Parameters  json.RawMessage `json:"parameters,omitempty"`
		Strict      *bool           `json:"strict,omitempty"`
	} `json:"function,omitempty"`

	// Non-function tools (web_search, file_search, ...) keep their definition.
	Raw map[string]json.RawMessage `json:"-"`

	Extra map[string]json.RawMessage `json:"-"`
}

// MarshalJSON preserves unknown tool fields.
func (t tool) MarshalJSON() ([]byte, error) {
	type alias tool
	return marshalWithExtra(alias(t), t.Extra)
}

// responseFormat constrains output.
type responseFormat struct {
	Type       string `json:"type"`
	JSONSchema *struct {
		Name        string          `json:"name,omitempty"`
		Description string          `json:"description,omitempty"`
		Schema      json.RawMessage `json:"schema,omitempty"`
		Strict      *bool           `json:"strict,omitempty"`
	} `json:"json_schema,omitempty"`
}

// streamOptions controls streaming extras.
type streamOptions struct {
	IncludeUsage bool `json:"include_usage,omitempty"`
}

// response is the wire shape of a chat completion.
type response struct {
	ID      string     `json:"id"`
	Object  string     `json:"object"`
	Created int64      `json:"created"`
	Model   string     `json:"model"`
	Choices []choice   `json:"choices"`
	Usage   *usage     `json:"usage,omitempty"`
	Error   *wireError `json:"error,omitempty"`

	Extra map[string]json.RawMessage `json:"-"`
}

// MarshalJSON preserves unknown response fields.
func (r response) MarshalJSON() ([]byte, error) {
	type alias response
	return marshalWithExtra(alias(r), r.Extra)
}

// choice is one candidate.
type choice struct {
	Index        int             `json:"index"`
	Message      message         `json:"message"`
	FinishReason *string         `json:"finish_reason"`
	Logprobs     json.RawMessage `json:"logprobs,omitempty"`
}

// usage is OpenAI's token accounting.
type usage struct {
	PromptTokens        int `json:"prompt_tokens"`
	CompletionTokens    int `json:"completion_tokens"`
	TotalTokens         int `json:"total_tokens"`
	PromptTokensDetails *struct {
		CachedTokens int `json:"cached_tokens"`
		AudioTokens  int `json:"audio_tokens"`
	} `json:"prompt_tokens_details,omitempty"`
	CompletionTokensDetails *struct {
		ReasoningTokens int `json:"reasoning_tokens"`
		AudioTokens     int `json:"audio_tokens"`
	} `json:"completion_tokens_details,omitempty"`
}

// wireError is OpenAI's error envelope.
type wireError struct {
	Message string `json:"message"`
	Type    string `json:"type"`
	Param   string `json:"param"`
	Code    string `json:"code"`
}

// ---- streaming chunks ----

// chunk is one SSE payload of a streaming response.
type chunk struct {
	ID      string        `json:"id"`
	Object  string        `json:"object"`
	Created int64         `json:"created"`
	Model   string        `json:"model"`
	Choices []chunkChoice `json:"choices"`
	Usage   *usage        `json:"usage,omitempty"`
	Error   *wireError    `json:"error,omitempty"`
}

// chunkChoice is the delta-carrying choice of a chunk.
type chunkChoice struct {
	Index        int             `json:"index"`
	Delta        chunkDelta      `json:"delta"`
	FinishReason *string         `json:"finish_reason"`
	Logprobs     json.RawMessage `json:"logprobs,omitempty"`
}

// chunkDelta is a partial message.
type chunkDelta struct {
	Role      string          `json:"role,omitempty"`
	Content   *string         `json:"content,omitempty"`
	Refusal   *string         `json:"refusal,omitempty"`
	ToolCalls []deltaToolCall `json:"tool_calls,omitempty"`
	// reasoning_content is emitted by several OpenAI-compatible vendors
	// (DeepSeek, Kimi, GLM) for chain-of-thought text.
	ReasoningContent *string `json:"reasoning_content,omitempty"`
	// reasoning is the OpenAI Responses-style field some vendors mirror.
	Reasoning *string `json:"reasoning,omitempty"`
}

// deltaToolCall is a partial tool call.
type deltaToolCall struct {
	Index    *int   `json:"index,omitempty"`
	ID       string `json:"id,omitempty"`
	Type     string `json:"type,omitempty"`
	Function struct {
		Name      string `json:"name,omitempty"`
		Arguments string `json:"arguments,omitempty"`
	} `json:"function"`
}
