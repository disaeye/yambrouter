package driver

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/yambrouter/yambrouter/internal/model"
)

// openaiShapeServer answers the OpenAI/Anthropic models shape.
func openaiShapeServer(t *testing.T, path string) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != path {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Bearer k" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"object":"list","data":[
			{"id":"gpt-4o"},{"id":"claude-sonnet-4-5"},{"id":"gpt-4o"},
			{"id":""},{"id":"gpt-4o-mini"}]}`))
	}))
	t.Cleanup(server.Close)
	return server
}

// TestFetchModelsDefaultShape 验证默认形状（/v1/models + data[].id）直接可用。
func TestFetchModelsDefaultShape(t *testing.T) {
	server := openaiShapeServer(t, "/v1/models")
	d := Get(model.DriverGeneric)
	p := &model.Provider{BaseURL: server.URL, APIKey: "k"}

	items, err := d.FetchModels(context.Background(), p)
	if err != nil {
		t.Fatalf("FetchModels failed: %v", err)
	}
	want := []string{"gpt-4o", "claude-sonnet-4-5", "gpt-4o-mini"}
	if len(items) != len(want) {
		t.Fatalf("got %v, want %v", items, want)
	}
	for i := range want {
		if items[i] != want[i] {
			t.Errorf("items[%d] = %q, want %q (dedupe should preserve first-seen order)", i, items[i], want[i])
		}
	}
}

// TestFetchModelsBaseURLWithoutDuplication 验证 base 带 /v1 时不会拼出 /v1/v1。
func TestFetchModelsBaseURLWithoutDuplication(t *testing.T) {
	server := openaiShapeServer(t, "/v1/models")
	d := Get(model.DriverGeneric)
	p := &model.Provider{BaseURL: server.URL + "/v1", APIKey: "k"}

	if _, err := d.FetchModels(context.Background(), p); err != nil {
		t.Fatalf("FetchModels failed: %v", err)
	}
}

// TestFetchModelsGeminiInference 验证纯 Gemini 渠道自动采用原生形状。
func TestFetchModelsGeminiInference(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1beta/models" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"models":[
			{"name":"models/gemini-2.0-flash","supportedGenerationMethods":["generateContent"]},
			{"name":"models/gemini-2.5-pro"}]}`))
	}))
	defer server.Close()

	d := Get(model.DriverGeneric)
	p := &model.Provider{
		BaseURL:  server.URL,
		APIKey:   "k",
		Protocol: model.ProtoGemini,
	}
	items, err := d.FetchModels(context.Background(), p)
	if err != nil {
		t.Fatalf("FetchModels failed: %v", err)
	}
	if len(items) != 2 || items[0] != "gemini-2.0-flash" || items[1] != "gemini-2.5-pro" {
		t.Errorf("gemini inference produced %v; the models/ prefix must be stripped", items)
	}
}

// TestFetchModelsDeclaredOverride 验证插件声明优先生效，包括对象数组的取值回退。
func TestFetchModelsDeclaredOverride(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/models" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"list":[{"name":"m1"},{"id":"m2"},{"model":"m3"}]}`))
	}))
	defer server.Close()

	isolateRegistry(t)
	Register(&manifestDriver{spec: Spec{
		ID: "models_decl", DisplayName: "Decl", Category: CategoryGeneric,
		DefaultProtocol: "openai.chat",
		Models:          &ModelsSpec{Path: "/api/models", ItemsPath: "list[]"},
	}})
	defer func() { installBuiltins() }()

	d := Get("models_decl")
	p := &model.Provider{BaseURL: server.URL, APIKey: "k"}
	items, err := d.FetchModels(context.Background(), p)
	if err != nil {
		t.Fatalf("FetchModels failed: %v", err)
	}
	if len(items) != 3 || items[0] != "m1" || items[1] != "m2" || items[2] != "m3" {
		t.Errorf("object fallback produced %v, want [m1 m2 m3]", items)
	}
}

// TestFetchModelsReportsUpstreamErrors 验证非 200 与空清单都显式报错。
func TestFetchModelsReportsUpstreamErrors(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			http.Error(w, `{"error":"nope"}`, http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[]}`))
	}))
	defer server.Close()

	d := Get(model.DriverGeneric)
	p := &model.Provider{BaseURL: server.URL, APIKey: "k", ModelsSupported: "*"}

	if _, err := d.FetchModels(context.Background(), p); err == nil {
		t.Error("a 403 models endpoint must be reported as an error")
	}

	empty := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":[{"id":""}]}`))
	}))
	defer empty.Close()
	p2 := &model.Provider{BaseURL: empty.URL, APIKey: "k"}
	if _, err := d.FetchModels(context.Background(), p2); err == nil {
		t.Error("a response with no usable names must be reported as an error, not an empty success")
	}
}

// TestFetchModelsLimit 验证清单长度受声明上限约束。
func TestFetchModelsLimit(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":[{"id":"a"},{"id":"b"},{"id":"c"},{"id":"d"}]}`))
	}))
	defer server.Close()

	isolateRegistry(t)
	Register(&manifestDriver{spec: Spec{
		ID: "models_limit", DisplayName: "Limit", Category: CategoryGeneric,
		DefaultProtocol: "openai.chat",
		Models:          &ModelsSpec{Limit: 2},
	}})
	defer func() { installBuiltins() }()

	d := Get("models_limit")
	p := &model.Provider{BaseURL: server.URL, APIKey: "k"}
	items, err := d.FetchModels(context.Background(), p)
	if err != nil {
		t.Fatalf("FetchModels failed: %v", err)
	}
	if len(items) != 2 {
		t.Errorf("limit produced %d items, want 2", len(items))
	}
}
