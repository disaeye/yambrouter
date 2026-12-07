package driver

import (
	"net/http"
	"testing"

	"github.com/yambrouter/yambrouter/internal/llm/ir"
	"github.com/yambrouter/yambrouter/internal/model"
)

// TestAnyRouterDeclaresNativeRoutes 验证内置 AnyRouter 插件同时声明了
// Anthropic 与 OpenAI 两条原生路由。
//
// anyrouter.top 的 /v1/messages、/v1/chat/completions、/v1/responses 都由
// 上游原生提供，插件少声明一条就会让对应客户端多走一次有损协议转换。
func TestAnyRouterDeclaresNativeRoutes(t *testing.T) {
	spec, ok := SpecFor(model.DriverAnyRouter)
	if !ok {
		t.Fatal("anyrouter plugin is not registered")
	}
	if !spec.Builtin {
		t.Error("anyrouter must ship as a builtin plugin")
	}
	want := []string{
		string(ir.FormatAnthropicMessages),
		string(ir.FormatOpenAIChat),
		string(ir.FormatOpenAIResponses),
	}
	for _, format := range want {
		if !containsString(spec.DefaultEndpoints, format) {
			t.Errorf("anyrouter does not declare %s: %v", format, spec.DefaultEndpoints)
		}
	}
	if spec.DefaultBaseURL != "https://anyrouter.top" {
		t.Errorf("default base url = %q", spec.DefaultBaseURL)
	}
	if spec.Probe.Path != "/v1/models" {
		t.Errorf("probe path = %q, want /v1/models", spec.Probe.Path)
	}
	if spec.HasQuota() {
		t.Error("anyrouter exposes no balance endpoint to an inference key")
	}
}

// TestAnyRouterEndpointsResolveWithoutVersionDuplication 验证不带 /v1 的
// 默认地址仍能拼出三个原生端点。
func TestAnyRouterEndpointsResolveWithoutVersionDuplication(t *testing.T) {
	d := Get(model.DriverAnyRouter)
	p := &model.Provider{APIKey: "sk-test"}

	cases := map[string]string{
		"/v1/messages":         "https://anyrouter.top/v1/messages",
		"/v1/chat/completions": "https://anyrouter.top/v1/chat/completions",
		"/v1/responses":        "https://anyrouter.top/v1/responses",
	}
	for path, want := range cases {
		if got := d.CanonicalEndpoint(p, path); got != want {
			t.Errorf("CanonicalEndpoint(%s) = %q, want %q", path, got, want)
		}
	}
}

// TestAnyRouterAuthIsBearer 验证凭据放在 Authorization 头，并且不额外带上
// Anthropic 的 x-api-key 约定。
func TestAnyRouterAuthIsBearer(t *testing.T) {
	d := Get(model.DriverAnyRouter)
	p := &model.Provider{APIKey: "sk-test"}
	header := http.Header{}
	d.ApplyHeaders(p, &header)
	if got := header.Get("Authorization"); got != "Bearer sk-test" {
		t.Errorf("Authorization = %q, want Bearer sk-test", got)
	}
	if got := header.Get("x-api-key"); got != "" {
		t.Errorf("x-api-key should be absent, got %q", got)
	}
}

func containsString(list []string, want string) bool {
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
}
