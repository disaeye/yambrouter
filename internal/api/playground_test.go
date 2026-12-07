package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/yambrouter/yambrouter/internal/db"
	"github.com/yambrouter/yambrouter/internal/model"
	"github.com/yambrouter/yambrouter/internal/resilience"
	"github.com/yambrouter/yambrouter/internal/router"
	"github.com/yambrouter/yambrouter/internal/session"
)

func playgroundHandler(t *testing.T) *AdminHandler {
	t.Helper()
	store, err := db.NewStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	sessionStore := session.NewStore(0)
	cb := resilience.NewCircuitBreaker(3, 0)
	dispatcher := router.NewDispatcher(store, sessionStore, cb)
	return NewAdminHandler(store, sessionStore, cb, dispatcher)
}

// decodeBody 把响应体解析成映射，供断言取字段。
func decodeBody(t *testing.T, rec *httptest.ResponseRecorder) map[string]interface{} {
	t.Helper()
	var out map[string]interface{}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode response: %v (%s)", err, rec.Body.String())
	}
	return out
}

// TestFetchProviderModelsEndpoint 验证管理端点把上游模型清单交给控制台。
//
// 端点只读不写：清单写入 models_supported 仍由使用者在表单里确认保存。
// 新建渠道场景（表单直接携带地址与密钥）与编辑场景（复用已存密钥）都要可用。
func TestFetchProviderModelsEndpoint(t *testing.T) {
	h := playgroundHandler(t)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Bearer real-key" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"m-a"},{"id":"m-b"}]}`))
	}))
	t.Cleanup(upstream.Close)

	p := &model.Provider{ID: "pm1", Name: "Up", BaseURL: upstream.URL, APIKey: "real-key", Driver: "generic", Status: "active"}
	if err := h.store.UpsertProvider(p); err != nil {
		t.Fatal(err)
	}

	// 编辑场景：只给 provider_id，密钥来自存储。
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/providers/pm1/models", strings.NewReader(`{"provider_id":"pm1"}`))
	h.FetchProviderModels(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("fetch models failed (%d): %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Count int      `json:"count"`
		Items []string `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Count != 2 || len(body.Items) != 2 || body.Items[0] != "m-a" {
		t.Errorf("unexpected body: %+v", body)
	}

	// 新建场景：表单直接携带地址与密钥，无需先保存渠道。
	recNew := httptest.NewRecorder()
	reqNew := httptest.NewRequest(http.MethodPost, "/api/v1/providers/fetch-models",
		strings.NewReader(`{"base_url":"`+upstream.URL+`","api_key":"real-key","driver":"generic"}`))
	h.FetchProviderModels(recNew, reqNew)
	if recNew.Code != http.StatusOK {
		t.Fatalf("form-only fetch failed (%d): %s", recNew.Code, recNew.Body.String())
	}

	// 渠道不存在时 404，而不是空清单的 200。
	rec404 := httptest.NewRecorder()
	h.FetchProviderModels(rec404, httptest.NewRequest(http.MethodPost, "/api/v1/providers/nope/models",
		strings.NewReader(`{"provider_id":"nope"}`)))
	if rec404.Code != http.StatusNotFound {
		t.Errorf("missing provider should 404, got %d", rec404.Code)
	}

	// 缺地址时 400。
	rec400 := httptest.NewRecorder()
	h.FetchProviderModels(rec400, httptest.NewRequest(http.MethodPost, "/api/v1/providers/fetch-models", strings.NewReader(`{}`)))
	if rec400.Code != http.StatusBadRequest {
		t.Errorf("missing base_url should 400, got %d", rec400.Code)
	}
}

// TestEnsurePlaygroundKeyCreatesOnce 验证首次调用创建专用密钥、后续调用返回同一把。
//
// 每次进入页面都会申请密钥，若每次都新建，密钥列表会被调试台刷满。
func TestEnsurePlaygroundKeyCreatesOnce(t *testing.T) {
	h := playgroundHandler(t)

	first := httptest.NewRecorder()
	h.EnsurePlaygroundKey(first, httptest.NewRequest(http.MethodPost, "/api/v1/playground/key", nil))
	if first.Code != http.StatusOK {
		t.Fatalf("first call failed (%d): %s", first.Code, first.Body.String())
	}
	firstBody := decodeBody(t, first)
	if firstBody["created"] != true {
		t.Errorf("first call should report created=true, got %v", firstBody["created"])
	}
	rawKey, _ := firstBody["key"].(string)
	if rawKey == "" {
		t.Fatal("first call returned no key")
	}

	second := httptest.NewRecorder()
	h.EnsurePlaygroundKey(second, httptest.NewRequest(http.MethodPost, "/api/v1/playground/key", nil))
	if second.Code != http.StatusOK {
		t.Fatalf("second call failed (%d): %s", second.Code, second.Body.String())
	}
	secondBody := decodeBody(t, second)
	if secondBody["created"] != false {
		t.Errorf("second call should report created=false, got %v", secondBody["created"])
	}
	if secondBody["key"] != rawKey {
		t.Error("second call returned a different key")
	}

	keys, err := h.store.ListApiKeys()
	if err != nil {
		t.Fatal(err)
	}
	named := 0
	for _, k := range keys {
		if k.Name == PlaygroundKeyName {
			named++
		}
	}
	if named != 1 {
		t.Errorf("want exactly 1 playground key, got %d", named)
	}
}

// TestEnsurePlaygroundKeyRespectsDisabled 验证被禁用的密钥按原样上报。
//
// 禁用这把密钥是运维关闭调试台的手段，静默重新启用会绕过这个决定。
func TestEnsurePlaygroundKeyRespectsDisabled(t *testing.T) {
	h := playgroundHandler(t)

	rec := httptest.NewRecorder()
	h.EnsurePlaygroundKey(rec, httptest.NewRequest(http.MethodPost, "/api/v1/playground/key", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("create failed (%d)", rec.Code)
	}
	body := decodeBody(t, rec)
	id, _ := body["id"].(string)

	disabled := "disabled"
	if _, err := h.store.UpdateApiKey(id, db.ApiKeyPatch{Status: &disabled}); err != nil {
		t.Fatalf("disable: %v", err)
	}

	rec2 := httptest.NewRecorder()
	h.EnsurePlaygroundKey(rec2, httptest.NewRequest(http.MethodPost, "/api/v1/playground/key", nil))
	if rec2.Code != http.StatusOK {
		t.Fatalf("second call failed (%d)", rec2.Code)
	}
	body2 := decodeBody(t, rec2)
	if body2["status"] != "disabled" {
		t.Errorf("a disabled key must be reported as-is, got %v", body2["status"])
	}
}
