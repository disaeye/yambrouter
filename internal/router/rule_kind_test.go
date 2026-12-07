package router

import (
	"testing"
	"time"

	"github.com/yambrouter/yambrouter/internal/db"
	"github.com/yambrouter/yambrouter/internal/driver"
	"github.com/yambrouter/yambrouter/internal/model"
	"github.com/yambrouter/yambrouter/internal/resilience"
	"github.com/yambrouter/yambrouter/internal/session"
)

// TestRouteRuleRequestKindsSurviveTheRoundTrip 验证请求类型限定真正落库。
//
// 断言从存储层回读，而不是信任接口响应。
func TestRouteRuleRequestKindsSurviveTheRoundTrip(t *testing.T) {
	store, err := db.NewStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	rule := &model.RouteRule{
		ID: "r1", Name: "仅对话", Pattern: "gpt-4o",
		TargetModel: "deepseek-chat", SessionSticky: false,
		RequestKinds: []string{"chat"},
	}
	if err := store.UpsertRouteRule(rule); err != nil {
		t.Fatal(err)
	}
	rules, err := store.ListRouteRules()
	if err != nil {
		t.Fatal(err)
	}
	if len(rules) != 1 {
		t.Fatalf("want 1 rule, got %d", len(rules))
	}
	if len(rules[0].RequestKinds) != 1 || rules[0].RequestKinds[0] != "chat" {
		t.Errorf("request kinds = %v", rules[0].RequestKinds)
	}
}

// TestRouteRuleWithoutRequestKindsAppliesToEveryKind 验证未限定类型的规则对所有请求类型生效。
//
// 既有规则不能因为新增字段而失效。
func TestRouteRuleWithoutRequestKindsAppliesToEveryKind(t *testing.T) {
	rule := model.RouteRule{Pattern: "gpt-4o"}
	for _, kind := range []string{"chat", "embedding", "image", "video"} {
		if !rule.AppliesToKind(kind) {
			t.Errorf("an unrestricted rule must apply to %q", kind)
		}
	}
}

// TestRouteRuleRequestKindsLimitTheScope 验证限定类型的规则只作用 于指定类型。
func TestRouteRuleRequestKindsLimitTheScope(t *testing.T) {
	rule := model.RouteRule{RequestKinds: []string{"chat", "embedding"}}
	if !rule.AppliesToKind("chat") {
		t.Error("the rule must apply to chat")
	}
	if !rule.AppliesToKind("embedding") {
		t.Error("the rule must apply to embedding")
	}
	if rule.AppliesToKind("image") {
		t.Error("the rule must not apply to image")
	}
	if rule.AppliesToKind("video") {
		t.Error("the rule must not apply to video")
	}
}

// TestGenerationRequestIsNotRewrittenByATextRule 验证文本改写规则不作用 于生成请求。
//
// 这是本次改动要防的实际事故：一条把 gpt-4o 改写成 deepseek-chat 的规则，
// 若作用 于生图请求，生成会被送到一个文本模型上。
func TestGenerationRequestIsNotRewrittenByATextRule(t *testing.T) {
	installKindPlugin(t, "kind_image", []string{"image"})
	store, err := db.NewStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	capable := &model.Provider{ID: "p-image", Name: "Image", BaseURL: "http://x", Driver: "kind_image", Status: "active", ModelsSupported: "*"}
	if err := store.UpsertProvider(capable); err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertRouteRule(&model.RouteRule{
		ID: "r1", Name: "文本改写", Pattern: "gpt-4o",
		TargetModel: "deepseek-chat", SessionSticky: false,
		RequestKinds: []string{"chat"},
	}); err != nil {
		t.Fatal(err)
	}

	d := newKindDispatcher(t, store)

	// 对话请求命中规则，模型被改写。
	chat, err := d.ResolveForKind("", "gpt-4o", StrategyWeight, RequestKindChat)
	if err != nil {
		t.Fatal(err)
	}
	if chat.MatchedRule == nil {
		t.Fatal("the chat request did not match the rule")
	}
	if chat.ModelResolved != "deepseek-chat" {
		t.Errorf("chat model = %q, want the rewritten name", chat.ModelResolved)
	}

	// 生成请求不命中规则，模型保持原样。
	image, err := d.ResolveForKind("", "gpt-4o", StrategyWeight, RequestKindImage)
	if err != nil {
		t.Fatal(err)
	}
	if image.MatchedRule != nil {
		t.Error("a text rewrite rule must not apply to a generation request")
	}
	if image.ModelResolved != "gpt-4o" {
		t.Errorf("image model = %q, want the requested name", image.ModelResolved)
	}
}

// TestUnrestrictedRuleStillAppliesToGenerations 验证未限定类型的规则仍作用 于生成请求。
//
// 这是兼容保证：既有规则的行为不因新增字段而改变。
func TestUnrestrictedRuleStillAppliesToGenerations(t *testing.T) {
	installKindPlugin(t, "kind_image", []string{"image"})
	store, err := db.NewStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	capable := &model.Provider{ID: "p-image", Name: "Image", BaseURL: "http://x", Driver: "kind_image", Status: "active", ModelsSupported: "*"}
	if err := store.UpsertProvider(capable); err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertRouteRule(&model.RouteRule{
		ID: "r1", Name: "通用改写", Pattern: "gpt-4o",
		TargetModel: "seedream-4.0", SessionSticky: false,
	}); err != nil {
		t.Fatal(err)
	}

	d := newKindDispatcher(t, store)
	image, err := d.ResolveForKind("", "gpt-4o", StrategyWeight, RequestKindImage)
	if err != nil {
		t.Fatal(err)
	}
	if image.MatchedRule == nil {
		t.Fatal("an unrestricted rule must still apply to a generation request")
	}
	if image.ModelResolved != "seedream-4.0" {
		t.Errorf("image model = %q", image.ModelResolved)
	}
}

// TestGenerationRuleDoesNotApplyToChat 验证生成专用规则不作用 于对话请求。
func TestGenerationRuleDoesNotApplyToChat(t *testing.T) {
	store, err := db.NewStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	if err := store.UpsertProvider(&model.Provider{
		ID: "p1", Name: "P", BaseURL: "http://x", Driver: "generic",
		Status: "active", ModelsSupported: "*",
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertRouteRule(&model.RouteRule{
		ID: "r1", Name: "仅生成", Pattern: "gpt-4o",
		TargetModel: "seedream-4.0", SessionSticky: false,
		RequestKinds: []string{"image"},
	}); err != nil {
		t.Fatal(err)
	}

	d := newKindDispatcher(t, store)
	chat, err := d.ResolveForKind("", "gpt-4o", StrategyWeight, RequestKindChat)
	if err != nil {
		t.Fatal(err)
	}
	if chat.MatchedRule != nil {
		t.Error("a generation-only rule must not apply to a chat request")
	}
	if chat.ModelResolved != "gpt-4o" {
		t.Errorf("chat model = %q, want the requested name", chat.ModelResolved)
	}
}

// helper: 一个只关心路由的调度器。
func newKindDispatcherWithStore(t *testing.T, store *db.Store) *Dispatcher {
	t.Helper()
	sessions := session.NewStore(time.Minute)
	cb := resilience.NewCircuitBreaker(3, time.Second)
	return NewDispatcher(store, sessions, cb)
}

// 确认 driver 包被引用，避免编译期裁剪。
var _ = driver.BuiltinIDs
