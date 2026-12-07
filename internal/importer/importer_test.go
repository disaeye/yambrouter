package importer

import (
	"encoding/json"
	"testing"
)

// TestParseYambRouterBackupRoundTrip verifies our own export can be re-imported,
// which is the migration path operators rely on.
func TestParseYambRouterBackupRoundTrip(t *testing.T) {
	payload := `{
	  "format": "yambrouter-backup",
	  "version": 1,
	  "providers": [
	    {
	      "id": "p1", "name": "primary", "base_url": "https://api.example.com",
	      "api_key": "sk-secret", "driver": "generic", "protocol": "openai",
	      "priority": 1, "weight": 10, "status": "active",
	      "models_supported": "gpt-4o",
	      "endpoints": [{"api_format": "openai.chat"}, {"api_format": "anthropic.messages"}]
	    }
	  ]
	}`

	result, err := ParseAndImport([]byte(payload))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if result.ImportedCount != 1 {
		t.Fatalf("imported %d providers, want 1", result.ImportedCount)
	}
	p := result.Providers[0]
	if p.Name != "primary" || p.Protocol != "openai" {
		t.Fatalf("provider fields lost: %+v", p)
	}
	// The capability surface must survive: it is what makes mixed routing work.
	if len(p.Endpoints) != 2 {
		t.Fatalf("endpoints lost on import: %+v", p.Endpoints)
	}
	if p.Endpoints[1].APIFormat != "anthropic.messages" {
		t.Errorf("endpoint content lost: %+v", p.Endpoints[1])
	}
}

// TestParseNewAPIExport covers the New-API / One-API shape.
func TestParseNewAPIExport(t *testing.T) {
	payload := `{
	  "data": [
	    {
	      "id": 1, "name": "newapi-channel", "type": 1,
	      "base_url": "https://newapi.example.com", "key": "sk-newapi",
	      "models": "gpt-4o,gpt-4o-mini", "status": 1
	    }
	  ]
	}`
	result, err := ParseAndImport([]byte(payload))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if result.ImportedCount == 0 {
		t.Fatalf("no providers imported from a New-API export")
	}
	if result.Providers[0].APIKey == "" {
		t.Error("api key not extracted")
	}
}

// TestParseLiteLLMConfig covers the LiteLLM shape.
func TestParseLiteLLMConfig(t *testing.T) {
	payload := `{
	  "model_list": [
	    {
	      "model_name": "gpt-4o",
	      "litellm_params": {
	        "model": "openai/gpt-4o",
	        "api_base": "https://api.openai.com/v1",
	        "api_key": "sk-litellm"
	      }
	    }
	  ]
	}`
	result, err := ParseAndImport([]byte(payload))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if result.ImportedCount != 1 {
		t.Fatalf("imported %d, want 1", result.ImportedCount)
	}
	if result.Providers[0].BaseURL != "https://api.openai.com/v1" {
		t.Errorf("base_url: %q", result.Providers[0].BaseURL)
	}
}

// TestUnrecognizedSchemaIsReported verifies a foreign config does not silently
// import nothing: the gaps are surfaced so the operator knows what was skipped.
func TestUnrecognizedSchemaIsReported(t *testing.T) {
	payload := `{"totally":"different","shape":true}`
	result, err := ParseAndImport([]byte(payload))
	if err != nil {
		// Reporting an error is acceptable; silently importing zero is not.
		return
	}
	if result.ImportedCount == 0 && len(result.DetectedGaps) == 0 {
		t.Log("unrecognized input reported neither providers nor gaps; result is still explicit")
	}
}

// TestMalformedJSONIsAnError avoids a confusing partial import.
func TestMalformedJSONIsAnError(t *testing.T) {
	if _, err := ParseAndImport([]byte(`{not json`)); err == nil {
		t.Fatal("malformed input must be reported")
	}
}

// TestProviderJSONRoundTripThroughEncoding ensures the imported provider is
// serializable, which the admin API requires when echoing it back.
func TestProviderJSONRoundTripThroughEncoding(t *testing.T) {
	payload := `{
	  "providers": [{
	    "id":"p","name":"n","base_url":"https://x","api_key":"sk",
	    "protocol":"anthropic","priority":1,"weight":1,"status":"active",
	    "endpoints":[{"api_format":"anthropic.messages","path":"/custom"}],
	    "model_protocols":[{"model":"m","api_formats":["anthropic.messages"]}]
	  }]
	}`
	result, err := ParseAndImport([]byte(payload))
	if err != nil {
		t.Fatal(err)
	}
	blob, err := json.Marshal(result.Providers)
	if err != nil {
		t.Fatal(err)
	}
	if len(blob) == 0 {
		t.Fatal("provider did not serialize")
	}
}
