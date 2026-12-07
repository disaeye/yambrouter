package driver

import (
	"testing"
	"time"

	"github.com/yambrouter/yambrouter/internal/model"
)

// TestQuotaModeResolutionOrder 验证额度模式的解析顺序。
//
// 插件声明钉死官方渠道的模式；渠道自己的设置覆盖它，因为同一套自建中转
// 在不同部署上可能按量、可能包月；两者都没有时才按有无余额接口推断。
func TestQuotaModeResolutionOrder(t *testing.T) {
	pinned := Spec{ID: "pinned", DisplayName: "P", Category: CategoryOfficial, QuotaMode: model.QuotaModePlan}
	choice := Spec{ID: "choice", DisplayName: "C", Category: CategorySelfHosted}

	t.Run("插件声明优先", func(t *testing.T) {
		p := &model.Provider{Meta: &model.ProviderMeta{QuotaMode: model.QuotaModePayg}}
		if got := QuotaModeFor(pinned, p); got != model.QuotaModePlan {
			t.Errorf("got %q, want %q", got, model.QuotaModePlan)
		}
	})

	t.Run("渠道设置覆盖未声明的插件", func(t *testing.T) {
		p := &model.Provider{Meta: &model.ProviderMeta{QuotaMode: model.QuotaModePayg}}
		if got := QuotaModeFor(choice, p); got != model.QuotaModePayg {
			t.Errorf("got %q, want %q", got, model.QuotaModePayg)
		}
	})

	t.Run("渠道设置不能推翻插件声明", func(t *testing.T) {
		p := &model.Provider{Meta: &model.ProviderMeta{QuotaMode: model.QuotaModeUnlimited}}
		if got := QuotaModeFor(pinned, p); got != model.QuotaModePlan {
			t.Errorf("got %q, want %q", got, model.QuotaModePlan)
		}
	})

	t.Run("非法渠道设置被忽略", func(t *testing.T) {
		p := &model.Provider{Meta: &model.ProviderMeta{QuotaMode: "nonsense"}}
		if got := QuotaModeFor(choice, p); got != model.QuotaModePayg {
			t.Errorf("got %q, want %q", got, model.QuotaModePayg)
		}
	})

	t.Run("未声明时默认按量计费", func(t *testing.T) {
		// 未声明不等于不限额：默认按量计费保住了「上游报余额耗尽就停止
		// 接触该渠道」这个保护，改为不限额必须是使用者的显式选择。
		s := Spec{ID: "free", DisplayName: "F", Category: CategorySelfHosted}
		if got := QuotaModeFor(s, &model.Provider{}); got != model.QuotaModePayg {
			t.Errorf("got %q, want %q", got, model.QuotaModePayg)
		}
	})

	t.Run("显式不限额被尊重", func(t *testing.T) {
		s := Spec{ID: "free", DisplayName: "F", Category: CategorySelfHosted}
		p := &model.Provider{Meta: &model.ProviderMeta{QuotaMode: model.QuotaModeUnlimited}}
		if got := QuotaModeFor(s, p); got != model.QuotaModeUnlimited {
			t.Errorf("got %q, want %q", got, model.QuotaModeUnlimited)
		}
	})
}

// TestBuiltinQuotaModes 验证官方渠道钉死了模式，自建渠道留给使用者选。
func TestBuiltinQuotaModes(t *testing.T) {
	pinned := map[string]model.QuotaMode{
		"deepseek":   model.QuotaModePayg,
		"openrouter": model.QuotaModePayg,
		"glm":        model.QuotaModePlan,
		"minimax":    model.QuotaModePlan,
	}
	for id, want := range pinned {
		spec, ok := SpecFor(id)
		if !ok {
			t.Fatalf("plugin %s is not registered", id)
		}
		if spec.QuotaMode != want {
			t.Errorf("plugin %s has quota mode %q, want %q", id, spec.QuotaMode, want)
		}
	}

	// 自建中转与聚合平台不钉死：同一套软件在不同部署上的计费方式不同。
	for _, id := range []string{"new_api", "cliproxy", "antigravity", "axonhub", "grok2api", "workbuddy", "anyrouter", "opencodego"} {
		spec, ok := SpecFor(id)
		if !ok {
			t.Fatalf("plugin %s is not registered", id)
		}
		if spec.QuotaMode != "" {
			t.Errorf("plugin %s pins quota mode %q; a self-hosted channel leaves the choice to the operator", id, spec.QuotaMode)
		}
	}
}

// TestBlocksNow 验证三种模式在耗尽时的不同处理。
//
// 按量计费一直阻塞到使用者充值；套餐按周期恢复，周期到了自动重新可用；
// 不限量根本不阻塞。
func TestBlocksNow(t *testing.T) {
	now := time.Now()
	past := now.Add(-time.Hour)
	future := now.Add(time.Hour)

	depleted := &model.ProviderQuota{IsDepleted: true}
	planExhausted := &model.ProviderQuota{IsDepleted: true, ResetAt: &past}
	planStillRunning := &model.ProviderQuota{IsDepleted: true, ResetAt: &future}

	if !BlocksNow(depleted, model.QuotaModePayg, now) {
		t.Error("a pay-as-you-go channel must stay blocked while exhausted")
	}
	if !BlocksNow(planStillRunning, model.QuotaModePlan, now) {
		t.Error("a plan must stay blocked until its period rolls over")
	}
	if BlocksNow(planExhausted, model.QuotaModePlan, now) {
		t.Error("a plan whose period has elapsed must become usable again on its own")
	}
	if BlocksNow(depleted, model.QuotaModeUnlimited, now) {
		t.Error("an unlimited channel must never be blocked; the gateway cannot judge its allowance")
	}
	if BlocksNow(nil, model.QuotaModePayg, now) {
		t.Error("a channel without a quota record must not be blocked")
	}
}

// TestRetiresOnQuotaError 验证上游报超额时哪些模式会被移出轮转。
//
// 不限额根本没有额度可耗尽；周期未知的套餐无法判断何时恢复，退下来就再也
// 回不去了，这两种都只能交给熔断器处理。
func TestRetiresOnQuotaError(t *testing.T) {
	now := time.Now()
	past := now.Add(-time.Hour)
	future := now.Add(time.Hour)

	if !RetiresOnQuotaError(model.QuotaModePayg, nil) {
		t.Error("a pay-as-you-go channel must retire when the upstream reports an exhausted balance")
	}
	if RetiresOnQuotaError(model.QuotaModeUnlimited, nil) {
		t.Error("an unlimited channel must never retire on a quota error")
	}
	if RetiresOnQuotaError(model.QuotaModePlan, nil) {
		t.Error("a plan with an unknown period must not retire; the gateway cannot tell when it returns")
	}
	if !RetiresOnQuotaError(model.QuotaModePlan, &model.ProviderQuota{ResetAt: &future}) {
		t.Error("a plan with a known period must retire until that time")
	}
	if RetiresOnQuotaError(model.QuotaModePlan, &model.ProviderQuota{ResetAt: &past}) {
		t.Error("a plan whose period already elapsed must not retire")
	}
}

// TestQuotaModeValidation 验证未知的额度模式被拒绝，而不是静默接受。
func TestQuotaModeValidation(t *testing.T) {
	spec := Spec{
		ID: "bad_mode", DisplayName: "Bad", Category: CategoryGeneric,
		Auth: Auth{Scheme: AuthNone}, QuotaMode: "nonsense",
	}
	if err := spec.Validate(); err == nil {
		t.Error("an unknown quota_mode must be rejected")
	}
	spec.QuotaMode = model.QuotaModePlan
	if err := spec.Validate(); err != nil {
		t.Errorf("a known quota_mode must be accepted: %v", err)
	}
}
