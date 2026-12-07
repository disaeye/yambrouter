package router

import (
	"testing"
	"time"

	"github.com/yambrouter/yambrouter/internal/db"
	"github.com/yambrouter/yambrouter/internal/model"
	"github.com/yambrouter/yambrouter/internal/resilience"
	"github.com/yambrouter/yambrouter/internal/session"
)

func TestMatchPattern(t *testing.T) {
	tests := []struct {
		pattern string
		model   string
		want    bool
	}{
		{"", "claude-3-7-sonnet", true},
		{"*", "anything", true},
		{"^claude-3-.*", "claude-3-7-sonnet", true},
		{"^claude-3-.*", "gpt-4o", false},
		{"claude-*", "claude-3-opus", true},
		{"glob:claude-*", "claude-3-opus", true},
		{"glob:claude-*", "gpt-4o", false},
		{"regex:^claude-[0-9].*", "claude-3-7-sonnet", true},
		{"regex:^claude-[0-9].*", "claude-opus", false},
		{"gpt-4o", "gpt-4o", true},
		{"gpt-4o", "gpt-4", false},
	}

	for _, tt := range tests {
		got := matchPattern(tt.pattern, tt.model)
		if got != tt.want {
			t.Errorf("matchPattern(%q, %q) = %v; want %v", tt.pattern, tt.model, got, tt.want)
		}
	}
}

func TestProviderSupportsModel(t *testing.T) {
	tests := []struct {
		supported string
		target    string
		want      bool
	}{
		{"", "claude-3-sonnet", true},
		{"*", "any-model", true},
		{"gpt-4o, gpt-4o-mini", "gpt-4o", true},
		{"gpt-4o, gpt-4o-mini", "claude-3-sonnet", false},
		{"claude-3-5-sonnet", "CLAUDE-3-5-SONNET", true},
	}

	for _, tt := range tests {
		p := model.Provider{ModelsSupported: tt.supported}
		got := providerSupportsModel(p, tt.target)
		if got != tt.want {
			t.Errorf("providerSupportsModel(%q, %q) = %v; want %v", tt.supported, tt.target, got, tt.want)
		}
	}
}

func TestOrderCandidatesByWeight(t *testing.T) {
	p1 := model.Provider{ID: "p1", Priority: 1, Weight: 10}
	p2 := model.Provider{ID: "p2", Priority: 2, Weight: 10}
	p3 := model.Provider{ID: "p3", Priority: 1, Weight: 90}

	ordered := orderCandidatesByWeight([]model.Provider{p2, p1, p3})
	if len(ordered) != 3 {
		t.Fatalf("expected 3 candidates, got %d", len(ordered))
	}
	// Priority 1 must come before Priority 2
	if ordered[2].Priority != 2 {
		t.Errorf("expected last item to be priority 2, got priority %d", ordered[2].Priority)
	}
	if ordered[0].Priority != 1 || ordered[1].Priority != 1 {
		t.Errorf("expected first two items to be priority 1")
	}
}

func TestResolveProviderModel(t *testing.T) {
	p := model.Provider{Meta: &model.ProviderMeta{ModelRedirects: map[string]string{
		"claude-3-7-sonnet": "vendor-claude-sonnet",
	}}}
	if got := ResolveProviderModel(p, "CLAUDE-3-7-SONNET"); got != "vendor-claude-sonnet" {
		t.Fatalf("redirect = %q, want vendor-claude-sonnet", got)
	}
	if got := ResolveProviderModel(p, "gpt-4o"); got != "gpt-4o" {
		t.Fatalf("unmapped model changed to %q", got)
	}
}

func TestResolveSkipsDisabledSessionReuse(t *testing.T) {
	store, err := db.NewStore(":memory:")
	if err != nil {
		t.Fatalf("store: %v", err)
	}
	defer store.Close()
	sessions := session.NewStore(time.Minute)
	cb := resilience.NewCircuitBreaker(3, time.Second)
	dispatcher := NewDispatcher(store, sessions, cb)
	p := model.Provider{ID: "p1", Name: "P1", Status: "active", ModelsSupported: "*", Meta: &model.ProviderMeta{DisableSessionReuse: true}}
	if err := store.UpsertProvider(&p); err != nil {
		t.Fatalf("provider: %v", err)
	}
	sessions.Bind("session-1", "p1", "m")
	resolution, err := dispatcher.Resolve("session-1", "m")
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if resolution.FromSessionAffinity {
		t.Fatal("disabled provider session reuse was applied")
	}
	if _, found := sessions.Get("session-1"); found {
		t.Fatal("disabled session binding was not removed")
	}
}
