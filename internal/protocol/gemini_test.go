package protocol

import (
	"encoding/json"
	"testing"
)

func TestGeminiConversion(t *testing.T) {
	// OpenAI to Gemini
	openAIRef := OpenAIChatRequest{
		Model: "gpt-4o",
		Messages: []OpenAIChatMessage{
			{Role: "system", Content: json.RawMessage(`"You are a helpful assistant"`)},
			{Role: "user", Content: json.RawMessage(`"Hello"`)},
		},
	}
	geminiReq, err := OpenAIChatToGemini(&openAIRef)
	if err != nil {
		t.Fatalf("OpenAIChatToGemini: %v", err)
	}
	if geminiReq.SystemInstruction == nil || len(geminiReq.SystemInstruction.Parts) == 0 {
		t.Fatalf("expected system instruction in gemini request")
	}
	if len(geminiReq.Contents) != 1 || geminiReq.Contents[0].Role != "user" {
		t.Fatalf("expected 1 user message in gemini contents, got %d", len(geminiReq.Contents))
	}

	// Gemini Response to OpenAI
	geminiResp := &GeminiGenerateContentResponse{
		Candidates: []GeminiCandidate{
			{
				Content: GeminiContent{
					Role:  "model",
					Parts: []GeminiContentPart{{Text: "Hi there!"}},
				},
				FinishReason: "STOP",
			},
		},
		UsageMetadata: &GeminiUsageMetadata{
			PromptTokenCount:     5,
			CandidatesTokenCount: 10,
			TotalTokenCount:      15,
		},
	}
	openAIBytes, pt, ct := GeminiResponseToOpenAIChat(geminiResp, "gemini-2.5-flash")
	if pt != 5 || ct != 10 {
		t.Fatalf("expected pt=5, ct=10; got %d, %d", pt, ct)
	}
	var resMap map[string]interface{}
	if err := json.Unmarshal(openAIBytes, &resMap); err != nil {
		t.Fatalf("unmarshal mapped openai: %v", err)
	}
}
