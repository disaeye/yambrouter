package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yambrouter/yambrouter/internal/db"
	"github.com/yambrouter/yambrouter/internal/driver"
	"github.com/yambrouter/yambrouter/internal/model"
	"github.com/yambrouter/yambrouter/internal/resilience"
	"github.com/yambrouter/yambrouter/internal/router"
	"github.com/yambrouter/yambrouter/internal/session"
)

func pluginHandler(t *testing.T) (*AdminHandler, *db.Store, string) {
	t.Helper()
	store, err := db.NewStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	ss := session.NewStore(time.Minute)
	cb := resilience.NewCircuitBreaker(3, time.Second)
	d := router.NewDispatcher(store, ss, cb)
	h := NewAdminHandler(store, ss, cb, d)
	dir := t.TempDir()
	h.SetPluginDir(dir)
	return h, store, dir
}

func postSpec(t *testing.T, h *AdminHandler, specJSON string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/plugins",
		bytes.NewReader([]byte(`{"spec":`+specJSON+`}`)))
	h.SavePlugin(rec, req)
	return rec
}

const acmeSpec = `{
	"driver":"acme_test","display_name":"Acme","category":"proxy",
	"default_protocol":"openai.chat","default_base_url":"https://acme.example/v1",
	"default_endpoints":["openai.chat"],"auth":{"scheme":"bearer"}
}`

// TestCreatePluginTakesEffectImmediately is the point of the feature: adding a
// channel type must not require shell access or a restart.
func TestCreatePluginTakesEffectImmediately(t *testing.T) {
	h, store, dir := pluginHandler(t)
	defer store.Close()
	defer driver.Reload("")

	if rec := postSpec(t, h, acmeSpec); rec.Code != http.StatusOK {
		t.Fatalf("create failed (%d): %s", rec.Code, rec.Body.String())
	}

	// The manifest exists on disk in the configured directory.
	if _, err := os.Stat(filepath.Join(dir, "acme_test.json")); err != nil {
		t.Fatalf("manifest was not written: %v", err)
	}
	// And the plugin is live in the registry, with no restart.
	spec, ok := driver.SpecFor("acme_test")
	if !ok {
		t.Fatal("the new plugin is not registered")
	}
	if spec.Builtin {
		t.Error("a console-created plugin must not claim to be builtin")
	}
	if len(driver.EndpointsForDriver("acme_test")) != 1 {
		t.Errorf("capability surface not applied: %v", driver.EndpointsForDriver("acme_test"))
	}
}

// TestUpdatePluginEditsInPlace covers editing an existing manifest.
func TestUpdatePluginEditsInPlace(t *testing.T) {
	h, store, dir := pluginHandler(t)
	defer store.Close()
	defer driver.Reload("")

	if rec := postSpec(t, h, acmeSpec); rec.Code != http.StatusOK {
		t.Fatal(rec.Body.String())
	}
	updated := strings.Replace(acmeSpec, `"display_name":"Acme"`, `"display_name":"Acme Renamed"`, 1)
	if rec := postSpec(t, h, updated); rec.Code != http.StatusOK {
		t.Fatal(rec.Body.String())
	}
	spec, _ := driver.SpecFor("acme_test")
	if spec.DisplayName != "Acme Renamed" {
		t.Errorf("edit did not take effect: %q", spec.DisplayName)
	}
	// Still exactly one manifest, not a second file.
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Errorf("editing should not leave extra files, found %d", len(entries))
	}
}

// TestRenameRemovesTheOldFile: two manifests defining the same channel under
// different filenames would make the effective definition depend on load order.
func TestRenameRemovesTheOldFile(t *testing.T) {
	h, store, dir := pluginHandler(t)
	defer store.Close()
	defer driver.Reload("")

	postSpec(t, h, acmeSpec)
	renamed := strings.Replace(acmeSpec, `"driver":"acme_test"`, `"driver":"acme_renamed"`, 1)

	rec := httptest.NewRecorder()
	h.SavePlugin(rec, httptest.NewRequest(http.MethodPost, "/api/v1/plugins",
		bytes.NewReader([]byte(`{"previous_id":"acme_test","spec":`+renamed+`}`))))
	if rec.Code != http.StatusOK {
		t.Fatalf("rename failed: %s", rec.Body.String())
	}

	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 || entries[0].Name() != "acme_renamed.json" {
		names := []string{}
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Fatalf("the old manifest should be gone, found %v", names)
	}
	if _, ok := driver.Lookup("acme_test"); ok {
		t.Error("the old plugin id should no longer be registered")
	}
}

// TestPathTraversalIsRefused is the security boundary: this API writes to the
// file system, so an id that escapes the plugin directory would be arbitrary
// file write.
func TestPathTraversalIsRefused(t *testing.T) {
	h, store, _ := pluginHandler(t)
	defer store.Close()

	for _, id := range []string{
		"../../etc/passwd",
		"..",
		"a/b",
		`a\b`,
		"/absolute",
		"Acme",   // uppercase is not in the allowed set
		"a b",    // space
		"a.json", // a dot would allow escaping the intended filename shape
		"",
	} {
		body := `{"spec":{"driver":"` + strings.ReplaceAll(id, `\`, `\\`) + `","display_name":"X","category":"proxy","auth":{"scheme":"none"}}}`
		rec := httptest.NewRecorder()
		h.SavePlugin(rec, httptest.NewRequest(http.MethodPost, "/api/v1/plugins", bytes.NewReader([]byte(body))))
		if rec.Code == http.StatusOK {
			t.Errorf("id %q must be refused, not written", id)
		}
	}
	// Nothing escaped the temp directory.
	if _, err := os.Stat("/etc/passwd.json"); err == nil {
		t.Fatal("a traversal actually wrote outside the plugin directory")
	}
}

// TestInvalidPluginIsRejected keeps a broken definition out of the manifest
// directory, where it would fail on the next reload.
func TestInvalidPluginIsRejected(t *testing.T) {
	h, store, dir := pluginHandler(t)
	defer store.Close()

	cases := []string{
		`{"driver":"bad1","display_name":"X","category":"proxy","default_protocol":"not.a.protocol","auth":{"scheme":"none"}}`,
		`{"driver":"bad2","display_name":"","category":"proxy","auth":{"scheme":"none"}}`,
		`{"driver":"bad3","display_name":"X","category":"nonsense","auth":{"scheme":"none"}}`,
		`{"driver":"bad4","display_name":"X","category":"proxy","default_endpoints":["nope"],"auth":{"scheme":"none"}}`,
	}
	for _, c := range cases {
		if rec := postSpec(t, h, c); rec.Code != http.StatusBadRequest {
			t.Errorf("expected 400 for %s, got %d", c, rec.Code)
		}
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 0 {
		t.Errorf("a rejected plugin must not be written, found %d files", len(entries))
	}
}

// TestGenericCannotBeRedefined: every unrecognised driver resolves to generic,
// so redefining it would change the behaviour of channels unrelated to the edit.
func TestGenericCannotBeRedefined(t *testing.T) {
	h, store, _ := pluginHandler(t)
	defer store.Close()
	rec := postSpec(t, h, `{"driver":"generic","display_name":"Mine","category":"generic","auth":{"scheme":"none"}}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("redefining generic must be refused, got %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "generic") {
		t.Errorf("the error should name the reason: %s", rec.Body.String())
	}
}

// TestBuiltinCanBeOverriddenAndRestored documents the intended workflow for
// customising a shipped plugin without a rebuild.
func TestBuiltinCanBeOverriddenAndRestored(t *testing.T) {
	h, store, _ := pluginHandler(t)
	defer store.Close()
	defer driver.Reload("")

	original, _ := driver.SpecFor("deepseek")
	if original.Builtin != true {
		t.Skip("deepseek is not a builtin in this build")
	}

	override := `{"driver":"deepseek","display_name":"DeepSeek Mirror","category":"official",
		"default_protocol":"openai.chat","default_base_url":"https://mirror.corp/v1",
		"default_endpoints":["openai.chat"],"auth":{"scheme":"bearer"}}`
	if rec := postSpec(t, h, override); rec.Code != http.StatusOK {
		t.Fatalf("override failed: %s", rec.Body.String())
	}
	spec, _ := driver.SpecFor("deepseek")
	if spec.Builtin {
		t.Error("an overridden builtin should no longer report itself builtin")
	}
	if spec.DefaultBaseURL != "https://mirror.corp/v1" {
		t.Errorf("override not applied: %q", spec.DefaultBaseURL)
	}

	// Deleting the override restores the shipped definition.
	rec := httptest.NewRecorder()
	h.DeletePlugin(rec, httptest.NewRequest(http.MethodDelete, "/api/v1/plugins/deepseek", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("delete override failed: %s", rec.Body.String())
	}
	restored, _ := driver.SpecFor("deepseek")
	if !restored.Builtin || restored.DefaultBaseURL != original.DefaultBaseURL {
		t.Errorf("deleting the override should restore the builtin, got %+v", restored)
	}
}

// TestDeletingABuiltinIsRefusedWhenNotOverridden.
func TestDeletingABuiltinIsRefusedWhenNotOverridden(t *testing.T) {
	h, store, _ := pluginHandler(t)
	defer store.Close()
	defer driver.Reload("")

	rec := httptest.NewRecorder()
	h.DeletePlugin(rec, httptest.NewRequest(http.MethodDelete, "/api/v1/plugins/openrouter", nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("a builtin with no override must not be deletable, got %d", rec.Code)
	}
}

// TestDeleteReportsAffectedChannels: removing a plugin silently degrades its
// channels to the generic fallback, so the response must say so.
func TestDeleteReportsAffectedChannels(t *testing.T) {
	h, store, _ := pluginHandler(t)
	defer store.Close()
	defer driver.Reload("")

	postSpec(t, h, acmeSpec)
	for i := 0; i < 3; i++ {
		p := &model.Provider{
			ID: "prov-" + string(rune('a'+i)), Name: "n", BaseURL: "https://x.example",
			APIKey: "k", Driver: "acme_test", Protocol: "openai", Status: "active",
			ModelsSupported: "*", CreatedAt: time.Now(), UpdatedAt: time.Now(),
		}
		if err := store.UpsertProvider(p); err != nil {
			t.Fatal(err)
		}
	}

	rec := httptest.NewRecorder()
	h.DeletePlugin(rec, httptest.NewRequest(http.MethodDelete, "/api/v1/plugins/acme_test", nil))
	var resp struct {
		Affected int    `json:"affected_channels"`
		Warning  string `json:"warning"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Affected != 3 {
		t.Errorf("should report 3 affected channels, got %d", resp.Affected)
	}
	if resp.Warning == "" {
		t.Error("a destructive change in use must carry a warning")
	}
}

// TestDryRunWritesNothing lets the editor show the outcome before committing.
func TestDryRunWritesNothing(t *testing.T) {
	h, store, dir := pluginHandler(t)
	defer store.Close()

	rec := httptest.NewRecorder()
	h.SavePlugin(rec, httptest.NewRequest(http.MethodPost, "/api/v1/plugins",
		bytes.NewReader([]byte(`{"dry_run":true,"spec":`+acmeSpec+`}`))))
	if rec.Code != http.StatusOK {
		t.Fatalf("dry run failed: %s", rec.Body.String())
	}
	var resp struct {
		DryRun   bool   `json:"dry_run"`
		Manifest string `json:"manifest"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if !resp.DryRun {
		t.Error("the response should be marked as a dry run")
	}
	if !strings.Contains(resp.Manifest, "acme_test") {
		t.Error("a dry run should show the manifest it would write")
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 0 {
		t.Errorf("a dry run must write nothing, found %d files", len(entries))
	}
}

// TestLoadErrorsAreReported is the visibility fix: a manifest that fails to load
// must be distinguishable from one that was never installed.
func TestLoadErrorsAreReported(t *testing.T) {
	h, store, dir := pluginHandler(t)
	defer store.Close()
	defer driver.Reload("")

	if err := os.WriteFile(filepath.Join(dir, "broken.json"),
		[]byte(`{"driver":"broken","display_name":"B","category":"proxy","default_protocol":"nope","auth":{"scheme":"none"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	// A file placed on disk by other means is picked up by a reload, not by the
	// read-only listing.
	reloadRec := httptest.NewRecorder()
	h.ReloadPlugins(reloadRec, httptest.NewRequest(http.MethodPost, "/api/v1/plugins/reload", nil))

	rec := httptest.NewRecorder()
	h.ListPlugins(rec, httptest.NewRequest(http.MethodGet, "/api/v1/plugins", nil))
	var resp struct {
		Errors []string `json:"errors"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Errors) == 0 {
		t.Fatal("a malformed manifest must be reported, not silently skipped")
	}
	if !strings.Contains(resp.Errors[0], "broken.json") {
		t.Errorf("the error should name the file, got %q", resp.Errors[0])
	}
}

// TestValidateEndpointReportsDefaults so the editor can show the effective
// configuration rather than leaving the operator to guess.
func TestValidateEndpointReportsDefaults(t *testing.T) {
	h, store, _ := pluginHandler(t)
	defer store.Close()

	rec := httptest.NewRecorder()
	h.ValidatePlugin(rec, httptest.NewRequest(http.MethodPost, "/api/v1/plugins/validate",
		bytes.NewReader([]byte(`{"driver":"ok_one","display_name":"OK","auth":{"scheme":"bearer"}}`))))
	var resp struct {
		Valid             bool   `json:"valid"`
		EndsInFile        string `json:"ends_in_file"`
		EffectiveProtocol string `json:"effective_protocol"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if !resp.Valid {
		t.Fatalf("a valid spec should validate: %s", rec.Body.String())
	}
	if resp.EndsInFile != "ok_one.json" {
		t.Errorf("editor should be told the filename: %q", resp.EndsInFile)
	}
	if resp.EffectiveProtocol == "" {
		t.Error("editor should be told the effective protocol")
	}

	// An invalid spec reports the reason rather than a bare failure.
	rec2 := httptest.NewRecorder()
	h.ValidatePlugin(rec2, httptest.NewRequest(http.MethodPost, "/api/v1/plugins/validate",
		bytes.NewReader([]byte(`{"driver":"bad","display_name":"B","default_protocol":"nope","auth":{"scheme":"none"}}`))))
	var resp2 struct {
		Valid bool   `json:"valid"`
		Error string `json:"error"`
	}
	_ = json.Unmarshal(rec2.Body.Bytes(), &resp2)
	if resp2.Valid || resp2.Error == "" {
		t.Errorf("an invalid spec should report why: %s", rec2.Body.String())
	}
}

// TestListPluginsShowsProvenance: the operator's first question is where a
// plugin came from and whether it overrides a builtin.
func TestListPluginsShowsProvenance(t *testing.T) {
	h, store, _ := pluginHandler(t)
	defer store.Close()
	defer driver.Reload("")

	if rec := postSpec(t, h, acmeSpec); rec.Code != http.StatusOK {
		t.Fatalf("acme setup failed: %s", rec.Body.String())
	}
	override := `{"driver":"deepseek","display_name":"Mirror","category":"official",
		"default_protocol":"openai.chat","default_base_url":"https://mirror.corp/v1",
		"default_endpoints":["openai.chat"],"auth":{"scheme":"bearer"}}`
	if rec := postSpec(t, h, override); rec.Code != http.StatusOK {
		t.Fatalf("deepseek override setup failed: %s", rec.Body.String())
	}

	rec := httptest.NewRecorder()
	h.ListPlugins(rec, httptest.NewRequest(http.MethodGet, "/api/v1/plugins", nil))
	var resp struct {
		Items []PluginDetail `json:"items"`
		Dir   string         `json:"dir"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Dir == "" {
		t.Error("the console needs the plugin directory to explain where files live")
	}
	var sawExternal, sawOverride bool
	for _, it := range resp.Items {
		if it.ID == "acme_test" {
			sawExternal = true
			if !it.Editable || it.File == "" {
				t.Errorf("an external plugin should be editable and name its file: %+v", it)
			}
		}
		if it.ID == "deepseek" && it.OverridesBuiltin {
			sawOverride = true
			if !it.Editable {
				t.Error("an override should be editable")
			}
		}
	}
	if !sawExternal {
		t.Error("the created plugin should be listed")
	}
	if !sawOverride {
		t.Error("the overridden builtin should be flagged as an override")
	}
}
