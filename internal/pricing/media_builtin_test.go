package pricing

import "testing"

// TestBuiltinMediaTableHasEntries 验证内置生成价格表不是空的。
//
// 一个空的表让每一次生成都显示「未定价」，等于没有计价功能。
func TestBuiltinMediaTableHasEntries(t *testing.T) {
	table := DefaultMediaTable()
	if table.Len() == 0 {
		t.Fatal("the built-in media price table is empty")
	}
	if table.AsOf() == "" {
		t.Error("the built-in table does not record when it was reviewed")
	}
	if table.Currency() != "USD" {
		t.Errorf("currency = %q", table.Currency())
	}
}

// TestBuiltinMediaTablePricesCommonModels 验证主流模型有真实价格。
func TestBuiltinMediaTablePricesCommonModels(t *testing.T) {
	table := DefaultMediaTable()
	cases := []struct {
		kind    string
		model   string
		items   int
		seconds float64
		want    float64
	}{
		{"image", "seedream-4.0", 1, 0, 0.03},
		{"image", "gpt-image-1", 1, 0, 0.042},
		{"image", "dall-e-3", 2, 0, 0.08},
		{"video", "kling-v2", 1, 10, 0.59},
		{"video", "veo-3", 1, 5, 2.00},
	}
	for _, c := range cases {
		cost := table.Compute(c.kind, c.model, c.items, c.seconds, 0)
		if !cost.Known {
			t.Errorf("%s %s has no price", c.kind, c.model)
			continue
		}
		if diff := cost.Total - c.want; diff > 0.001 || diff < -0.001 {
			t.Errorf("%s %s total = %v, want %v", c.kind, c.model, cost.Total, c.want)
		}
	}
}

// TestBuiltinMediaTableUsesWildcards 验证通配条目覆盖同族模型。
//
// 厂商给模型名加版本后缀，没有通配条目就会让「seedream-4.0-turbo」这类
// 名字变成未定价。
func TestBuiltinMediaTableUsesWildcards(t *testing.T) {
	table := DefaultMediaTable()
	cost := table.Compute("image", "seedream-4.0-turbo", 1, 0, 0)
	if !cost.Known {
		t.Error("the wildcard entry did not cover the versioned model name")
	}
}

// TestBuiltinMediaTableStillReportsUnknown 验证内置表没有覆盖到所有模型。
//
// 未定价必须显式标出来，否则操作者会把免费当成正常。
func TestBuiltinMediaTableStillReportsUnknown(t *testing.T) {
	table := DefaultMediaTable()
	cost := table.Compute("image", "a-model-that-does-not-exist", 1, 0, 0)
	if cost.Known {
		t.Error("an unknown model must not report a known cost")
	}
	if cost.Total != 0 {
		t.Errorf("total = %v, want 0", cost.Total)
	}
}

// TestMediaFileOverridesTheBuiltin 验证价格文件能覆盖内置条目。
//
// 内置价格只是起点，操作者必须能不重新编译就改掉它。
func TestMediaFileOverridesTheBuiltin(t *testing.T) {
	table := DefaultMediaTable()
	before := table.Compute("image", "seedream-4.0", 1, 0, 0)
	if !before.Known {
		t.Fatal("the built-in entry is missing")
	}
	blob := `{"currency":"CNY","entries":[
		{"kind":"image","model":"seedream-4.0","rates":{"per_item":0.2}}
	]}`
	if err := table.LoadJSON([]byte(blob)); err != nil {
		t.Fatal(err)
	}
	after := table.Compute("image", "seedream-4.0", 1, 0, 0)
	if after.Total != 0.2 {
		t.Errorf("total = %v, want 0.2", after.Total)
	}
	if table.Currency() != "CNY" {
		t.Errorf("currency = %q, want CNY", table.Currency())
	}
}
