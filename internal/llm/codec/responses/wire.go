// Package responses implements the OpenAI Responses wire protocol
// (/v1/responses) as a bidirectional codec. The Codex backend speaks the same
// shape, so the Codex adapter reuses this codec and only overrides endpoint,
// path and headers.
package responses

import "encoding/json"

// request is the wire shape of a /v1/responses request.
type request struct {
	Model        string          `json:"model"`
	Input        json.RawMessage `json:"input,omitempty"` // string or []item
	Instructions string          `json:"instructions,omitempty"`

	MaxOutputTokens   *int     `json:"max_output_tokens,omitempty"`
	Temperature       *float64 `json:"temperature,omitempty"`
	TopP              *float64 `json:"top_p,omitempty"`
	ParallelToolCalls *bool    `json:"parallel_tool_calls,omitempty"`
	ServiceTier       string   `json:"service_tier,omitempty"`
	Verbosity         string   `json:"verbosity,omitempty"`

	Tools      []tool          `json:"tools,omitempty"`
	ToolChoice json.RawMessage `json:"tool_choice,omitempty"`

	Reasoning *reasoning  `json:"reasoning,omitempty"`
	Text      *textConfig `json:"text,omitempty"`

	Stream *bool `json:"stream,omitempty"`
	Store  *bool `json:"store,omitempty"`

	Metadata           map[string]string `json:"metadata,omitempty"`
	PreviousResponseID string            `json:"previous_response_id,omitempty"`
	PromptCacheKey     *string           `json:"prompt_cache_key,omitempty"`
	SafetyIdentifier   *string           `json:"safety_identifier,omitempty"`
	Truncation         string            `json:"truncation,omitempty"`
	Include            []string          `json:"include,omitempty"`

	// Unmodeled fields are preserved here.
	Extra map[string]json.RawMessage `json:"-"`
}

func (r request) MarshalJSON() ([]byte, error) {
	type alias request
	return marshalWithExtra(alias(r), r.Extra)
}

// reasoning carries the reasoning controls of the Responses API.
type reasoning struct {
	Effort  string `json:"effort,omitempty"`
	Summary string `json:"summary,omitempty"`
}

// textConfig constrains output formatting.
type textConfig struct {
	Format    *textFormat `json:"format,omitempty"`
	Verbosity string      `json:"verbosity,omitempty"`
}

// textFormat is the structured-output constraint.
type textFormat struct {
	Type   string          `json:"type"` // "text" | "json_object" | "json_schema"
	Name   string          `json:"name,omitempty"`
	Schema json.RawMessage `json:"schema,omitempty"`
	Strict *bool           `json:"strict,omitempty"`
}

// item is one entry of the input array. The same shape covers input and output
// items because the Responses API reuses them.
type item struct {
	Type string `json:"type,omitempty"` // message | function_call | function_call_output | reasoning
	ID   string `json:"id,omitempty"`

	// message
	Role    string          `json:"role,omitempty"`
	Status  string          `json:"status,omitempty"`
	Content json.RawMessage `json:"content,omitempty"` // string or []contentPart

	// function_call
	CallID    string `json:"call_id,omitempty"`
	Name      string `json:"name,omitempty"`
	Arguments string `json:"arguments,omitempty"`

	// function_call_output
	Output json.RawMessage `json:"output,omitempty"`

	// reasoning
	Summary          []summaryPart `json:"summary,omitempty"`
	EncryptedContent string        `json:"encrypted_content,omitempty"`

	Extra map[string]json.RawMessage `json:"-"`
}

func (i item) MarshalJSON() ([]byte, error) {
	type alias item
	return marshalWithExtra(alias(i), i.Extra)
}

// contentPart is one part of a message's content array.
type contentPart struct {
	Type string `json:"type"` // input_text | output_text | input_image | input_file | refusal
	Text string `json:"text,omitempty"`

	// input_image
	ImageURL string `json:"image_url,omitempty"`
	Detail   string `json:"detail,omitempty"`

	// input_file
	Filename string `json:"filename,omitempty"`
	FileData string `json:"file_data,omitempty"`
	FileID   string `json:"file_id,omitempty"`

	// refusal
	Refusal string `json:"refusal,omitempty"`

	Annotations json.RawMessage `json:"annotations,omitempty"`

	Extra map[string]json.RawMessage `json:"-"`
}

func (c contentPart) MarshalJSON() ([]byte, error) {
	type alias contentPart
	return marshalWithExtra(alias(c), c.Extra)
}

// summaryPart is a reasoning summary fragment.
type summaryPart struct {
	Type string `json:"type"` // summary_text
	Text string `json:"text"`
}

// tool is a tool definition in the Responses shape (flat, not nested under
// "function" as in chat completions).
type tool struct {
	Type        string          `json:"type"`
	Name        string          `json:"name,omitempty"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters,omitempty"`
	Strict      *bool           `json:"strict,omitempty"`

	Extra map[string]json.RawMessage `json:"-"`
}

func (t tool) MarshalJSON() ([]byte, error) {
	type alias tool
	return marshalWithExtra(alias(t), t.Extra)
}

// response is the wire shape of a Responses result.
type response struct {
	ID        string `json:"id"`
	Object    string `json:"object"`
	CreatedAt int64  `json:"created_at"`
	Model     string `json:"model"`
	Status    string `json:"status,omitempty"`

	Output     []item     `json:"output,omitempty"`
	OutputText string     `json:"output_text,omitempty"`
	Usage      *usage     `json:"usage,omitempty"`
	Error      *wireError `json:"error,omitempty"`

	IncompleteDetails *struct {
		Reason string `json:"reason,omitempty"`
	} `json:"incomplete_details,omitempty"`

	Instructions       string            `json:"instructions,omitempty"`
	Metadata           map[string]string `json:"metadata,omitempty"`
	ParallelToolCalls  *bool             `json:"parallel_tool_calls,omitempty"`
	PreviousResponseID string            `json:"previous_response_id,omitempty"`
	Reasoning          *reasoning        `json:"reasoning,omitempty"`
	Temperature        *float64          `json:"temperature,omitempty"`
	TopP               *float64          `json:"top_p,omitempty"`
	MaxOutputTokens    *int              `json:"max_output_tokens,omitempty"`
	ToolChoice         json.RawMessage   `json:"tool_choice,omitempty"`
	Tools              []tool            `json:"tools,omitempty"`

	Extra map[string]json.RawMessage `json:"-"`
}

func (r response) MarshalJSON() ([]byte, error) {
	type alias response
	return marshalWithExtra(alias(r), r.Extra)
}

// usage is the Responses token accounting.
type usage struct {
	InputTokens  int `json:"input_tokens"`
	OutputTokens int `json:"output_tokens"`
	TotalTokens  int `json:"total_tokens"`

	InputTokensDetails *struct {
		CachedTokens int `json:"cached_tokens"`
	} `json:"input_tokens_details,omitempty"`
	OutputTokensDetails *struct {
		ReasoningTokens int `json:"reasoning_tokens"`
	} `json:"output_tokens_details,omitempty"`
}

// wireError is the Responses error envelope.
type wireError struct {
	Code    string `json:"code,omitempty"`
	Message string `json:"message"`
	Type    string `json:"type,omitempty"`
	Param   string `json:"param,omitempty"`
}

// ---- streaming events ----

// streamEvent is the union of the Responses SSE payloads.
type streamEvent struct {
	Type string `json:"type"`

	// Envelope fields common to item-oriented events.
	SequenceNumber int    `json:"sequence_number,omitempty"`
	OutputIndex    int    `json:"output_index,omitempty"`
	ContentIndex   int    `json:"content_index,omitempty"`
	ItemID         string `json:"item_id,omitempty"`
	SummaryIndex   int    `json:"summary_index,omitempty"`

	// Payloads.
	Response  *response    `json:"response,omitempty"`
	Item      *item        `json:"item,omitempty"`
	Part      *contentPart `json:"part,omitempty"`
	Delta     string       `json:"delta,omitempty"`
	Text      string       `json:"text,omitempty"`
	Arguments string       `json:"arguments,omitempty"`
	Error     *wireError   `json:"error,omitempty"`
}

// codexHeaders are the headers the Codex backend expects. Values mirror what
// the Codex CLI sends; the version is configurable by the adapter.
const (
	// CodexDefaultBaseURL is the ChatGPT Codex backend root.
	CodexDefaultBaseURL = "https://chatgpt.com/backend-api/codex"
	// CodexResponsesPath is the Codex generation endpoint.
	CodexResponsesPath = "/responses"
	// CodexOriginator identifies the calling client.
	CodexOriginator = "yambrouter"
	// CodexDefaultVersion is the client version reported upstream.
	CodexDefaultVersion = "0.153.4"
	// CodexBetaFeatures mirrors the beta feature header the CLI sends.
	CodexBetaFeatures = "remote_compaction_v2"
)
