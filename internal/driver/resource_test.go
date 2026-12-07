package driver

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/yambrouter/yambrouter/internal/model"
)

// providerWithURL 构造一个只关心地址的渠道。
func providerWithURL(baseURL string) *model.Provider {
	return &model.Provider{ID: "p1", BaseURL: baseURL, Driver: "generic"}
}

const resourceManifest = `{
	"driver":"resdemo","display_name":"Resource Demo","category":"proxy",
	"default_protocol":"openai.chat","default_base_url":"http://127.0.0.1:8317",
	"default_endpoints":["openai.chat"],"auth":{"scheme":"none"},
	"management_key_required":true,
	"resources":[
		{
			"id":"accounts","title":"账号池","type":"accounts",
			"fetch":{"path":"/v0/management/auth-files","strip_v1":true,
			         "auth":{"scheme":"header","header":"X-Management-Key"},"items_path":"files"},
			"mapping":{"id":"auth_index","name":"name","provider":"provider",
			           "state":{"path":"status","states":{"ready":["ready"],"cooldown":["cooldown"]}},
			           "cooldown_until":"quota_cooldown_until"},
			"actions":[
				{"id":"reset-cooldown","label":"清除冷却","method":"POST",
				 "path":"/v0/management/reset-quota","body":{"auth_index":"$id"},"confirm":true}
			],
			"interval":30
		}
	]
}`

// TestResourceManifestLoads 验证管理资源声明可以被加载并校验。
func TestResourceManifestLoads(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "resdemo.json")
	if err := os.WriteFile(path, []byte(resourceManifest), 0o644); err != nil {
		t.Fatal(err)
	}
	loaded, errs := LoadManifests(dir)
	if len(errs) > 0 {
		t.Fatalf("manifest rejected: %v", errs)
	}
	if len(loaded) != 1 {
		t.Fatalf("want 1 loaded manifest, got %d", len(loaded))
	}
	spec := loaded[0]
	if len(spec.Resources) != 1 {
		t.Fatalf("want 1 resource, got %d", len(spec.Resources))
	}
	resource := spec.Resources[0]
	if resource.Type != "accounts" || resource.Fetch.ItemsPath != "files" {
		t.Errorf("resource not parsed: %+v", resource)
	}
	if resource.Mapping.State.States["ready"][0] != "ready" {
		t.Errorf("state mapping not parsed: %+v", resource.Mapping.State)
	}
	if len(resource.Actions) != 1 || resource.Actions[0].Confirm != true {
		t.Errorf("action not parsed: %+v", resource.Actions)
	}
	if !spec.ManagementKeyRequired {
		t.Error("management_key_required was dropped")
	}
}

// TestResourceManifestRoundTrips 验证资源声明可以原样导出再导入。
func TestResourceManifestRoundTrips(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "resdemo.json")
	if err := os.WriteFile(path, []byte(resourceManifest), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, errs := LoadManifests(dir); len(errs) > 0 {
		t.Fatalf("manifest rejected: %v", errs)
	}
	exported := ExportedManifests(true)
	var found *Spec
	for i := range exported {
		if exported[i].ID == "resdemo" {
			found = &exported[i]
		}
	}
	if found == nil {
		t.Fatal("exported manifests do not contain the resource plugin")
	}
	blob, err := json.Marshal(found)
	if err != nil {
		t.Fatal(err)
	}
	second := t.TempDir()
	if err := os.WriteFile(filepath.Join(second, "resdemo.json"), blob, 0o644); err != nil {
		t.Fatal(err)
	}
	loaded, errs := LoadManifests(second)
	if len(errs) > 0 {
		t.Fatalf("round-tripped manifest rejected: %v", errs)
	}
	if len(loaded) != 1 || len(loaded[0].Resources) != 1 {
		t.Fatalf("round trip lost the resource: %+v", loaded)
	}
	if loaded[0].Resources[0].Mapping.ID != "auth_index" {
		t.Errorf("round trip lost the mapping: %+v", loaded[0].Resources[0].Mapping)
	}
}

// TestInvalidResourceIsRejected 验证无法执行的资源声明在加载时被拒绝。
func TestInvalidResourceIsRejected(t *testing.T) {
	cases := map[string]string{
		"unknown type":      `{"driver":"bad1","display_name":"B","resources":[{"id":"a","title":"A","type":"weird","fetch":{"path":"/x"}}]}`,
		"missing path":      `{"driver":"bad2","display_name":"B","resources":[{"id":"a","title":"A","type":"accounts"}]}`,
		"missing title":     `{"driver":"bad3","display_name":"B","resources":[{"id":"a","type":"accounts","fetch":{"path":"/x"}}]}`,
		"duplicate id":      `{"driver":"bad4","display_name":"B","resources":[{"id":"a","title":"A","type":"accounts","fetch":{"path":"/x"}},{"id":"a","title":"B","type":"accounts","fetch":{"path":"/y"}}]}`,
		"action no path":    `{"driver":"bad5","display_name":"B","resources":[{"id":"a","title":"A","type":"accounts","fetch":{"path":"/x"},"actions":[{"id":"x","label":"X"}]}]}`,
		"bad action body":   `{"driver":"bad6","display_name":"B","resources":[{"id":"a","title":"A","type":"accounts","fetch":{"path":"/x"},"actions":[{"id":"x","label":"X","path":"/y","body":"not json"}]}]}`,
		"negative interval": `{"driver":"bad7","display_name":"B","resources":[{"id":"a","title":"A","type":"accounts","fetch":{"path":"/x"},"interval":-1}]}`,
	}
	for name, manifest := range cases {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "bad.json"), []byte(manifest), 0o644); err != nil {
				t.Fatal(err)
			}
			_, errs := LoadManifests(dir)
			if len(errs) == 0 {
				t.Fatal("want the manifest to be rejected")
			}
		})
	}
}

// TestResourceURLStripsV1 验证管理地址去掉版本前缀。
func TestResourceURLStripsV1(t *testing.T) {
	spec := ResourceSpec{Fetch: ResourceFetch{Path: "/v0/management/auth-files", StripV1: true}}
	p := providerWithURL("http://127.0.0.1:8317/v1")
	got, err := ResourceURL(spec, p)
	if err != nil {
		t.Fatal(err)
	}
	if got != "http://127.0.0.1:8317/v0/management/auth-files" {
		t.Errorf("url = %q", got)
	}
}

// TestResourceURLAddsVersionPrefix 验证基础地址补齐版本前缀。
func TestResourceURLAddsVersionPrefix(t *testing.T) {
	spec := ResourceSpec{Fetch: ResourceFetch{Path: "/credits", BaseVersionPrefix: "/api/v1"}}
	p := providerWithURL("https://openrouter.ai")
	got, err := ResourceURL(spec, p)
	if err != nil {
		t.Fatal(err)
	}
	if got != "https://openrouter.ai/api/v1/credits" {
		t.Errorf("url = %q", got)
	}
}

// TestActionURLIsRelativeToManagementBase 验证动作地址基于管理基础地址。
func TestActionURLIsRelativeToManagementBase(t *testing.T) {
	spec := ResourceSpec{Fetch: ResourceFetch{Path: "/v0/management/auth-files", StripV1: true}}
	p := providerWithURL("http://127.0.0.1:8317/v1")
	got, err := ActionURL(spec, p, "/v0/management/reset-quota")
	if err != nil {
		t.Fatal(err)
	}
	if got != "http://127.0.0.1:8317/v0/management/reset-quota" {
		t.Errorf("url = %q", got)
	}
}
