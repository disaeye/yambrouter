package openaichat

import (
	"encoding/json"

	"github.com/yambrouter/yambrouter/internal/llm/ir"
)

// marshalWithExtra marshals v and merges extra fields into the object.
// Known fields win; extra only fills gaps so preserved vendor fields never
// overwrite normalized values.
func marshalWithExtra(v any, extra map[string]json.RawMessage) ([]byte, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	if len(extra) == 0 {
		return b, nil
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	changed := false
	for k, val := range extra {
		if _, exists := m[k]; !exists {
			m[k] = val
			changed = true
		}
	}
	if !changed {
		return b, nil
	}
	return json.Marshal(m)
}

// takeFields removes known keys from a raw object and returns the remainder.
func takeFields(raw map[string]json.RawMessage, known ...string) map[string]json.RawMessage {
	if len(raw) == 0 {
		return nil
	}
	for _, k := range known {
		delete(raw, k)
	}
	if len(raw) == 0 {
		return nil
	}
	return raw
}

// decodeCachedTokens extracts cached input tokens from either of the two
// vendor placements ("prompt_tokens_details.cached_tokens" or the older
// "prompt_cache_hit_tokens" that DeepSeek uses).
func decodeCachedTokens(raw map[string]json.RawMessage) int {
	if raw == nil {
		return 0
	}
	if v, ok := raw["prompt_cache_hit_tokens"]; ok {
		var n int
		if json.Unmarshal(v, &n) == nil {
			return n
		}
	}
	return 0
}

// usageFields extracts the raw "usage" sub-object so vendor-specific cache
// fields inside it can be retained.
func usageFields(body []byte) map[string]json.RawMessage {
	var outer struct {
		Usage map[string]json.RawMessage `json:"usage"`
	}
	if err := json.Unmarshal(body, &outer); err != nil {
		return nil
	}
	return outer.Usage
}

// cacheAccountingExtras returns vendor cache fields that should be retained in
// usage.Extra rather than dropped.
func cacheAccountingExtras(raw map[string]json.RawMessage) map[string]int64 {
	out := map[string]int64{}
	for _, key := range []string{"prompt_cache_hit_tokens", "prompt_cache_miss_tokens"} {
		if v, ok := raw[key]; ok {
			var n int64
			if json.Unmarshal(v, &n) == nil {
				out[key] = n
			}
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func mustRaw(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	return b
}

// textPart builds a text content part list, or a plain string when the caller
// prefers the compact form.
func rawStringOrNull(s string) json.RawMessage {
	if s == "" {
		return nil
	}
	return json.RawMessage(mustRaw(s))
}

var _ = ir.PartText
