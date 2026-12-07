package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/yambrouter/yambrouter/internal/driver"
)

// pluginDir returns the directory plugin manifests live in.
func (a *AdminHandler) pluginDir() string {
	if a.pluginDirPath != "" {
		return a.pluginDirPath
	}
	return driver.DefaultPluginDir
}

// SetPluginDir overrides where plugin manifests are read and written.
func (a *AdminHandler) SetPluginDir(dir string) { a.pluginDirPath = dir }

// PluginDetail is one plugin with its full configuration, for the console.
//
// It carries the source path and load status in addition to the Spec, because
// the questions an operator actually has are "where did this come from" and "is
// it the version I wrote", neither of which the Spec alone answers.
type PluginDetail struct {
	driver.Spec
	// File is the manifest path for an external plugin; empty for a builtin.
	File string `json:"file,omitempty"`
	// OverridesBuiltin is true when a manifest replaces a compiled-in plugin.
	OverridesBuiltin bool `json:"overrides_builtin,omitempty"`
	// Editable is true when the console may rewrite this plugin. Builtins are
	// not editable in place; editing one means creating an override.
	Editable bool `json:"editable"`
}

// ListPlugins returns every installed plugin with its provenance.
func (a *AdminHandler) ListPlugins(w http.ResponseWriter, r *http.Request) {
	specs := driver.ListSpecs()
	items := make([]PluginDetail, 0, len(specs))
	for _, s := range specs {
		d := PluginDetail{
			Spec: s,
			File: s.Source,
			// Compiled-in ids, not the installed list: an overridden builtin is
			// no longer "builtin", so the installed list cannot answer this.
			OverridesBuiltin: !s.Builtin && driver.OverridesBuiltin(s.ID),
			Editable:         !s.Builtin,
		}
		items = append(items, d)
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].Builtin != items[j].Builtin {
			return !items[i].Builtin // external plugins first: they are what changes
		}
		return items[i].DisplayName < items[j].DisplayName
	})

	jsonResponse(w, map[string]any{
		"items": items,
		"total": len(items),
		"dir":   a.pluginDir(),
		// Load errors are surfaced here rather than only in the startup log: a
		// manifest that failed to load is otherwise indistinguishable from one
		// that was never installed, which is the failure mode that wastes the
		// most operator time.
		"errors": driver.LoadErrors(),
		"counts": map[string]int{
			// Builtins are counted by what shipped in the binary, so the number
			// does not fall when an operator overrides one.
			"builtin":  len(driver.BuiltinIDs()),
			"external": countExternal(items),
		},
	})
}

func countExternal(items []PluginDetail) int {
	n := 0
	for _, it := range items {
		if !it.Builtin {
			n++
		}
	}
	return n
}

// GetPlugin returns one plugin's full configuration.
func (a *AdminHandler) GetPlugin(w http.ResponseWriter, r *http.Request) {
	id := pluginIDFromPath(r.URL.Path)
	if id == "" {
		jsonError(w, "missing plugin id", http.StatusBadRequest)
		return
	}
	spec, ok := driver.SpecFor(id)
	if !ok {
		jsonError(w, "plugin not found", http.StatusNotFound)
		return
	}
	jsonResponse(w, PluginDetail{
		Spec:             spec,
		File:             spec.Source,
		OverridesBuiltin: !spec.Builtin && driver.OverridesBuiltin(spec.ID),
		Editable:         !spec.Builtin,
	})
}

// PluginUpsertRequest is the console's editor payload.
//
// It accepts a Spec directly: the plugin file format and the API payload are the
// same shape, so the console can round-trip an exported plugin without a mapping
// layer that could drift from the on-disk format.
type PluginUpsertRequest struct {
	// Spec is the plugin definition.
	Spec driver.Spec `json:"spec"`
	// PreviousID renames an existing plugin when it differs from Spec.ID. Empty
	// means "no rename", which is distinct from an id that happens to be empty
	// (rejected by validation).
	PreviousID string `json:"previous_id,omitempty"`
	// DryRun validates and reports the resulting configuration without writing
	// anything, so the editor can show what would happen before it happens.
	DryRun bool `json:"dry_run,omitempty"`
}

// SavePlugin creates or updates a plugin manifest.
func (a *AdminHandler) SavePlugin(w http.ResponseWriter, r *http.Request) {
	var req PluginUpsertRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}

	spec := req.Spec
	spec.Builtin = false
	spec.Source = ""
	if err := spec.Validate(); err != nil {
		jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}
	if spec.ID == driver.DriverGenericID() {
		// The generic plugin is the fallback every unknown driver resolves to;
		// redefining it would change the behaviour of every unrecognised
		// channel, not just this one.
		jsonError(w, `the built-in "generic" plugin cannot be redefined; create a new plugin instead`, http.StatusBadRequest)
		return
	}

	dir := a.pluginDir()
	path, err := a.pluginPath(spec.ID)
	if err != nil {
		jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}

	// Serialize exactly the shape the loader accepts, so what the console writes
	// is byte-identical to a hand-written manifest.
	blob, err := json.MarshalIndent(spec, "", "  ")
	if err != nil {
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	blob = append(blob, '\n')

	if req.DryRun {
		jsonResponse(w, map[string]any{
			"dry_run":  true,
			"valid":    true,
			"id":       spec.ID,
			"path":     path,
			"manifest": string(blob),
		})
		return
	}

	if err := os.MkdirAll(dir, 0o755); err != nil {
		// The raw OS error ("permission denied") gives an operator nothing to
		// act on. In a container this almost always means the plugin directory
		// is not under a writable volume, which is worth saying.
		jsonError(w, fmt.Sprintf(
			"cannot create plugin directory %s: %v — the directory must be writable by the gateway process (in a container, mount it under the data volume and set plugin_dir accordingly)",
			dir, err), http.StatusInternalServerError)
		return
	}

	// A rename removes the old file so two manifests cannot define the same
	// channel under different filenames, which would make the effective
	// definition depend on load order.
	if prev := strings.TrimSpace(req.PreviousID); prev != "" && prev != spec.ID {
		if oldPath, perr := a.pluginPath(prev); perr == nil {
			if _, statErr := os.Stat(oldPath); statErr == nil {
				if rmErr := os.Remove(oldPath); rmErr != nil {
					jsonError(w, fmt.Sprintf("cannot remove previous manifest: %v", rmErr), http.StatusInternalServerError)
					return
				}
			}
		}
	}

	// Write to a temporary file and rename, so a crash mid-write cannot leave a
	// truncated manifest that fails to load on the next reload.
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, blob, 0o644); err != nil {
		jsonError(w, fmt.Sprintf(
			"cannot write manifest to %s: %v — the plugin directory must be writable by the gateway process",
			dir, err), http.StatusInternalServerError)
		return
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		jsonError(w, fmt.Sprintf("cannot install manifest: %v", err), http.StatusInternalServerError)
		return
	}

	// Reload so the change takes effect immediately. Without this the operator
	// would have to restart, which is the workflow this feature exists to remove.
	_, errs := driver.Reload(dir)
	resp := map[string]any{
		"status": "success",
		"id":     spec.ID,
		"path":   path,
		"errors": errStrings(errs),
	}
	jsonResponse(w, resp)
}

// DeletePlugin removes a plugin manifest.
//
// Only external plugins can be deleted. A builtin is part of the binary, so
// "deleting" it could only mean restoring its default definition, which is what
// SavePlugin with the builtin's id as PreviousID already does.
func (a *AdminHandler) DeletePlugin(w http.ResponseWriter, r *http.Request) {
	id := pluginIDFromPath(r.URL.Path)
	if id == "" {
		jsonError(w, "missing plugin id", http.StatusBadRequest)
		return
	}
	spec, ok := driver.SpecFor(id)
	if !ok {
		jsonError(w, "plugin not found", http.StatusNotFound)
		return
	}
	if spec.Builtin {
		jsonError(w, "built-in plugins cannot be deleted; edit one to create an override, or reset it to its default", http.StatusBadRequest)
		return
	}

	// Count how many channels depend on this plugin, so the response can warn
	// instead of leaving the operator to discover it later. The channels are not
	// deleted: they fall back to the generic plugin, which changes their
	// behaviour, so the operator should decide deliberately.
	affected, _ := a.channelsUsingDriver(id)

	path, err := a.pluginPath(id)
	if err != nil {
		jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		jsonError(w, fmt.Sprintf("cannot remove manifest: %v", err), http.StatusInternalServerError)
		return
	}
	_, errs := driver.Reload(a.pluginDir())

	jsonResponse(w, map[string]any{
		"status": "success",
		"id":     id,
		"errors": errStrings(errs),
		// Reported because deleting a plugin in use silently degrades those
		// channels to the generic fallback.
		"affected_channels": affected,
		"warning": func() string {
			if affected > 0 {
				return fmt.Sprintf("%d channel(s) referenced this plugin and now fall back to the generic plugin", affected)
			}
			return ""
		}(),
	})
}

// ReloadPlugins re-reads the plugin directory.
//
// It exists so an operator can install a manifest by other means (a config
// management system, a sidecar) and apply it without a restart.
func (a *AdminHandler) ReloadPlugins(w http.ResponseWriter, r *http.Request) {
	dir := a.pluginDir()
	loaded, errs := driver.Reload(dir)
	jsonResponse(w, map[string]any{
		"status": "success",
		"dir":    dir,
		"loaded": len(loaded),
		"errors": errStrings(errs),
	})
}

// ValidatePlugin checks a plugin definition without saving it, so the editor can
// report a problem while it is still being typed.
func (a *AdminHandler) ValidatePlugin(w http.ResponseWriter, r *http.Request) {
	var spec driver.Spec
	if err := json.NewDecoder(r.Body).Decode(&spec); err != nil {
		jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}
	spec.Builtin = false
	if err := spec.Validate(); err != nil {
		jsonResponse(w, map[string]any{"valid": false, "error": err.Error()})
		return
	}
	// Report the defaults the server would apply, so the editor can show the
	// effective configuration rather than leaving the operator to guess.
	jsonResponse(w, map[string]any{
		"valid":              true,
		"normalized":         spec,
		"would_override":     driver.IsBuiltinID(spec.ID),
		"ends_in_file":       driver.ManifestFile(spec.ID),
		"effective_protocol": spec.DefaultProtocol,
	})
}

// pluginIDFromPath extracts the id from a plugin admin route.
func pluginIDFromPath(p string) string {
	for _, prefix := range []string{"/api/v1/plugins/", "/api/v1/plugins"} {
		if strings.HasPrefix(p, prefix) {
			id := strings.Trim(strings.TrimPrefix(p, prefix), "/")
			if i := strings.Index(id, "/"); i >= 0 {
				id = id[:i]
			}
			return id
		}
	}
	return ""
}

// pluginPath resolves a manifest path for a plugin id, refusing anything that
// could escape the plugin directory.
//
// Spec.Validate already restricts ids to lowercase alphanumerics plus '_' and
// '-', so a traversal is not reachable through the API today. The check is
// repeated here because this is the function that actually touches the file
// system, and a future relaxation of id validation must not silently turn into
// an arbitrary-file-write.
func (a *AdminHandler) pluginPath(id string) (string, error) {
	if strings.TrimSpace(id) == "" {
		return "", fmt.Errorf("plugin id is required")
	}
	if strings.ContainsAny(id, `/\`) || strings.Contains(id, "..") {
		return "", fmt.Errorf("plugin id %q must not contain a path separator", id)
	}
	for _, r := range id {
		if !(r == '_' || r == '-' || (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9')) {
			return "", fmt.Errorf("plugin id %q must be lowercase alphanumeric with '_' or '-'", id)
		}
	}
	dir := a.pluginDir()
	if strings.TrimSpace(dir) == "" {
		return "", fmt.Errorf("no plugin directory is configured")
	}
	// Resolve the directory once so the containment check compares absolute,
	// symlink-free paths.
	base, err := filepath.Abs(dir)
	if err != nil {
		return "", fmt.Errorf("invalid plugin directory: %w", err)
	}
	full := filepath.Join(base, driver.ManifestFile(id))
	// Belt and braces: the joined path must still be inside the base.
	if !strings.HasPrefix(full, base+string(filepath.Separator)) {
		return "", fmt.Errorf("plugin path escapes the plugin directory")
	}
	return full, nil
}

// channelsUsingDriver counts providers configured with a driver id.
func (a *AdminHandler) channelsUsingDriver(id string) (int, error) {
	list, err := a.store.ListProviders()
	if err != nil {
		return 0, err
	}
	n := 0
	for _, p := range list {
		if p.Driver == id {
			n++
		}
	}
	return n, nil
}

func errStrings(errs []error) []string {
	out := make([]string, 0, len(errs))
	for _, e := range errs {
		out = append(out, e.Error())
	}
	return out
}
