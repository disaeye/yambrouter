package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/yambrouter/yambrouter/internal/driver"
	"github.com/yambrouter/yambrouter/internal/model"
)

// mustJSON renders a value as JSON.
func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	blob, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return blob
}

const capabilityPluginSpec = `{
	"driver":"cap_test","display_name":"Capability","category":"proxy",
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
			"actions":[{"id":"reset-cooldown","label":"清除冷却","method":"POST",
			            "path":"/v0/management/reset-quota","body":{"auth_index":"$id"},"confirm":true}],
			"interval":30
		}
	],
	"media":{
		"kinds":["image","video"],
		"image":{"mode":"sync","path":"/v1/images/generations","edit_path":"/v1/images/edits",
		         "artifacts":"data[].url","error":"error.message"},
		"video":{"mode":"async","path":"/v1/videos","task_id":"data.task_id",
		         "poll":{"path":"/v1/videos/{task_id}","status":"data.status",
		                "status_map":{"succeeded":["completed"]},"artifacts":"data.videos[*].url"},
		         "cancel":{"method":"POST","path":"/v1/videos/{task_id}/cancel"}}
	}
}`

// TestPluginRoundTripsCapabilities 验证控制台能写入并读回资源与生成能力声明。
//
// 这条断言从插件注册表回读，而不是信任接口响应：响应可以回显请求而未真正写入。
func TestPluginRoundTripsCapabilities(t *testing.T) {
	h, store, dir := pluginHandler(t)
	defer store.Close()
	defer driver.Reload("")

	if rec := postSpec(t, h, capabilityPluginSpec); rec.Code != http.StatusOK {
		t.Fatalf("create failed (%d): %s", rec.Code, rec.Body.String())
	}

	spec, ok := driver.SpecFor("cap_test")
	if !ok {
		t.Fatal("the plugin is not registered")
	}
	if !spec.ManagementKeyRequired {
		t.Error("management_key_required was dropped")
	}
	if len(spec.Resources) != 1 {
		t.Fatalf("want 1 resource, got %d", len(spec.Resources))
	}
	resource := spec.Resources[0]
	if resource.Type != "accounts" || resource.Fetch.ItemsPath != "files" {
		t.Errorf("resource not persisted: %+v", resource)
	}
	if resource.Mapping.ID != "auth_index" {
		t.Errorf("mapping not persisted: %+v", resource.Mapping)
	}
	if resource.Mapping.State.States["cooldown"][0] != "cooldown" {
		t.Errorf("state mapping not persisted: %+v", resource.Mapping.State)
	}
	if len(resource.Actions) != 1 {
		t.Fatalf("action not persisted: %+v", resource.Actions)
	}
	// The body is compared semantically: the manifest writer re-indents the
	// JSON, so the byte form changes while the content does not.
	var actionBody map[string]any
	if err := json.Unmarshal(resource.Actions[0].Body, &actionBody); err != nil {
		t.Fatalf("action body is not valid JSON: %v", err)
	}
	if actionBody["auth_index"] != "$id" {
		t.Errorf("action body = %v, want the canonical id reference", actionBody)
	}
	if !resource.Actions[0].Confirm {
		t.Error("the action must require confirmation")
	}
	if resource.Interval != 30 {
		t.Errorf("interval = %d, want 30", resource.Interval)
	}
	if len(spec.Media.KindList()) != 2 {
		t.Errorf("media kinds = %+v", spec.Media.KindList())
	}
	if spec.Media.ImageSpec() == nil || spec.Media.ImageSpec().EditPath != "/v1/images/edits" {
		t.Errorf("image capability not persisted: %+v", spec.Media.Image)
	}
	video := spec.Media.VideoSpec()
	if video == nil || video.Poll == nil || video.Poll.Path != "/v1/videos/{task_id}" {
		t.Errorf("video capability not persisted: %+v", spec.Media.Video)
	}
	if video.Cancel == nil || video.Cancel.Path != "/v1/videos/{task_id}/cancel" {
		t.Errorf("cancel declaration not persisted: %+v", video.Cancel)
	}

	// The manifest landed on disk with the same content, so the file and the
	// registry cannot disagree.
	blob, err := os.ReadFile(filepath.Join(dir, "cap_test.json"))
	if err != nil {
		t.Fatal(err)
	}
	var onDisk driver.Spec
	if err := json.Unmarshal(blob, &onDisk); err != nil {
		t.Fatal(err)
	}
	if len(onDisk.Resources) != 1 || len(onDisk.Media.KindList()) != 2 {
		t.Errorf("the file on disk lost the declarations: %+v", onDisk)
	}
}

// TestPluginListReportsCapabilities 验证插件列表把能力声明发给控制台。
func TestPluginListReportsCapabilities(t *testing.T) {
	h, store, _ := pluginHandler(t)
	defer store.Close()
	defer driver.Reload("")

	postSpec(t, h, capabilityPluginSpec)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/plugins", nil)
	h.ListPlugins(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	var payload struct {
		Items []struct {
			Driver                string                `json:"driver"`
			Resources             []driver.ResourceSpec `json:"resources"`
			Media                 driver.MediaSpec      `json:"media"`
			ManagementKeyRequired bool                  `json:"management_key_required"`
		} `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, item := range payload.Items {
		if item.Driver != "cap_test" {
			continue
		}
		found = true
		if len(item.Resources) != 1 {
			t.Errorf("resources = %+v", item.Resources)
		}
		if len(item.Media.KindList()) != 2 {
			t.Errorf("media = %+v", item.Media)
		}
		if !item.ManagementKeyRequired {
			t.Error("management_key_required missing from the list")
		}
	}
	if !found {
		t.Fatal("the plugin is not listed")
	}
}

// TestPluginExportKeepsCapabilities 验证导出的 manifest 保留能力声明。
func TestPluginExportKeepsCapabilities(t *testing.T) {
	h, store, _ := pluginHandler(t)
	defer store.Close()
	defer driver.Reload("")

	postSpec(t, h, capabilityPluginSpec)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/drivers?raw=manifest", nil)
	h.ListDriverSpecs(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	var payload struct {
		Items []driver.Spec `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, spec := range payload.Items {
		if spec.ID != "cap_test" {
			continue
		}
		found = true
		if len(spec.Resources) != 1 {
			t.Errorf("export lost the resources: %+v", spec.Resources)
		}
		if len(spec.Media.KindList()) != 2 {
			t.Errorf("export lost the media declaration: %+v", spec.Media)
		}
	}
	if !found {
		t.Fatal("the plugin is not exported")
	}
}

// TestPluginWithBrokenResourceIsRejected 验证无法执行的资源声明被拒绝。
func TestPluginWithBrokenResourceIsRejected(t *testing.T) {
	h, store, _ := pluginHandler(t)
	defer store.Close()
	defer driver.Reload("")

	broken := `{
		"driver":"broken_res","display_name":"Broken","category":"proxy",
		"default_protocol":"openai.chat","default_endpoints":["openai.chat"],
		"resources":[{"id":"accounts","title":"A","type":"accounts"}]
	}`
	if rec := postSpec(t, h, broken); rec.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", rec.Code)
	}
	if _, ok := driver.SpecFor("broken_res"); ok {
		t.Error("a rejected plugin must not be registered")
	}
}

// TestPluginWithBrokenMediaIsRejected 验证无法执行的生成声明被拒绝。
func TestPluginWithBrokenMediaIsRejected(t *testing.T) {
	h, store, _ := pluginHandler(t)
	defer store.Close()
	defer driver.Reload("")

	broken := `{
		"driver":"broken_media","display_name":"Broken","category":"proxy",
		"default_protocol":"openai.chat","default_endpoints":["openai.chat"],
		"media":{"kinds":["video"],"video":{"mode":"async","path":"/v1/videos"}}
	}`
	if rec := postSpec(t, h, broken); rec.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", rec.Code)
	}
}

// TestProviderManagementKeySurvivesTheForm 验证渠道表单保存管理密钥。
//
// 断言从存储层回读：响应可以回显请求而未真正写入。
func TestProviderManagementKeySurvivesTheForm(t *testing.T) {
	h, store, _ := pluginHandler(t)
	defer store.Close()

	rec := httptest.NewRecorder()
	payload := model.Provider{
		Name: "CPA", BaseURL: "http://127.0.0.1:8317", Driver: "cliproxy",
		APIKey: "sk-inference", ManagementKey: "mgmt-secret", Protocol: "openai",
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/providers",
		bytes.NewReader([]byte(mustJSON(t, payload))))
	h.SaveProvider(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	stored, err := store.ListProviders()
	if err != nil {
		t.Fatal(err)
	}
	if len(stored) != 1 {
		t.Fatalf("want 1 provider, got %d", len(stored))
	}
	if stored[0].ManagementKey != "mgmt-secret" {
		t.Errorf("management key = %q, want mgmt-secret", stored[0].ManagementKey)
	}
}
