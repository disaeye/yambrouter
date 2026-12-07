package driver

import (
	"strings"
	"testing"

	"github.com/yambrouter/yambrouter/internal/llm/ir"
	"github.com/yambrouter/yambrouter/internal/model"
)

// TestEveryDriverDeclaresEndpoints verifies the registry is complete, so the
// console can render a capability surface for any plugin and the router knows
// what a plugin speaks without a hardcoded fallback.
func TestEveryDriverDeclaresEndpoints(t *testing.T) {
	for _, spec := range ListSpecs() {
		if spec.ID == "" {
			t.Error("a plugin spec has no id")
		}
		if spec.DisplayName == "" {
			t.Errorf("plugin %s has no display name", spec.ID)
		}
		if len(spec.DefaultEndpoints) == 0 {
			t.Errorf("plugin %s declares no default endpoints", spec.ID)
		}
		for _, ep := range spec.DefaultEndpoints {
			if _, ok := ir.ParseAPIFormat(ep); !ok {
				t.Errorf("plugin %s declares an unknown api_format %q", spec.ID, ep)
			}
		}
	}
}

// TestEveryRegisteredDriverIsListed keeps the registry and the spec list in
// sync: an installed plugin missing from the list would be invisible in the UI.
func TestEveryRegisteredDriverIsListed(t *testing.T) {
	listed := map[string]bool{}
	for _, spec := range ListSpecs() {
		listed[spec.ID] = true
	}
	for _, id := range IDs() {
		if !listed[id] {
			t.Errorf("plugin %s is registered but missing from ListSpecs", id)
		}
	}
	// And the reverse: a listed plugin must be resolvable.
	for _, spec := range ListSpecs() {
		if _, ok := Lookup(spec.ID); !ok {
			t.Errorf("plugin %s is listed but not registered", spec.ID)
		}
	}
}

// TestDriverNamesAreUnique guards against a copy-paste collision.
func TestDriverNamesAreUnique(t *testing.T) {
	seen := map[string]bool{}
	for _, spec := range ListSpecs() {
		if seen[spec.ID] {
			t.Errorf("plugin %s is listed more than once", spec.ID)
		}
		seen[spec.ID] = true
	}
}

// TestDriverSpecsExposeConsoleContract pins the JSON fields the console reads.
//
// These names are a wire contract between the server and the web UI. When the
// plugin registry moved to Spec, SupportsQuota became a method and silently
// vanished from the JSON, which would have disabled the "fetch balance" button
// for every channel without any test failing. Asserting on the encoded JSON,
// not on the Go struct, is what makes that detectable.
func TestDriverSpecsExposeConsoleContract(t *testing.T) {
	required := []string{
		`"driver"`,
		`"display_name"`,
		`"category"`,
		`"default_protocol"`,
		`"default_base_url"`,
		`"default_endpoints"`,
		`"supports_quota"`,
		`"builtin"`,
	}
	var raws []string
	var specIDs []string
	for _, spec := range ListSpecs() {
		raws = append(raws, marshalSpec(spec))
		specIDs = append(specIDs, spec.ID)
	}
	if len(raws) == 0 {
		t.Fatal("no plugins are installed")
	}
	for i, raw := range raws {
		for _, field := range required {
			if !strings.Contains(raw, field) {
				t.Errorf("plugin %s is missing %s from its JSON: %s", specIDs[i], field, raw)
			}
		}
	}

	// A plugin that declares quota must advertise it, and one that does not
	// must not. This is what decides whether the console shows the action.
	for _, spec := range ListSpecs() {
		if spec.HasQuota() && !spec.SupportsQuota {
			t.Errorf("plugin %s declares a quota endpoint but reports supports_quota=false", spec.ID)
		}
		if !spec.HasQuota() && spec.SupportsQuota {
			t.Errorf("plugin %s reports supports_quota=true without a quota endpoint", spec.ID)
		}
	}
}

// TestEndpointsForDriver covers the accessor the console uses.
func TestEndpointsForDriver(t *testing.T) {
	got := EndpointsForDriver(model.DriverGeneric)
	if len(got) == 0 {
		t.Fatal("generic plugin should declare endpoints")
	}
	if len(EndpointsForDriver(model.DriverDeepSeek)) != 1 {
		t.Errorf("deepseek should declare a single endpoint: %v", EndpointsForDriver(model.DriverDeepSeek))
	}
	// An unknown plugin falls back rather than returning nothing.
	if len(EndpointsForDriver("nonexistent")) == 0 {
		t.Error("an unknown plugin should fall back to a usable default")
	}
}

// TestGetFallsBackToGeneric keeps an unknown plugin from panicking.
func TestGetFallsBackToGeneric(t *testing.T) {
	d := Get("nonexistent-driver")
	if d == nil {
		t.Fatal("Get must never return nil")
	}
	if d.Spec().ID != model.DriverGeneric {
		t.Fatalf("expected the generic fallback, got %s", d.Spec().ID)
	}
	// Lookup, unlike Get, reports the truth so callers can distinguish a real
	// plugin from the fallback.
	if _, ok := Lookup("nonexistent-driver"); ok {
		t.Error("Lookup should not report an unknown id as installed")
	}
	if _, ok := Lookup(model.DriverGeneric); !ok {
		t.Error("Lookup should find the generic plugin")
	}
}

// TestBuiltinSpecsAreValid checks every shipped plugin passes its own
// validation, so a typo in a builtin table cannot ship a broken channel.
//
// It deliberately iterates the raw table rather than BuiltinSpecs(), because
// filtering by the flag under test would make a spec whose flag was never set
// silently skip validation — which is exactly how the flag regressed once.
func TestBuiltinSpecsAreValid(t *testing.T) {
	raw := builtinSpecs()
	if len(raw) < 12 {
		t.Fatalf("expected at least 12 builtin channel plugins, got %d", len(raw))
	}
	for _, spec := range raw {
		s := spec
		if err := s.Validate(); err != nil {
			t.Errorf("builtin plugin %s is invalid: %v", spec.ID, err)
		}
	}

	// And every one of them must actually be installed, flagged as builtin and
	// reportable to the console as such.
	for _, spec := range raw {
		d, ok := Lookup(spec.ID)
		if !ok {
			t.Errorf("builtin plugin %s is not installed", spec.ID)
			continue
		}
		if !d.Spec().Builtin {
			t.Errorf("plugin %s must report builtin=true so the console can "+
				"distinguish it from an externally loaded manifest", spec.ID)
		}
		if d.Spec().Source != "" {
			t.Errorf("builtin plugin %s must not carry a load source, got %q", spec.ID, d.Spec().Source)
		}
	}

	// BuiltinSpecs must be the complete builtin set, not a subset.
	if got := len(BuiltinSpecs()); got != len(raw) {
		t.Errorf("BuiltinSpecs returned %d plugins, want %d", got, len(raw))
	}
}

// TestManifestPluginsAreNotBuiltin keeps the two origins distinguishable, so a
// manifest that overrides a builtin is reported as an override rather than
// silently looking like it shipped in the binary.
func TestManifestPluginsAreNotBuiltin(t *testing.T) {
	isolateRegistry(t)
	dir := t.TempDir()
	writeManifest(t, dir, "ext.json", `{
	  "driver": "ext_vendor", "display_name": "Ext", "category": "proxy",
	  "default_base_url": "https://ext.example/v1", "auth": {"scheme": "none"}
	}`)
	if _, errs := LoadManifests(dir); len(errs) != 0 {
		t.Fatalf("load: %v", errs)
	}
	for _, spec := range ListSpecs() {
		if spec.ID != "ext_vendor" {
			continue
		}
		if spec.Builtin {
			t.Error("a manifest plugin must not report builtin=true")
		}
		if spec.Source == "" {
			t.Error("a manifest plugin must report where it was loaded from")
		}
		return
	}
	t.Fatal("ext_vendor missing from ListSpecs")
}
