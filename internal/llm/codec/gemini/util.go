package gemini

import (
	"encoding/json"
)

// marshalWithExtra marshals v and merges extra fields into the object.
// Known fields win; extra only fills gaps.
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

func mustRaw(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	return b
}
