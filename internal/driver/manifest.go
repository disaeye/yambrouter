package driver

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/yambrouter/yambrouter/internal/llm/codec"
	"github.com/yambrouter/yambrouter/internal/model"
)

// manifestDriver implements Driver entirely from a Spec.
//
// This is what makes a channel type data rather than code. The behaviours that
// genuinely differ between vendors — where the credential goes, which path
// answers a health check, how a balance is shaped — are all expressible in a
// Spec, so a vendor with a JSON API needs no Go at all. Vendors whose API is
// unusual still implement Driver directly in Go; both kinds live in the same
// registry and are indistinguishable to the router.
type manifestDriver struct {
	spec Spec
}

// NewManifestDriver validates a spec and returns a Driver for it.
func NewManifestDriver(spec Spec) (Driver, error) {
	spec.Builtin = false
	if err := spec.Validate(); err != nil {
		return nil, err
	}
	return &manifestDriver{spec: spec}, nil
}

// Spec returns the plugin's declarative metadata.
//
// SupportsQuota is derived on the way out so it can never disagree with the
// declared quota spec, however the plugin was installed.
func (d *manifestDriver) Spec() Spec {
	s := d.spec
	s.SupportsQuota = s.HasQuota()
	return s
}

// CanonicalEndpoint resolves an upstream URL using the plugin's conventions.
func (d *manifestDriver) CanonicalEndpoint(p *model.Provider, targetPath string) string {
	return joinVersionedPath(canonicalBase(d.spec, p), targetPath)
}

// ApplyHeaders sets the credential and any operator-defined headers.
func (d *manifestDriver) ApplyHeaders(p *model.Provider, target *http.Header) {
	auth := d.spec.Auth
	if err := auth.Normalize(); err != nil {
		auth = Auth{Scheme: AuthBearer, Header: "Authorization", Prefix: "Bearer "}
	}
	// Clear the opposite convention so a provider switched from Anthropic to
	// OpenAI does not send both credentials upstream.
	switch auth.Scheme {
	case AuthBearer:
		target.Del("x-api-key")
	case AuthXAPIKey:
		target.Del("Authorization")
	}
	auth.Apply(p.APIKey, headerSetter{*target}, nil)
	if p.Meta != nil {
		for k, v := range p.Meta.CustomHeaders {
			target.Set(k, v)
		}
	}
}

// Ping probes the plugin's declared health endpoint.
func (d *manifestDriver) Ping(ctx context.Context, p *model.Provider) (int64, error) {
	if d.spec.Probe.Path == "" {
		return 0, fmt.Errorf("%s declares no health-check endpoint", d.spec.ID)
	}
	target, err := probeURL(d.spec, p)
	if err != nil {
		return 0, err
	}
	method := d.spec.Probe.Method
	if method == "" {
		method = http.MethodGet
	}
	req, err := http.NewRequestWithContext(ctx, method, target, nil)
	if err != nil {
		return 0, err
	}
	ApplyAuth(d.spec, p, req)
	return measurePingWithClient(ctx, clientFor(p), req)
}

// FetchQuota reads the balance using the plugin's declared field mapping.
func (d *manifestDriver) FetchQuota(ctx context.Context, p *model.Provider) (*model.ProviderQuota, error) {
	if d.spec.Quota == nil || d.spec.Quota.Path == "" {
		return nil, fmt.Errorf("%s does not support automated quota fetching", d.spec.ID)
	}
	target, err := quotaURL(d.spec, p)
	if err != nil {
		return nil, err
	}
	method := d.spec.Quota.Method
	if method == "" {
		method = http.MethodGet
	}
	req, err := http.NewRequestWithContext(ctx, method, target, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")

	// A quota endpoint often sits outside the API prefix and authenticates
	// differently from the inference path, so it may override auth.
	authSpec := d.spec
	if d.spec.Quota.Auth != nil {
		authSpec.Auth = *d.spec.Quota.Auth
	}
	ApplyAuth(authSpec, p, req)

	client := clientFor(p)
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, err := readBounded(resp.Body, 1<<20)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s quota returned status %d: %s",
			d.spec.ID, resp.StatusCode, truncate(string(body), 200))
	}
	return d.spec.Quota.Parse(body)
}

// ClassifyRetry decides whether an upstream error should trigger failover.
//
// It delegates to the shared classifier so every plugin inherits the same
// detection of depleted balances, context overflows and overload, rather than
// each re-deriving a narrower rule.
func (d *manifestDriver) ClassifyRetry(statusCode int, bodySnippet string) bool {
	return classifyRetry(statusCode, bodySnippet)
}

// classifyRetry is the shared retry policy for every plugin.
func classifyRetry(statusCode int, bodySnippet string) bool {
	typ, _ := codec.ClassifyByStatus(statusCode, bodySnippet)
	switch typ {
	case "rate_limit", "quota", "overloaded", "server", "network", "model_not_found", "context_length":
		return true
	case "invalid_request":
		// Some gateways report a missing model as a validation error.
		return codec.IsModelNotFoundMessage(bodySnippet)
	default:
		return false
	}
}

// readBounded reads at most limit bytes so a hostile or broken upstream cannot
// exhaust memory during a health check.
func readBounded(r io.Reader, limit int64) ([]byte, error) {
	limited := io.LimitReader(r, limit+1)
	buf, err := io.ReadAll(limited)
	if err != nil {
		return nil, err
	}
	if int64(len(buf)) > limit {
		return nil, fmt.Errorf("response exceeds %d bytes", limit)
	}
	return buf, nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}

// --- Manifest loading --------------------------------------------------------

// Manifest is the on-disk form of a channel plugin.
//
// A manifest lets an operator add a channel type the binary does not know
// about without recompiling it:
//
//	{"driver":"acme","display_name":"Acme AI","category":"aggregator",
//	 "default_protocol":"openai.chat",
//	 "default_base_url":"https://api.acme.example/v1",
//	 "auth":{"scheme":"bearer"},
//	 "probe":{"path":"/v1/models"},
//	 "quota":{"path":"/v1/credits","type":"currency","currency":"USD",
//	          "total":"data.total","remaining":"data.remaining",
//	          "derive":"used=total-remaining"}}
//
// The JSON shape is exactly Spec, so the two can never drift.
type Manifest = Spec

// LoadManifests reads every *.json file in dir and installs it as a plugin.
//
// A file that fails to parse is reported and skipped rather than aborting the
// load: one bad manifest must not take away the other channels. Replacing a
// builtin ID is allowed and is how an operator retargets a builtin's base URL.
func LoadManifests(dir string) (loaded []Spec, errs []error) {
	if strings.TrimSpace(dir) == "" {
		return nil, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, []error{fmt.Errorf("read plugin dir %s: %w", dir, err)}
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".json") {
			continue
		}
		names = append(names, e.Name())
	}
	// Deterministic order so an override always wins the same way.
	sort.Strings(names)

	for _, name := range names {
		full := filepath.Join(dir, name)
		raw, readErr := os.ReadFile(full)
		if readErr != nil {
			errs = append(errs, fmt.Errorf("%s: %w", name, readErr))
			continue
		}
		var spec Spec
		dec := json.NewDecoder(strings.NewReader(string(raw)))
		dec.DisallowUnknownFields()
		if jsonErr := dec.Decode(&spec); jsonErr != nil {
			errs = append(errs, fmt.Errorf("%s: %w", name, jsonErr))
			continue
		}
		spec.Builtin = false
		spec.Source = full
		if vErr := spec.Validate(); vErr != nil {
			errs = append(errs, fmt.Errorf("%s: %w", name, vErr))
			continue
		}
		Register(&manifestDriver{spec: spec})
		loaded = append(loaded, spec)
	}
	return loaded, errs
}

// DefaultPluginDir is where manifests are read from when none is configured.
const DefaultPluginDir = "plugins"

// BuiltinSpecs returns the specs of compiled-in plugins only.
func BuiltinSpecs() []Spec {
	all := ListSpecs()
	out := make([]Spec, 0, len(all))
	for _, s := range all {
		if s.Builtin {
			out = append(out, s)
		}
	}
	return out
}

// ExportedManifests renders installed plugins as manifests, so an operator can
// copy a builtin's configuration into the plugin directory and edit it. This
// is the documented path from "builtin" to "customised".
func ExportedManifests(includeBuiltin bool) []Spec {
	out := []Spec{}
	for _, s := range ListSpecs() {
		if !includeBuiltin && s.Builtin {
			continue
		}
		// Source is installation state, not configuration.
		s.Source = ""
		s.Builtin = false
		out = append(out, s)
	}
	return out
}

// compile-time assertion that the manifest driver satisfies the contract.
var _ Driver = (*manifestDriver)(nil)

// ManifestFile is the on-disk name of a manifest, derived from its plugin id.
//
// Ids are already constrained to lowercase alphanumerics plus '_' and '-' by
// Spec.Validate, so the id is safe to use as a filename and cannot escape the
// plugin directory.
func ManifestFile(id string) string { return id + ".json" }

// Dir returns the directory manifests are loaded from.
func Dir() string {
	reg.mu.RLock()
	defer reg.mu.RUnlock()
	return reg.dir
}

// SetDir records the plugin directory so later reloads use it.
func SetDir(dir string) {
	reg.mu.Lock()
	defer reg.mu.Unlock()
	reg.dir = dir
}

// Reload rebuilds the plugin registry from the compiled-in set plus whatever
// manifests are currently in dir.
//
// It is atomic with respect to readers: the new set is built in full and swapped
// in under one lock, so a request in flight never observes a half-loaded
// registry. That matters because Get() is called on the request path.
//
// Replacing the whole set (rather than adding to it) is what makes deletion and
// edits take effect: a manifest that was removed from disk must disappear from
// the registry, which an incremental load could not express.
func Reload(dir string) (loaded []Spec, errs []error) {
	fresh := map[string]Driver{}
	var order []string
	for _, spec := range builtinSpecs() {
		spec.Builtin = true
		fresh[spec.ID] = &manifestDriver{spec: spec}
		order = append(order, spec.ID)
	}

	// Manifests are applied over the builtins, so a manifest may override one.
	if strings.TrimSpace(dir) != "" {
		entries, err := os.ReadDir(dir)
		if err != nil && !os.IsNotExist(err) {
			errs = append(errs, fmt.Errorf("read plugin dir %s: %w", dir, err))
		}
		if err == nil {
			names := make([]string, 0, len(entries))
			for _, e := range entries {
				if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".json") {
					continue
				}
				names = append(names, e.Name())
			}
			sort.Strings(names)

			for _, name := range names {
				full := filepath.Join(dir, name)
				raw, readErr := os.ReadFile(full)
				if readErr != nil {
					errs = append(errs, fmt.Errorf("%s: %w", name, readErr))
					continue
				}
				var spec Spec
				dec := json.NewDecoder(strings.NewReader(string(raw)))
				dec.DisallowUnknownFields()
				if jsonErr := dec.Decode(&spec); jsonErr != nil {
					errs = append(errs, fmt.Errorf("%s: %w", name, jsonErr))
					continue
				}
				spec.Builtin = false
				spec.Source = full
				if vErr := spec.Validate(); vErr != nil {
					errs = append(errs, fmt.Errorf("%s: %w", name, vErr))
					continue
				}
				if _, exists := fresh[spec.ID]; !exists {
					order = append(order, spec.ID)
				}
				fresh[spec.ID] = &manifestDriver{spec: spec}
				loaded = append(loaded, spec)
			}
		}
	}

	msgs := make([]string, 0, len(errs))
	for _, e := range errs {
		msgs = append(msgs, e.Error())
	}

	reg.mu.Lock()
	reg.byID = fresh
	reg.order = order
	reg.dir = dir
	reg.sources = map[string]string{}
	for id, d := range fresh {
		reg.sources[id] = d.Spec().Source
	}
	reg.loadErrs = msgs
	reg.mu.Unlock()

	return loaded, errs
}

// LoadErrors returns the problems found during the most recent reload.
//
// They are kept so the console can show why a manifest did not take effect.
// Reporting them only to a startup log means a plugin that silently failed to
// load looks identical to one that was never installed.
func LoadErrors() []string {
	reg.mu.RLock()
	defer reg.mu.RUnlock()
	out := make([]string, len(reg.loadErrs))
	copy(out, reg.loadErrs)
	return out
}
