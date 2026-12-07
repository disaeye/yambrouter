package driver

import "testing"

// TestCliProxyDeclaresAccountPool 验证内置 CPA 插件声明了账号池资源。
//
// 这条断言保证控制台不需要为某个厂商写专用代码：声明一旦缺失，
// 工作台上的账号池面板会静默消失。
func TestCliProxyDeclaresAccountPool(t *testing.T) {
	spec, ok := SpecFor("cliproxy")
	if !ok {
		t.Fatal("cliproxy plugin is not registered")
	}
	if len(spec.Resources) == 0 {
		t.Fatal("cliproxy declares no management resources")
	}
	if !spec.ManagementKeyRequired {
		t.Error("cliproxy must ask the operator for a management key")
	}
	var accounts *ResourceSpec
	for i := range spec.Resources {
		if spec.Resources[i].ID == "accounts" {
			accounts = &spec.Resources[i]
		}
	}
	if accounts == nil {
		t.Fatal("cliproxy declares no accounts resource")
	}
	if accounts.Type != "accounts" {
		t.Errorf("accounts resource type = %q", accounts.Type)
	}
	if accounts.Fetch.ItemsPath != "files" {
		t.Errorf("accounts items_path = %q, want files", accounts.Fetch.ItemsPath)
	}
	if accounts.Mapping.ID != "auth_index" {
		t.Errorf("accounts id mapping = %q, want auth_index", accounts.Mapping.ID)
	}
	// The action must reference the canonical id, not the upstream field name,
	// so the console stays decoupled from the vendor's naming.
	var reset *ResourceAction
	for i := range accounts.Actions {
		if accounts.Actions[i].ID == "reset-cooldown" {
			reset = &accounts.Actions[i]
		}
	}
	if reset == nil {
		t.Fatal("cliproxy declares no reset-cooldown action")
	}
	if string(reset.Body) != `{"auth_index":"$id"}` {
		t.Errorf("reset action body = %s, want the canonical id reference", reset.Body)
	}
	if !reset.Confirm {
		t.Error("resetting a cooldown must require confirmation")
	}
}
