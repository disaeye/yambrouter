package responses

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

func rawObjectFields(body []byte) (map[string]json.RawMessage, error) {
	if len(body) == 0 {
		return nil, nil
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(body, &m); err != nil {
		return nil, err
	}
	return m, nil
}

// splitDataURL separates a data URL into media type and base64 payload.
func splitDataURL(u string) (media, data string, ok bool) {
	const prefix = "data:"
	if len(u) < len(prefix) || u[:len(prefix)] != prefix {
		return "", "", false
	}
	rest := u[len(prefix):]
	semi := -1
	for i := 0; i < len(rest); i++ {
		if rest[i] == ';' {
			semi = i
			break
		}
	}
	if semi < 0 {
		return "", "", false
	}
	media = rest[:semi]
	after := rest[semi+1:]
	const b64 = "base64,"
	if len(after) < len(b64) || after[:len(b64)] != b64 {
		return "", "", false
	}
	return media, after[len(b64):], true
}

// joinDataURL builds a data URL from media type and base64 payload.
func joinDataURL(media, data string) string {
	if media == "" {
		media = "application/octet-stream"
	}
	return "data:" + media + ";base64," + data
}
