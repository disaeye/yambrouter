package pricing

import (
	"os"
	"path/filepath"
	"testing"
)

// TestMediaTablePricesPerItem 验证按件计价。
func TestMediaTablePricesPerItem(t *testing.T) {
	table := NewMediaTable()
	table.Set("image", "seedream-4.0", MediaRates{PerItem: 0.04})
	table.Set("video", "kling-v2", MediaRates{PerItem: 0.5, PerSecond: 0.1})

	image := table.Compute("image", "seedream-4.0", 2, 0, 0)
	if !image.Known {
		t.Fatal("the image price is not known")
	}
	if image.Total != 0.08 {
		t.Errorf("image total = %v, want 0.08", image.Total)
	}
	if image.Items != 2 {
		t.Errorf("items = %v", image.Items)
	}

	video := table.Compute("video", "kling-v2", 1, 10, 0)
	if !video.Known {
		t.Fatal("the video price is not known")
	}
	if video.Total != 1.5 {
		t.Errorf("video total = %v, want 1.5", video.Total)
	}
}

// TestMediaTableUnknownPriceIsNotFree 验证未知价格不被当作免费。
func TestMediaTableUnknownPriceIsNotFree(t *testing.T) {
	table := NewMediaTable()
	cost := table.Compute("image", "unknown-model", 1, 0, 0)
	if cost.Known {
		t.Error("an unpriced generation must not report a known cost")
	}
	if cost.Total != 0 {
		t.Errorf("total = %v, want 0", cost.Total)
	}
}

// TestMediaTableWildcardAndExact 验证精确条目优先于通配条目。
func TestMediaTableWildcardAndExact(t *testing.T) {
	table := NewMediaTable()
	table.Set("image", "seedream-*", MediaRates{PerItem: 0.10})
	table.Set("image", "seedream-4.0", MediaRates{PerItem: 0.04})

	exact := table.Compute("image", "seedream-4.0", 1, 0, 0)
	if exact.Total != 0.04 {
		t.Errorf("exact price = %v, want 0.04", exact.Total)
	}
	if exact.PricedAs != "seedream-4.0" {
		t.Errorf("priced as = %q", exact.PricedAs)
	}
	wildcard := table.Compute("image", "seedream-3.5", 1, 0, 0)
	if wildcard.Total != 0.10 {
		t.Errorf("wildcard price = %v, want 0.10", wildcard.Total)
	}
	if wildcard.PricedAs != "seedream-*" {
		t.Errorf("priced as = %q", wildcard.PricedAs)
	}
}

// TestMediaTableKindSeparation 验证图片与视频价格互不干扰。
func TestMediaTableKindSeparation(t *testing.T) {
	table := NewMediaTable()
	table.Set("image", "shared-model", MediaRates{PerItem: 0.04})
	table.Set("video", "shared-model", MediaRates{PerItem: 0.50})

	image := table.Compute("image", "shared-model", 1, 0, 0)
	video := table.Compute("video", "shared-model", 1, 0, 0)
	if image.Total != 0.04 {
		t.Errorf("image = %v, want 0.04", image.Total)
	}
	if video.Total != 0.50 {
		t.Errorf("video = %v, want 0.5", video.Total)
	}
}

// TestMediaTableFileRoundTrip 验证价格表可以落盘再读回。
func TestMediaTableFileRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "media-prices.json")
	blob := `{
		"currency": "USD",
		"entries": [
			{"kind": "image", "model": "seedream-4.0", "rates": {"per_item": 0.04}},
			{"kind": "video", "model": "kling-*", "rates": {"per_item": 0.5, "per_second": 0.1}}
		]
	}`
	if err := os.WriteFile(path, []byte(blob), 0o644); err != nil {
		t.Fatal(err)
	}
	table := NewMediaTable()
	if err := table.LoadFile(path); err != nil {
		t.Fatalf("load: %v", err)
	}
	if table.Currency() != "USD" {
		t.Errorf("currency = %q", table.Currency())
	}
	cost := table.Compute("image", "seedream-4.0", 1, 0, 0)
	if !cost.Known || cost.Total != 0.04 {
		t.Errorf("image cost = %+v", cost)
	}
	video := table.Compute("video", "kling-v2", 1, 10, 0)
	if !video.Known || video.Total != 1.5 {
		t.Errorf("video cost = %+v", video)
	}
}

// TestMediaTableDelete 验证价格条目可以删除。
func TestMediaTableDelete(t *testing.T) {
	table := NewMediaTable()
	table.Set("image", "seedream-4.0", MediaRates{PerItem: 0.04})
	if err := table.Delete("image", "seedream-4.0"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, ok := table.Rates("image", "seedream-4.0"); ok {
		t.Error("the deleted entry is still resolvable")
	}
	if err := table.Delete("image", "missing"); err == nil {
		t.Error("want an error when deleting an unknown entry")
	}
}
