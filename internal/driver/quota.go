package driver

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/yambrouter/yambrouter/internal/model"
)

// QuotaSpec declares how to read a balance from an upstream vendor's API.
//
// Vendors expose balances in mutually incompatible JSON shapes, and encoding
// each one as Go code is what forced a recompile per vendor. This spec instead
// describes the shape: which field holds the remaining amount, how to derive
// the total when it is not stated, and how to interpret units. Adding a vendor
// that answers with JSON is therefore a configuration change.
//
// Field references use a small path syntax:
//
//	"data.total_credits"       nested object
//	"balance_infos[0].currency" first array element
//	"is_available"             top level
type QuotaSpec struct {
	// Path is the balance endpoint, joined onto the cleaned base URL.
	Path string `json:"path"`
	// Method defaults to GET.
	Method string `json:"method,omitempty"`
	// StripV1 removes a trailing "/v1" from the base URL before joining Path.
	StripV1 bool `json:"strip_v1,omitempty"`
	// BaseVersionPrefix is inserted before Path when the base URL does not
	// already contain it. Some vendors publish a base URL without the API
	// version segment while their admin API still lives under it, so the
	// operator may enter either form and both must resolve.
	BaseVersionPrefix string `json:"base_version_prefix,omitempty"`
	// Auth overrides the plugin's auth for the quota call only.
	Auth *Auth `json:"auth,omitempty"`

	// Type is the quota unit: "currency", "tokens", "points" or "unlimited".
	Type string `json:"type,omitempty"`
	// Currency is the default currency when CurrencyPath yields nothing.
	Currency string `json:"currency,omitempty"`
	// Scale divides raw amounts (e.g. New-API points -> USD: 500000).
	Scale float64 `json:"scale,omitempty"`

	// Total is the path to the total allowance or balance.
	Total string `json:"total,omitempty"`
	// Remaining is the path to the remaining balance.
	Remaining string `json:"remaining,omitempty"`
	// Used is the path to the consumed amount.
	Used string `json:"used,omitempty"`
	// Currency is the path to the currency code.
	CurrencyPath string `json:"currency_path,omitempty"`
	// Unlimited is a bool path: when true the balance is unlimited.
	Unlimited string `json:"unlimited,omitempty"`
	// Available is a bool path that is false when the account is in arrears.
	Available string `json:"available,omitempty"`
	// ExpiresAt is a path to a unix-seconds expiry timestamp.
	ExpiresAt string `json:"expires_at,omitempty"`
	// ExpiresAtMs is a path to a unix-milliseconds expiry timestamp.
	ExpiresAtMs string `json:"expires_at_ms,omitempty"`
	// ResetAt is a path to a unix-seconds renewal timestamp.
	ResetAt string `json:"reset_at,omitempty"`
	// Success is a bool path that must be true for the response to be trusted.
	Success string `json:"success,omitempty"`
	// Message is a path to an error message used when Success is false.
	Message string `json:"message,omitempty"`

	// Derive fills a missing amount from the other two. Values:
	// "total=remaining+used", "remaining=total-used", "used=total-remaining".
	Derive string `json:"derive,omitempty"`
}

// Validate checks the spec is internally consistent.
func (q *QuotaSpec) Validate(driverID string) error {
	if strings.TrimSpace(q.Path) == "" {
		return fmt.Errorf("driver %s: quota.path is required", driverID)
	}
	if q.Method != "" && !strings.EqualFold(q.Method, "GET") && !strings.EqualFold(q.Method, "POST") {
		return fmt.Errorf("driver %s: quota.method must be GET or POST", driverID)
	}
	if q.Total == "" && q.Remaining == "" && q.Used == "" && q.Unlimited == "" {
		return fmt.Errorf("driver %s: quota needs at least one of total, remaining, used or unlimited", driverID)
	}
	if q.Scale < 0 {
		return fmt.Errorf("driver %s: quota.scale must not be negative", driverID)
	}
	if q.Type != "" && !validQuotaType(q.Type) {
		return fmt.Errorf("driver %s: unknown quota.type %q", driverID, q.Type)
	}
	if q.Derive != "" {
		switch q.Derive {
		case "total=remaining+used", "remaining=total-used", "used=total-remaining":
		default:
			return fmt.Errorf("driver %s: unknown quota.derive %q", driverID, q.Derive)
		}
	}
	if q.Auth != nil {
		if err := q.Auth.Normalize(); err != nil {
			return fmt.Errorf("driver %s: quota.auth: %w", driverID, err)
		}
	}
	return nil
}

func validQuotaType(t string) bool {
	switch t {
	case model.QuotaTypeCurrency, model.QuotaTypeTokens, model.QuotaTypePoints, model.QuotaTypeUnlimited:
		return true
	}
	return false
}

// resolvePath walks a dotted path with optional [index] array steps.
//
// Returning (nil, false) rather than an error keeps a missing optional field
// from failing the whole fetch: a vendor that omits total_credits should still
// report its remaining balance.
// ResolvePath 按点路径读取 JSON 值，供管理面与任务面共享。
func ResolvePath(root any, path string) (any, bool) { return resolvePath(root, path) }

func resolvePath(root any, path string) (any, bool) {
	if path == "" {
		return nil, false
	}
	cur := root
	for _, seg := range splitPath(path) {
		// A named step descends through an object. A bare "[0]" step (empty
		// name) is only valid directly against an array.
		if seg.name != "" {
			m, ok := cur.(map[string]any)
			if !ok {
				return nil, false
			}
			next, found := m[seg.name]
			if !found {
				return nil, false
			}
			cur = next
		}
		if seg.hasIndex {
			arr, ok := cur.([]any)
			if !ok || seg.index < 0 || seg.index >= len(arr) {
				return nil, false
			}
			cur = arr[seg.index]
		}
	}
	return cur, true
}

type pathSeg struct {
	name     string
	index    int
	hasIndex bool
	wildcard bool
}

// splitPath parses "a.b[0].c" into segments.
//
// A step may address an array element ("[0]") or every element of an array
// ("[]" or "[*]"). The wildcard form is what a manifest uses to reach a
// collection of artifacts such as "data[].url".
func splitPath(path string) []pathSeg {
	var out []pathSeg
	for _, raw := range strings.Split(path, ".") {
		if raw == "" {
			continue
		}
		name := raw
		seg := pathSeg{index: -1}
		if i := strings.IndexByte(raw, '['); i >= 0 {
			name = raw[:i]
			if j := strings.IndexByte(raw[i:], ']'); j > 0 {
				inner := raw[i+1 : i+j]
				if inner == "" || inner == "*" {
					seg.wildcard = true
				} else if n, err := strconv.Atoi(inner); err == nil {
					seg.index = n
					seg.hasIndex = true
				}
			}
		}
		seg.name = name
		out = append(out, seg)
	}
	return out
}

// ResolvePathAll reads every value a path addresses.
//
// Array wildcards expand to one result per element, so a manifest can name a
// collection of artifacts ("data[].url") without knowing how many there are.
func ResolvePathAll(root any, path string) []any {
	if path == "" {
		return nil
	}
	return walkPath(root, splitPath(path))
}

// walkPath applies the remaining segments to a value and collects the results.
func walkPath(current any, segments []pathSeg) []any {
	if len(segments) == 0 {
		return []any{current}
	}
	seg := segments[0]
	rest := segments[1:]

	if seg.name != "" {
		object, ok := current.(map[string]any)
		if !ok {
			return nil
		}
		next, found := object[seg.name]
		if !found {
			return nil
		}
		current = next
	}
	if seg.wildcard {
		array, ok := current.([]any)
		if !ok {
			return nil
		}
		var out []any
		for _, item := range array {
			out = append(out, walkPath(item, rest)...)
		}
		return out
	}
	if seg.hasIndex {
		array, ok := current.([]any)
		if !ok || seg.index < 0 || seg.index >= len(array) {
			return nil
		}
		current = array[seg.index]
	}
	return walkPath(current, rest)
}

// toFloat coerces a JSON value to a number. Vendors send amounts as both
// numbers and quoted strings, so both are accepted.
func toFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	case string:
		s := strings.TrimSpace(n)
		if s == "" {
			return 0, false
		}
		f, err := strconv.ParseFloat(s, 64)
		return f, err == nil
	case bool:
		if n {
			return 1, true
		}
		return 0, true
	default:
		return 0, false
	}
}

// toBool coerces a JSON value to a boolean.
func toBool(v any) (bool, bool) {
	switch b := v.(type) {
	case bool:
		return b, true
	case string:
		parsed, err := strconv.ParseBool(strings.TrimSpace(b))
		return parsed, err == nil
	case float64:
		return b != 0, true
	default:
		return false, false
	}
}

// toTime interprets a numeric field as a unix timestamp, in seconds or ms.
func toTime(v any, millis bool) *time.Time {
	f, ok := toFloat(v)
	if !ok || f <= 0 {
		return nil
	}
	if millis {
		f /= 1000
	}
	// Guard against nanosecond timestamps arriving where seconds are expected.
	if f > 1e15 {
		f /= 1e9
	} else if f > 1e12 {
		f /= 1e3
	}
	t := time.Unix(int64(f), 0)
	return &t
}

// ParseQuota builds a ProviderQuota from a decoded JSON body using the spec.
//
// All fields are optional except that at least one amount must resolve; the
// caller decides whether a partial result is usable.
func (q *QuotaSpec) Parse(body []byte) (*model.ProviderQuota, error) {
	var root any
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	if err := dec.Decode(&root); err != nil {
		return nil, fmt.Errorf("quota response is not JSON: %w", err)
	}
	return q.ParseValue(root)
}

// ParseValue is Parse for an already-decoded body.
func (q *QuotaSpec) ParseValue(root any) (*model.ProviderQuota, error) {
	// A declared success flag that is false means the body carries an error
	// message rather than a balance; reporting a zero balance instead would
	// look like a depleted account and wrongly trip failover.
	if q.Success != "" {
		if v, ok := resolvePath(root, q.Success); ok {
			if ok2, isBool := toBool(v); isBool && !ok2 {
				msg := "upstream reported failure"
				if q.Message != "" {
					if m, ok := resolvePath(root, q.Message); ok {
						if s, isStr := m.(string); isStr && s != "" {
							msg = s
						}
					}
				}
				return nil, fmt.Errorf("%s", msg)
			}
		}
	}

	scale := q.Scale
	if scale == 0 {
		scale = 1
	}
	get := func(path string) (float64, bool) {
		if path == "" {
			return 0, false
		}
		v, ok := resolvePath(root, path)
		if !ok {
			return 0, false
		}
		f, ok := toFloat(v)
		if !ok {
			return 0, false
		}
		return f / scale, true
	}

	total, hasTotal := get(q.Total)
	remaining, hasRemaining := get(q.Remaining)
	used, hasUsed := get(q.Used)

	// Fill the missing amount so the console can render a ratio.
	switch q.Derive {
	case "total=remaining+used":
		if !hasTotal && hasRemaining && hasUsed {
			total, hasTotal = remaining+used, true
		}
	case "remaining=total-used":
		if !hasRemaining && hasTotal && hasUsed {
			remaining, hasRemaining = total-used, true
		}
	case "used=total-remaining":
		if !hasUsed && hasTotal && hasRemaining {
			used, hasUsed = total-remaining, true
		}
	}
	if !hasTotal && hasRemaining && hasUsed {
		total, hasTotal = remaining+used, true
	}
	if !hasUsed && hasTotal && hasRemaining {
		used, hasUsed = total-remaining, true
	}
	if !hasRemaining && hasTotal && hasUsed {
		remaining, hasRemaining = total-used, true
	}

	quota := &model.ProviderQuota{
		Type:          q.Type,
		Currency:      q.Currency,
		LastCheckedAt: time.Now(),
	}
	if quota.Type == "" {
		quota.Type = model.QuotaTypeCurrency
	}
	if quota.Currency == "" {
		quota.Currency = "USD"
	}
	if q.CurrencyPath != "" {
		if v, ok := resolvePath(root, q.CurrencyPath); ok {
			if s, isStr := v.(string); isStr && s != "" {
				quota.Currency = s
			}
		}
	}

	// An unlimited flag supersedes any numeric reading.
	if q.Unlimited != "" {
		if v, ok := resolvePath(root, q.Unlimited); ok {
			if b, isBool := toBool(v); isBool && b {
				quota.Type = model.QuotaTypeUnlimited
				quota.Remaining = -1
				quota.Total = 0
				quota.Used = 0
				quota.UsagePercent = 0
				quota.IsDepleted = false
				applyQuotaTimes(quota, q, root)
				return quota, nil
			}
		}
	}

	if !hasTotal && !hasRemaining && !hasUsed {
		return nil, fmt.Errorf("no balance field resolved from the response")
	}

	if hasTotal {
		quota.Total = total
	}
	if hasRemaining {
		quota.Remaining = remaining
	}
	if hasUsed {
		quota.Used = used
	}
	if quota.Used < 0 {
		quota.Used = 0
	}
	if quota.Total > 0 {
		quota.UsagePercent = (quota.Used / quota.Total) * 100
		if quota.UsagePercent > 100 {
			quota.UsagePercent = 100
		}
		if quota.UsagePercent < 0 {
			quota.UsagePercent = 0
		}
	}
	quota.IsDepleted = hasRemaining && quota.Remaining <= 0
	if q.Available != "" {
		if v, ok := resolvePath(root, q.Available); ok {
			if b, isBool := toBool(v); isBool && !b {
				quota.IsDepleted = true
			}
		}
	}
	applyQuotaTimes(quota, q, root)
	return quota, nil
}

func applyQuotaTimes(quota *model.ProviderQuota, q *QuotaSpec, root any) {
	if q.ExpiresAt != "" {
		if v, ok := resolvePath(root, q.ExpiresAt); ok {
			quota.ExpiresAt = toTime(v, false)
		}
	}
	if q.ExpiresAtMs != "" {
		if v, ok := resolvePath(root, q.ExpiresAtMs); ok {
			quota.ExpiresAt = toTime(v, true)
		}
	}
	if q.ResetAt != "" {
		if v, ok := resolvePath(root, q.ResetAt); ok {
			quota.ResetAt = toTime(v, false)
		}
	}
}
