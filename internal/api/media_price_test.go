package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/yambrouter/yambrouter/internal/pricing"
)

// TestMediaPriceTableIsExposed 验证生成价格表对操作者可见。
//
// 一个不可见的价格表让「未定价」变成一个无法处理的问题：操作者不知道
// 缺的是哪个条目。
func TestMediaPriceTableIsExposed(t *testing.T) {
	h, store := mgmtHandler(t)
	defer store.Close()
	h.SetMediaPrices(pricing.DefaultMediaTable())

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/media-prices", nil)
	h.GetMediaPrices(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	var payload struct {
		Loaded  bool                          `json:"loaded"`
		Entries int                           `json:"entries"`
		AsOf    string                        `json:"as_of"`
		Models  map[string]pricing.MediaRates `json:"models"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if !payload.Loaded {
		t.Fatal("the built-in generation price table is not loaded")
	}
	if payload.Entries == 0 {
		t.Error("the table has no entries")
	}
	if payload.AsOf == "" {
		t.Error("the table does not report when it was reviewed")
	}
	if len(payload.Models) == 0 {
		t.Error("no entries were returned")
	}
}

// TestMediaPriceCanBeEditedAtRuntime 验证操作者能在控制台改生成价格。
//
// 内置价格只是起点；改价不该要求编辑文件并重启。
func TestMediaPriceCanBeEditedAtRuntime(t *testing.T) {
	h, store := mgmtHandler(t)
	defer store.Close()
	table := pricing.DefaultMediaTable()
	h.SetMediaPrices(table)

	rec := httptest.NewRecorder()
	body := `{"kind":"image","model":"my-image-model","rates":{"per_item":0.25}}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/media-prices", bytes.NewReader([]byte(body)))
	h.UpsertMediaPrice(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}

	cost := table.Compute("image", "my-image-model", 1, 0, 0)
	if !cost.Known {
		t.Fatal("the price was not applied")
	}
	if cost.Total != 0.25 {
		t.Errorf("total = %v, want 0.25", cost.Total)
	}
}

// TestMediaPriceRejectsAnEmptyRate 验证零价格被拒绝。
//
// 零价格会让生成看起来免费，而免费不是操作者想要的结果。
func TestMediaPriceRejectsAnEmptyRate(t *testing.T) {
	h, store := mgmtHandler(t)
	defer store.Close()
	h.SetMediaPrices(pricing.DefaultMediaTable())

	rec := httptest.NewRecorder()
	body := `{"kind":"image","model":"my-image-model","rates":{"per_item":0}}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/media-prices", bytes.NewReader([]byte(body)))
	h.UpsertMediaPrice(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", rec.Code)
	}
}

// TestMediaPriceCanBeDeleted 验证生成价格可以删除。
func TestMediaPriceCanBeDeleted(t *testing.T) {
	h, store := mgmtHandler(t)
	defer store.Close()
	table := pricing.DefaultMediaTable()
	h.SetMediaPrices(table)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodDelete, "/api/v1/media-prices/image/seedream-4.0", nil)
	h.DeleteMediaPrice(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	cost := table.Compute("image", "seedream-4.0", 1, 0, 0)
	if cost.Known {
		t.Error("the deleted entry is still priced")
	}
}
