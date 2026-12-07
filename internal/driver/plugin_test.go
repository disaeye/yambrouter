package driver

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/yambrouter/yambrouter/internal/model"
)

// TestNewChannelTypeNeedsNoCodeChange is the load-bearing test of the plugin
// architecture: it introduces a vendor this repository has never heard of,
// using nothing but a manifest, and asserts the result is indistinguishable
// from a compiled-in channel.
//
// It deliberately does not reference any vendor constant. If a future change
// makes adding a channel require editing a list in Go, this test stops
// compiling or fails, which is the point.
func TestNewChannelTypeNeedsNoCodeChange(t *testing.T) {
	isolateRegistry(t)
	const id = "acme_test_vendor"

	// 1. A vendor arrives as data only.
	manifest := `{
	  "driver": "acme_test_vendor",
	  "display_name": "Acme AI",
	  "category": "aggregator",
	  "default_protocol": "openai.chat",
	  "default_base_url": "https://api.acme.example/v1",
	  "default_endpoints": ["openai.chat", "anthropic.messages"],
	  "default_models": "acme-large, acme-small",
	  "description": "A vendor that did not exist when this binary was built",
	  "auth": {"scheme": "bearer"},
	  "probe": {"path": "/v1/models"},
	  "quota": {
	    "path": "/v1/billing",
	    "type": "currency",
	    "currency": "USD",
	    "total": "data.limit",
	    "used": "data.spent",
	    "derive": "remaining=total-used"
	  }
	}`

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "acme.json"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}

	loaded, errs := LoadManifests(dir)
	if len(errs) != 0 {
		t.Fatalf("manifest rejected: %v", errs)
	}
	if len(loaded) != 1 || loaded[0].ID != id {
		t.Fatalf("expected one loaded plugin %q, got %+v", id, loaded)
	}

	// 2. It resolves through the same accessors the router and console use.
	d, ok := Lookup(id)
	if !ok {
		t.Fatalf("plugin %s is not resolvable", id)
	}
	if got := d.Spec().Category; got != CategoryAggregator {
		t.Errorf("category: got %q", got)
	}
	if got := EndpointsForDriver(id); len(got) != 2 {
		t.Errorf("expected the declared capability surface, got %v", got)
	}
	if got := DefaultProtocolFor(id); got != "openai.chat" {
		t.Errorf("default protocol: got %q", got)
	}

	// 3. It appears in the console's list without being in any hardcoded table.
	found := false
	for _, spec := range ListSpecs() {
		if spec.ID == id {
			found = true
			if spec.Builtin {
				t.Error("a manifest plugin must not claim to be builtin")
			}
			if !spec.HasQuota() {
				t.Error("the manifest declared quota support")
			}
		}
	}
	if !found {
		t.Fatalf("plugin %s missing from ListSpecs", id)
	}

	// 4. It routes: canonical endpoint + auth headers match the declaration.
	p := &model.Provider{ID: "p1", Driver: id, APIKey: "secret-key"}
	if got := d.CanonicalEndpoint(p, "/v1/chat/completions"); got != "https://api.acme.example/v1/chat/completions" {
		t.Errorf("canonical endpoint: got %q", got)
	}
	h := http.Header{}
	d.ApplyHeaders(p, &h)
	if got := h.Get("Authorization"); got != "Bearer secret-key" {
		t.Errorf("auth header: got %q", got)
	}
}

// TestQuotaSpecParsesVendorShapes verifies the declarative quota reader against
// the response shapes real vendors actually return: nested objects, arrays,
// quoted numbers, points needing a scale, and unlimited flags.
func TestQuotaSpecParsesVendorShapes(t *testing.T) {
	cases := []struct {
		name  string
		spec  QuotaSpec
		body  string
		check func(t *testing.T, q *model.ProviderQuota)
	}{
		{
			name: "nested object with derived remaining",
			spec: QuotaSpec{
				Path: "/credits", Type: model.QuotaTypeCurrency, Currency: "USD",
				Total: "data.total_credits", Used: "data.total_usage",
				Derive: "remaining=total-used",
			},
			body: `{"data":{"total_credits":100.0,"total_usage":40.0}}`,
			check: func(t *testing.T, q *model.ProviderQuota) {
				if q.Remaining != 60 {
					t.Errorf("remaining: got %v", q.Remaining)
				}
				if q.UsagePercent != 40 {
					t.Errorf("usage: got %v", q.UsagePercent)
				}
			},
		},
		{
			name: "array element and quoted numbers",
			spec: QuotaSpec{
				Path: "/user/balance", Type: model.QuotaTypeCurrency, Currency: "CNY",
				Total:     "balance_infos[0].topped_up_balance",
				Remaining: "balance_infos[0].total_balance",
				Available: "is_available",
			},
			body: `{"is_available":true,"balance_infos":[{"currency":"CNY","total_balance":"88.50","topped_up_balance":"78.50"}]}`,
			check: func(t *testing.T, q *model.ProviderQuota) {
				if q.Remaining != 88.50 {
					t.Errorf("remaining: got %v", q.Remaining)
				}
				if q.Total != 78.50 {
					t.Errorf("total: got %v", q.Total)
				}
				if q.IsDepleted {
					t.Error("an available account must not read as depleted")
				}
			},
		},
		{
			name: "scale converts points to currency",
			spec: QuotaSpec{
				Path: "/api/token/key_info", Type: model.QuotaTypePoints, Currency: "USD",
				Scale: 500000, Remaining: "data.remain_quota", Used: "data.used_quota",
				Derive: "total=remaining+used",
			},
			body: `{"data":{"remain_quota":2500000.0,"used_quota":2500000.0}}`,
			check: func(t *testing.T, q *model.ProviderQuota) {
				if q.Remaining != 5.0 || q.Used != 5.0 || q.Total != 10.0 {
					t.Errorf("scaled amounts wrong: r=%v u=%v t=%v", q.Remaining, q.Used, q.Total)
				}
			},
		},
		{
			name: "unlimited flag supersedes numbers",
			spec: QuotaSpec{
				Path: "/api/token/key_info", Type: model.QuotaTypePoints,
				Remaining: "data.remain_quota", Unlimited: "data.unlimited_quota",
			},
			body: `{"data":{"remain_quota":0,"unlimited_quota":true}}`,
			check: func(t *testing.T, q *model.ProviderQuota) {
				if q.Type != model.QuotaTypeUnlimited {
					t.Errorf("expected unlimited, got %v", q.Type)
				}
				if q.IsDepleted {
					t.Error("an unlimited account must not read as depleted")
				}
			},
		},
		{
			name: "success flag false is an error, not a zero balance",
			spec: QuotaSpec{
				Path: "/api/token/key_info", Type: model.QuotaTypePoints,
				Remaining: "data.remain_quota", Success: "success", Message: "message",
			},
			body:  `{"success":false,"message":"invalid token","data":{"remain_quota":0}}`,
			check: nil, // asserted separately below
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			q, err := c.spec.Parse([]byte(c.body))
			if c.check == nil {
				if err == nil {
					t.Fatal("a failed upstream call must surface as an error, " +
						"otherwise a valid key looks depleted and trips failover")
				}
				if err.Error() != "invalid token" {
					t.Errorf("error should carry the upstream message, got %q", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("parse: %v", err)
			}
			c.check(t, q)
		})
	}
}

// TestManifestOverridesBuiltin lets an operator retarget a shipped channel
// (for example pointing a builtin at an internal mirror) without a rebuild.
func TestManifestOverridesBuiltin(t *testing.T) {
	isolateRegistry(t)
	const id = "override_probe_vendor"
	dir := t.TempDir()
	writeManifest(t, dir, "a.json", `{
	  "driver": "`+id+`",
	  "display_name": "First",
	  "category": "proxy",
	  "default_base_url": "https://first.example/v1",
	  "auth": {"scheme": "none"},
	  "probe": {"path": "/v1/models"}
	}`)
	if _, errs := LoadManifests(dir); len(errs) != 0 {
		t.Fatalf("load: %v", errs)
	}

	dir2 := t.TempDir()
	writeManifest(t, dir2, "b.json", `{
	  "driver": "`+id+`",
	  "display_name": "Second",
	  "category": "proxy",
	  "default_base_url": "https://second.example/v1",
	  "auth": {"scheme": "none"},
	  "probe": {"path": "/v1/models"}
	}`)
	if _, errs := LoadManifests(dir2); len(errs) != 0 {
		t.Fatalf("override: %v", errs)
	}

	d, ok := Lookup(id)
	if !ok {
		t.Fatalf("%s disappeared after override", id)
	}
	if got := d.Spec().DefaultBaseURL; got != "https://second.example/v1" {
		t.Errorf("override did not take effect: %q", got)
	}
	if got := d.Spec().DisplayName; got != "Second" {
		t.Errorf("display name: %q", got)
	}
}

// TestBadManifestDoesNotRemoveOtherChannels pins the failure isolation: one
// malformed file must not cost the operator every other custom channel.
func TestBadManifestDoesNotRemoveOtherChannels(t *testing.T) {
	isolateRegistry(t)
	dir := t.TempDir()
	writeManifest(t, dir, "good.json", `{
	  "driver": "good_vendor", "display_name": "Good", "category": "proxy",
	  "default_base_url": "https://good.example/v1", "auth": {"scheme": "none"}
	}`)
	writeManifest(t, dir, "broken.json", `{"driver": "broken_vendor", "display_name":`)
	writeManifest(t, dir, "invalid.json", `{
	  "driver": "invalid_vendor", "display_name": "Nope",
	  "default_protocol": "not.a.protocol", "auth": {"scheme": "none"}
	}`)
	writeManifest(t, dir, "unknown_field.json", `{
	  "driver": "unknown_field_vendor", "display_name": "Typo",
	  "base_url_typo": "https://x.example", "auth": {"scheme": "none"}
	}`)

	loaded, errs := LoadManifests(dir)
	if len(loaded) != 1 || loaded[0].ID != "good_vendor" {
		t.Fatalf("the valid manifest should still load, got %+v", loaded)
	}
	// The typo'd field must be rejected rather than silently ignored, which
	// would leave the operator believing their setting took effect.
	if len(errs) != 3 {
		t.Errorf("expected 3 rejected manifests, got %d: %v", len(errs), errs)
	}
	if _, ok := Lookup("good_vendor"); !ok {
		t.Error("the valid plugin must remain installed")
	}
}

// TestManifestDrivesRealRequests proves a manifest-only plugin performs an
// actual health probe and quota fetch against a live server.
func TestManifestDrivesRealRequests(t *testing.T) {
	isolateRegistry(t)
	var probeHits, quotaHits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			probeHits++
			if got := r.Header.Get("Authorization"); got != "Bearer k" {
				t.Errorf("probe auth: %q", got)
			}
			w.WriteHeader(http.StatusOK)
		case "/v1/billing":
			quotaHits++
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":{"limit":20,"spent":5}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	writeManifest(t, dir, "live.json", `{
	  "driver": "live_vendor", "display_name": "Live", "category": "aggregator",
	  "default_base_url": "`+srv.URL+`/v1", "auth": {"scheme": "bearer"},
	  "probe": {"path": "/v1/models"},
	  "quota": {"path": "/v1/billing", "type": "currency", "currency": "USD",
	            "total": "data.limit", "used": "data.spent",
	            "derive": "remaining=total-used"}
	}`)
	if _, errs := LoadManifests(dir); len(errs) != 0 {
		t.Fatalf("load: %v", errs)
	}
	d, _ := Lookup("live_vendor")
	p := &model.Provider{ID: "p", BaseURL: srv.URL + "/v1", APIKey: "k"}

	if _, err := d.Ping(context.Background(), p); err != nil {
		t.Fatalf("ping: %v", err)
	}
	q, err := d.FetchQuota(context.Background(), p)
	if err != nil {
		t.Fatalf("quota: %v", err)
	}
	if q.Remaining != 15 {
		t.Errorf("remaining should be derived as 20-5=15, got %v", q.Remaining)
	}
	if probeHits != 1 || quotaHits != 1 {
		t.Errorf("expected one probe and one quota call, got %d/%d", probeHits, quotaHits)
	}
}

// TestBuiltinVendorsStillWork guards the migration: moving the builtin vendors
// from Go code into declarative specs must not change their observable
// behaviour.
func TestBuiltinVendorsStillWork(t *testing.T) {
	// DeepSeek: array-based balance with quoted strings and a currency field.
	ds := Get(model.DriverDeepSeek)
	spec := ds.Spec()
	if spec.DefaultBaseURL != "https://api.deepseek.com" {
		t.Errorf("deepseek base url regressed: %q", spec.DefaultBaseURL)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/user/balance" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"is_available":true,"balance_infos":[{"currency":"CNY","total_balance":"88.50","topped_up_balance":"88.50"}]}`))
	}))
	defer srv.Close()

	q, err := ds.FetchQuota(context.Background(), &model.Provider{BaseURL: srv.URL, APIKey: "k"})
	if err != nil {
		t.Fatalf("deepseek quota: %v", err)
	}
	if q.Currency != "CNY" || q.Remaining != 88.50 {
		t.Errorf("deepseek quota regressed: currency=%q remaining=%v", q.Currency, q.Remaining)
	}

	// OpenRouter: the base URL may or may not carry /api/v1, and both must
	// resolve to the credits endpoint.
	or := Get(model.DriverOpenRouter)
	var gotPath string
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		_, _ = w.Write([]byte(`{"data":{"total_credits":100,"total_usage":40}}`))
	}))
	defer srv2.Close()
	if _, err := or.FetchQuota(context.Background(), &model.Provider{BaseURL: srv2.URL, APIKey: "k"}); err != nil {
		t.Fatalf("openrouter quota: %v", err)
	}
	if gotPath != "/api/v1/credits" {
		t.Errorf("openrouter should reach /api/v1/credits when the base omits it, got %q", gotPath)
	}

	// New-API: points are scaled to USD.
	na := Get(model.DriverNewAPI)
	srv3 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/token/key_info" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"success":true,"data":{"remain_quota":2500000.0,"used_quota":2500000.0,"unlimited_quota":false}}`))
	}))
	defer srv3.Close()
	q3, err := na.FetchQuota(context.Background(), &model.Provider{BaseURL: srv3.URL + "/v1", APIKey: "k"})
	if err != nil {
		t.Fatalf("new-api quota: %v", err)
	}
	if q3.Remaining != 5.0 || q3.Total != 10.0 {
		t.Errorf("new-api scaling regressed: r=%v t=%v", q3.Remaining, q3.Total)
	}
}

// TestExportedManifestsRoundTrip verifies the documented path from a builtin
// to a customised channel: export, edit, reload.
func TestExportedManifestsRoundTrip(t *testing.T) {
	isolateRegistry(t)
	exported := ExportedManifests(true)
	if len(exported) == 0 {
		t.Fatal("expected builtin plugins to be exportable")
	}
	dir := t.TempDir()
	found := false
	for i, spec := range exported {
		if spec.ID != model.DriverDeepSeek {
			continue
		}
		found = true
		if spec.Builtin || spec.Source != "" {
			t.Error("exported manifests must not carry installation state")
		}
		writeManifest(t, dir, "ds.json", marshalSpec(spec))
		_ = i
	}
	if !found {
		t.Fatal("deepseek should be exportable")
	}
	loaded, errs := LoadManifests(dir)
	if len(errs) != 0 {
		t.Fatalf("an exported manifest must reload cleanly: %v", errs)
	}
	if len(loaded) != 1 || loaded[0].ID != model.DriverDeepSeek {
		t.Fatalf("round trip failed: %+v", loaded)
	}
}

// TestPluginDirWithNoFilesIsNotAnError keeps a missing plugin directory from
// failing startup.
func TestPluginDirWithNoFilesIsNotAnError(t *testing.T) {
	if loaded, errs := LoadManifests(filepath.Join(t.TempDir(), "does-not-exist")); len(loaded) != 0 || len(errs) != 0 {
		t.Errorf("a missing plugin dir should be a no-op, got %v / %v", loaded, errs)
	}
	if loaded, errs := LoadManifests(""); len(loaded) != 0 || len(errs) != 0 {
		t.Errorf("an empty plugin dir should be a no-op, got %v / %v", loaded, errs)
	}
}

func writeManifest(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// isolateRegistry snapshots the registry and restores it when the test ends.
//
// Installing a manifest mutates process-wide registry state, and a manifest is
// allowed to override a builtin. Without this, a test that installs plugins
// leaks that state into every later test, which is how a builtin once ended up
// reporting itself as an external plugin.
func isolateRegistry(t *testing.T) {
	t.Helper()
	snap := snapshotRegistry()
	t.Cleanup(snap.restore)
}
