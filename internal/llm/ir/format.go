// Package ir defines the protocol-neutral intermediate representation (IR)
// for the gateway. Every client-side and upstream-side protocol is converted
// to and from this representation, so any combination of inbound and outbound
// protocols can be mixed (hub-and-spoke), with conversion losses made explicit
// through LossSet rather than silently dropped.
package ir

import "fmt"

// APIFormat identifies a wire protocol handled by a codec.
type APIFormat string

const (
	// FormatOpenAIChat is OpenAI chat completions (/v1/chat/completions).
	FormatOpenAIChat APIFormat = "openai.chat"
	// FormatOpenAIResponses is OpenAI responses (/v1/responses). The Codex
	// entry protocol shares this family.
	FormatOpenAIResponses APIFormat = "openai.responses"
	// FormatAnthropicMessages is Anthropic messages (/v1/messages).
	FormatAnthropicMessages APIFormat = "anthropic.messages"
	// FormatGeminiContents is Google Gemini contents
	// (/v1beta/models/{model}:generateContent).
	FormatGeminiContents APIFormat = "gemini.contents"
)

// AllFormats returns every registered protocol family.
func AllFormats() []APIFormat {
	return []APIFormat{
		FormatOpenAIChat,
		FormatOpenAIResponses,
		FormatAnthropicMessages,
		FormatGeminiContents,
	}
}

// RequestType identifies the semantic type of a request, independent of the
// wire protocol used to carry it.
type RequestType string

const (
	RequestChat      RequestType = "chat"
	RequestEmbedding RequestType = "embedding"
	RequestRerank    RequestType = "rerank"
	RequestImage     RequestType = "image"
)

// Capability declares what a wire protocol can express natively. Codecs use
// it when picking an outbound format and when computing conversion losses.
type Capability struct {
	Format          APIFormat
	Stream          bool // native streaming
	Tools           bool // function calling
	ParallelTools   bool // parallel tool calls
	Vision          bool // image input
	Reasoning       bool // thinking/reasoning
	ReasoningBudget bool // thinking token budget
	PromptCache     bool // prompt cache breakpoints
	JSONMode        bool // JSON output constraint
	JSONSchema      bool // JSON Schema output constraint
	SystemBlocks    bool // system supports block arrays
	TopK            bool
	Seed            bool
	MultiCandidate  bool // n > 1
	Logprobs        bool
	StopSequences   bool
	UsageInStream   bool // stream tail can return usage
	ServerTools     bool // server-side tools (google_search, etc.)
}

// CapableFormats returns the formats that can serve the given request type.
// Used by the outbound-format selector.
func CapableFormats(rt RequestType) map[APIFormat]struct{} {
	switch rt {
	case RequestChat:
		return map[APIFormat]struct{}{
			FormatOpenAIChat:        {},
			FormatOpenAIResponses:   {},
			FormatAnthropicMessages: {},
			FormatGeminiContents:    {},
		}
	case RequestEmbedding:
		// Embeddings have their own endpoint on each provider, not the chat
		// endpoint. Responses has no embedding surface.
		return map[APIFormat]struct{}{
			FormatOpenAIChat:     {},
			FormatGeminiContents: {},
		}
	default:
		return nil
	}
}

// ParseAPIFormat parses a format string, tolerating common aliases.
func ParseAPIFormat(s string) (APIFormat, bool) {
	switch s {
	case "openai.chat", "openai", "openai/chat_completions", "chat_completions":
		return FormatOpenAIChat, true
	case "openai.responses", "responses", "openai/responses", "codex":
		return FormatOpenAIResponses, true
	case "anthropic.messages", "anthropic", "claude", "anthropic/messages":
		return FormatAnthropicMessages, true
	case "gemini.contents", "gemini", "google", "gemini/contents":
		return FormatGeminiContents, true
	default:
		return "", false
	}
}

// String implements fmt.Stringer.
func (f APIFormat) String() string { return string(f) }

// String implements fmt.Stringer.
func (rt RequestType) String() string { return string(rt) }

// CoverageScore estimates how well this capability can express a request.
// It is one of the inputs to outbound-format selection: prefer the format
// that drops the fewest fields. Returns a count of native capabilities that
// are requested by the request but unsupported by this format.
func (c Capability) MissingFeatures(req *Request) []string {
	if req == nil {
		return nil
	}
	var missing []string
	g := req.Generation
	if g.TopK != nil && !c.TopK {
		missing = append(missing, "generation.top_k")
	}
	if g.Seed != nil && !c.Seed {
		missing = append(missing, "generation.seed")
	}
	if g.N != nil && *g.N > 1 && !c.MultiCandidate {
		missing = append(missing, "generation.n")
	}
	if g.Logprobs != nil && *g.Logprobs && !c.Logprobs {
		missing = append(missing, "generation.logprobs")
	}
	if req.Reasoning != nil && req.Reasoning.Enabled {
		if !c.Reasoning {
			missing = append(missing, "reasoning")
		} else if req.Reasoning.Budget != nil && !c.ReasoningBudget {
			missing = append(missing, "reasoning.budget")
		}
	}
	if req.ResponseFormat != nil {
		switch req.ResponseFormat.Kind {
		case "json":
			if !c.JSONMode {
				missing = append(missing, "response_format.json")
			}
		case "json_schema":
			if !c.JSONSchema {
				missing = append(missing, "response_format.json_schema")
			}
		}
	}
	if len(req.Tools) > 0 {
		if !c.Tools {
			missing = append(missing, "tools")
		} else if req.ToolChoice != nil && req.ToolChoice.DisableParallel != nil && *req.ToolChoice.DisableParallel && !c.ParallelTools {
			missing = append(missing, "tool_choice.disable_parallel")
		}
	}
	for _, m := range req.Messages {
		for _, p := range m.Parts {
			if p.Kind == PartImage && !c.Vision {
				missing = append(missing, "image")
			}
			if p.CacheControl != nil && !c.PromptCache {
				missing = append(missing, "cache_control")
			}
		}
	}
	if req.Stream && req.StreamOptions.IncludeUsage && !c.UsageInStream {
		missing = append(missing, "stream.usage")
	}
	return missing
}

// String returns a human-readable summary of the capability.
func (c Capability) String() string {
	return fmt.Sprintf("%s(stream=%v,tools=%v,vision=%v,reasoning=%v,cache=%v)",
		c.Format, c.Stream, c.Tools, c.Vision, c.Reasoning, c.PromptCache)
}
