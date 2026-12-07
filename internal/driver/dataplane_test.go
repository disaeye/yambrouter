package driver

import (
	"net/http"
	"testing"

	"github.com/yambrouter/yambrouter/internal/model"
)

func TestDriver_CanonicalEndpointAndHeaders(t *testing.T) {
	d := Get(model.DriverGeneric)

	// OpenAI protocol endpoint normalization
	pOpenAI := &model.Provider{
		BaseURL:  "https://api.openai.com/v1",
		Protocol: model.ProtoOpenAI,
		APIKey:   "sk-test",
		Meta: &model.ProviderMeta{
			CustomHeaders: map[string]string{"X-Org-Id": "org-123"},
		},
	}
	url := d.CanonicalEndpoint(pOpenAI, "/v1/chat/completions")
	if url != "https://api.openai.com/v1/chat/completions" {
		t.Fatalf("unexpected canonical url: %s", url)
	}

	headers := http.Header{}
	d.ApplyHeaders(pOpenAI, &headers)
	if headers.Get("Authorization") != "Bearer sk-test" {
		t.Fatalf("expected Bearer sk-test, got %s", headers.Get("Authorization"))
	}
	if headers.Get("X-Org-Id") != "org-123" {
		t.Fatalf("expected custom header preserved")
	}

	// Retry classification
	if !d.ClassifyRetry(429, "") {
		t.Fatal("429 should be retryable")
	}
	if !d.ClassifyRetry(503, "") {
		t.Fatal("503 should be retryable")
	}
	if !d.ClassifyRetry(400, "unknown model 'claude-99'") {
		t.Fatal("unknown model 400 should be retryable")
	}
	if d.ClassifyRetry(400, "invalid json syntax") {
		t.Fatal("syntax error 400 should not be retryable")
	}
}
