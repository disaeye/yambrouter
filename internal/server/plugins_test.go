package server

import (
	"context"
	"encoding/json"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
)

// TestServerLoadsChannelPluginsFromDisk is the end-to-end contract of the
// plugin system: a channel type the binary has never heard of, described only
// by a manifest on disk, is installed at startup and served by the same API the
// console reads.
//
// It exercises the real startup path (NewServer through the HTTP mux) rather
// than calling the registry directly, because the integration is precisely
// what unit tests of the registry cannot prove.
func TestServerLoadsChannelPluginsFromDisk(t *testing.T) {
	pluginDir := t.TempDir()
	manifest := `{
	  "driver": "e2e_vendor",
	  "display_name": "E2E Vendor",
	  "category": "aggregator",
	  "default_protocol": "openai.chat",
	  "default_base_url": "https://e2e.example/v1",
	  "default_endpoints": ["openai.chat", "anthropic.messages"],
	  "description": "installed from a manifest at startup",
	  "auth": {"scheme": "bearer"},
	  "probe": {"path": "/v1/models"}
	}`
	if err := os.WriteFile(filepath.Join(pluginDir, "e2e.json"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}

	srv, err := NewServer(Config{
		Port:          0,
		DBPath:        filepath.Join(t.TempDir(), "e2e.db"),
		ProbeInterval: -1, // disable background probing
		PluginDir:     pluginDir,
	}, nil)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	defer srv.Shutdown(context.Background())

	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/api/v1/drivers")
	if err != nil {
		t.Fatalf("GET /api/v1/drivers: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d: %s", resp.StatusCode, body)
	}

	var payload struct {
		Items []struct {
			Driver      string   `json:"driver"`
			DisplayName string   `json:"display_name"`
			Builtin     bool     `json:"builtin"`
			Source      string   `json:"source"`
			Endpoints   []string `json:"default_endpoints"`
		} `json:"items"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("decode: %v (%s)", err, body)
	}

	var found bool
	builtins := 0
	for _, item := range payload.Items {
		if item.Builtin {
			builtins++
		}
		if item.Driver == "e2e_vendor" {
			found = true
			if item.DisplayName != "E2E Vendor" {
				t.Errorf("display name: %q", item.DisplayName)
			}
			if item.Builtin {
				t.Error("a manifest plugin must not be reported as builtin")
			}
			if item.Source == "" {
				t.Error("a manifest plugin should report where it came from")
			}
			if len(item.Endpoints) != 2 {
				t.Errorf("capability surface: %v", item.Endpoints)
			}
		}
	}
	if !found {
		t.Fatalf("the manifest channel is not exposed by the API: %s", body)
	}
	if builtins < 12 {
		t.Errorf("expected the compiled-in channels to remain available, got %d builtins", builtins)
	}
}

// TestUnknownAPIPathIsNotFoundNotSilentSuccess pins the fix for a bug where an
// unmatched /api/ route fell through to the SPA handler, which returned a bare
// 200 OK with an empty body.
//
// That made a wrong method or mistyped path look like success. It is how the
// console's key enable/disable call sat broken: it POSTed to a PUT-only route
// and received 200, so the failure was invisible until someone noticed the key
// was still active.
func TestUnknownAPIPathIsNotFoundNotSilentSuccess(t *testing.T) {
	srv, err := NewServer(Config{
		Port:          0,
		DBPath:        filepath.Join(t.TempDir(), "spa.db"),
		ProbeInterval: -1,
	}, spaTestFS())
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	defer srv.Shutdown(context.Background())

	cases := []struct {
		name   string
		method string
		path   string
		want   int
	}{
		{"wrong method on a real route", http.MethodPost, "/api/v1/keys/x", http.StatusNotFound},
		{"unknown api route", http.MethodGet, "/api/v1/does-not-exist", http.StatusNotFound},
		{"unknown v1 route", http.MethodPost, "/v1/does-not-exist", http.StatusNotFound},
		// /v1beta/models/{model} is a real route, so it must NOT 404. It rejects
		// the empty body instead, which proves the request reached the handler
		// rather than the SPA fallback.
		{"registered v1beta route reaches its handler", http.MethodPost, "/v1beta/models/foo", http.StatusBadRequest},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			req := httptest.NewRequest(c.method, c.path, nil)
			rec := httptest.NewRecorder()
			srv.Handler().ServeHTTP(rec, req)
			if rec.Code != c.want {
				t.Errorf("%s %s: got %d, want %d (an unmatched API route must not "+
					"report success)", c.method, c.path, rec.Code, c.want)
			}
		})
	}
}

// TestSPARouteStillServesIndex keeps the 404 fix from breaking client-side
// routing, which legitimately serves index.html for arbitrary paths.
func TestSPARouteStillServesIndex(t *testing.T) {
	srv, err := NewServer(Config{
		Port:          0,
		DBPath:        filepath.Join(t.TempDir(), "spa2.db"),
		ProbeInterval: -1,
	}, spaTestFS())
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	defer srv.Shutdown(context.Background())

	for _, p := range []string{"/", "/providers", "/some/deep/spa/route"} {
		req := httptest.NewRequest(http.MethodGet, p, nil)
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Errorf("GET %s: got %d, want 200", p, rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "index") {
			t.Errorf("GET %s should serve the SPA shell, got %q", p, rec.Body.String())
		}
	}
}

// spaTestFS builds a minimal web filesystem: an index.html plus one asset.
func spaTestFS() fs.FS {
	return fstest.MapFS{
		"index.html":    &fstest.MapFile{Data: []byte("<html>index</html>")},
		"favicon.svg":   &fstest.MapFile{Data: []byte("<svg/>")},
		"assets/app.js": &fstest.MapFile{Data: []byte("console.log(1)")},
	}
}

// TestServerWithoutPluginDirStarts keeps a missing plugin directory from
// breaking startup, which is the default for a plain deployment.
func TestServerWithoutPluginDirStarts(t *testing.T) {
	srv, err := NewServer(Config{
		Port:          0,
		DBPath:        filepath.Join(t.TempDir(), "noplugins.db"),
		ProbeInterval: -1,
		PluginDir:     filepath.Join(t.TempDir(), "absent"),
	}, nil)
	if err != nil {
		t.Fatalf("NewServer should tolerate an absent plugin dir: %v", err)
	}
	defer srv.Shutdown(context.Background())

	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	resp, err := http.Get(ts.URL + "/api/v1/drivers")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(body), "generic") {
		t.Errorf("the builtin channels should still be listed: %s", body)
	}
}
