package router

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yambrouter/yambrouter/internal/db"
	"github.com/yambrouter/yambrouter/internal/driver"
	"github.com/yambrouter/yambrouter/internal/model"
	"github.com/yambrouter/yambrouter/internal/resilience"
	"github.com/yambrouter/yambrouter/internal/session"
)

// installKindPlugin registers a channel plugin that declares a generation
// capability, so the router has something to filter on.
func installKindPlugin(t *testing.T, id string, kinds []string) {
	t.Helper()
	spec := driver.Spec{
		ID: id, DisplayName: id, Category: driver.CategorySelfHosted,
		DefaultProtocol: "openai.chat", DefaultEndpoints: []string{"openai.chat"},
		Auth:  driver.Auth{Scheme: driver.AuthBearer},
		Media: driver.MediaSpec{Kinds: kinds},
	}
	if len(kinds) > 0 {
		spec.Media.Image = &driver.MediaImageSpec{Mode: "sync", Path: "/v1/images/generations"}
	}
	dir := t.TempDir()
	blob := mustMarshal(t, spec)
	if err := os.WriteFile(filepath.Join(dir, id+".json"), blob, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, errs := driver.LoadManifests(dir); len(errs) > 0 {
		t.Fatalf("plugin rejected: %v", errs)
	}
	t.Cleanup(func() { driver.Reload("") })
}

// mustMarshal renders a value as JSON.
func mustMarshal(t *testing.T, v any) []byte {
	t.Helper()
	blob, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return blob
}

// newKindDispatcher builds a dispatcher over a store with two channels.
func newKindDispatcher(t *testing.T, store *db.Store) *Dispatcher {
	t.Helper()
	sessions := session.NewStore(time.Minute)
	cb := resilience.NewCircuitBreaker(3, time.Second)
	return NewDispatcher(store, sessions, cb)
}

// TestResolveForKindExcludesChannelsWithoutTheCapability 验证生成请求只到达声明了该能力的渠道。
func TestResolveForKindExcludesChannelsWithoutTheCapability(t *testing.T) {
	installKindPlugin(t, "kind_image", []string{"image"})
	store, err := db.NewStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	capable := &model.Provider{ID: "p-image", Name: "Image", BaseURL: "http://x", Driver: "kind_image", Status: "active", ModelsSupported: "*"}
	plain := &model.Provider{ID: "p-plain", Name: "Plain", BaseURL: "http://y", Driver: "generic", Status: "active", ModelsSupported: "*"}
	if err := store.UpsertProvider(capable); err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertProvider(plain); err != nil {
		t.Fatal(err)
	}

	d := newKindDispatcher(t, store)
	resolution, err := d.ResolveForKind("", "seedream-4.0", StrategyWeight, RequestKindImage)
	if err != nil {
		t.Fatal(err)
	}
	if len(resolution.Candidates) != 1 {
		t.Fatalf("want 1 candidate, got %d", len(resolution.Candidates))
	}
	if resolution.Candidates[0].ID != "p-image" {
		t.Errorf("candidate = %q, want the channel that declares the capability", resolution.Candidates[0].ID)
	}
}

// TestResolveForKindReportsNoCandidateWhenNothingSupportsIt 验证没有渠道支持时返回空候选。
func TestResolveForKindReportsNoCandidateWhenNothingSupportsIt(t *testing.T) {
	store, err := db.NewStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	plain := &model.Provider{ID: "p-plain", Name: "Plain", BaseURL: "http://y", Driver: "generic", Status: "active", ModelsSupported: "*"}
	if err := store.UpsertProvider(plain); err != nil {
		t.Fatal(err)
	}
	d := newKindDispatcher(t, store)
	resolution, err := d.ResolveForKind("", "kling-v2", StrategyWeight, RequestKindVideo)
	if err != nil {
		t.Fatal(err)
	}
	if len(resolution.Candidates) != 0 {
		t.Fatalf("want no candidate, got %d", len(resolution.Candidates))
	}
}

// TestResolveForKindKeepsChatUnaffected 验证对话请求不受生成能力影响。
func TestResolveForKindKeepsChatUnaffected(t *testing.T) {
	store, err := db.NewStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	plain := &model.Provider{ID: "p-plain", Name: "Plain", BaseURL: "http://y", Driver: "generic", Status: "active", ModelsSupported: "*"}
	if err := store.UpsertProvider(plain); err != nil {
		t.Fatal(err)
	}
	d := newKindDispatcher(t, store)
	resolution, err := d.ResolveForKind("", "gpt-4o", StrategyWeight, RequestKindChat)
	if err != nil {
		t.Fatal(err)
	}
	if len(resolution.Candidates) != 1 {
		t.Fatalf("want 1 candidate, got %d", len(resolution.Candidates))
	}
}

// TestResolveForKindAppliesToRuleCandidates 验证路由规则指定的渠道同样受能力约束。
func TestResolveForKindAppliesToRuleCandidates(t *testing.T) {
	installKindPlugin(t, "kind_image", []string{"image"})
	store, err := db.NewStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	plain := &model.Provider{ID: "p-plain", Name: "Plain", BaseURL: "http://y", Driver: "generic", Status: "active", ModelsSupported: "*"}
	if err := store.UpsertProvider(plain); err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertRouteRule(&model.RouteRule{
		ID: "r1", Name: "r", Pattern: "seedream-*", TargetModel: "seedream-4.0",
		TargetProviderIDs: []string{"p-plain"}, SessionSticky: false,
	}); err != nil {
		t.Fatal(err)
	}
	d := newKindDispatcher(t, store)
	resolution, err := d.ResolveForKind("", "seedream-4.0", StrategyWeight, RequestKindImage)
	if err != nil {
		t.Fatal(err)
	}
	for _, candidate := range resolution.Candidates {
		if candidate.ID == "p-plain" {
			t.Error("a rule must not override the capability requirement")
		}
	}
}

// TestMediaKindOfMapsOnlyGenerationKinds 验证只有生成类型需要能力声明。
func TestMediaKindOfMapsOnlyGenerationKinds(t *testing.T) {
	if _, ok := MediaKindOf(RequestKindChat); ok {
		t.Error("a chat request must not require a generation capability")
	}
	if _, ok := MediaKindOf(RequestKindEmbedding); ok {
		t.Error("an embedding request must not require a generation capability")
	}
	kind, ok := MediaKindOf(RequestKindImage)
	if !ok || kind != "image" {
		t.Errorf("image kind = %q ok=%v", kind, ok)
	}
	kind, ok = MediaKindOf(RequestKindVideo)
	if !ok || kind != "video" {
		t.Errorf("video kind = %q ok=%v", kind, ok)
	}
}
