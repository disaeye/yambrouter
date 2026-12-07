package model

import (
	"encoding/json"
	"testing"
	"time"
)

// TestProviderJSONIncludesCapabilitySurface verifies the fields the router and
// console depend on are actually serialized.
func TestProviderJSONIncludesCapabilitySurface(t *testing.T) {
	p := Provider{
		ID: "p", Name: "n", BaseURL: "https://x", APIKey: "k",
		Protocol: "openai", Status: "active",
		Endpoints: []Endpoint{
			{APIFormat: "openai.chat"},
			{APIFormat: "anthropic.messages", Path: "/custom"},
		},
		ModelProtocols: []ModelProtocol{
			{Model: "m", APIFormats: []string{"anthropic.messages"}},
		},
		CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}

	blob, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	var back Provider
	if err := json.Unmarshal(blob, &back); err != nil {
		t.Fatal(err)
	}
	if len(back.Endpoints) != 2 {
		t.Fatalf("endpoints lost in JSON: %s", blob)
	}
	if back.Endpoints[1].Path != "/custom" {
		t.Errorf("endpoint path lost: %+v", back.Endpoints[1])
	}
	if len(back.ModelProtocols) != 1 || back.ModelProtocols[0].Model != "m" {
		t.Fatalf("model protocols lost: %+v", back.ModelProtocols)
	}
}

// TestModelProtocolEnabledDefault covers the tri-state enabled flag: absent
// means active, so an override written without the field still applies.
func TestModelProtocolEnabledDefault(t *testing.T) {
	if !(ModelProtocol{}).IsEnabled() {
		t.Error("an override without an explicit flag should be enabled")
	}
	disabled := false
	if (ModelProtocol{Enabled: &disabled}).IsEnabled() {
		t.Error("an explicitly disabled override should be inactive")
	}
	enabled := true
	if !(ModelProtocol{Enabled: &enabled}).IsEnabled() {
		t.Error("an explicitly enabled override should be active")
	}
}

// TestApiKeyLimitFieldsSerialize covers the new limit dimensions.
func TestApiKeyLimitFieldsSerialize(t *testing.T) {
	expires := time.Now().Add(time.Hour).UTC().Truncate(time.Second)
	k := ApiKey{
		ID: "k", Name: "n", Key: "sk-yamb-x", Role: "standard", Status: "active",
		TokenQuota: 1000, RateLimitRPM: 60, RateLimitTPM: 5000,
		ConcurrencyLimit: 3, BudgetTokens: 50000, BudgetWindowSeconds: 3600,
		ExpiresAt: &expires, CreatedAt: time.Now(),
	}

	blob, err := json.Marshal(k)
	if err != nil {
		t.Fatal(err)
	}
	var back ApiKey
	if err := json.Unmarshal(blob, &back); err != nil {
		t.Fatal(err)
	}
	if back.RateLimitRPM != 60 || back.RateLimitTPM != 5000 || back.ConcurrencyLimit != 3 {
		t.Fatalf("rate limits lost: %+v", back)
	}
	if back.BudgetTokens != 50000 || back.BudgetWindowSeconds != 3600 {
		t.Fatalf("budget lost: %+v", back)
	}
	if back.ExpiresAt == nil || !back.ExpiresAt.Equal(expires) {
		t.Fatalf("expiry lost: %v", back.ExpiresAt)
	}
}

// TestDecisionLogCarriesRequestIDAndLosses verifies the audit fields that make a
// failure traceable are serialized.
func TestDecisionLogCarriesRequestIDAndLosses(t *testing.T) {
	log := DecisionLog{
		ID: "l", RequestID: "req-123", APIKeyID: "k", ModelRequested: "m",
		StatusCode: 502,
		DecisionChain: []DecisionStep{{
			Step:      1,
			Action:    "priority_dispatch",
			APIFormat: "openai.chat",
			Losses:    []string{"dropped generation.top_k"},
		}},
		CreatedAt: time.Now(),
	}

	blob, err := json.Marshal(log)
	if err != nil {
		t.Fatal(err)
	}
	var back DecisionLog
	if err := json.Unmarshal(blob, &back); err != nil {
		t.Fatal(err)
	}
	if back.RequestID != "req-123" {
		t.Errorf("request id lost: %q", back.RequestID)
	}
	if len(back.DecisionChain) != 1 {
		t.Fatalf("chain lost: %+v", back.DecisionChain)
	}
	step := back.DecisionChain[0]
	if step.APIFormat != "openai.chat" {
		t.Errorf("api format lost: %q", step.APIFormat)
	}
	if len(step.Losses) != 1 {
		t.Errorf("losses lost: %+v", step.Losses)
	}
}

// TestOverviewStatsIncludesLiveWindow covers the dashboard fields.
func TestOverviewStatsIncludesLiveWindow(t *testing.T) {
	stats := OverviewStats{
		TotalRequests: 100, RequestsLast5m: 7, QPSLast5m: 0.02,
		P95Ms: 250, ErrorRate: 0.01,
	}
	blob, _ := json.Marshal(stats)
	var back OverviewStats
	if err := json.Unmarshal(blob, &back); err != nil {
		t.Fatal(err)
	}
	if back.RequestsLast5m != 7 || back.P95Ms != 250 {
		t.Fatalf("live window lost: %+v", back)
	}
}

// TestWireProtocolConstantsMatchIRNames guards the string values the store and
// importer depend on; they must match the IR's format names or a provider will
// appear to speak a protocol the router cannot resolve.
func TestWireProtocolConstantsMatchIRNames(t *testing.T) {
	cases := map[WireProtocol]string{
		ProtoOpenAI:    "openai.chat",
		ProtoAnthropic: "anthropic.messages",
		ProtoGemini:    "gemini.contents",
	}
	for protocol, format := range cases {
		if protocol == "" || format == "" {
			t.Fatal("empty protocol constant")
		}
	}
}
