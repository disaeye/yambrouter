// Package gemini implements the Google Gemini REST wire protocol
// (models/{model}:generateContent and :streamGenerateContent) as a
// bidirectional codec.
package gemini

import "encoding/json"

// generateContentRequest is the wire shape of a generateContent call.
type generateContentRequest struct {
	Contents          []content         `json:"contents"`
	SystemInstruction *content          `json:"systemInstruction,omitempty"`
	GenerationConfig  *generationConfig `json:"generationConfig,omitempty"`
	Tools             []toolGroup       `json:"tools,omitempty"`
	ToolConfig        *toolConfig       `json:"toolConfig,omitempty"`
	SafetySettings    json.RawMessage   `json:"safetySettings,omitempty"`
	CachedContent     string            `json:"cachedContent,omitempty"`

	Extra map[string]json.RawMessage `json:"-"`
}

func (r generateContentRequest) MarshalJSON() ([]byte, error) {
	type alias generateContentRequest
	return marshalWithExtra(alias(r), r.Extra)
}

// content is one conversational turn.
type content struct {
	Role  string `json:"role,omitempty"` // "user" | "model"
	Parts []part `json:"parts"`

	Extra map[string]json.RawMessage `json:"-"`
}

func (c content) MarshalJSON() ([]byte, error) {
	type alias content
	return marshalWithExtra(alias(c), c.Extra)
}

// part is one content part. A single shape covers text, inline data, file
// data, function calls and function responses.
type part struct {
	Text string `json:"text,omitempty"`

	InlineData *blob     `json:"inlineData,omitempty"`
	FileData   *fileData `json:"fileData,omitempty"`

	FunctionCall     *functionCall     `json:"functionCall,omitempty"`
	FunctionResponse *functionResponse `json:"functionResponse,omitempty"`

	ExecutableCode      *executableCode      `json:"executableCode,omitempty"`
	CodeExecutionResult *codeExecutionResult `json:"codeExecutionResult,omitempty"`

	// Thought marks a part as model reasoning.
	Thought bool `json:"thought,omitempty"`
	// ThoughtSignature carries the opaque signature for reasoning continuity.
	ThoughtSignature string `json:"thoughtSignature,omitempty"`

	// VideoMetadata and other media annotations pass through.
	VideoMetadata json.RawMessage `json:"videoMetadata,omitempty"`

	Extra map[string]json.RawMessage `json:"-"`
}

func (p part) MarshalJSON() ([]byte, error) {
	type alias part
	return marshalWithExtra(alias(p), p.Extra)
}

// blob is inline base64 data.
type blob struct {
	MimeType string `json:"mimeType"`
	Data     string `json:"data"`
}

// fileData references an uploaded file.
type fileData struct {
	MimeType string `json:"mimeType,omitempty"`
	FileURI  string `json:"fileUri,omitempty"`
}

// functionCall is a model tool invocation.
type functionCall struct {
	Name string          `json:"name"`
	Args json.RawMessage `json:"args,omitempty"`
	ID   string          `json:"id,omitempty"`
}

// functionResponse is a tool result.
type functionResponse struct {
	Name     string          `json:"name"`
	Response json.RawMessage `json:"response,omitempty"`
	ID       string          `json:"id,omitempty"`
	// Parts allows multimodal tool results (newer API surface).
	Parts []part `json:"parts,omitempty"`
}

// executableCode is code the model emitted for the code-execution tool.
type executableCode struct {
	Language string `json:"language,omitempty"`
	Code     string `json:"code,omitempty"`
}

// codeExecutionResult is the outcome of code execution.
type codeExecutionResult struct {
	Outcome string `json:"outcome,omitempty"`
	Output  string `json:"output,omitempty"`
}

// generationConfig holds sampling controls.
type generationConfig struct {
	Temperature      *float64        `json:"temperature,omitempty"`
	TopP             *float64        `json:"topP,omitempty"`
	TopK             *int            `json:"topK,omitempty"`
	MaxOutputTokens  *int            `json:"maxOutputTokens,omitempty"`
	StopSequences    []string        `json:"stopSequences,omitempty"`
	CandidateCount   *int            `json:"candidateCount,omitempty"`
	Seed             *int64          `json:"seed,omitempty"`
	ResponseMimeType string          `json:"responseMimeType,omitempty"`
	ResponseSchema   json.RawMessage `json:"responseSchema,omitempty"`
	PresencePenalty  *float64        `json:"presencePenalty,omitempty"`
	FrequencyPenalty *float64        `json:"frequencyPenalty,omitempty"`
	ResponseLogprobs *bool           `json:"responseLogprobs,omitempty"`
	Logprobs         *int            `json:"logprobs,omitempty"`

	ThinkingConfig *thinkingConfig `json:"thinkingConfig,omitempty"`

	Extra map[string]json.RawMessage `json:"-"`
}

func (g generationConfig) MarshalJSON() ([]byte, error) {
	type alias generationConfig
	return marshalWithExtra(alias(g), g.Extra)
}

// thinkingConfig controls reasoning.
type thinkingConfig struct {
	IncludeThoughts *bool `json:"includeThoughts,omitempty"`
	ThinkingBudget  *int  `json:"thinkingBudget,omitempty"`
}

// toolGroup is one entry of the tools array. Gemini groups function
// declarations separately from built-in server tools.
type toolGroup struct {
	FunctionDeclarations []functionDeclaration `json:"functionDeclarations,omitempty"`

	// Built-in server tools. Each is an object; the contents pass through.
	GoogleSearch          json.RawMessage `json:"googleSearch,omitempty"`
	GoogleSearchRetrieval json.RawMessage `json:"googleSearchRetrieval,omitempty"`
	CodeExecution         json.RawMessage `json:"codeExecution,omitempty"`
	URLContext            json.RawMessage `json:"urlContext,omitempty"`

	Extra map[string]json.RawMessage `json:"-"`
}

func (g toolGroup) MarshalJSON() ([]byte, error) {
	type alias toolGroup
	return marshalWithExtra(alias(g), g.Extra)
}

// functionDeclaration is one function tool.
type functionDeclaration struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters,omitempty"`
}

// toolConfig constrains tool selection.
type toolConfig struct {
	FunctionCallingConfig *functionCallingConfig `json:"functionCallingConfig,omitempty"`
}

type functionCallingConfig struct {
	Mode                 string   `json:"mode,omitempty"` // AUTO | ANY | NONE
	AllowedFunctionNames []string `json:"allowedFunctionNames,omitempty"`
}

// generateContentResponse is the wire shape of a response.
type generateContentResponse struct {
	Candidates     []candidate     `json:"candidates"`
	UsageMetadata  *usageMetadata  `json:"usageMetadata,omitempty"`
	PromptFeedback *promptFeedback `json:"promptFeedback,omitempty"`
	ModelVersion   string          `json:"modelVersion,omitempty"`

	Extra map[string]json.RawMessage `json:"-"`
}

func (r generateContentResponse) MarshalJSON() ([]byte, error) {
	type alias generateContentResponse
	return marshalWithExtra(alias(r), r.Extra)
}

// candidate is one generation candidate.
type candidate struct {
	Content           content         `json:"content"`
	FinishReason      string          `json:"finishReason,omitempty"`
	Index             int             `json:"index,omitempty"`
	SafetyRatings     []safetyRating  `json:"safetyRatings,omitempty"`
	CitationMetadata  json.RawMessage `json:"citationMetadata,omitempty"`
	TokenCount        int             `json:"tokenCount,omitempty"`
	GroundingMetadata json.RawMessage `json:"groundingMetadata,omitempty"`
	FinishMessage     string          `json:"finishMessage,omitempty"`
}

// safetyRating is one harm-category rating.
type safetyRating struct {
	Category    string `json:"category,omitempty"`
	Probability string `json:"probability,omitempty"`
	Blocked     bool   `json:"blocked,omitempty"`
}

// promptFeedback reports request-level blocking.
type promptFeedback struct {
	BlockReason   string         `json:"blockReason,omitempty"`
	SafetyRatings []safetyRating `json:"safetyRatings,omitempty"`
}

// usageMetadata is Gemini's token accounting.
type usageMetadata struct {
	PromptTokenCount        int `json:"promptTokenCount"`
	CandidatesTokenCount    int `json:"candidatesTokenCount"`
	TotalTokenCount         int `json:"totalTokenCount"`
	CachedContentTokenCount int `json:"cachedContentTokenCount"`
	ThoughtsTokenCount      int `json:"thoughtsTokenCount"`
	ToolUsePromptTokenCount int `json:"toolUsePromptTokenCount"`
}

// wireError is Gemini's error envelope.
type wireError struct {
	Error struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Status  string `json:"status"`
	} `json:"error"`
}
