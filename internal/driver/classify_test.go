package driver

import (
	"testing"

	"github.com/yambrouter/yambrouter/internal/llm/codec"
	"github.com/yambrouter/yambrouter/internal/model"
)

// TestRealWorldErrorClassification pins the classification of the error bodies
// that real providers return. Three of these used to be misclassified, which
// left a request pinned to a depleted channel instead of failing over.
func TestRealWorldErrorClassification(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		want   string // normalized ir.ErrorType
	}{
		{
			name:   "anthropic credit balance too low (400)",
			status: 400,
			body:   `{"type":"error","error":{"type":"invalid_request_error","message":"Your credit balance is too low to access the Anthropic API."}}`,
			want:   "quota",
		},
		{
			name:   "deepseek insufficient balance (402)",
			status: 402,
			body:   `{"error":{"message":"Insufficient Balance","type":"insufficient_quota"}}`,
			want:   "quota",
		},
		{
			name:   "deepseek insufficient balance (400)",
			status: 400,
			body:   `{"error":{"message":"Insufficient Balance","type":"invalid_request_error"}}`,
			want:   "quota",
		},
		{
			name:   "openai billing hard limit (403)",
			status: 403,
			body:   `{"error":{"message":"Your account is not active, please check your billing details.","type":"invalid_request_error","code":"billing_not_active"}}`,
			want:   "quota",
		},
		{
			name:   "openai insufficient_quota (429)",
			status: 429,
			body:   `{"error":{"message":"You exceeded your current quota, please check your plan and billing details.","type":"insufficient_quota","code":"insufficient_quota"}}`,
			want:   "quota",
		},
		{
			name:   "chinese provider balance exhausted",
			status: 400,
			body:   `{"error":{"message":"账户余额不足，请充值"}}`,
			want:   "quota",
		},
		{
			name:   "gemini quota exhausted (429)",
			status: 429,
			body:   `{"error":{"code":429,"message":"Quota exceeded for quota metric 'Generate requests'","status":"RESOURCE_EXHAUSTED"}}`,
			want:   "quota",
		},
		{
			name:   "plain rate limit is not a quota problem",
			status: 429,
			body:   `{"error":{"message":"Rate limit reached for requests","type":"rate_limit_error"}}`,
			want:   "rate_limit",
		},
		{
			name:   "model not found (404)",
			status: 404,
			body:   `{"error":{"message":"The model 'gpt-99' does not exist"}}`,
			want:   "model_not_found",
		},
		{
			name:   "genuine bad request (400)",
			status: 400,
			body:   `{"error":{"message":"messages: at least one message is required"}}`,
			want:   "invalid_request",
		},
		{
			name:   "context too long (400)",
			status: 400,
			body:   `{"error":{"message":"This model's maximum context length is 128000 tokens"}}`,
			want:   "context_length",
		},
		{
			name:   "overloaded (529)",
			status: 529,
			body:   `{"error":{"type":"overloaded_error","message":"Overloaded"}}`,
			want:   "overloaded",
		},
		{
			name:   "server error (500)",
			status: 500,
			body:   `{"error":{"message":"internal error"}}`,
			want:   "server",
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, _ := codec.ClassifyByStatus(c.status, c.body)
			if got != c.want {
				t.Fatalf("got %q, want %q", got, c.want)
			}
		})
	}
}

// TestAllDriversShareClassification verifies every registered driver inherits
// the shared classifier, so a new driver cannot silently regress quota
// detection by omitting an override.
func TestAllDriversShareClassification(t *testing.T) {
	quotaBody := `{"error":{"message":"Your credit balance is too low to access the Anthropic API."}}`
	for _, spec := range ListSpecs() {
		d := Get(spec.ID)
		if d == nil {
			t.Fatalf("driver %s is not registered", spec.ID)
		}
		// A depleted-balance 400 must be retryable for every driver.
		if !d.ClassifyRetry(400, quotaBody) {
			t.Errorf("driver %s does not recognize a depleted balance", spec.ID)
		}
	}
}

// TestClassifyRetryQuotaAcrossStatuses verifies the driver-facing helper agrees
// with the shared classifier for the statuses providers actually use.
func TestClassifyRetryQuotaAcrossStatuses(t *testing.T) {
	d := Get(model.DriverGeneric)
	for _, status := range []int{400, 402, 403, 429} {
		if !d.ClassifyRetry(status, `{"error":{"message":"Insufficient Balance"}}`) {
			t.Errorf("status %d with a balance error should be retryable", status)
		}
	}
}

// TestClassifyRetryDoesNotOverTrigger keeps genuine client errors from fanning
// out across every provider.
func TestClassifyRetryDoesNotOverTrigger(t *testing.T) {
	d := Get(model.DriverGeneric)
	nonRetryable := []struct {
		status int
		body   string
	}{
		{400, `{"error":{"message":"invalid request: messages is required"}}`},
		{400, `{"error":{"message":"unsupported image format"}}`},
		{401, `{"error":{"message":"invalid api key"}}`},
	}
	for _, c := range nonRetryable {
		if d.ClassifyRetry(c.status, c.body) {
			t.Errorf("status %d body %q should not be retryable", c.status, c.body)
		}
	}
}
