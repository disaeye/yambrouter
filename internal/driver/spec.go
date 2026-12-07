package driver

import (
	"fmt"
	"strings"

	"github.com/yambrouter/yambrouter/internal/llm/ir"
	"github.com/yambrouter/yambrouter/internal/model"
)

// Category classifies a channel plugin by how it reaches the upstream model.
type Category string

const (
	// CategoryOfficial is a first-party vendor API.
	CategoryOfficial Category = "official"
	// CategoryTokenPlan is a first-party subscription/package plan.
	CategoryTokenPlan Category = "tokenplan"
	// CategoryAggregator is a third-party multi-vendor aggregator.
	CategoryAggregator Category = "aggregator"
	// CategorySelfHosted is a channel the operator runs themselves: a
	// self-hosted open-source relay or a local/reverse proxy. Both are the
	// same thing from the console's point of view — software the operator
	// deploys and points at an upstream — so they share one category.
	CategorySelfHosted Category = "selfhosted"
	// CategoryGeneric is a plain OpenAI/Anthropic-compatible endpoint.
	CategoryGeneric Category = "generic"
)

// ValidCategories is the set accepted from manifests.
var ValidCategories = []Category{
	CategoryOfficial, CategoryTokenPlan, CategoryAggregator,
	CategorySelfHosted, CategoryGeneric,
}

// categoryAliases maps the category names that earlier releases accepted onto
// their current value.
//
// A manifest on disk keeps working after an upgrade, so an operator's own
// plugin file does not have to be edited just because the console merged two
// categories. The alias is resolved on load and the file is left untouched.
var categoryAliases = map[Category]Category{
	"opensource": CategorySelfHosted,
	"proxy":     CategorySelfHosted,
}

// NormalizeCategory resolves a declared category name to its current value.
func NormalizeCategory(c Category) Category {
	if alias, ok := categoryAliases[c]; ok {
		return alias
	}
	return c
}

// AuthScheme is how a plugin presents its credential upstream.
type AuthScheme string

const (
	// AuthBearer sends "Authorization: Bearer <key>".
	AuthBearer AuthScheme = "bearer"
	// AuthXAPIKey sends "x-api-key: <key>" (Anthropic convention).
	AuthXAPIKey AuthScheme = "x-api-key"
	// AuthHeader sends the key in a named header, verbatim.
	AuthHeader AuthScheme = "header"
	// AuthQuery appends the key as a query parameter.
	AuthQuery AuthScheme = "query"
	// AuthNone sends no credential (local proxies).
	AuthNone AuthScheme = "none"
)

// ValidAuthSchemes is the set accepted from manifests.
var ValidAuthSchemes = []AuthScheme{
	AuthBearer, AuthXAPIKey, AuthHeader, AuthQuery, AuthNone,
}

// Auth describes how a plugin authenticates against its upstream.
//
// It is declarative because credential placement varies per vendor while the
// routing logic around it does not: keeping it in data lets a new vendor be
// added without touching the request path.
type Auth struct {
	// Scheme selects the credential convention.
	Scheme AuthScheme `json:"scheme"`
	// Header overrides the header name for AuthHeader.
	Header string `json:"header,omitempty"`
	// Prefix is prepended to the key for AuthHeader (e.g. "Bearer ").
	Prefix string `json:"prefix,omitempty"`
	// QueryParam is the parameter name for AuthQuery.
	QueryParam string `json:"query_param,omitempty"`
	// AnthropicVersion, when set, sends the anthropic-version header that
	// Anthropic-compatible relays require.
	AnthropicVersion string `json:"anthropic_version,omitempty"`
}

// Normalize fills defaults and reports whether the scheme is usable.
func (a *Auth) Normalize() error {
	if a.Scheme == "" {
		a.Scheme = AuthBearer
	}
	switch a.Scheme {
	case AuthBearer:
		a.Header = "Authorization"
		a.Prefix = "Bearer "
	case AuthXAPIKey:
		a.Header = "x-api-key"
		a.Prefix = ""
		if a.AnthropicVersion == "" {
			a.AnthropicVersion = "2023-06-01"
		}
	case AuthHeader:
		if a.Header == "" {
			return fmt.Errorf("auth.header is required when auth.scheme is %q", AuthHeader)
		}
	case AuthQuery:
		if a.QueryParam == "" {
			a.QueryParam = "key"
		}
	case AuthNone:
	default:
		return fmt.Errorf("unknown auth.scheme %q (want one of %s)", a.Scheme, joinSchemes(ValidAuthSchemes))
	}
	return nil
}

// Apply writes the credential onto an upstream request.
func (a Auth) Apply(apiKey string, target interface {
	Set(string, string)
}, query func(string, string)) {
	if apiKey == "" || a.Scheme == AuthNone {
		return
	}
	switch a.Scheme {
	case AuthQuery:
		if query != nil {
			query(a.QueryParam, apiKey)
		}
	default:
		target.Set(a.Header, a.Prefix+apiKey)
	}
	if a.AnthropicVersion != "" {
		target.Set("anthropic-version", a.AnthropicVersion)
	}
}

// Probe describes the plugin's health-check endpoint.
type Probe struct {
	// Path is appended to the (cleaned) base URL. Empty means "no probe":
	// the plugin can still be routed to, it just reports no latency.
	Path string `json:"path,omitempty"`
	// Method defaults to GET.
	Method string `json:"method,omitempty"`
	// StripV1 removes a trailing "/v1" from the base URL before joining Path,
	// which some admin APIs need because they live outside the API prefix.
	StripV1 bool `json:"strip_v1,omitempty"`
}

// Spec is the declarative identity and capability surface of a channel plugin.
//
// Everything the console renders and the router needs in order to decide
// whether a plugin can serve a request lives here. A plugin is therefore
// added by supplying a Spec (built in Go or loaded from a manifest), never by
// editing this package's list of known vendors.
type Spec struct {
	// ID is the stable identifier persisted on providers ("driver" column).
	ID string `json:"driver"`
	// DisplayName is the human label shown in the console.
	DisplayName string `json:"display_name"`
	// Category groups the plugin in the console picker.
	Category Category `json:"category"`
	// DefaultProtocol is the wire protocol used when a provider sets none.
	DefaultProtocol string `json:"default_protocol"`
	// DefaultBaseURL prefills the provider form; empty means the operator must
	// supply one (typical for self-hosted relays).
	DefaultBaseURL string `json:"default_base_url"`
	// DefaultEndpoints is the capability surface a provider of this type gets
	// when the operator configures none.
	DefaultEndpoints []string `json:"default_endpoints"`
	// DefaultModels prefills the model list; "*" means all.
	DefaultModels string `json:"default_models,omitempty"`
	// Description explains the plugin in the console.
	Description string `json:"description,omitempty"`
	// Auth declares credential placement.
	Auth Auth `json:"auth"`
	// Probe declares the health-check endpoint.
	Probe Probe `json:"probe,omitempty"`
	// Resources declares normalized upstream management resources.
	Resources []ResourceSpec `json:"resources,omitempty"`
	// Media declares the generation capabilities of the channel.
	Media MediaSpec `json:"media,omitempty"`
	// ManagementKeyRequired tells the console to collect a separate key for
	// management resources.
	ManagementKeyRequired bool `json:"management_key_required,omitempty"`
	// Quota declares how to read the upstream balance, if it exposes one.
	Quota *QuotaSpec `json:"quota,omitempty"`
	// QuotaMode pins how this channel type's allowance behaves.
	//
	// A vendor whose terms leave no choice states it here: an official
	// pay-as-you-go API is always pay-as-you-go. When it is empty the
	// operator chooses per channel, which is what a self-hosted relay needs —
	// the same relay can be pay-as-you-go on one deployment and unlimited on
	// another.
	QuotaMode string `json:"quota_mode,omitempty"`
	// Models declares how to read the upstream model list. When absent the
	// effective shape is derived per provider (see ModelListSpec).
	Models *ModelsSpec `json:"models,omitempty"`
	// SupportsQuota tells the console whether to offer a "fetch balance"
	// action. It is derived from Quota but sent explicitly so the console does
	// not have to re-derive the plugin's capability from its internals.
	SupportsQuota bool `json:"supports_quota"`
	// QuotaDescription explains the quota source in the console.
	QuotaDescription string `json:"quota_description,omitempty"`
	// BrandColor tints the plugin's badge in the console.
	BrandColor string `json:"brand_color,omitempty"`
	// Builtin is true for plugins compiled into the binary.
	Builtin bool `json:"builtin"`
	// Source names where a non-builtin plugin was loaded from.
	Source string `json:"source,omitempty"`
}

// HasQuota reports whether the plugin can fetch a balance.
func (s Spec) HasQuota() bool { return s.Quota != nil && s.Quota.Path != "" }

// Validate normalizes defaults and reports whether the spec is usable.
//
// A malformed spec is rejected at load time rather than at first use: a plugin
// that declares an unknown protocol would otherwise silently disappear from
// every routing decision.
func (s *Spec) Validate() error {
	if strings.TrimSpace(s.ID) == "" {
		return fmt.Errorf("driver id is required")
	}
	for _, r := range s.ID {
		if !(r == '_' || (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9')) {
			return fmt.Errorf("driver id %q must be lowercase alphanumeric with '_' between words", s.ID)
		}
	}
	if strings.HasPrefix(s.ID, "_") || strings.HasSuffix(s.ID, "_") ||
		strings.Contains(s.ID, "__") {
		return fmt.Errorf("driver id %q must not start, end or repeat '_'", s.ID)
	}
	if strings.TrimSpace(s.DisplayName) == "" {
		return fmt.Errorf("driver %s: display_name is required", s.ID)
	}
	if s.Category == "" {
		s.Category = CategoryGeneric
	}
	s.Category = NormalizeCategory(s.Category)
	if !containsCategory(s.Category) {
		return fmt.Errorf("driver %s: unknown category %q (want one of %s)", s.ID, s.Category, joinCategories(ValidCategories))
	}
	if s.QuotaMode != "" && !model.IsValidQuotaMode(s.QuotaMode) {
		return fmt.Errorf("driver %s: unknown quota_mode %q (want one of %s)", s.ID, s.QuotaMode, joinQuotaModes(model.ValidQuotaModes))
	}
	if err := s.Auth.Normalize(); err != nil {
		return fmt.Errorf("driver %s: %w", s.ID, err)
	}

	// The declared protocol must be one the codec layer actually implements,
	// otherwise the router would pick a format it cannot encode.
	if s.DefaultProtocol == "" {
		s.DefaultProtocol = string(ir.FormatOpenAIChat)
	}
	if _, ok := ir.ParseAPIFormat(s.DefaultProtocol); !ok {
		return fmt.Errorf("driver %s: unknown default_protocol %q", s.ID, s.DefaultProtocol)
	}
	if len(s.DefaultEndpoints) == 0 {
		s.DefaultEndpoints = []string{s.DefaultProtocol}
	}
	seen := map[string]bool{}
	for i, ep := range s.DefaultEndpoints {
		f, ok := ir.ParseAPIFormat(ep)
		if !ok {
			return fmt.Errorf("driver %s: default_endpoints[%d]: unknown api_format %q", s.ID, i, ep)
		}
		// Normalize aliases ("anthropic" -> "anthropic.messages") so the value
		// handed to the console and the router is always canonical.
		s.DefaultEndpoints[i] = string(f)
		if seen[string(f)] {
			return fmt.Errorf("driver %s: default_endpoints[%d]: duplicate api_format %q", s.ID, i, f)
		}
		seen[string(f)] = true
	}
	// The default protocol should be routable; otherwise the fallback surface
	// and the declared preference disagree.
	if !seen[s.DefaultProtocol] {
		if f, ok := ir.ParseAPIFormat(s.DefaultProtocol); ok {
			s.DefaultProtocol = string(f)
		}
	}
	if s.Quota != nil {
		if err := s.Quota.Validate(s.ID); err != nil {
			return err
		}
	}
	if s.Models != nil {
		if err := s.Models.Validate(s.ID); err != nil {
			return err
		}
	}
	resourceIDs := map[string]bool{}
	for i := range s.Resources {
		if err := s.Resources[i].Validate(s.ID); err != nil {
			return err
		}
		if resourceIDs[s.Resources[i].ID] {
			return fmt.Errorf("driver %s: duplicate resource %q", s.ID, s.Resources[i].ID)
		}
		resourceIDs[s.Resources[i].ID] = true
	}
	if err := s.Media.Validate(s.ID); err != nil {
		return err
	}
	// Keep the console-facing flag consistent with the declared quota spec, so
	// a plugin cannot advertise a balance fetch it cannot perform (or hide one
	// it can).
	s.SupportsQuota = s.HasQuota()
	return nil
}

func containsCategory(c Category) bool {
	for _, v := range ValidCategories {
		if v == c {
			return true
		}
	}
	return false
}

func joinCategories(cs []Category) string {
	out := make([]string, len(cs))
	for i, c := range cs {
		out[i] = string(c)
	}
	return strings.Join(out, ", ")
}

// joinQuotaModes renders the known allowance modes for an error message.
func joinQuotaModes(ms []model.QuotaMode) string {
	out := make([]string, len(ms))
	for i, m := range ms {
		out[i] = string(m)
	}
	return strings.Join(out, ", ")
}

func joinSchemes(ss []AuthScheme) string {
	out := make([]string, len(ss))
	for i, s := range ss {
		out[i] = string(s)
	}
	return strings.Join(out, ", ")
}

// IsBuiltinID reports whether an id belongs to a compiled-in plugin.
func IsBuiltinID(id string) bool {
	for _, spec := range ListSpecs() {
		if spec.ID == id {
			return spec.Builtin
		}
	}
	return false
}
