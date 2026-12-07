package driver

import (
	"testing"
)

// TestCategoryAliasesResolveToSelfHosted 验证旧分类名被归一化到自建中转。
//
// 合并分类后，用户磁盘上已有的插件文件可能仍然写着 "opensource" 或
// "proxy"。加载时必须把它们解析成当前分类，否则这些文件会直接加载失败。
func TestCategoryAliasesResolveToSelfHosted(t *testing.T) {
	for _, legacy := range []Category{"opensource", "proxy"} {
		spec := Spec{
			ID:          "legacy_cat",
			DisplayName: "Legacy",
			Category:    legacy,
			Auth:        Auth{Scheme: AuthNone},
		}
		if err := spec.Validate(); err != nil {
			t.Fatalf("category %q was rejected: %v", legacy, err)
		}
		if spec.Category != CategorySelfHosted {
			t.Errorf("category %q resolved to %q, want %q", legacy, spec.Category, CategorySelfHosted)
		}
	}
}

// TestCategoriesAreDistinct 验证当前分类集合里没有重复项。
//
// 合并过一次分类之后，两个名字指向同一个含义的情况最容易复发：校验通过、
// 界面分组却把同一类拆成两组。
func TestCategoriesAreDistinct(t *testing.T) {
	seen := map[Category]bool{}
	for _, c := range ValidCategories {
		if seen[c] {
			t.Errorf("category %q appears twice in ValidCategories", c)
		}
		seen[c] = true
	}
	if len(ValidCategories) != 5 {
		t.Errorf("want 5 categories, got %d", len(ValidCategories))
	}
}

// TestBuiltinPluginsUseCurrentCategories 验证内置插件没有再用旧分类名。
func TestBuiltinPluginsUseCurrentCategories(t *testing.T) {
	for _, spec := range builtinSpecs() {
		if _, ok := categoryAliases[spec.Category]; ok {
			t.Errorf("builtin plugin %s still declares the retired category %q", spec.ID, spec.Category)
		}
		if !containsCategory(spec.Category) {
			t.Errorf("builtin plugin %s declares an unknown category %q", spec.ID, spec.Category)
		}
	}
}

// TestSelfHostedCoversRelayAndProxy 验证自建中转这一类同时容纳了自建中转与本地代理。
//
// 这两类插件在控制台上没有区别可讲：都是使用者自己部署、自己指向上游的软件。
// 分成两组只会让筛选器多出一个意义相近的选项。
func TestSelfHostedCoversRelayAndProxy(t *testing.T) {
	for _, id := range []string{"new_api", "axonhub", "antigravity", "cliproxy", "grok2api", "workbuddy"} {
		spec, ok := SpecFor(id)
		if !ok {
			t.Fatalf("plugin %s is not registered", id)
		}
		if spec.Category != CategorySelfHosted {
			t.Errorf("plugin %s has category %q, want %q", id, spec.Category, CategorySelfHosted)
		}
	}
}
