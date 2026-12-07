package driver

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/yambrouter/yambrouter/internal/llm/ir"
	"github.com/yambrouter/yambrouter/internal/model"
)

// Driver defines the behaviour a channel plugin must implement.
//
// Identity and capability metadata live in Spec, not on the interface, because
// the console, the importer and the router all need that metadata without
// needing the behaviour. Keeping the two separate is what lets a purely
// declarative plugin (a manifest with no Go code at all) satisfy the same
// contract as a compiled-in vendor.
type Driver interface {
	// Spec returns the plugin's declarative identity and capabilities.
	Spec() Spec
	// FetchQuota retrieves structured quota/balance details from upstream.
	FetchQuota(ctx context.Context, p *model.Provider) (*model.ProviderQuota, error)
	// FetchModels retrieves the model names the upstream currently serves.
	FetchModels(ctx context.Context, p *model.Provider) ([]string, error)
	// Ping measures latency in ms and checks network/auth health.
	Ping(ctx context.Context, p *model.Provider) (int64, error)
	// CanonicalEndpoint formats and resolves the upstream target URL.
	CanonicalEndpoint(p *model.Provider, targetPath string) string
	// ApplyHeaders populates authentication and vendor-specific headers.
	ApplyHeaders(p *model.Provider, target *http.Header)
	// ClassifyRetry determines whether an upstream error should trigger failover.
	ClassifyRetry(statusCode int, bodySnippet string) bool
}

// registry holds the installed plugins. It is guarded because manifests can be
// loaded after startup (and tests install plugins concurrently).
type registry struct {
	mu      sync.RWMutex
	byID    map[string]Driver
	order   []string // insertion order, so the console list is stable
	sources map[string]string
	// dir is the manifest directory, retained so Reload and errors reporting do
	// not need it passed on every call.
	dir string
	// loadErrs records why manifests failed to load, for the console.
	loadErrs []string
}

var reg = &registry{
	byID:    map[string]Driver{},
	sources: map[string]string{},
}

// Register installs a plugin, replacing any plugin with the same ID.
//
// Replacement is deliberate: a manifest in the plugin directory is how an
// operator overrides a builtin's base URL or probe path without rebuilding.
func Register(d Driver) {
	if d == nil {
		return
	}
	spec := d.Spec()
	if spec.ID == "" {
		panic("driver: plugin registered with an empty id")
	}
	reg.mu.Lock()
	defer reg.mu.Unlock()
	if _, exists := reg.byID[spec.ID]; !exists {
		reg.order = append(reg.order, spec.ID)
	}
	reg.byID[spec.ID] = d
	reg.sources[spec.ID] = spec.Source
}

// Get returns the plugin registered for the given ID, falling back to the
// generic plugin so an unknown or removed driver never breaks routing.
func Get(name string) Driver {
	reg.mu.RLock()
	d, ok := reg.byID[name]
	fallback, hasFallback := reg.byID[model.DriverGeneric]
	reg.mu.RUnlock()
	if ok {
		return d
	}
	if hasFallback {
		return fallback
	}
	return &manifestDriver{spec: defaultGenericSpec()}
}

// Lookup returns the plugin for an ID and whether it is actually installed.
// Unlike Get it does not fall back, so callers can distinguish "unknown
// plugin" from "generic plugin".
func Lookup(name string) (Driver, bool) {
	reg.mu.RLock()
	defer reg.mu.RUnlock()
	d, ok := reg.byID[name]
	return d, ok
}

// ListSpecs returns the metadata for every installed plugin, sorted by
// category then display name so the console picker is stable across restarts.
func ListSpecs() []Spec {
	reg.mu.RLock()
	out := make([]Spec, 0, len(reg.order))
	for _, id := range reg.order {
		if d, ok := reg.byID[id]; ok {
			out = append(out, d.Spec())
		}
	}
	reg.mu.RUnlock()

	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Category != out[j].Category {
			return categoryRank(out[i].Category) < categoryRank(out[j].Category)
		}
		return out[i].DisplayName < out[j].DisplayName
	})
	return out
}

// IDs returns every installed plugin ID in registration order.
func IDs() []string {
	reg.mu.RLock()
	defer reg.mu.RUnlock()
	out := make([]string, len(reg.order))
	copy(out, reg.order)
	return out
}

// registrySnapshot captures the installed plugin set.
type registrySnapshot struct {
	byID  map[string]Driver
	order []string
}

// snapshotRegistry captures the current registry so a caller that installs
// plugins (a test, or a hot reload) can restore it. Manifests legitimately
// override builtins, which makes an un-restored install a lasting change to
// process-wide state.
func snapshotRegistry() registrySnapshot {
	reg.mu.RLock()
	defer reg.mu.RUnlock()
	byID := make(map[string]Driver, len(reg.byID))
	for k, v := range reg.byID {
		byID[k] = v
	}
	order := make([]string, len(reg.order))
	copy(order, reg.order)
	return registrySnapshot{byID: byID, order: order}
}

// restore reinstalls a previously captured plugin set.
func (s registrySnapshot) restore() {
	reg.mu.Lock()
	defer reg.mu.Unlock()
	reg.byID = make(map[string]Driver, len(s.byID))
	for k, v := range s.byID {
		reg.byID[k] = v
	}
	reg.order = make([]string, len(s.order))
	copy(reg.order, s.order)
	reg.sources = map[string]string{}
	for id, d := range reg.byID {
		reg.sources[id] = d.Spec().Source
	}
}

// SpecFor returns the spec for a plugin ID.
func SpecFor(name string) (Spec, bool) {
	reg.mu.RLock()
	defer reg.mu.RUnlock()
	d, ok := reg.byID[name]
	if !ok {
		return Spec{}, false
	}
	return d.Spec(), true
}

// EndpointsForDriver returns the default capability surface for a plugin.
//
// The console uses it to prefill a new provider; the router falls back to the
// same list when a provider declares none, so the two cannot disagree about
// what a plugin serves.
func EndpointsForDriver(name string) []string {
	if spec, ok := SpecFor(name); ok && len(spec.DefaultEndpoints) > 0 {
		out := make([]string, len(spec.DefaultEndpoints))
		copy(out, spec.DefaultEndpoints)
		return out
	}
	return []string{string(ir.FormatOpenAIChat)}
}

// DefaultProtocolFor returns the plugin's preferred wire protocol.
func DefaultProtocolFor(name string) string {
	if spec, ok := SpecFor(name); ok && spec.DefaultProtocol != "" {
		return spec.DefaultProtocol
	}
	return string(ir.FormatOpenAIChat)
}

func categoryRank(c Category) int {
	for i, v := range ValidCategories {
		if v == c {
			return i
		}
	}
	return len(ValidCategories)
}

var (
	httpClientMu       sync.RWMutex
	httpClientResolver func(p *model.Provider) *http.Client
)

// SetHTTPClientResolver installs a provider-aware HTTP client builder (for
// example, one wired to the gateway's transport & proxy pool manager).
func SetHTTPClientResolver(fn func(p *model.Provider) *http.Client) {
	httpClientMu.Lock()
	defer httpClientMu.Unlock()
	httpClientResolver = fn
}

// defaultClient returns a shared HTTP client with timeout for ping and quota
// fetches.
func defaultClient() *http.Client {
	return &http.Client{Timeout: 10 * time.Second}
}

func clientFor(p *model.Provider) *http.Client {
	httpClientMu.RLock()
	fn := httpClientResolver
	httpClientMu.RUnlock()
	if fn != nil && p != nil {
		if c := fn(p); c != nil {
			return c
		}
	}
	return defaultClient()
}

// measurePing executes an HTTP request and measures its duration in ms.
func measurePing(ctx context.Context, req *http.Request) (int64, error) {
	return measurePingWithClient(ctx, defaultClient(), req)
}

func measurePingWithClient(ctx context.Context, client *http.Client, req *http.Request) (int64, error) {
	start := time.Now()
	resp, err := client.Do(req.WithContext(ctx))
	duration := time.Since(start).Milliseconds()
	if err != nil {
		return duration, err
	}
	defer resp.Body.Close()
	// Drain a bounded amount so the connection can be reused.
	_, _ = io.CopyN(io.Discard, resp.Body, 4096)

	if resp.StatusCode >= 500 {
		return duration, fmt.Errorf("upstream responded with status: %d", resp.StatusCode)
	}
	return duration, nil
}

// joinVersionedPath joins a base URL with an API path without duplicating the
// version segment.
//
// Providers differ on whether their base URL already carries "/v1", and a
// duplicated segment is a 404 that presents as an upstream outage. So a "/v1"
// in the path always wins: the base is trimmed to its root and the canonical
// path is appended once. Versioned paths that are not "/v1" (Gemini's
// "/v1beta") are appended verbatim, since they are not interchangeable.
func joinVersionedPath(base, path string) string {
	base = strings.TrimRight(base, "/")
	path = "/" + strings.TrimLeft(path, "/")
	if path == "/" {
		return base
	}
	if base == "" {
		return path
	}
	if strings.HasPrefix(path, "/v1/") {
		return stripVersionSuffix(base) + path
	}
	// A base already ending in the same non-/v1 version must not repeat it.
	for _, v := range []string{"/v1beta", "/v1alpha"} {
		if strings.HasPrefix(path, v+"/") && strings.HasSuffix(base, v) {
			return base + strings.TrimPrefix(path, v)
		}
	}
	return base + path
}

// stripVersionSuffix removes a trailing API version segment from a base URL so
// an admin endpoint that lives outside the API prefix can be addressed.
func stripVersionSuffix(base string) string {
	for _, suffix := range []string{"/v1beta", "/v1"} {
		if strings.HasSuffix(base, suffix) {
			return strings.TrimSuffix(base, suffix)
		}
	}
	return base
}

// canonicalBase resolves the base URL for a provider, falling back to the
// plugin's default when the provider leaves it empty.
func canonicalBase(spec Spec, p *model.Provider) string {
	base := strings.TrimRight(p.BaseURL, "/")
	if base == "" {
		base = strings.TrimRight(spec.DefaultBaseURL, "/")
	}
	return base
}

// ApplyAuth writes credentials onto a request according to the plugin's
// declared auth scheme, including the plugin's custom headers.
func ApplyAuth(spec Spec, p *model.Provider, req *http.Request) {
	auth := spec.Auth
	if err := auth.Normalize(); err != nil {
		// A bad scheme should not silently drop the credential; fall back to
		// the most common convention.
		auth = Auth{Scheme: AuthBearer, Header: "Authorization", Prefix: "Bearer "}
	}
	auth.Apply(p.APIKey, headerSetter{req.Header}, func(k, v string) {
		q := req.URL.Query()
		q.Set(k, v)
		req.URL.RawQuery = q.Encode()
	})
	if p.Meta != nil {
		for k, v := range p.Meta.CustomHeaders {
			req.Header.Set(k, v)
		}
	}
}

// headerSetter adapts http.Header to the Set(string,string) interface used by
// Auth.Apply, which keeps the auth logic independent of net/http.
type headerSetter struct{ h http.Header }

func (s headerSetter) Set(k, v string) { s.h.Set(k, v) }

// probeURL builds the health-check URL for a provider.
func probeURL(spec Spec, p *model.Provider) (string, error) {
	base := strings.TrimRight(p.BaseURL, "/")
	if base == "" {
		base = strings.TrimRight(spec.DefaultBaseURL, "/")
	}
	if base == "" {
		return "", fmt.Errorf("base_url is empty")
	}
	target := joinVersionedPath(base, spec.Probe.Path)
	if spec.Probe.StripV1 {
		target = stripVersionSuffix(base) + "/" + strings.TrimLeft(spec.Probe.Path, "/")
	}
	if _, err := url.Parse(target); err != nil {
		return "", fmt.Errorf("invalid probe url %q: %w", target, err)
	}
	return target, nil
}

// quotaURL builds the balance endpoint for a provider.
func quotaURL(spec Spec, p *model.Provider) (string, error) {
	base := strings.TrimRight(p.BaseURL, "/")
	if base == "" {
		base = strings.TrimRight(spec.DefaultBaseURL, "/")
	}
	if base == "" {
		return "", fmt.Errorf("base_url is empty")
	}
	if pfx := spec.Quota.BaseVersionPrefix; pfx != "" && !strings.Contains(base, pfx) {
		base = base + strings.TrimRight(pfx, "/")
	}
	if spec.Quota.StripV1 {
		return stripVersionSuffix(base) + "/" + strings.TrimLeft(spec.Quota.Path, "/"), nil
	}
	return joinVersionedPath(base, spec.Quota.Path), nil
}

// marshalSpec is a helper for tests and the export endpoint.
func marshalSpec(s Spec) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// DriverGenericID returns the id of the fallback plugin.
func DriverGenericID() string { return model.DriverGeneric }
