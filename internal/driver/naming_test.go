package driver

import (
	"strings"
	"testing"
)

// 命名规则：内置插件的 ID 与显示名遵循统一形式，新增渠道时照此填写。
//
// 这套规则的意义在于让插件列表一眼可读：ID 说明它是谁，显示名说明它
// 是什么品牌，位置由分类说明。三者各司其职，不需要靠显示名的后缀重复
// 分类信息。

// TestBuiltinIDsFollowTheNamingRule 验证内置插件的 ID 都是小写字母数字加
// 下划线，且下划线只在单词之间出现。
func TestBuiltinIDsFollowTheNamingRule(t *testing.T) {
	for _, spec := range builtinSpecs() {
		if spec.ID == "" {
			t.Fatalf("%s has no id", spec.DisplayName)
		}
		for _, r := range spec.ID {
			if !(r == '_' || (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9')) {
				t.Errorf("driver id %q contains %q: only lowercase letters, digits and '_' are allowed", spec.ID, r)
			}
		}
		if strings.HasPrefix(spec.ID, "_") || strings.HasSuffix(spec.ID, "_") || strings.Contains(spec.ID, "__") {
			t.Errorf("driver id %q must not start, end or repeat '_'", spec.ID)
		}
	}
}

// TestBuiltinDisplayNamesAreBrands 验证内置插件的显示名是品牌名本身。
//
// 判断依据是显示名不以定位后缀结尾。这些后缀表达的是渠道在列表里的位置，
// 而位置已经由分类表达、控制台单独显示了，描述也在 description 字段里。
//
// 品牌名本身带这些词的照原样写：`智谱 GLM` 的品牌就叫智谱 GLM。
func TestBuiltinDisplayNamesAreBrands(t *testing.T) {
	suffixes := []string{
		" 官方", " 官方 API", " 编程中枢", " 反向代理", " 本地代理",
		" 逆向中继", " 编程聚合", " 聚合平台", " 开源中枢", " 官方直连",
	}
	for _, spec := range builtinSpecs() {
		if spec.ID == "generic" {
			continue
		}
		for _, suffix := range suffixes {
			if strings.HasSuffix(spec.DisplayName, suffix) {
				t.Errorf("driver %s display name %q ends with the positioning suffix %q: the display name is the brand alone", spec.ID, spec.DisplayName, strings.TrimSpace(suffix))
			}
		}
	}
}

// TestBuiltinDisplayNamesAreDistinct 验证显示名互不相同。
//
// 插件卡片按显示名排序，显示名重复会让两个不同的渠道看起来一样。
func TestBuiltinDisplayNamesAreDistinct(t *testing.T) {
	seen := map[string]string{}
	for _, spec := range builtinSpecs() {
		if other, exists := seen[spec.DisplayName]; exists {
			t.Errorf("drivers %s and %s share the display name %q", other, spec.ID, spec.DisplayName)
		}
		seen[spec.DisplayName] = spec.ID
	}
}

// TestBuiltinDescriptionsCarryThePositioning 验证每个内置插件都写了说明。
//
// 显示名不再带定位后缀，说明文字就是渠道在列表里的定位描述，所以它不能
// 缺。
func TestBuiltinDescriptionsCarryThePositioning(t *testing.T) {
	for _, spec := range builtinSpecs() {
		if strings.TrimSpace(spec.Description) == "" {
			t.Errorf("driver %s has no description", spec.ID)
		}
	}
}

// TestDriverIDRejectsMalformedNames 验证校验器拒绝不合规的 ID。
func TestDriverIDRejectsMalformedNames(t *testing.T) {
	cases := []struct {
		name string
		id   string
	}{
		{"连字符", "new-api"},
		{"大写字母", "NewAPI"},
		{"句点", "new.api"},
		{"前导下划线", "_newapi"},
		{"结尾下划线", "newapi_"},
		{"重复下划线", "new__api"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			spec := Spec{
				ID:          tc.id,
				DisplayName: "测试",
				Category:    CategoryGeneric,
				Auth:        Auth{Scheme: AuthNone},
			}
			if err := spec.Validate(); err == nil {
				t.Errorf("driver id %q was accepted", tc.id)
			}
		})
	}
}

// TestDriverIDAcceptsTheNamingRule 验证合规的 ID 被接受。
func TestDriverIDAcceptsTheNamingRule(t *testing.T) {
	for _, id := range []string{"generic", "new_api", "one_api", "grok2api", "opencodego"} {
		spec := Spec{
			ID:          id,
			DisplayName: "测试",
			Category:    CategoryGeneric,
			Auth:        Auth{Scheme: AuthNone},
		}
		if err := spec.Validate(); err != nil {
			t.Errorf("driver id %q was rejected: %v", id, err)
		}
	}
}
