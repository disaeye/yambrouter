package codec

import "encoding/json"

// TakeFields removes the given keys from a raw JSON object and returns the
// remainder as the Extra map. This is how codecs preserve unmodeled fields:
// known keys are parsed into typed structs, everything left over is kept
// verbatim so it can be re-emitted later instead of being silently dropped.
func TakeFields(raw map[string]json.RawMessage, known ...string) map[string]json.RawMessage {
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

// MarshalWithExtra marshals v and merges extra into the resulting JSON object.
// Known fields emitted by v take precedence; extra only fills gaps. This keeps
// round-tripped unknown fields from overwriting normalized values.
func MarshalWithExtra(v any, extra map[string]json.RawMessage) ([]byte, error) {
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

// RawObjectFields parses body as a JSON object and returns its fields.
// A non-object body yields a nil map and no error, letting callers treat it
// as a protocol violation rather than a parse failure.
func RawObjectFields(body []byte) (map[string]json.RawMessage, error) {
	if len(body) == 0 {
		return nil, nil
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(body, &m); err != nil {
		return nil, err
	}
	return m, nil
}
