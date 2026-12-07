package protocol

import (
	"encoding/json"
	"fmt"
	"strings"
)

// GeminiContentPart is a single piece of content in Gemini format.
type GeminiContentPart struct {
	Text string `json:"text,omitempty"`
}

// GeminiContent represents one turn in Gemini chat.
type GeminiContent struct {
	Role  string              `json:"role"` // "user" | "model"
	Parts []GeminiContentPart `json:"parts"`
}

// GeminiGenerationConfig holds hyperparameters for Gemini.
type GeminiGenerationConfig struct {
	Temperature     *float64 `json:"temperature,omitempty"`
	TopP            *float64 `json:"topP,omitempty"`
	MaxOutputTokens *int     `json:"maxOutputTokens,omitempty"`
}

// GeminiGenerateContentRequest is the payload sent to Google Gemini REST API.
type GeminiGenerateContentRequest struct {
	Contents          []GeminiContent         `json:"contents"`
	SystemInstruction *GeminiContent          `json:"systemInstruction,omitempty"`
	GenerationConfig  *GeminiGenerationConfig `json:"generationConfig,omitempty"`
}

// GeminiCandidate represents one candidate generation.
type GeminiCandidate struct {
	Content      GeminiContent `json:"content"`
	FinishReason string        `json:"finishReason"`
	Index        int           `json:"index"`
}

// GeminiUsageMetadata holds token counts from Gemini.
type GeminiUsageMetadata struct {
	PromptTokenCount     int `json:"promptTokenCount"`
	CandidatesTokenCount int `json:"candidatesTokenCount"`
	TotalTokenCount      int `json:"totalTokenCount"`
}

// GeminiGenerateContentResponse represents a response from Gemini.
type GeminiGenerateContentResponse struct {
	Candidates    []GeminiCandidate    `json:"candidates"`
	UsageMetadata *GeminiUsageMetadata `json:"usageMetadata,omitempty"`
}

// OpenAIChatToGemini converts an OpenAI Chat Request to Gemini REST Request.
func OpenAIChatToGemini(src *OpenAIChatRequest) (*GeminiGenerateContentRequest, error) {
	if src == nil {
		return nil, fmt.Errorf("nil openai request")
	}

	req := &GeminiGenerateContentRequest{
		Contents: make([]GeminiContent, 0, len(src.Messages)),
	}

	for _, m := range src.Messages {
		text := extractRawText(m.Content)
		if text == "" {
			continue
		}

		if m.Role == "system" {
			req.SystemInstruction = &GeminiContent{
				Role:  "user",
				Parts: []GeminiContentPart{{Text: text}},
			}
			continue
		}

		geminiRole := "user"
		if m.Role == "assistant" {
			geminiRole = "model"
		}

		req.Contents = append(req.Contents, GeminiContent{
			Role:  geminiRole,
			Parts: []GeminiContentPart{{Text: text}},
		})
	}

	cfg := &GeminiGenerationConfig{
		Temperature: src.Temperature,
		TopP:        src.TopP,
	}
	if src.MaxTokens != nil {
		cfg.MaxOutputTokens = src.MaxTokens
	} else if src.MaxCompletionTokens != nil {
		cfg.MaxOutputTokens = src.MaxCompletionTokens
	}
	if cfg.Temperature != nil || cfg.TopP != nil || cfg.MaxOutputTokens != nil {
		req.GenerationConfig = cfg
	}

	return req, nil
}

// AnthropicToGemini converts an Anthropic Request to Gemini REST Request.
func AnthropicToGemini(src *AnthropicRequest) (*GeminiGenerateContentRequest, error) {
	if src == nil {
		return nil, fmt.Errorf("nil anthropic request")
	}

	req := &GeminiGenerateContentRequest{
		Contents: make([]GeminiContent, 0, len(src.Messages)),
	}

	if sysText := extractRawText(src.System); sysText != "" {
		req.SystemInstruction = &GeminiContent{
			Role:  "user",
			Parts: []GeminiContentPart{{Text: sysText}},
		}
	}

	for _, m := range src.Messages {
		text := extractRawText(m.Content)
		if text == "" {
			continue
		}
		role := "user"
		if m.Role == "assistant" {
			role = "model"
		}
		req.Contents = append(req.Contents, GeminiContent{
			Role:  role,
			Parts: []GeminiContentPart{{Text: text}},
		})
	}

	cfg := &GeminiGenerationConfig{
		Temperature: src.Temperature,
		TopP:        src.TopP,
	}
	if src.MaxTokens > 0 {
		maxT := src.MaxTokens
		cfg.MaxOutputTokens = &maxT
	}
	if cfg.Temperature != nil || cfg.TopP != nil || cfg.MaxOutputTokens != nil {
		req.GenerationConfig = cfg
	}

	return req, nil
}

// GeminiResponseToOpenAIChat maps Gemini REST response back to OpenAI Chat Response.
func GeminiResponseToOpenAIChat(src *GeminiGenerateContentResponse, model string) ([]byte, int, int) {
	var answerText strings.Builder
	var pt, ct int

	if src != nil {
		if src.UsageMetadata != nil {
			pt = src.UsageMetadata.PromptTokenCount
			ct = src.UsageMetadata.CandidatesTokenCount
		}
		if len(src.Candidates) > 0 {
			for _, part := range src.Candidates[0].Content.Parts {
				answerText.WriteString(part.Text)
			}
		}
	}

	resp := map[string]interface{}{
		"id":     "chatcmpl-gemini",
		"object": "chat.completion",
		"model":  model,
		"choices": []map[string]interface{}{
			{
				"index": 0,
				"message": map[string]string{
					"role":    "assistant",
					"content": answerText.String(),
				},
				"finish_reason": "stop",
			},
		},
		"usage": map[string]int{
			"prompt_tokens":     pt,
			"completion_tokens": ct,
			"total_tokens":      pt + ct,
		},
	}
	b, _ := json.Marshal(resp)
	return b, pt, ct
}

// GeminiResponseToAnthropic maps Gemini REST response back to Anthropic Message Response.
func GeminiResponseToAnthropic(src *GeminiGenerateContentResponse, model string) ([]byte, int, int) {
	var answerText strings.Builder
	var pt, ct int

	if src != nil {
		if src.UsageMetadata != nil {
			pt = src.UsageMetadata.PromptTokenCount
			ct = src.UsageMetadata.CandidatesTokenCount
		}
		if len(src.Candidates) > 0 {
			for _, part := range src.Candidates[0].Content.Parts {
				answerText.WriteString(part.Text)
			}
		}
	}

	resp := map[string]interface{}{
		"id":    "msg-gemini",
		"type":  "message",
		"role":  "assistant",
		"model": model,
		"content": []map[string]string{
			{
				"type": "text",
				"text": answerText.String(),
			},
		},
		"stop_reason": "end_turn",
		"usage": map[string]int{
			"input_tokens":  pt,
			"output_tokens": ct,
		},
	}
	b, _ := json.Marshal(resp)
	return b, pt, ct
}

// GeminiToOpenAIResponse is a helper unmarshaling raw Gemini body and returning converted OpenAI body.
func GeminiToOpenAIResponse(body []byte, model string) ([]byte, error) {
	var gemResp GeminiGenerateContentResponse
	if err := json.Unmarshal(body, &gemResp); err != nil {
		return nil, fmt.Errorf("unmarshal gemini response: %w", err)
	}
	converted, _, _ := GeminiResponseToOpenAIChat(&gemResp, model)
	return converted, nil
}

// GeminiToAnthropicResponse is a helper unmarshaling raw Gemini body and returning converted Anthropic body.
func GeminiToAnthropicResponse(body []byte, model string) ([]byte, error) {
	var gemResp GeminiGenerateContentResponse
	if err := json.Unmarshal(body, &gemResp); err != nil {
		return nil, fmt.Errorf("unmarshal gemini response: %w", err)
	}
	converted, _, _ := GeminiResponseToAnthropic(&gemResp, model)
	return converted, nil
}

func extractRawText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}

	var parts []map[string]interface{}
	if err := json.Unmarshal(raw, &parts); err == nil {
		var sb strings.Builder
		for _, p := range parts {
			if t, ok := p["text"].(string); ok {
				sb.WriteString(t)
			}
		}
		return sb.String()
	}
	return string(raw)
}
