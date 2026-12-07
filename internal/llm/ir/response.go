package ir

import "encoding/json"

// Choice is one candidate response. Most protocols always produce a single
// candidate.
type Choice struct {
	Index      int                        `json:"index"`
	Parts      []Part                     `json:"parts"`
	StopReason StopReason                 `json:"stop_reason,omitempty"`
	Extra      map[string]json.RawMessage `json:"extra,omitempty"`
}

// StopReason is the normalized stop reason.
type StopReason string

const (
	StopEndTurn       StopReason = "end_turn"       // finished normally
	StopMaxTokens     StopReason = "max_tokens"     // hit the output cap
	StopSequence      StopReason = "stop_sequence"  // hit a stop sequence
	StopToolUse       StopReason = "tool_use"       // wants to call a tool
	StopContentFilter StopReason = "content_filter" // filtered
	StopRefusal       StopReason = "refusal"
	StopIncomplete    StopReason = "incomplete"
	StopOther         StopReason = "other"
)

// Usage is the normalized token accounting.
type Usage struct {
	InputTokens      int              `json:"input_tokens"`
	OutputTokens     int              `json:"output_tokens"`
	CacheReadTokens  int              `json:"cache_read_tokens"`
	CacheWriteTokens int              `json:"cache_write_tokens"`
	ReasoningTokens  int              `json:"reasoning_tokens"`
	TotalTokens      int              `json:"total_tokens"`
	Extra            map[string]int64 `json:"extra,omitempty"`
}

// Total returns the best-effort total when TotalTokens is not populated.
func (u Usage) Total() int {
	if u.TotalTokens > 0 {
		return u.TotalTokens
	}
	return u.InputTokens + u.OutputTokens
}

// Response is the normalized response.
type Response struct {
	ID      string                     `json:"id"`
	Model   string                     `json:"model"`
	Created int64                      `json:"created"` // Unix seconds
	Choices []Choice                   `json:"choices"`
	Usage   Usage                      `json:"usage"`
	Error   *Error                     `json:"error,omitempty"`
	Extra   map[string]json.RawMessage `json:"extra,omitempty"`
}
