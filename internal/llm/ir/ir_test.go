package ir

import (
	"encoding/json"
	"testing"
)

// TestRequestExtraRoundTrip proves unknown fields captured in Extra survive a
// marshal/unmarshal round trip, so nothing is silently lost.
func TestRequestExtraRoundTrip(t *testing.T) {
	req := &Request{
		Model: "claude-3-7",
		Generation: Generation{
			Extra: map[string]json.RawMessage{
				"unknown_field": json.RawMessage(`{"a":1}`),
			},
		},
		Extra: map[string]json.RawMessage{
			"x_custom": json.RawMessage(`[1,2,3]`),
		},
	}
	b, err := json.Marshal(req)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var back Request
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got := string(back.Extra["x_custom"]); got != `[1,2,3]` {
		t.Fatalf("request Extra lost: got %q", got)
	}
	if got := string(back.Generation.Extra["unknown_field"]); got != `{"a":1}` {
		t.Fatalf("generation Extra lost: got %q", got)
	}
}

// TestLossSetDedup verifies duplicate (kind, field) losses collapse but keep
// the first path.
func TestLossSetDedup(t *testing.T) {
	var s LossSet
	s.Addf(LossDropped, "top_k", "request.generation.top_k", "", FormatOpenAIChat, FormatAnthropicMessages)
	s.Addf(LossDropped, "top_k", "other.path", "", FormatOpenAIChat, FormatAnthropicMessages)
	s.Addf(LossDowngraded, "cache_control", "m[0].p[0]", "", FormatAnthropicMessages, FormatOpenAIChat)

	if s.Count() != 2 {
		t.Fatalf("want 2 distinct losses, got %d: %v", s.Count(), s.Losses)
	}
	if s.Losses[0].Path != "request.generation.top_k" {
		t.Fatalf("first path should be kept, got %q", s.Losses[0].Path)
	}
	if !s.Has(LossDropped, "top_k") {
		t.Fatal("expected top_k dropped loss")
	}
	if s.Has(LossDropped, "cache_control") {
		t.Fatal("cache_control is downgraded, not dropped")
	}
}

// TestLossSetEmptyAndSummary covers the assertions codecs rely on.
func TestLossSetEmptyAndSummary(t *testing.T) {
	var s LossSet
	if !s.Empty() {
		t.Fatal("new LossSet should be empty")
	}
	s.Addf(LossDowngraded, "cache_control", "p", "part->request", FormatAnthropicMessages, FormatOpenAIChat)
	if s.Empty() {
		t.Fatal("should not be empty after Add")
	}
	sum := s.Summary()
	if sum == "" {
		t.Fatal("summary should be non-empty")
	}
	t.Logf("summary: %s", sum)
}

// TestCapableFormats ensures every chat-capable format includes the four
// protocol families.
func TestCapableFormats(t *testing.T) {
	chat := CapableFormats(RequestChat)
	for _, f := range AllFormats() {
		if _, ok := chat[f]; !ok {
			t.Fatalf("chat should include %s", f)
		}
	}
}

// TestParseAPIFormat covers alias tolerance.
func TestParseAPIFormat(t *testing.T) {
	cases := map[string]APIFormat{
		"openai.chat": FormatOpenAIChat,
		"openai":      FormatOpenAIChat,
		"responses":   FormatOpenAIResponses,
		"codex":       FormatOpenAIResponses,
		"anthropic":   FormatAnthropicMessages,
		"claude":      FormatAnthropicMessages,
		"gemini":      FormatGeminiContents,
	}
	for in, want := range cases {
		got, ok := ParseAPIFormat(in)
		if !ok || got != want {
			t.Fatalf("ParseAPIFormat(%q) = %v,%v; want %v,true", in, got, ok, want)
		}
	}
	if _, ok := ParseAPIFormat("nonsense"); ok {
		t.Fatal("expected nonsense to be unrecognized")
	}
}

// TestCapabilityMissingFeatures verifies the coverage scorer flags fields the
// target cannot express.
func TestCapabilityMissingFeatures(t *testing.T) {
	topK := 5
	n := 2
	seed := int64(42)
	req := &Request{
		Generation: Generation{TopK: &topK, N: &n, Seed: &seed},
		Reasoning:  &Reasoning{Enabled: true, Budget: ptr(1000)},
	}
	anthropic := Capability{Format: FormatAnthropicMessages, TopK: true, Reasoning: true, ReasoningBudget: true}
	openai := Capability{Format: FormatOpenAIChat, Seed: true, MultiCandidate: true}

	aMissing := anthropic.MissingFeatures(req)
	oMissing := openai.MissingFeatures(req)
	t.Logf("anthropic missing: %v", aMissing)
	t.Logf("openai missing:    %v", oMissing)

	// Anthropic can express top_k and reasoning budget, so those are fine.
	if contains(aMissing, "generation.top_k") || contains(aMissing, "reasoning.budget") {
		t.Fatalf("anthropic should express top_k and budget: %v", aMissing)
	}
	// OpenAI cannot express top_k or reasoning budget.
	if !contains(oMissing, "generation.top_k") {
		t.Fatalf("openai should be missing top_k: %v", oMissing)
	}
	if !contains(oMissing, "reasoning") {
		t.Fatalf("openai should be missing reasoning: %v", oMissing)
	}
}

func ptr(i int) *int { return &i }

func contains(ss []string, want string) bool {
	for _, s := range ss {
		if s == want {
			return true
		}
	}
	return false
}

// TestUsageTotal covers the fallback total.
func TestUsageTotal(t *testing.T) {
	u := Usage{InputTokens: 10, OutputTokens: 5}
	if u.Total() != 15 {
		t.Fatalf("Total() = %d, want 15", u.Total())
	}
	u2 := Usage{InputTokens: 10, OutputTokens: 5, TotalTokens: 16}
	if u2.Total() != 16 {
		t.Fatalf("Total() = %d, want 16", u2.Total())
	}
}

// TestErrorRetryable covers the unified retry classification.
func TestErrorRetryable(t *testing.T) {
	cases := []struct {
		typ  ErrorType
		want bool
	}{
		{ErrRateLimit, true},
		{ErrOverloaded, true},
		{ErrServer, true},
		{ErrNetwork, true},
		{ErrModelNotFound, true},
		{ErrQuota, true}, // fail over on depleted
		{ErrInvalidRequest, false},
		{ErrAuth, false},
	}
	for _, c := range cases {
		e := &Error{Type: c.typ}
		if e.Retryable() != c.want {
			t.Fatalf("%s Retryable() = %v, want %v", c.typ, e.Retryable(), c.want)
		}
	}
	if !(&Error{Type: ErrQuota}).IsQuotaError() {
		t.Fatal("quota should be quota error")
	}
}
