package driver

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/yambrouter/yambrouter/internal/model"
)

// ModelsSpec declares how to read the model list from an upstream.
//
// Almost every upstream answers a models endpoint, but the shape is not
// universal: OpenAI- and Anthropic-compatible services return
// {"data":[{"id":...}]}, Gemini returns {"models":[{"name":"models/x"}]}.
// The spec absorbs exactly that difference, so a plugin needs no code to make
// its channel's model list queryable.
type ModelsSpec struct {
	// Path is the models endpoint, joined onto the cleaned base URL.
	Path string `json:"path,omitempty"`
	// ItemsPath locates the model names inside the response.
	ItemsPath string `json:"items_path,omitempty"`
	// StripPrefix is removed from each name when present (Gemini's
	// "models/gemini-2.0-flash" -> "gemini-2.0-flash").
	StripPrefix string `json:"strip_prefix,omitempty"`
	// StripV1 removes a trailing "/v1" from the base URL before joining Path.
	StripV1 bool `json:"strip_v1,omitempty"`
	// Auth overrides the plugin's auth for this call only.
	Auth *Auth `json:"auth,omitempty"`
	// Limit caps the returned list; zero uses the default.
	Limit int `json:"limit,omitempty"`
}

const (
	defaultModelsPath      = "/v1/models"
	defaultModelsItemsPath = "data[].id"
	defaultModelsLimit     = 500
)

// Validate checks the declared spec is usable after defaults are applied.
func (m *ModelsSpec) Validate(driverID string) error {
	filled := *m
	filled.fillDefaults()
	if strings.TrimSpace(filled.ItemsPath) == "" {
		return fmt.Errorf("driver %s: models.items_path is required", driverID)
	}
	if filled.Limit < 0 {
		return fmt.Errorf("driver %s: models.limit must not be negative", driverID)
	}
	if m.Auth != nil {
		if err := m.Auth.Normalize(); err != nil {
			return fmt.Errorf("driver %s: models.auth: %w", driverID, err)
		}
	}
	return nil
}

// fillModelsDefaults completes a spec with the OpenAI/Anthropic shape.
func (m *ModelsSpec) fillDefaults() {
	if strings.TrimSpace(m.Path) == "" {
		m.Path = defaultModelsPath
	}
	if strings.TrimSpace(m.ItemsPath) == "" {
		m.ItemsPath = defaultModelsItemsPath
	}
	if m.Limit <= 0 {
		m.Limit = defaultModelsLimit
	}
}

// geminiModelListSpec is the native Gemini shape: v1beta/models answers
// {"models":[{"name":"models/gemini-2.0-flash"}]}.
var geminiModelListSpec = ModelsSpec{
	Path:        "/v1beta/models",
	ItemsPath:   "models[].name",
	StripPrefix: "models/",
}

// providerSpeaksOnlyGemini reports whether every protocol this provider
// accepts is the Gemini family.
func providerSpeaksOnlyGemini(p *model.Provider) bool {
	if len(p.Endpoints) > 0 {
		for _, ep := range p.Endpoints {
			if ep.APIFormat != "gemini.contents" {
				return false
			}
		}
		return true
	}
	return p.Protocol == model.ProtoGemini
}

// ModelListSpec resolves the effective model-list spec for one provider.
//
// A declared plugin spec wins. Without one, the provider's own capability
// surface decides the shape: a provider that only speaks Gemini gets Gemini's
// native endpoint, everything else gets the OpenAI/Anthropic convention.
func (s Spec) ModelListSpec(p *model.Provider) ModelsSpec {
	if s.Models != nil {
		eff := *s.Models
		eff.fillDefaults()
		return eff
	}
	if p != nil && providerSpeaksOnlyGemini(p) {
		eff := geminiModelListSpec
		eff.fillDefaults()
		return eff
	}
	eff := ModelsSpec{}
	eff.fillDefaults()
	return eff
}

// modelsURL builds the models endpoint for a provider.
func modelsURL(spec Spec, ms ModelsSpec, p *model.Provider) (string, error) {
	base := strings.TrimRight(p.BaseURL, "/")
	if base == "" {
		base = strings.TrimRight(spec.DefaultBaseURL, "/")
	}
	if base == "" {
		return "", fmt.Errorf("base_url is empty")
	}
	if ms.StripV1 {
		return stripVersionSuffix(base) + "/" + strings.TrimLeft(ms.Path, "/"), nil
	}
	return joinVersionedPath(base, ms.Path), nil
}

// FetchModels reads the upstream model list using the effective spec.
//
// Names are deduplicated in arrival order and capped at the declared limit, so
// a hostile or broken upstream cannot push an unbounded list into the console.
func (d *manifestDriver) FetchModels(ctx context.Context, p *model.Provider) ([]string, error) {
	ms := d.spec.ModelListSpec(p)
	target, err := modelsURL(d.spec, ms, p)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")

	// The models endpoint usually sits under the same auth as inference; an
	// override exists for vendors that disagree.
	authSpec := d.spec
	if ms.Auth != nil {
		authSpec.Auth = *ms.Auth
	}
	ApplyAuth(authSpec, p, req)

	client := clientFor(p)
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, err := readBounded(resp.Body, 8<<20)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("models endpoint returned status %d: %s",
			resp.StatusCode, truncate(string(body), 200))
	}

	var root any
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	if err := dec.Decode(&root); err != nil {
		return nil, fmt.Errorf("models response is not JSON: %w", err)
	}

	seen := make(map[string]bool)
	out := make([]string, 0, 16)
	for _, raw := range ResolvePathAll(root, ms.ItemsPath) {
		name := modelName(raw)
		if ms.StripPrefix != "" {
			name = strings.TrimPrefix(name, ms.StripPrefix)
		}
		name = strings.TrimSpace(name)
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, name)
		if len(out) >= ms.Limit {
			break
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no model names resolved from the response (items_path %q)", ms.ItemsPath)
	}
	return out, nil
}

// modelName coerces one resolved value to a name.
//
// An ItemsPath may point straight at the name ("data[].id") or at whole
// objects ("models"); the object form reads the conventional id/name keys.
func modelName(raw any) string {
	switch v := raw.(type) {
	case string:
		return v
	case json.Number:
		return v.String()
	case map[string]any:
		for _, key := range []string{"id", "name", "model"} {
			if s, ok := v[key].(string); ok && s != "" {
				return s
			}
		}
	}
	return ""
}
