package protocol

import (
	"bufio"

	crand "crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

// ---------------- Anthropic SSE -> OpenAI SSE ----------------

// AnthropicSSEToOpenAIStream reads an Anthropic SSE stream and writes the
// equivalent OpenAI chat.completion.chunk stream. Returns final usage counts.
func AnthropicSSEToOpenAIStream(src io.Reader, dst io.Writer, model string) (promptTokens, completionTokens int) {
	flusher, _ := dst.(interface{ Flush() })
	scanner := bufio.NewScanner(src)
	buf := make([]byte, 64*1024)
	scanner.Buffer(buf, 1024*1024)

	id := "chatcmpl-yamb"
	created := 0

	writeChunk := func(delta map[string]interface{}, finishReason interface{}) {
		chunk := map[string]interface{}{
			"id":      id,
			"object":  "chat.completion.chunk",
			"created": created,
			"model":   model,
			"choices": []map[string]interface{}{{
				"index":         0,
				"delta":         delta,
				"finish_reason": finishReason,
			}},
		}
		b, _ := json.Marshal(chunk)
		_, _ = fmt.Fprintf(dst, "data: %s\n\n", b)
		if flusher != nil {
			flusher.Flush()
		}
	}

	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		data := strings.TrimPrefix(line, "data: ")
		if data == "[DONE]" {
			continue
		}

		var ev struct {
			Type         string          `json:"type"`
			Message      json.RawMessage `json:"message"`
			Index        int             `json:"index"`
			ContentBlock json.RawMessage `json:"content_block"`
			Delta        json.RawMessage `json:"delta"`
			Usage        json.RawMessage `json:"usage"`
			ErrorMessage *struct {
				Type    string `json:"type"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal([]byte(data), &ev); err != nil {
			continue
		}

		switch ev.Type {
		case "message_start":
			var msg struct {
				ID    string `json:"id"`
				Model string `json:"model"`
				Usage struct {
					InputTokens int `json:"input_tokens"`
				} `json:"usage"`
			}
			_ = json.Unmarshal(ev.Message, &msg)
			if msg.ID != "" {
				id = "chatcmpl-" + msg.ID
			}
			if msg.Model != "" {
				model = msg.Model
			}
			promptTokens = msg.Usage.InputTokens
			writeChunk(map[string]interface{}{"role": "assistant", "content": ""}, nil)
		case "content_block_start":
			var cb struct {
				Type string `json:"type"`
				ID   string `json:"id"`
				Name string `json:"name"`
			}
			_ = json.Unmarshal(ev.ContentBlock, &cb)
			if cb.Type == "tool_use" {
				writeChunk(map[string]interface{}{
					"tool_calls": []map[string]interface{}{{
						"index": 0,
						"id":    cb.ID,
						"type":  "function",
						"function": map[string]interface{}{
							"name":      cb.Name,
							"arguments": "",
						},
					}},
				}, nil)
			}
		case "content_block_delta":
			var d struct {
				Type        string `json:"type"`
				Text        string `json:"text"`
				PartialJSON string `json:"partial_json"`
				Thinking    string `json:"thinking"`
			}
			_ = json.Unmarshal(ev.Delta, &d)
			switch d.Type {
			case "text_delta":
				writeChunk(map[string]interface{}{"content": d.Text}, nil)
			case "input_json_delta":
				writeChunk(map[string]interface{}{
					"tool_calls": []map[string]interface{}{{
						"index":    0,
						"function": map[string]interface{}{"arguments": d.PartialJSON},
					}},
				}, nil)
			}
		case "message_delta":
			var d struct {
				StopReason string `json:"stop_reason"`
			}
			_ = json.Unmarshal(ev.Delta, &d)
			var u struct {
				Usage struct {
					OutputTokens int `json:"output_tokens"`
				} `json:"usage"`
			}
			_ = json.Unmarshal([]byte(data), &u)
			completionTokens = u.Usage.OutputTokens
			if d.StopReason != "" {
				writeChunk(map[string]interface{}{}, stopReasonToOpenAI(d.StopReason))
			}
		case "message_stop":
			// final [DONE] emitted below
		case "error":
			if ev.ErrorMessage != nil {
				errChunk := map[string]interface{}{
					"error": map[string]interface{}{
						"type":    ev.ErrorMessage.Type,
						"message": ev.ErrorMessage.Message,
					},
				}
				b, _ := json.Marshal(errChunk)
				_, _ = fmt.Fprintf(dst, "data: %s\n\n", b)
			}
		case "ping":
			// ignore
		}
	}

	_, _ = fmt.Fprint(dst, "data: [DONE]\n\n")
	if flusher != nil {
		flusher.Flush()
	}
	return promptTokens, completionTokens
}

func stopReasonToOpenAI(stop string) string {
	switch stop {
	case "max_tokens":
		return "length"
	case "stop_sequence":
		return "stop"
	case "tool_use":
		return "tool_calls"
	default:
		return "stop"
	}
}

// ---------------- OpenAI SSE -> Anthropic SSE ----------------

// OpenAISSEToAnthropicStream reads an OpenAI SSE stream and writes the
// equivalent Anthropic event stream. Returns final usage counts.
func OpenAISSEToAnthropicStream(src io.Reader, dst io.Writer, model string) (promptTokens, completionTokens int) {
	flusher, _ := dst.(interface{ Flush() })
	scanner := bufio.NewScanner(src)
	buf := make([]byte, 64*1024)
	scanner.Buffer(buf, 1024*1024)

	writeEvent := func(eventName string, payload interface{}) {
		b, _ := json.Marshal(payload)
		_, _ = fmt.Fprintf(dst, "event: %s\ndata: %s\n\n", eventName, b)
		if flusher != nil {
			flusher.Flush()
		}
	}

	firstTextSent := false
	toolIndex := -1
	started := false
	msgID := "msg_yamb_" + randomHex(12)

	ensureStarted := func() {
		if started {
			return
		}
		started = true
		writeEvent("message_start", map[string]interface{}{
			"type": "message_start",
			"message": map[string]interface{}{
				"id":            msgID,
				"type":          "message",
				"role":          "assistant",
				"model":         model,
				"content":       []map[string]interface{}{},
				"stop_reason":   nil,
				"stop_sequence": nil,
				"usage": map[string]interface{}{
					"input_tokens":                0,
					"output_tokens":               0,
					"cache_creation_input_tokens": 0,
					"cache_read_input_tokens":     0,
				},
			},
		})
	}

	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		data := strings.TrimPrefix(line, "data: ")
		if data == "[DONE]" {
			break
		}

		var chunk struct {
			Choices []struct {
				Delta struct {
					Role      string `json:"role"`
					Content   string `json:"content"`
					ToolCalls []struct {
						Index    int    `json:"index"`
						ID       string `json:"id"`
						Function struct {
							Name      string `json:"name"`
							Arguments string `json:"arguments"`
						} `json:"function"`
					} `json:"tool_calls"`
				} `json:"delta"`
				FinishReason *string `json:"finish_reason"`
			} `json:"choices"`
			Usage *struct {
				PromptTokens     int `json:"prompt_tokens"`
				CompletionTokens int `json:"completion_tokens"`
			} `json:"usage"`
		}
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			continue
		}

		if chunk.Usage != nil {
			promptTokens = chunk.Usage.PromptTokens
			completionTokens = chunk.Usage.CompletionTokens
		}

		for _, choice := range chunk.Choices {
			if choice.Delta.Role == "assistant" && !started {
				ensureStarted()
			}
			if choice.Delta.Content != "" {
				ensureStarted()
				if !firstTextSent {
					firstTextSent = true
					writeEvent("content_block_start", map[string]interface{}{
						"type":          "content_block_start",
						"index":         0,
						"content_block": map[string]interface{}{"type": "text", "text": ""},
					})
				}
				writeEvent("content_block_delta", map[string]interface{}{
					"type":  "content_block_delta",
					"index": 0,
					"delta": map[string]interface{}{"type": "text_delta", "text": choice.Delta.Content},
				})
			}
			for _, tc := range choice.Delta.ToolCalls {
				ensureStarted()
				if tc.ID != "" {
					// close any open text block
					if firstTextSent {
						writeEvent("content_block_stop", map[string]interface{}{
							"type":  "content_block_stop",
							"index": 0,
						})
						firstTextSent = false
					}
					toolIndex++
					writeEvent("content_block_start", map[string]interface{}{
						"type":  "content_block_start",
						"index": toolIndex + 1,
						"content_block": map[string]interface{}{
							"type": "tool_use",
							"id":   tc.ID,
							"name": tc.Function.Name,
						},
					})
				}
				if tc.Function.Arguments != "" {
					writeEvent("content_block_delta", map[string]interface{}{
						"type":  "content_block_delta",
						"index": toolIndex + 1,
						"delta": map[string]interface{}{
							"type":         "input_json_delta",
							"partial_json": tc.Function.Arguments,
						},
					})
				}
			}
			if choice.FinishReason != nil && *choice.FinishReason != "" {
				ensureStarted()
				stopReason := finishReasonToAnthropic(*choice.FinishReason)
				if firstTextSent {
					writeEvent("content_block_stop", map[string]interface{}{
						"type":  "content_block_stop",
						"index": 0,
					})
					firstTextSent = false
				}
				if toolIndex >= 0 {
					writeEvent("content_block_stop", map[string]interface{}{
						"type":  "content_block_stop",
						"index": toolIndex + 1,
					})
				}
				writeEvent("message_delta", map[string]interface{}{
					"type":  "message_delta",
					"delta": map[string]interface{}{"stop_reason": stopReason, "stop_sequence": nil},
					"usage": map[string]interface{}{"output_tokens": completionTokens},
				})
			}
		}
	}

	if started {
		writeEvent("message_stop", map[string]interface{}{"type": "message_stop"})
	}
	return promptTokens, completionTokens
}

func finishReasonToAnthropic(reason string) string {
	switch reason {
	case "length":
		return "max_tokens"
	case "tool_calls", "function_call":
		return "tool_use"
	default:
		return "end_turn"
	}
}

// ---------------- non-streaming JSON conversion ----------------

// AnthropicToOpenAIResponse converts an Anthropic /v1/messages JSON response
// into an OpenAI chat.completion JSON response.
func AnthropicToOpenAIResponse(body []byte, model string) ([]byte, error) {
	var ar struct {
		ID      string `json:"id"`
		Model   string `json:"model"`
		Role    string `json:"role"`
		Content []struct {
			Type  string          `json:"type"`
			Text  string          `json:"text"`
			ID    string          `json:"id"`
			Name  string          `json:"name"`
			Input json.RawMessage `json:"input"`
		} `json:"content"`
		StopReason string `json:"stop_reason"`
		Usage      struct {
			InputTokens  int `json:"input_tokens"`
			OutputTokens int `json:"output_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(body, &ar); err != nil {
		return nil, fmt.Errorf("anthropic response: %w", err)
	}

	var textParts []string
	var toolCalls []map[string]interface{}
	for _, b := range ar.Content {
		switch b.Type {
		case "text":
			textParts = append(textParts, b.Text)
		case "tool_use":
			toolCalls = append(toolCalls, map[string]interface{}{
				"id":   b.ID,
				"type": "function",
				"function": map[string]interface{}{
					"name":      b.Name,
					"arguments": string(b.Input),
				},
			})
		}
	}

	content := strings.Join(textParts, "\n")
	if content == "" && len(toolCalls) == 0 {
		content = ""
	}

	respModel := ar.Model
	if respModel == "" {
		respModel = model
	}

	resp := map[string]interface{}{
		"id":      "chatcmpl-" + ar.ID,
		"object":  "chat.completion",
		"created": 0,
		"model":   respModel,
		"choices": []map[string]interface{}{{
			"index":         0,
			"message":       map[string]interface{}{"role": "assistant", "content": content},
			"finish_reason": stopReasonToOpenAI(ar.StopReason),
		}},
		"usage": map[string]interface{}{
			"prompt_tokens":     ar.Usage.InputTokens,
			"completion_tokens": ar.Usage.OutputTokens,
			"total_tokens":      ar.Usage.InputTokens + ar.Usage.OutputTokens,
		},
	}
	if len(toolCalls) > 0 {
		resp["choices"].([]map[string]interface{})[0]["message"].(map[string]interface{})["tool_calls"] = toolCalls
	}
	return json.Marshal(resp)
}

// OpenAIToAnthropicResponse converts an OpenAI chat.completion JSON response
// into an Anthropic /v1/messages JSON response.
func OpenAIToAnthropicResponse(body []byte, model string) ([]byte, error) {
	var or struct {
		ID      string `json:"id"`
		Model   string `json:"model"`
		Choices []struct {
			Message struct {
				Role      string `json:"role"`
				Content   string `json:"content"`
				ToolCalls []struct {
					ID       string `json:"id"`
					Function struct {
						Name      string `json:"name"`
						Arguments string `json:"arguments"`
					} `json:"function"`
				} `json:"tool_calls"`
			} `json:"message"`
			FinishReason string `json:"finish_reason"`
		} `json:"choices"`
		Usage struct {
			PromptTokens     int `json:"prompt_tokens"`
			CompletionTokens int `json:"completion_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(body, &or); err != nil {
		return nil, fmt.Errorf("openai response: %w", err)
	}

	var content []map[string]interface{}
	stopReason := "end_turn"
	if len(or.Choices) > 0 {
		msg := or.Choices[0].Message
		if msg.Content != "" {
			content = append(content, map[string]interface{}{"type": "text", "text": msg.Content})
		}
		for _, tc := range msg.ToolCalls {
			content = append(content, map[string]interface{}{
				"type":  "tool_use",
				"id":    tc.ID,
				"name":  tc.Function.Name,
				"input": json.RawMessage(orZero(tc.Function.Arguments)),
			})
		}
		stopReason = finishReasonToAnthropic(or.Choices[0].FinishReason)
	}
	if content == nil {
		content = []map[string]interface{}{}
	}

	respModel := or.Model
	if respModel == "" {
		respModel = model
	}

	resp := map[string]interface{}{
		"id":            strings.TrimPrefix(or.ID, "chatcmpl-"),
		"type":          "message",
		"role":          "assistant",
		"model":         respModel,
		"content":       content,
		"stop_reason":   stopReason,
		"stop_sequence": nil,
		"usage": map[string]interface{}{
			"input_tokens":                or.Usage.PromptTokens,
			"output_tokens":               or.Usage.CompletionTokens,
			"cache_creation_input_tokens": 0,
			"cache_read_input_tokens":     0,
		},
	}
	return json.Marshal(resp)
}

func orZero(s string) string {
	if strings.TrimSpace(s) == "" {
		return "{}"
	}
	return s
}

// CountTokensEstimate gives a rough token count for an Anthropic request body:
// chars/4 heuristic, accurate enough for client pre-flight checks.
func CountTokensEstimate(body []byte) int {
	var req struct {
		Messages []struct {
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
		System json.RawMessage `json:"system"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		return len(body) / 4
	}
	total := plainText(req.System)
	for _, m := range req.Messages {
		total += plainText(m.Content)
	}
	return len([]byte(total)) / 4
}

// ValidateJSON reports whether body parses as a JSON object.
func ValidateJSON(body []byte) bool {
	var obj map[string]interface{}
	return json.Unmarshal(body, &obj) == nil && obj != nil
}

func randomHex(n int) string {
	b := make([]byte, n/2)
	_, _ = crand.Read(b)
	return hex.EncodeToString(b)
}
